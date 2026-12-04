package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zummed/corbie/client/cli"
	"github.com/zummed/corbie/identity"
	"github.com/zummed/corbie/manual"
	"github.com/zummed/corbie/role"
	_ "github.com/zummed/corbie/runner"

	_ "github.com/zummed/corbie/machine/agent"
	_ "github.com/zummed/corbie/machine/flow"
	_ "github.com/zummed/corbie/machine/statechart"
	_ "github.com/zummed/corbie/plugin/bundled"
)

func TestMain(m *testing.M) {
	role.Main()
	// No test reads or runs the config of the person running the tests.
	home, err := os.MkdirTemp("", "corbie-config-home")
	if err != nil {
		panic(err)
	}
	if err := os.Setenv("XDG_CONFIG_HOME", home); err != nil {
		panic(err)
	}
	if err := os.Unsetenv("CORBIE_CONFIG"); err != nil {
		panic(err)
	}
	if err := os.Unsetenv("CORBIE_STORE"); err != nil {
		panic(err)
	}
	status := m.Run()
	if err := os.RemoveAll(home); err != nil {
		panic(err)
	}
	os.Exit(status)
}

// machine is one machine's config, and a way to run commands on it.
type machine struct {
	t      *testing.T
	config string
}

// run runs one command and gives its exit status, its result and what it
// said along the way.
func (m machine) run(stdin string, args ...string) (int, string, string) {
	m.t.Helper()
	return m.runFor(30*time.Second, stdin, args...)
}

// runFor runs corbie as run does, stopping it after a time.
func (m machine) runFor(limit time.Duration, stdin string, args ...string) (int, string, string) {
	m.t.Helper()
	var out, said bytes.Buffer
	full := append(args, "--config", m.config)
	// Not a deadline: a runner takes a context's deadline for its host's
	// limit, and takes no job it could not finish before it.
	ctx, cancel := context.WithCancel(context.Background())
	defer time.AfterFunc(limit, cancel).Stop()
	defer cancel()
	status := cli.Run(ctx, cli.Commands, full, strings.NewReader(stdin), false, &out, &said)
	return status, out.String(), said.String()
}

func (m machine) ok(stdin string, args ...string) string {
	m.t.Helper()
	status, out, said := m.run(stdin, args...)
	if status != 0 {
		m.t.Fatalf("corbie %s ended %d:\n%s%s", strings.Join(args, " "), status, out, said)
	}
	return out
}

// recorded records a file as a tree of one file, as corbie run submit does,
// with the flags given, and gives its location: / and the file's name
// without its extension. A run of it is started by its location.
func (m machine) recorded(file string, flags ...string) string {
	m.t.Helper()
	m.ok("", append([]string{"run", "submit", file}, flags...)...)
	return "/" + strings.TrimSuffix(strings.TrimSuffix(filepath.Base(file), ".js"), ".yaml")
}

func files(t *testing.T, contents map[string]string) string {
	dir := t.TempDir()
	for name, text := range contents {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

const hello = `flow: hello
input: { name: any }
stages:
  greet:
    job: { script: ./greet.js, input: { name: "${input.name}" } }
output: ${stages.greet.output}
`

func TestTestNeedsNothingSetUp(t *testing.T) {
	m := machine{t, t.TempDir()}
	dir := files(t, map[string]string{"hello.yaml": hello, "greet.js": `return { text: "hello " + input.name }`})
	out := m.ok("", "test", filepath.Join(dir, "hello.yaml"), "--input", `{"name": "world"}`, "--json")
	var run map[string]any
	if err := json.Unmarshal([]byte(out), &run); err != nil || run["status"] != "done" || run["output"].(map[string]any)["text"] != "hello world" {
		t.Fatalf("corbie test printed %s", out)
	}
	if entries, _ := os.ReadDir(m.config); len(entries) != 0 {
		t.Fatal("corbie test left a config behind")
	}
	// A run that does not end well fails the command.
	bad := files(t, map[string]string{"hello.yaml": hello, "greet.js": `throw new Error("no")`})
	if status, _, _ := m.run("", "test", filepath.Join(bad, "hello.yaml"), "--input", `{"name": "x"}`); status != 1 {
		t.Fatalf("a failed run ended the command with %d", status)
	}
	// A definition with mistakes is a failure that lists them, and a flag
	// written wrong is a mistake in how the command was written.
	wrong := files(t, map[string]string{"hello.yaml": strings.Replace(hello, "stages.greet", "stages.missing", 1), "greet.js": ""})
	if status, _, said := m.run("", "test", filepath.Join(wrong, "hello.yaml")); status != 1 || !strings.Contains(said, `no stage named "missing"`) {
		t.Fatalf("a wrong definition: %d %s", status, said)
	}
	if status, _, _ := m.run("", "test", filepath.Join(dir, "hello.yaml"), "--no-such-flag"); status != 2 {
		t.Fatalf("an unknown flag ended the command with %d", status)
	}
}

// With --json, corbie test prints one value: its run, with each other run it
// shows as others.
func Test_client_test_prints_one_value_in_json(t *testing.T) {
	m := machine{t, t.TempDir()}
	dir := files(t, map[string]string{
		// The flow waits for the keyed run's answer, so that run is there
		// when the flow ends.
		"shop.yaml": "flow: shop\nallow: [send:box]\nstages:\n  ask: { job: { call: box, key: ann } }\n",
		"box.yaml": "statechart: box\nlifetime: keyed\ninitial: open\nstates:\n" +
			"  open: { on: { call: { go: open, send: { to: \"${event.from}\", event: total, data: 2 } } } }\n",
	})
	out := m.ok("", "test", filepath.Join(dir, "shop.yaml"), "--in", dir, "--json")
	var run struct {
		Machine string
		Others  []struct{ Machine, Key string }
	}
	if err := json.Unmarshal([]byte(out), &run); err != nil || run.Machine != "shop" || len(run.Others) != 1 ||
		run.Others[0].Machine != "box" || run.Others[0].Key != "ann" {
		t.Fatalf("corbie test --json printed %s", out)
	}
}

func TestAScriptFileIsSubmittedAsItIs(t *testing.T) {
	m := machine{t, t.TempDir()}
	dir := files(t, map[string]string{"double.js": `return input.n * 2`, "reads.js": `return fs.read("/etc/hostname")`})
	out := m.ok("", "test", filepath.Join(dir, "double.js"), "--input", `{"n": 21}`, "--json")
	if !strings.Contains(out, `"output":42`) {
		t.Fatalf("a script file printed %s", out)
	}
	// With nothing allowed on the command line, the script may do nothing
	// outside itself.
	if status, out, _ := m.run("", "test", filepath.Join(dir, "reads.js")); status != 1 || !strings.Contains(out, "denied") {
		t.Fatalf("a script allowed nothing printed (%d) %s", status, out)
	}
}

// A script file given --files loads them, each path read as a job's files:
// reads it, and runs alone.
func Test_client_a_script_file_loads_its_files(t *testing.T) {
	m := machine{t, t.TempDir()}
	dir := files(t, map[string]string{"sub/double.js": `return require("./lib.js").double(input.n)`,
		"sub/lib.js": `exports.double = (n) => n * 2`})
	script := filepath.Join(dir, "sub", "double.js")
	if out := m.ok("", "test", script, "--files", "./lib.js", "--input", `{"n": 21}`, "--json"); !strings.Contains(out, `"output":42`) {
		t.Fatalf("a script given --files ./lib.js printed %s", out)
	}
	// ./ is the script's directory, and a path with no ./ is from the
	// directory the command runs in.
	from, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(from) }()
	for _, given := range []string{"./lib.js", "sub/lib.js"} {
		if out := m.ok("", "test", "sub/double.js", "--files", given, "--input", `{"n": 21}`, "--json"); !strings.Contains(out, `"output":42`) {
			t.Fatalf("a script in sub/ given --files %s printed %s", given, out)
		}
	}
	// Without it, the script may not load the file.
	if status, out, _ := m.run("", "test", script, "--input", `{"n": 21}`); status != 1 || !strings.Contains(out, "not among the files the job lists") {
		t.Fatalf("a script given no --files ended %d: %s", status, out)
	}
	// A file that is not there is a problem of the script, and nothing runs.
	if status, out, said := m.run("", "test", script, "--files", "./missing.js"); status != 1 || !strings.Contains(said, "missing.js") || out != "" {
		t.Fatalf("a script given --files ./missing.js ended %d: %s%s", status, out, said)
	}
}

func TestInitRunSubmitStart(t *testing.T) {
	m := machine{t, filepath.Join(t.TempDir(), "config")}
	storeDir := filepath.Join(t.TempDir(), "store")
	out := m.ok("", "init", "--store", storeDir, "--name", "box")
	for _, want := range []string{"box-controller", "box-runner", "box-client", "A directory keeps no one out", "The ceiling is empty"} {
		if !strings.Contains(out, want) {
			t.Fatalf("init printed nothing of %q:\n%s", want, out)
		}
	}
	dir := files(t, map[string]string{"hello.yaml": hello, "greet.js": `return { text: "hello " + input.name }`})
	roles := make(chan int, 1)
	var stop context.CancelFunc
	start := func() {
		var ctx context.Context
		ctx, stop = context.WithCancel(context.Background())
		go func() {
			var out, said bytes.Buffer
			roles <- cli.Run(ctx, cli.Commands, []string{"start", "controller", "--interval", "200ms", "runner", "--interval", "200ms", "--config", m.config}, strings.NewReader(""), false, &out, &said)
		}()
	}
	start()
	defer func() { stop() }()
	if out := m.ok("", "run", "submit", filepath.Join(dir, "hello.yaml")); out != "/hello   transient   recorded\n" {
		t.Fatalf("the file was recorded as %q", out)
	}
	stop()
	<-roles

	// With the controller stopped, a start waits for one to take it, and
	// prints the run's ID once one has.
	type ended struct {
		status    int
		out, said string
	}
	started := make(chan ended, 1)
	go func() {
		status, out, said := m.run("", "run", "start", "/hello", "--input", `{"name": "directory"}`, "--label", "team=ops")
		started <- ended{status, out, said}
	}()
	time.Sleep(3 * time.Second)
	start()
	e := <-started
	id := strings.TrimSpace(e.out)
	if e.status != 0 || strings.ContainsAny(id, " \n") || !strings.HasPrefix(id, "box-client/") || e.said != "waiting up to 15m for a controller to take it: is one running?\n" {
		t.Fatalf("the start ended %d, printed %q and said %q", e.status, e.out, e.said)
	}
	if out := m.ok("", "run", "show", id, "--wait", "--json"); !strings.Contains(out, `"status":"done"`) || !strings.Contains(out, "hello directory") {
		t.Fatalf("the run ended as %s", out)
	}
	// A row of the listing shows how long ago the run's latest step was
	// written, and the run's labels.
	if out := m.ok("", "run", "ls", "--all", "--label", "team=ops"); !strings.Contains(out, id) || !regexp.MustCompile(`  step \d+  \d+s ago  `).MatchString(out) || !strings.Contains(out, "  labels: team=ops\n") {
		t.Fatalf("ls printed %s", out)
	}
	if out := m.ok("", "run", "ls", "--all", "--label", "team=ops", "--json"); !strings.Contains(out, `"stepped":"`) {
		t.Fatalf("ls --json printed %s", out)
	}
	if out := m.ok("", "run", "show", id, "--definition"); !strings.Contains(out, `"name":"hello"`) {
		t.Fatalf("the definition printed %s", out)
	}
	// A run that does not exist is a failure that says so.
	if status, _, said := m.run("", "run", "show", "box-client/20200101T000000.000Z-0000000000"); status != 1 || !strings.Contains(said, "no such run") {
		t.Fatalf("no such run: %d %s", status, said)
	}
	// With no ceiling, a script that reads a file is denied, and the fix
	// names the command that changes it. The script's own list allowed it,
	// so nothing is said of adding to the command line.
	// A script file submitted with --files loads them where it runs.
	loads := files(t, map[string]string{"double.js": `return require("./lib.js").double(input.n)`, "lib.js": `exports.double = (n) => n * 2`})
	if out := m.ok("", "run", "start", m.recorded(filepath.Join(loads, "double.js"), "--files", "./lib.js"), "--input", `{"n": 21}`, "--wait", "--json"); !strings.Contains(out, `"output":42`) {
		t.Fatalf("a script submitted with --files ./lib.js ended as %s", out)
	}
	reads := files(t, map[string]string{"reads.js": `return fs.read("/etc/hostname")`})
	_, out, _ = m.run("", "run", "start", m.recorded(filepath.Join(reads, "reads.js"), "--allow", "disk"), "--wait")
	if !strings.Contains(out, "denied") || !strings.Contains(out, "corbie controller enrol box-client --allow fs.read:/etc/hostname") || strings.Contains(out, "add to the command") {
		t.Fatalf("a denied run printed %s", out)
	}
	m.ok("", "controller", "enrol", "box-client", "--allow", "fs.read:/etc/hostname")
	m.ok("", "runner", "trust", "box-controller", "--allow", "fs.read:/etc/hostname")
	if _, out, _ := m.run("", "run", "start", "/reads", "--wait"); !strings.Contains(out, "done") {
		t.Fatalf("after the ceilings were raised: %s", out)
	}
	stop()
	<-roles
}

// With no --store, the store is the directory store in the config, and the
// roles run on it as on any other.
func TestInitWithNoStoreSetsItUpInTheConfig(t *testing.T) {
	t.Setenv("CORBIE_STORE", "")
	m := machine{t, filepath.Join(t.TempDir(), "config")}
	out := m.ok("", "init", "--name", "box")
	storeDir := filepath.Join(m.config, "store")
	if !strings.Contains(out, "The store is "+storeDir+".") || !strings.Contains(out, "To change that: corbie init --ceiling all") {
		t.Fatalf("init with no --store printed:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(storeDir, "version")); err != nil {
		t.Fatalf("the store was not set up in the config: %v", err)
	}
	// A party keeps its name: init again with another is refused, and with
	// the same one or none it sets up the same three.
	if status, _, said := m.run("", "init", "--name", "laptop"); status != 1 || !strings.Contains(said, "this config holds box-controller, and a party keeps the name it was made with") {
		t.Fatalf("init with another name ended %d, and said:\n%s", status, said)
	}
	for _, again := range [][]string{{"init", "--name", "box"}, {"init"}} {
		if out := m.ok("", again...); !strings.Contains(out, "box-client") {
			t.Fatalf("corbie %s printed:\n%s", strings.Join(again, " "), out)
		}
	}
	m.staying("start", "controller", "--interval", "20ms", "runner", "--interval", "20ms")
	dir := files(t, map[string]string{"one.js": `return 1`})
	if out := m.ok("", "run", "start", m.recorded(filepath.Join(dir, "one.js")), "--wait", "--json"); !strings.Contains(out, `"status":"done"`) || !strings.Contains(out, `"output":1`) {
		t.Fatalf("the run ended as %s", out)
	}
}

// The three steps of enrolling across machines join into one line.
func TestEnrolPipe(t *testing.T) {
	ctl := machine{t, filepath.Join(t.TempDir(), "ctl")}
	laptop := machine{t, filepath.Join(t.TempDir(), "laptop")}
	storeDir := filepath.Join(t.TempDir(), "store")
	ctl.ok("", "controller", "card", "--store", storeDir, "--name", "ctl")

	_, card, said := laptop.run("", "runner", "card", "--name", "laptop")
	if strings.Count(card, "\n") != 1 || !strings.HasPrefix(card, "corbie-card:runner:laptop:") || !strings.Contains(said, "laptop") {
		t.Fatalf("runner card printed %q and said %q", card, said)
	}
	_, enrolled, said := ctl.run(card, "controller", "enrol", "-", "--tags", "laptop")
	lines := strings.Split(strings.TrimSpace(enrolled), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "corbie-card:controller:ctl:") || lines[1] != storeDir {
		t.Fatalf("enrol printed %q (said %q)", enrolled, said)
	}
	laptop.ok(enrolled, "runner", "trust", "-", "--ceiling", "disk,exec")
	if out := ctl.ok("", "controller", "parties"); !strings.Contains(out, "laptop") || !strings.Contains(out, "tags: laptop") {
		t.Fatalf("the controller's parties: %s", out)
	}
	// Enrolled again by name with no tags named, the tags stay, and only
	// --tags none takes them away.
	ctl.ok("", "controller", "enrol", "laptop")
	if out := ctl.ok("", "controller", "parties"); !strings.Contains(out, "tags: laptop") {
		t.Fatalf("enrolled again with nothing named, the runner's tags are gone: %s", out)
	}
	ctl.ok("", "controller", "enrol", "laptop", "--tags", "none")
	if out := ctl.ok("", "controller", "parties"); strings.Contains(out, "tags: laptop") {
		t.Fatalf("with --tags none, the runner still has its tags: %s", out)
	}
	ctl.ok("", "controller", "enrol", "laptop", "--tags", "laptop")
	// A step given empty input trusts nothing and says what it expected.
	if status, _, said := laptop.run("", "runner", "trust", "-"); status != 2 || !strings.Contains(said, "was expected") {
		t.Fatalf("trust on empty input: %d %s", status, said)
	}
	// Another key under a used name is refused unless it replaces.
	other := machine{t, filepath.Join(t.TempDir(), "other")}
	_, otherCard, _ := other.run("", "runner", "card", "--name", "laptop")
	if status, out, said := ctl.run(otherCard, "controller", "enrol", "-"); status != 1 || out != "" || !strings.Contains(said, "already used with another key") {
		t.Fatalf("a different key under a used name: %d %q %s", status, out, said)
	}
	ctl.ok(otherCard, "controller", "enrol", "-", "--replace")
	// A client's card where a controller's is needed is refused.
	_, clientCard, _ := laptop.run("", "client", "card", "--name", "someone")
	if status, _, said := laptop.run(clientCard+" "+storeDir, "runner", "trust", "-"); status != 1 || !strings.Contains(said, "controller's is needed") {
		t.Fatalf("a client's card given to runner trust: %d %s", status, said)
	}
}

// A runner's prefixes are given with --at on both sides, shown, and set
// again as tags are.
func TestEnrolAtPrefixes(t *testing.T) {
	ctl := machine{t, filepath.Join(t.TempDir(), "ctl")}
	tools := machine{t, filepath.Join(t.TempDir(), "tools")}
	storeDir := filepath.Join(t.TempDir(), "store")
	ctl.ok("", "controller", "card", "--store", storeDir, "--name", "ctl")
	_, card, _ := tools.run("", "runner", "card", "--name", "tools")
	_, enrolled, said := ctl.run(card, "controller", "enrol", "-", "--tags", "onprem", "--at", "/netops/tools")
	if !strings.Contains(said, "at or under /netops/tools, with the tags: onprem") {
		t.Fatalf("enrol said %q", said)
	}
	if _, _, said := tools.run(enrolled, "runner", "trust", "-", "--at", "/netops/tools"); !strings.Contains(said, "at or under /netops/tools") {
		t.Fatalf("trust said %q", said)
	}
	parties := func(want string) {
		t.Helper()
		if out := ctl.ok("", "controller", "parties"); !strings.Contains(out, want) {
			t.Fatalf("the controller's parties do not show %q: %s", want, out)
		}
	}
	parties("at: /netops/tools")
	// Named again with no --at, the prefixes stay, on both sides.
	ctl.ok("", "controller", "enrol", "tools", "--tags", "gpu")
	parties("at: /netops/tools")
	if _, _, said := tools.run("", "runner", "trust", "ctl", "--ceiling", "exec"); !strings.Contains(said, "at or under /netops/tools") {
		t.Fatalf("trust again said %q", said)
	}
	// --at / is every tree again, and is shown.
	ctl.ok("", "controller", "enrol", "tools", "--at", "/")
	parties("at: /\n")
	if _, _, said := tools.run("", "runner", "trust", "ctl", "--at", "/"); !strings.Contains(said, "at or under /\n") {
		t.Fatalf("trust with --at / said %q", said)
	}
	// A prefix is a location with no *, and none is no prefix. A client is
	// given no --at.
	for _, bad := range []string{"none", "/netops/*", "netops"} {
		if status, _, said := ctl.run("", "controller", "enrol", "tools", "--at", bad); status != 2 || !strings.Contains(said, "--at") {
			t.Fatalf("enrol --at %s: %d %s", bad, status, said)
		}
		if status, _, _ := tools.run("", "runner", "trust", "ctl", "--at", bad); status != 2 {
			t.Fatalf("trust --at %s ended %d", bad, status)
		}
	}
	parties("at: /\n")
	_, clientCard, _ := tools.run("", "client", "card", "--name", "someone")
	if status, _, said := ctl.run(clientCard, "controller", "enrol", "-", "--at", "/x"); status != 2 || !strings.Contains(said, "--at") {
		t.Fatalf("a client enrolled with --at: %d %s", status, said)
	}
}

// A replacement keeps the prefixes of the one it replaces, on both sides,
// unless the command names --at, and gets no tags or ceiling it is not
// given.
func TestReplacementKeepsPrefixes(t *testing.T) {
	ctl := machine{t, filepath.Join(t.TempDir(), "ctl")}
	tools := machine{t, filepath.Join(t.TempDir(), "tools")}
	ctl.ok("", "controller", "card", "--store", filepath.Join(t.TempDir(), "store"), "--name", "ctl")
	_, card, _ := tools.run("", "runner", "card", "--name", "tools")
	enrolled := ctl.ok(card, "controller", "enrol", "-", "--tags", "onprem", "--at", "/netops/tools")
	tools.ok(enrolled, "runner", "trust", "-", "--ceiling", "exec", "--at", "/netops/tools")
	shown := func() string {
		t.Helper()
		var rows []struct {
			Name string
			Tags []string
			At   []string
		}
		if err := json.Unmarshal([]byte(ctl.ok("", "controller", "parties", "--json")), &rows); err != nil || len(rows) != 1 {
			t.Fatalf("the parties: %v %+v", err, rows)
		}
		if len(rows[0].Tags) != 0 {
			t.Fatalf("the replacement was given the old tags: %+v", rows[0])
		}
		return strings.Join(rows[0].At, ",")
	}

	// The controller's side: a new key, with --replace and no --at.
	again := machine{t, filepath.Join(t.TempDir(), "again")}
	_, card, _ = again.run("", "runner", "card", "--name", "tools")
	if _, _, said := ctl.run(card, "controller", "enrol", "-", "--replace"); !strings.Contains(said, "at or under /netops/tools,") {
		t.Fatalf("enrol --replace said %q", said)
	}
	if at := shown(); at != "/netops/tools" {
		t.Fatalf("the replacement is sent the jobs of runs at %s", at)
	}
	// Removed, then replaced: the record still holds the prefixes.
	ctl.ok("", "controller", "remove", "tools")
	_, card, _ = tools.run("", "runner", "card", "--name", "tools")
	ctl.ok(card, "controller", "enrol", "-", "--replace")
	if at := shown(); at != "/netops/tools" {
		t.Fatalf("the replacement of a removed runner is sent the jobs of runs at %s", at)
	}
	_, card, _ = again.run("", "runner", "card", "--name", "tools")
	ctl.ok(card, "controller", "enrol", "-", "--replace", "--at", "/")
	if at := shown(); at != "/" {
		t.Fatalf("replaced with --at /, the runner is sent the jobs of runs at %s", at)
	}

	// The runner's side: a controller of the same name with a new key.
	other := machine{t, filepath.Join(t.TempDir(), "other")}
	other.ok("", "controller", "card", "--store", filepath.Join(t.TempDir(), "store2"), "--name", "ctl")
	_, card, _ = tools.run("", "runner", "card", "--name", "tools")
	enrolled = other.ok(card, "controller", "enrol", "-")
	if _, _, said := tools.run(enrolled, "runner", "trust", "-", "--replace"); !strings.Contains(said, "at or under /netops/tools") {
		t.Fatalf("trust --replace said %q", said)
	}
	held, err := (&identity.Config{Dir: tools.config}).Trust(identity.Runner, "ctl")
	if err != nil || held == nil || len(held.Prefixes) != 1 || held.Prefixes[0] != "/netops/tools" || len(held.Ceiling.Allow) != 0 {
		t.Fatalf("the runner holds %+v (%v)", held, err)
	}
	if _, _, said := tools.run(enrolled, "runner", "trust", "-", "--replace", "--at", "/"); !strings.Contains(said, "at or under /\n") {
		t.Fatalf("trust --replace --at / said %q", said)
	}
}

func TestManualAndHelp(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	m := machine{t, t.TempDir()}
	listing := m.ok("", "manual")
	// Every page the list names can be printed, and everything the binary
	// holds has a page.
	for _, page := range manual.Pages() {
		if !strings.Contains(listing, page.Name) {
			t.Errorf("the page %s is not in the list", page.Name)
		}
		if out := m.ok("", "manual", page.Name); len(out) < 40 {
			t.Errorf("the page %s prints %q", page.Name, out)
		}
	}
	for _, want := range []string{"flow", "statechart", "agent", "http", "blobs", "corbie run submit", "permissions"} {
		if _, ok := manual.Find(want); !ok {
			t.Errorf("there is no page for %s", want)
		}
	}
	if status, _, _ := m.run("", "manual", "no-such-page"); status != 2 {
		t.Fatalf("a page that is not one ended %d", status)
	}
	for i := range cli.Commands {
		c := &cli.Commands[i]
		status, out, _ := m.run("", append(strings.Fields(c.Name), "--help")...)
		if status != 0 || !strings.Contains(out, c.Summary) {
			t.Errorf("corbie %s --help: %d %q", c.Name, status, out)
		}
	}
	if status, out, _ := m.run("", "help"); status != 0 || !strings.Contains(out, "\n  run ") {
		t.Fatalf("corbie help: %d", status)
	}
	if status, _, _ := m.run("", "frobnicate"); status != 2 {
		t.Fatalf("an unknown command ended %d", status)
	}
}

func TestModelServer(t *testing.T) {
	m := machine{t, t.TempDir()}
	dir := files(t, map[string]string{"double.js": `return input.n * 2`})
	calls := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"manual","arguments":{"page":"flow"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"corbie","arguments":{"args":["test","` + filepath.Join(dir, "double.js") + `","--input","{\"n\":4}"]}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"corbie","arguments":{"args":["init","--store","/tmp/x"]}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"corbie","arguments":{"args":["test","x.js","--store","/elsewhere"]}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"corbie","arguments":{"args":["test","x.js","--gateway","http://elsewhere.example"]}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"corbie","arguments":{"args":["test","x.js","--gateway=http://elsewhere.example"]}}}`,
	}, "\n") + "\n"
	out := m.ok(calls, "mcp", "--allow", "test")
	// Calls run side by side and are answered as each ends: an answer
	// begins with the ID of its call, and they are read in that order.
	answers := strings.Split(strings.TrimSpace(out), "\n")
	slices.Sort(answers)
	if len(answers) != 8 {
		t.Fatalf("eight calls were answered %d times:\n%s", len(answers), out)
	}
	// The briefing names the server's version and the directory its
	// commands run in.
	here, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(answers[0], "This server is corbie ") || !strings.Contains(answers[0], "Commands run in "+here+";") {
		t.Fatalf("the briefing was %s", answers[0])
	}
	if !strings.Contains(answers[1], "corbie test") || strings.Contains(answers[1], "corbie init ") || !strings.Contains(answers[1], "stays until the run ends") {
		t.Fatalf("the tools were described as %s", answers[1])
	}
	if !strings.Contains(answers[2], `"text":"Flow: a flow `) {
		t.Fatalf("the manual tool gave %s", answers[2])
	}
	if !strings.Contains(answers[3], `\"output\\\":8`) && !strings.Contains(answers[3], `output\\\":8`) {
		t.Fatalf("the command tool gave %s", answers[3])
	}
	if !strings.Contains(answers[4], "not one this server was started with permission for") || !strings.Contains(answers[4], `"isError":true`) {
		t.Fatalf("a command not allowed was answered %s", answers[4])
	}
	for _, answer := range answers[5:] {
		if !strings.Contains(answer, "may not name a config, a store or a gateway") {
			t.Fatalf("a call naming a store or a gateway was answered %s", answer)
		}
	}
}

// enrolled sets up a controller on one config and gives it and the
// address of its store.
func controllerOn(t *testing.T) (machine, string) {
	ctl := machine{t, filepath.Join(t.TempDir(), "ctl")}
	storeDir := filepath.Join(t.TempDir(), "store")
	ctl.ok("", "controller", "card", "--store", storeDir, "--name", "ctl")
	return ctl, storeDir
}

func Test_identity_enrol_pipe_output_is_only_what_next_step_reads(t *testing.T) {
	ctl, storeDir := controllerOn(t)
	laptop := machine{t, filepath.Join(t.TempDir(), "laptop")}
	_, card, said := laptop.run("", "runner", "card", "--name", "laptop")
	// The card alone on standard output; the fingerprint beside it.
	if strings.TrimSpace(card) != strings.Fields(card)[0] || !strings.Contains(said, "-") || strings.Contains(card, "(") {
		t.Fatalf("runner card printed %q and said %q", card, said)
	}
	_, enrolled, said := ctl.run(card, "controller", "enrol", "-")
	if fields := strings.Fields(enrolled); len(fields) != 2 || fields[1] != storeDir || !strings.Contains(said, "enrolled the runner laptop") {
		t.Fatalf("enrol printed %q and said %q", enrolled, said)
	}
	// Both showings of each card's fingerprint agree.
	_, _, again := laptop.run("", "runner", "card")
	fingerprint := said[strings.Index(said, "(")+1 : strings.Index(said, ")")]
	if !strings.Contains(again, fingerprint) {
		t.Fatalf("the runner's fingerprint was shown as %q by the controller and as %q by the runner", fingerprint, again)
	}
}

func Test_identity_enrol_prints_nothing_when_trust_not_written(t *testing.T) {
	ctl, storeDir := controllerOn(t)
	laptop := machine{t, filepath.Join(t.TempDir(), "laptop")}
	_, card, _ := laptop.run("", "runner", "card", "--name", "laptop")
	// The store goes out of reach: a file stands where its directory was.
	if err := os.RemoveAll(storeDir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(storeDir, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	status, out, _ := ctl.run(card, "controller", "enrol", "-")
	if status == 0 || out != "" {
		t.Fatalf("with the store out of reach enrol ended %d and printed %q", status, out)
	}
}

func Test_identity_enrol_refuses_the_controllers_own_name(t *testing.T) {
	ctl, storeDir := controllerOn(t)
	other := machine{t, filepath.Join(t.TempDir(), "other")}
	_, card, _ := other.run("", "runner", "card", "--name", "ctl")
	status, out, said := ctl.run(card, "controller", "enrol", "-")
	if status == 0 || out != "" || !strings.Contains(said, "controller's own name") {
		t.Fatalf("enrol of the controller's own name ended %d, printed %q and said %q", status, out, said)
	}
	if err := filepath.WalkDir(storeDir, func(path string, _ os.DirEntry, _ error) error {
		if strings.Contains(path, "/trust/") {
			t.Fatalf("trust was written: %s", path)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func Test_identity_enrol_prints_address_without_credentials(t *testing.T) {
	ctl, storeDir := controllerOn(t)
	laptop := machine{t, filepath.Join(t.TempDir(), "laptop")}
	_, card, _ := laptop.run("", "client", "card", "--name", "laptop")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "the-controllers-own-key")
	_, enrolled, said := ctl.run(card, "controller", "enrol", "-")
	if strings.Contains(enrolled+said, "the-controllers-own-key") || !strings.Contains(enrolled, storeDir) {
		t.Fatalf("enrol printed %q", enrolled)
	}
}

func Test_identity_trust_on_empty_input_trusts_nothing(t *testing.T) {
	laptop := machine{t, filepath.Join(t.TempDir(), "laptop")}
	laptop.ok("", "runner", "card", "--name", "laptop")
	status, _, said := laptop.run("", "runner", "trust", "-")
	if status != 2 || !strings.Contains(said, "was expected") {
		t.Fatalf("trust on empty input ended %d: %s", status, said)
	}
	if entries, _ := os.ReadDir(filepath.Join(laptop.config, "runner", "trust")); len(entries) != 0 {
		t.Fatalf("empty input left trust behind: %v", entries)
	}
}

// The commands of a pipe start together: the last step reads its input to
// the end before it looks at its own config.
func Test_identity_trust_reads_input_before_config(t *testing.T) {
	ctl, _ := controllerOn(t)
	laptop := machine{t, filepath.Join(t.TempDir(), "laptop")}
	_, card, _ := laptop.run("", "client", "card", "--name", "laptop")
	_, enrolled, _ := ctl.run(card, "controller", "enrol", "-")
	// A config that does not exist yet when trust starts.
	fresh := machine{t, filepath.Join(t.TempDir(), "not", "there", "yet")}
	fresh.ok(enrolled, "client", "trust", "-")
	if _, err := os.Stat(filepath.Join(fresh.config, "client", "trust", "ctl")); err != nil {
		t.Fatalf("trust was not written: %v", err)
	}
}

// Seeing where runs stand needs no identity: the controller's card and
// the store's address are enough.
func TestViewerNeedsNoIdentity(t *testing.T) {
	m := machine{t, filepath.Join(t.TempDir(), "config")}
	storeDir := filepath.Join(t.TempDir(), "store")
	m.ok("", "init", "--store", storeDir, "--name", "box")
	dir := files(t, map[string]string{"hello.yaml": hello, "greet.js": `return 1`})
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() {
		var out, said bytes.Buffer
		done <- cli.Run(ctx, cli.Commands, []string{"start", "controller", "--interval", "100ms", "runner", "--interval", "100ms", "--config", m.config}, strings.NewReader(""), false, &out, &said)
	}()
	id := strings.TrimSpace(m.ok("", "run", "start", m.recorded(filepath.Join(dir, "hello.yaml")), "--input", `{"name": "x"}`))
	m.ok("", "run", "show", id, "--wait")
	// The record says the run has ended a moment before its head does:
	// let the controller finish the step before it is stopped.
	for range 200 {
		if strings.Contains(m.ok("", "run", "ls", "--all"), "done") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	stop()
	<-done

	card := strings.Fields(m.ok("", "controller", "card"))[0]
	viewer := machine{t, filepath.Join(t.TempDir(), "viewer")}
	viewer.ok("", "client", "trust", card, storeDir)
	if _, err := os.Stat(filepath.Join(viewer.config, "client", "identity")); err == nil {
		t.Fatal("a viewer was given an identity")
	}
	if out := viewer.ok("", "run", "ls", "--all"); !strings.Contains(out, id) || !strings.Contains(out, "done") {
		t.Fatalf("a viewer's listing: %s", out)
	}
	// What is inside a run cannot be read.
	if out := viewer.ok("", "run", "show", id, "--json"); strings.Contains(out, "output") || strings.Contains(out, "input") {
		t.Fatalf("a viewer was shown what is inside a run: %s", out)
	}
	if status, _, _ := viewer.run("", "run", "show", id, "--definition"); status == 0 {
		t.Fatal("a viewer was given a run's definition")
	}
}

func Test_client_test_reads_a_directory(t *testing.T) {
	m := machine{t, t.TempDir()}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "on"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "on", "hello.yaml"), []byte(hello), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "on", "greet.js"), []byte(`return input`), 0o644); err != nil {
		t.Fatal(err)
	}
	from, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(from) }()
	if out := m.ok("", "test", "on"); out != "on/hello.yaml  ok\n" {
		t.Fatalf("corbie test on printed %q", out)
	}
	if err := os.MkdirAll(filepath.Join(dir, "on", "shared"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "on", "shared", "base.yaml"), []byte("allow: [env:HOME]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "on", "notes.yaml"), []byte("- later\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "on", ".drafts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "on", ".drafts", "broken.yaml"), []byte("flow: [\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out := m.ok("", "test", "on"); out != "on/hello.yaml  ok\nno type: on/notes.yaml\nno type: on/shared/base.yaml\n" {
		t.Fatalf("corbie test on, with files with no type, printed %q", out)
	}
	if err := os.RemoveAll(filepath.Join(dir, "on", "shared")); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(dir, "on", ".drafts")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "on", "notes.yaml")); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(m.config); len(entries) != 0 {
		t.Fatal("corbie test on a directory left a config behind")
	}
	if status, _, said := m.run("", "test", "on", "--input", "{}"); status != 2 || !strings.Contains(said, "--input applies to one definition") {
		t.Fatalf("corbie test on --input ended %d and said %q", status, said)
	}
	if status, _, _ := m.run("", "run", "submit", "on", "--check"); status != 2 {
		t.Fatalf("corbie run submit --check ended %d", status)
	}
	if err := os.Remove(filepath.Join(dir, "on", "greet.js")); err != nil {
		t.Fatal(err)
	}
	status, out, _ := m.run("", "test", "on")
	if status != 1 || !strings.Contains(out, "on/hello.yaml\n    ") {
		t.Fatalf("with its script gone, corbie test on ended %d and printed %q", status, out)
	}
}

// corbie test <file> --in <dir> records the directory as a submit does and
// runs the file at its location there, so its call reaches the tree's
// machine. Alone, the same call finds nothing at its location.
func Test_client_test_runs_a_file_in_its_tree(t *testing.T) {
	m := machine{t, t.TempDir()}
	dir := files(t, map[string]string{
		"ask.yaml":      "flow: ask\nstages:\n  a: { job: { call: answer, input: { n: 2 }, allow: [send:answer] } }\noutput: ${stages.a.output}\n",
		"answer.yaml":   "flow: answer\ninput: { n: number }\nstages:\n  a: { job: { script: ./double.js, input: { n: \"${input.n}\" } } }\noutput: ${stages.a.output}\n",
		"double.js":     "return input.n * 2",
		"data.yml":      "flow: data\nstages:\n  a: { job: ./double.js }\n",
		"notes.yaml":    "- later\n",
		".parts/x.yaml": "flow: x\nstages:\n  a: { job: ./double.js }\n",
	})
	ask := filepath.Join(dir, "ask.yaml")
	if out := m.ok("", "test", ask, "--in", dir, "--json"); !strings.Contains(out, `"status":"done","output":4`) || !strings.Contains(out, `"location":"/`+filepath.Base(dir)+`/ask"`) {
		t.Fatalf("corbie test ask.yaml --in printed %s", out)
	}
	if status, out, _ := m.run("", "test", ask); status != 1 || !strings.Contains(out, "nothing is recorded at /ask/answer") {
		t.Fatalf("corbie test ask.yaml alone ended %d and printed %q", status, out)
	}
	for _, c := range []struct{ file, in, said string }{
		{filepath.Join(dir, "double.js"), dir, "a script file runs alone"},
		{filepath.Join(dir, "notes.yaml"), dir, "it names no type"},
		{filepath.Join(dir, ".parts", "x.yaml"), dir, "it is under a directory whose name starts with ."},
		{filepath.Join(dir, "gone.yaml"), dir, "the directory has no file gone.yaml"},
		{filepath.Join(dir, "data.yml"), dir, "it is no *.yaml file"},
		{ask, t.TempDir(), "is not in"},
		{dir, dir, "a directory or a test file takes no flag of a start"},
	} {
		if status, _, said := m.run("", "test", c.file, "--in", c.in); status != 2 || !strings.Contains(said, c.said) {
			t.Errorf("corbie test %s --in %s ended %d and said %q", c.file, c.in, status, said)
		}
	}
	// A file of the tree with a problem is printed, and nothing runs.
	if err := os.WriteFile(filepath.Join(dir, "helper.yaml"), []byte("flow: helper\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if status, out, said := m.run("", "test", ask, "--in", dir); status != 1 || out != "" || !strings.Contains(said, "helper.yaml\n    line 1: stages: a flow needs at least one stage") || !strings.Contains(said, "1 of 3 files have problems, and nothing is started") {
		t.Errorf("corbie test ask.yaml --in a tree with a problem ended %d: %s%s", status, out, said)
	}
}

// corbie test given a directory checks each send and call to a location of
// the tree against the file there and the sender's own lists, and names a
// location with no machine without failing.
func Test_client_test_checks_the_sends_of_a_tree(t *testing.T) {
	m := machine{t, t.TempDir()}
	chart := func(head, entry string) string {
		return "statechart: x\n" + head + "initial: a\nstates:\n  a:\n" + entry + "    on: { set: a }\n"
	}
	dir := files(t, map[string]string{
		"rooms/room.yaml": chart("lifetime: keyed\n", ""),
		"boiler.yaml":     chart("lifetime: singleton\nreceive: [panel]\n", ""),
		"weather.yaml":    "flow: weather\nstages:\n  a: { job: ./a.js }\n",
		"steady.yaml":     "flow: steady\nlifetime: singleton\nstages:\n  a: { job: ./a.js }\n",
		"a.js":            "return 1",
		"panel.yaml": chart(`allow: ["send:**"]`+"\n", "    entry:\n      send:\n"+
			"        - { to: { at: rooms/room, key: k }, event: set }\n"+
			"        - { to: { at: boiler }, event: set }\n"+
			"        - { to: { at: \"rooms/${input.r}\" }, event: set }\n"+
			"        - { to: { at: later }, event: set }\n"+
			"        - { to: { at: weather }, event: go }\n"+
			"    job: { call: weather }\n"),
		"sensor.yaml": chart(`allow: ["send:rooms/**", "send:steady"]`+"\n", "    entry:\n      send:\n"+
			"        - { to: { at: rooms/room }, event: set }\n"+
			"        - { to: { at: boiler }, event: set }\n"+
			"        - { to: { at: steady }, event: set }\n"+
			"    job: { call: rooms/room }\n"),
		"door.yaml": chart(`allow: ["send:**"]`+"\n", "    entry:\n      send:\n"+
			"        - { to: { at: boiler }, event: set }\n"+
			"        - { to: { at: bell }, event: ring }\n"+
			"    job: { call: weather, deny: [\"send:weather\"] }\n"),
		"bell.yaml": "statechart: bell\nlifetime: singleton\ninitial: a\nstates:\n  a: { timers: { ring: 1h }, on: { ring: a } }\n",
	})
	status, out, _ := m.run("", "test", dir)
	out = strings.ReplaceAll(out, dir+"/", "")
	name := filepath.Base(dir)
	for _, want := range []string{
		"panel.yaml       ok\n",
		"bell.yaml        ok\n",
		"sensor.yaml\n",
		"    states.a.job.call: /" + name + "/rooms/room is keyed: a call to it names a key, with key: beside call:\n",
		"    states.a.entry.send[0].to: /" + name + "/rooms/room is keyed: a send to it names a key, as /" + name + "/rooms/room#<key>\n",
		"    states.a.entry.send[1].to: send:/" + name + "/boiler was refused by the definition of \"x\"",
		"    states.a.entry.send[2].to: /" + name + "/steady is a flow, which takes no sent event\n",
		"door.yaml\n    states.a.job.call: send:/" + name + "/weather was refused by the job states.a.job in the definition of \"x\"",
		"    states.a.entry.send[0].to: /" + name + "/boiler does not receive set from /" + name + "/door\n",
		"    states.a.entry.send[1].to: \"ring\" is the name of an event /" + name + "/bell gives itself\n",
		"nothing in the tree is at /" + name + "/later, named by panel.yaml states.a.entry.send[3].to\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("corbie test printed no %q:\n%s", want, out)
		}
	}
	if status != 1 {
		t.Errorf("corbie test ended %d", status)
	}
	if err := os.Remove(filepath.Join(dir, "sensor.yaml")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "door.yaml")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "bell.yaml")); err != nil {
		t.Fatal(err)
	}
	if out := m.ok("", "test", dir); !strings.Contains(out, "nothing in the tree is at /"+name+"/later") {
		t.Errorf("a location with no machine failed the test:\n%s", out)
	}
}

// corbie test runs a file by its lifetime: a transient file with its input,
// a singleton started by its submit, and a keyed file not at all.
func Test_client_test_runs_each_lifetime(t *testing.T) {
	m := machine{t, t.TempDir()}
	dir := files(t, map[string]string{"hello.yaml": hello, "greet.js": `return { text: "hello " + input.name }`,
		"once.yaml": "statechart: once\nlifetime: singleton\ninitial: over\nstates:\n  over: { end: done, output: once }\n",
		"room.yaml": "statechart: room\nlifetime: keyed\ninitial: open\nstates:\n  open: { on: { said: open } }\n"})
	if out := m.ok("", "test", filepath.Join(dir, "hello.yaml"), "--input", `{"name": "x"}`, "--json"); !strings.Contains(out, `"text":"hello x"`) {
		t.Fatalf("a transient file printed %s", out)
	}
	if out := m.ok("", "test", filepath.Join(dir, "once.yaml"), "--json"); !strings.Contains(out, `"output":"once"`) {
		t.Fatalf("a singleton printed %s", out)
	}
	status, out, said := m.run("", "test", filepath.Join(dir, "room.yaml"))
	if status != 1 || out != "" || !strings.Contains(said, "room.yaml is keyed: a run starts there when an event is sent to a key") {
		t.Fatalf("a keyed file ended %d: %s%s", status, out, said)
	}
}

func Test_client_test_ends_when_nothing_can_send(t *testing.T) {
	m := machine{t, t.TempDir()}
	const waits = "each run still running waits on an event that nothing in this process sends"
	dir := files(t, map[string]string{
		"door.yaml":  "statechart: door\ninitial: closed\nstates:\n  closed: { on: { open: opened } }\n  opened: { end: done }\n",
		"gate.yaml":  "statechart: gate\nlifetime: singleton\ninitial: closed\nstates:\n  closed: { on: { open: opened } }\n  opened: { end: done }\n",
		"timer.yaml": "statechart: timer\ninitial: closed\nstates:\n  closed: { timers: { t: 2s }, on: { t: opened } }\n  opened: { end: done }\n",
	})
	for _, file := range []string{"door.yaml", "gate.yaml"} {
		began := time.Now()
		status, out, said := m.run("", "test", filepath.Join(dir, file))
		if status != 1 || !strings.Contains(out, "  running  statechart ") || !strings.Contains(said, waits) || time.Since(began) > 10*time.Second {
			t.Fatalf("%s ended %d after %s: %s%s", file, status, time.Since(began), out, said)
		}
	}
	if out := m.ok("", "test", filepath.Join(dir, "timer.yaml")); !strings.Contains(out, "  done  statechart timer") {
		t.Fatalf("a chart with a timer printed %s", out)
	}
	// Nothing in this process answers a ticket.
	ask := files(t, map[string]string{
		"ask.yaml": "statechart: ask\ninitial: waiting\nstates:\n  waiting:\n    ticket: verdict\n    on: { verdict: finished }\n  finished: { end: done }\n",
	})
	began := time.Now()
	status, out, said := m.run("", "test", filepath.Join(ask, "ask.yaml"))
	ticket := regexp.MustCompile(`\n  the run \S+ waits on the ticket verdict: without --json, corbie test asks for its answer at a terminal, and a test file gives it with reply: verdict\n`)
	if status != 1 || !strings.Contains(out, "  running  statechart ask") || !strings.Contains(said, waits) || !ticket.MatchString(said) || time.Since(began) > 10*time.Second {
		t.Fatalf("a chart waiting on a ticket ended %d after %s: %s%s", status, time.Since(began), out, said)
	}
	// With --json it asks nothing, even at a terminal.
	status, out, said = m.typed("{}\n", "test", filepath.Join(ask, "ask.yaml"), "--json")
	if status != 1 || !strings.Contains(out, `"status":"running"`) || !ticket.MatchString(said) {
		t.Fatalf("a chart waiting on a ticket, with --json, ended %d: %s%s", status, out, said)
	}
	// A chart run alone sent to a location of its tree.
	alone := files(t, map[string]string{
		"root.yaml": "statechart: root\nallow: [send:worker]\ninitial: asking\nstates:\n  asking:\n    entry: { send: { to: { at: worker }, event: job } }\n    on: { result: finished }\n  finished: { end: done }\n",
	})
	_, _, said = m.run("", "test", filepath.Join(alone, "root.yaml"))
	if want := waits + "\n  the event job sent to /root/worker was not delivered: nothing is recorded at /root/worker\n  " +
		filepath.Join(alone, "root.yaml") + " ran alone: give --in, the directory of the tree it is in\n"; !strings.Contains(said, want) {
		t.Fatalf("a chart whose send was not delivered said %s", said)
	}
	// The root waits for the reply of a singleton whose job failed.
	tree := files(t, map[string]string{
		"root.yaml":   "statechart: root\nallow: [send:worker]\ninitial: asking\nstates:\n  asking:\n    entry: { send: { to: { at: worker }, event: job } }\n    on: { result: finished }\n  finished: { end: done }\n",
		"worker.yaml": "statechart: worker\nlifetime: singleton\ninitial: ready\nstates:\n  ready: { on: { job: working } }\n  working: { job: ./bad.js }\n",
		"bad.js":      `throw new Error("the worker broke")`,
	})
	status, out, said = m.run("", "test", filepath.Join(tree, "root.yaml"), "--in", tree)
	if status != 1 || !strings.Contains(out, "  running  statechart root") || !strings.Contains(out, "  failed (error)  statechart worker") ||
		!strings.Contains(out, "the worker broke") || !strings.Contains(said, waits) {
		t.Fatalf("a root waiting on a failed singleton ended %d: %s%s", status, out, said)
	}
}

// typed runs one command as run does, with standard input a terminal at
// which a person types the lines given.
func (m machine) typed(lines string, args ...string) (int, string, string) {
	m.t.Helper()
	var out, said bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	defer time.AfterFunc(30*time.Second, cancel).Stop()
	defer cancel()
	status := cli.Run(ctx, cli.Commands, append(args, "--config", m.config), strings.NewReader(lines), true, &out, &said)
	return status, out.String(), said.String()
}

// At a terminal, corbie test asks for the answer of a ticket a run waits on
// once nothing else can move its runs, replies with it, and goes on. It asks
// for one ticket at a time.
func Test_client_test_asks_at_a_terminal(t *testing.T) {
	m := machine{t, t.TempDir()}
	const waits = "each run still running waits on an event that nothing in this process sends"
	dir := files(t, map[string]string{
		"ask.yaml":    "statechart: ask\ninitial: waiting\nstates:\n  waiting:\n    ticket: verdict\n    on: { verdict: finished }\n  finished: { end: done, output: \"${event.data}\" }\n",
		"twice.yaml":  "statechart: twice\ninitial: first\nstates:\n  first:\n    ticket: one\n    on: { one: second }\n  second:\n    ticket: two\n    on: { two: finished }\n  finished: { end: done, output: \"${event.data ?? 'none'}\" }\n",
		"parent.yaml": "statechart: parent\ninitial: waiting\nstates:\n  waiting:\n    ticket: a\n    job: { machine: ./child.yaml }\n    on: { a: finished }\n  finished: { end: done }\n",
		"child.yaml":  "statechart: child\ninitial: waiting\nstates:\n  waiting:\n    ticket: b\n    on: { b: finished }\n  finished: { end: done }\n",
	})
	asked := func(ticket string) *regexp.Regexp {
		return regexp.MustCompile(`The run \S+ waits on the ticket ` + ticket + `\. Type its answer, as JSON or text: `)
	}
	status, out, said := m.typed("{\"ok\": true}\n", "test", filepath.Join(dir, "ask.yaml"))
	if status != 0 || !strings.Contains(out, "  done  statechart ask") || !strings.Contains(out, `output: {"ok":true}`) || len(asked("verdict").FindAllString(said, -1)) != 1 {
		t.Fatalf("a chart waiting on a ticket ended %d: %s%s", status, out, said)
	}
	// The second ticket is asked for once the first is answered, and an
	// empty line answers it with no value.
	status, out, said = m.typed("yes\n\n", "test", filepath.Join(dir, "twice.yaml"))
	if status != 0 || !strings.Contains(out, "  done  statechart twice") || !strings.Contains(out, "  output: \"none\"\n") ||
		!asked("one").MatchString(said) || !asked("two").MatchString(said) || strings.Index(said, "ticket one") > strings.Index(said, "ticket two") {
		t.Fatalf("a chart waiting on two tickets ended %d: %s%s", status, out, said)
	}
	// Once nothing more can be typed, it stops as without a terminal.
	status, out, said = m.typed("yes\n", "test", filepath.Join(dir, "twice.yaml"))
	stops := regexp.MustCompile(waits + `\n  the run \S+ waits on the ticket two: without --json, corbie test asks for its answer at a terminal, and a test file gives it with reply: two\n`)
	if status != 1 || !strings.Contains(out, "  running  statechart twice") || !asked("two").MatchString(said) || !stops.MatchString(said) {
		t.Fatalf("a chart whose second ticket had no answer ended %d: %s%s", status, out, said)
	}
	// An answer that ends the parent cancels the child, whose ticket is not
	// asked for.
	status, out, said = m.typed("yes\n", "test", filepath.Join(dir, "parent.yaml"))
	if status != 0 || !strings.Contains(out, "  done  statechart parent") || !asked("a").MatchString(said) || strings.Contains(said, "ticket b") {
		t.Fatalf("a parent whose answer ended it ended %d: %s%s", status, out, said)
	}
	// With --watch, each entry of the record is printed once.
	status, out, said = m.typed("{}\n", "test", filepath.Join(dir, "ask.yaml"), "--watch")
	lines := strings.Split(out, "\n")
	if status != 0 || !strings.Contains(out, "step 1") || !strings.Contains(out, "step 2") {
		t.Fatalf("a chart followed at a terminal ended %d: %s%s", status, out, said)
	}
	for i, line := range lines {
		if line != "" && slices.Contains(lines[i+1:], line) {
			t.Fatalf("a chart followed at a terminal printed %q twice: %s", line, out)
		}
	}
}

// corbie test --definition prints the definition written out, each value
// with its file and line, and runs nothing; a flag of a start beside it is
// a mistake.
func Test_client_test_definition_prints_file_and_line(t *testing.T) {
	m := machine{t, t.TempDir()}
	dir := files(t, map[string]string{
		"base.yaml":   "allow: [net:example.com]\ntitle: base\n",
		"family.yaml": "flow: family\ninclude: base.yaml\nstages:\n  greet: { job: ./greet.js }\n",
		"greet.js":    "this script would fail: (",
	})
	out := m.ok("", "test", filepath.Join(dir, "family.yaml"), "--definition")
	for _, line := range []string{"flow: family", "# family.yaml:1", "net:example.com", "# base.yaml:1", "title: base", "# base.yaml:2", "job: ./greet.js", "# family.yaml:4"} {
		if !strings.Contains(out, line) {
			t.Fatalf("--definition printed no %q:\n%s", line, out)
		}
	}
	var def map[string]any
	if err := json.Unmarshal([]byte(m.ok("", "test", filepath.Join(dir, "family.yaml"), "--definition", "--json")), &def); err != nil || def["name"] != "family" || def["lines"] == nil {
		t.Fatalf("--definition --json printed %v (%v)", def, err)
	}
	for _, flags := range [][]string{{"--input", "{}"}, {"--watch"}, {"--value", "A=b"}} {
		args := append([]string{"test", filepath.Join(dir, "family.yaml"), "--definition"}, flags...)
		if status, out, said := m.run("", args...); status != 2 || out != "" || !strings.Contains(said, "--definition runs nothing") {
			t.Errorf("corbie %s ended %d: %s%s", strings.Join(args, " "), status, out, said)
		}
	}
	if status, _, said := m.run("", "test", dir, "--definition"); status != 2 || !strings.Contains(said, "--definition applies to one definition") {
		t.Fatalf("a directory with --definition ended %d: %s", status, said)
	}
	// A call: entry names a location of the tree, which --in gives.
	tree := files(t, map[string]string{
		"a.yaml":    "agent: a\nmodel: { service: anthropic, name: m, secret: K }\nprompt: hi\ntools:\n  look: { call: look }\n",
		"look.yaml": "flow: look\ndescription: look at things\nstages:\n  s: { job: ./look.js }\n",
		"look.js":   "return 1",
	})
	agent := filepath.Join(tree, "a.yaml")
	if status, _, said := m.run("", "test", agent, "--definition"); status != 1 || !strings.Contains(said, "give the tree's directory, as in corbie test <file> --in <dir>") {
		t.Fatalf("a call: entry with --definition alone ended %d: %s", status, said)
	}
	if out := m.ok("", "test", agent, "--in", tree, "--definition"); !strings.Contains(out, "call: look") || !strings.Contains(out, "# a.yaml:5") {
		t.Fatalf("--definition --in printed:\n%s", out)
	}
}
