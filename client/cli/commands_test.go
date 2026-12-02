package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// changer is a flow that exports a tree, builds it with the files its input
// gives, and submits it: the three stages a change to a tree is.
const changer = `flow: change
input: { at: string, files: map }
stages:
  read:
    job: { command: export, input: { at: "${input.at}" }, allow: ["at:${input.at}"] }
  build:
    job:
      script: ./build.js
      input: { tree: "${stages.read.output}", files: "${input.files}" }
  submit:
    when: ${stages.build.output.problems.length == 0}
    job:
      command: submit
      input: { at: "${input.at}", tree: "${stages.build.output.tree}" }
      allow: ["at:${input.at}"]
output:
  paths: ${Object.keys(stages.read.output.files).sort()}
  from: ${stages.read.output.version}
  problems: ${stages.build.output.problems}
  submitted: ${stages.submit.output}
`

const changerBuild = `return trees.build(input.tree, { files: input.files })`

// A flow exports a tree, builds it in a script with a file written, a file
// added and a file removed, and submits it. The submit job ends when the
// tree is recorded, and its output gives the new version. The changed
// machine then runs, and a submit from the tree's directory is refused
// until an export has written the files there.
func Test_plugin_job_exports_builds_and_submits_a_tree(t *testing.T) {
	m, _ := working(t, "all")
	dir := files(t, map[string]string{
		"home/hall.yaml":      "# The hall's light.\nflow: hall\nstages:\n  say: { job: { script: ./hall.js } }\noutput: ${stages.say.output}\n",
		"home/hall.js":        `return "the hall is dark"`,
		"home/notes.md":       "The hall has one light.\n",
		"builder/change.yaml": changer,
		"builder/build.js":    changerBuild,
	})
	home := filepath.Join(dir, "home")
	m.ok("", "run", "submit", home)
	m.ok("", "run", "submit", filepath.Join(dir, "builder"))

	stairs := "flow: stairs\nstages:\n  say: { job: { script: ./hall.js } }\n"
	input, _ := json.Marshal(map[string]any{"at": "/home", "files": map[string]any{"hall.js": `return "the hall is lit"`, "stairs.yaml": stairs, "notes.md": nil}})
	out := m.ok("", "run", "start", "/builder/change", "--input", string(input), "--wait", "--json")
	var run struct {
		Status string
		Error  string
		Used   []string
		Output struct {
			Paths     []string
			From      string
			Problems  []any
			Submitted struct {
				Version   string
				Missing   []string
				Untrusted []string
			}
		}
	}
	if err := json.Unmarshal([]byte(out), &run); err != nil {
		t.Fatalf("the run printed %s: %v", out, err)
	}
	got := run.Output
	if run.Status != "done" || strings.Join(got.Paths, " ") != "hall.js hall.yaml notes.md" || len(got.From) != 64 || len(got.Problems) != 0 ||
		len(got.Submitted.Version) != 64 || got.Submitted.Version == got.From || got.Submitted.Missing == nil {
		t.Fatalf("the run ended %s with %+v: %s", run.Status, got, run.Error)
	}
	if strings.Join(run.Used, " ") != "at:/home" {
		t.Errorf("the run used %v", run.Used)
	}
	// The tree was recorded before the submit job ended.
	if out := m.ok("", "run", "start", "/home/hall", "--wait"); !strings.Contains(out, `output: "the hall is lit"`) {
		t.Fatalf("the changed hall gave %s", out)
	}
	if out := m.ok("", "run", "start", "/home/stairs", "--wait"); !strings.Contains(out, "  done  ") {
		t.Errorf("the new machine ended %s", out)
	}
	copied := filepath.Join(t.TempDir(), "copy")
	if out := m.ok("", "run", "export", "/home", copied); !strings.Contains(out, "hall.js       written\nhall.yaml     written\nstairs.yaml   written\n") || strings.Contains(out, "notes.md") ||
		!strings.Contains(out, got.Submitted.Version) {
		t.Fatalf("the export printed:\n%s", out)
	}
	if text, _ := os.ReadFile(filepath.Join(copied, "hall.yaml")); !strings.HasPrefix(string(text), "# The hall's light.\n") {
		t.Errorf("the export wrote hall.yaml as %q", text)
	}
	// The directory lacks the job's change: its submit is refused, and the
	// diff lists the files.
	if status, out, said := m.run("", "run", "submit", home); status == 0 || !strings.Contains(out+said, "lacks 1 of its files and differs in 1") ||
		!strings.Contains(out+said, "corbie run diff /home "+home) || !strings.Contains(out+said, "corbie run submit --force") {
		t.Fatalf("the directory's submit ended %d: %s%s", status, out, said)
	}
	if status, out, said := m.run("", "run", "diff", "/home", home); status != 1 ||
		!strings.HasPrefix(out, "hall.js       differs\nstairs.yaml   only in the tree\nnotes.md      only in the directory\n/home is at version "+got.Submitted.Version) ||
		!strings.Contains(said, "3 files are not the same in the tree /home and in "+home) {
		t.Fatalf("the diff ended %d: %s%s", status, out, said)
	}
	m.ok("", "run", "export", "/home", home)
	if status, out, _ := m.run("", "run", "diff", "/home", home); status != 1 || !strings.HasPrefix(out, "notes.md   only in the directory\n") {
		t.Fatalf("after the export the diff ended %d: %s", status, out)
	}
	if err := os.Remove(filepath.Join(home, "notes.md")); err != nil {
		t.Fatal(err)
	}
	if out := m.ok("", "run", "submit", home); !strings.Contains(out, "/home/stairs   transient   recorded") {
		t.Fatalf("after the export the directory's submit printed %s", out)
	}

	// A file that is no machine comes back as a problem, and nothing is
	// submitted. A file with no type and one under a directory whose name
	// starts with . are read as a submit of a directory reads them.
	input, _ = json.Marshal(map[string]any{"at": "/home", "files": map[string]any{"hall.yaml": "flow: hall\nstages: 3\n", "attic.yaml": "flow: attic\nstages: 3\n",
		"people.yaml": "people: []\n", ".drafts/cellar.yaml": "flow: [\n"}})
	out = m.ok("", "run", "start", "/builder/change", "--input", string(input), "--wait", "--json")
	var broken struct {
		Status string
		Output struct {
			Problems  []struct{ Path, Text string }
			Submitted any
		}
	}
	if err := json.Unmarshal([]byte(out), &broken); err != nil {
		t.Fatalf("the run printed %s: %v", out, err)
	}
	if p := broken.Output.Problems; broken.Status != "done" || len(p) != 2 || p[0].Path != "attic.yaml" || p[1].Path != "hall.yaml" || p[1].Text == "" || broken.Output.Submitted != nil {
		t.Fatalf("the broken change ended %s with %+v", broken.Status, broken.Output)
	}
	if out := m.ok("", "run", "start", "/home/hall", "--wait"); !strings.Contains(out, `output: "the hall is lit"`) {
		t.Errorf("after the broken change the hall gave %s", out)
	}

	// A prefix that holds no tree exports no files, and a submit of a tree
	// built from that makes the tree.
	hello := "flow: hello\nstages:\n  s: { job: { script: ./hello.js } }\noutput: ${stages.s.output}\n"
	input, _ = json.Marshal(map[string]any{"at": "/made", "files": map[string]any{"hello.yaml": hello, "hello.js": `return "made"`}})
	if out := m.ok("", "run", "start", "/builder/change", "--input", string(input), "--wait"); !strings.Contains(out, `"from":"","paths":[]`) {
		t.Fatalf("a change at a prefix with no tree gave %s", out)
	}
	if out := m.ok("", "run", "start", "/made/hello", "--wait"); !strings.Contains(out, `output: "made"`) {
		t.Errorf("the made tree gave %s", out)
	}
}

// A job lists and shows runs as the command line does for the tree's
// client: each run of the listing as corbie run ls --json gives it, and a
// run as corbie run show --json gives it, with its record as a blob a
// script reads.
func Test_permission_job_lists_and_shows_runs(t *testing.T) {
	m, _ := working(t, "all")
	dir := files(t, map[string]string{
		"home/hall.yaml":  "flow: hall\nstages:\n  say: { job: { script: ./hall.js } }\noutput: ${stages.say.output}\n",
		"home/hall.js":    `log("lit"); return "the hall is dark"`,
		"watch/many.yaml": "flow: many\ninput: { limit: number }\nstages:\n  ls: { job: { command: ls, input: { at: /home, limit: \"${input.limit}\" }, allow: [runs:/home] } }\n",
		"watch/ls.yaml":   "flow: ls\nstages:\n  ls: { job: { command: ls, input: { at: /home, limit: 5 }, allow: [runs:/home] } }\noutput: ${stages.ls.output}\n",
		"watch/show.yaml": "flow: show\ninput: { run: string }\nstages:\n  show: { job: { command: show, input: { run: \"${input.run}\", record: true }, allow: [runs:/home] } }\n  read: { job: { script: ./read.js, input: { record: \"${stages.show.output.record}\" } } }\noutput: { run: \"${stages.show.output}\", record: \"${stages.read.output}\" }\n",
		"watch/read.js":   `return blobs.read(input.record, { as: "json" }).map(e => e.step ? "step" : e.name)`,
		"watch/at.yaml":   "flow: at\nstages:\n  ls: { job: { command: ls, input: { at: /home }, allow: [at:/home] } }\noutput: ${stages.ls.output.runs.length}\n",
		"big/loud.yaml":   "flow: loud\nstages:\n  say: { job: { script: ./loud.js } }\n",
		"big/loud.js":     `for (let i = 0; i < 5; i++) emit("note", "a".repeat(1 << 20))`,
		"watch/big.yaml":  "flow: big\ninput: { run: string }\nstages:\n  show: { job: { command: show, input: { run: \"${input.run}\", record: true }, allow: [runs:/big] } }\n",
	})
	m.ok("", "run", "submit", filepath.Join(dir, "home"))
	m.ok("", "run", "submit", filepath.Join(dir, "watch"))
	var hall struct{ ID string }
	if err := json.Unmarshal([]byte(m.ok("", "run", "start", "/home/hall", "--wait", "--json")), &hall); err != nil || hall.ID == "" {
		t.Fatalf("the hall's run: %v", err)
	}
	m.ok("", "run", "start", "/home/hall", "--wait")

	plain := func(text string) any {
		var v any
		if err := json.Unmarshal([]byte(text), &v); err != nil {
			t.Fatalf("%s: %v", text, err)
		}
		return v
	}
	same := func(a, b any) bool {
		x, _ := json.Marshal(a)
		y, _ := json.Marshal(b)
		return string(x) == string(y)
	}
	// A listing reads heads, and a head may be a moment behind.
	var rows []any
	until(t, "both runs listed as done", func() bool {
		rows = nil
		for _, row := range plain(m.ok("", "run", "ls", "--all", "--json")).([]any) {
			if row.(map[string]any)["location"] == "/home/hall" {
				rows = append(rows, row)
			}
		}
		return len(rows) == 2 && rows[0].(map[string]any)["status"] == "done" && rows[1].(map[string]any)["status"] == "done"
	})
	listed := plain(m.ok("", "run", "start", "/watch/ls", "--wait", "--json")).(map[string]any)
	runs, _ := listed["output"].(map[string]any)["runs"].([]any)
	if len(runs) != 2 {
		t.Fatalf("the job listed %v: %v", runs, listed["error"])
	}
	for _, run := range runs {
		found := false
		for _, row := range rows {
			found = found || same(run, row)
		}
		if !found {
			t.Errorf("the job listed %v, which the command line does not list among %v", run, rows)
		}
	}
	// The newest is first.
	if first, second := runs[0].(map[string]any), runs[1].(map[string]any); first["started"].(string) < second["started"].(string) {
		t.Errorf("the job listed %v before %v", first["started"], second["started"])
	}

	shown := plain(m.ok("", "run", "show", hall.ID, "--json"))
	out := plain(m.ok("", "run", "start", "/watch/show", "--input", `{"run": "`+hall.ID+`"}`, "--wait", "--json")).(map[string]any)
	got, _ := out["output"].(map[string]any)
	run, _ := got["run"].(map[string]any)
	if run == nil {
		t.Fatalf("the job showed %v: %v", out["output"], out["error"])
	}
	delete(run, "record")
	if !same(run, shown) {
		t.Errorf("the job showed\n%v\nand the command line\n%v", run, shown)
	}
	kinds, _ := json.Marshal(got["record"])
	if !strings.Contains(string(kinds), `"step"`) || !strings.Contains(string(kinds), `"log"`) {
		t.Errorf("the record's entries are %s", kinds)
	}
	// A record past 4 MiB fails the job, with the reason.
	m.ok("", "run", "submit", filepath.Join(dir, "big"))
	var loud struct{ ID string }
	if err := json.Unmarshal([]byte(m.ok("", "run", "start", "/big/loud", "--wait", "--json")), &loud); err != nil || loud.ID == "" {
		t.Fatalf("the loud run: %v", err)
	}
	if status, out, said := m.run("", "run", "start", "/watch/big", "--input", `{"run": "`+loud.ID+`"}`, "--wait"); status == 0 ||
		!strings.Contains(out+said, "the record of the run "+loud.ID+" is larger than 4 MiB, the most a job is given of one") {
		t.Errorf("a record past the limit ended %d: %s%s", status, out, said)
	}
	// A limit is a whole number from 1 to 1000.
	for _, limit := range []string{"0", "1.5", "1001", "1e300"} {
		if status, out, said := m.run("", "run", "start", "/watch/many", "--input", `{"limit": `+limit+`}`, "--wait"); status == 0 ||
			!strings.Contains(out+said, "input.limit: a whole number from 1 to 1000") {
			t.Errorf("the limit %s ended %d: %s%s", limit, status, out, said)
		}
	}
	// The record says the command was asked for.
	var lister struct{ ID string }
	if err := json.Unmarshal([]byte(m.ok("", "run", "start", "/watch/many", "--input", `{"limit": 2}`, "--wait", "--json")), &lister); err != nil || lister.ID == "" {
		t.Fatalf("the run that lists: %v", err)
	}
	if out := m.ok("", "run", "show", lister.ID, "--record"); !strings.Contains(out, "-> job ls: a command, ls") {
		t.Errorf("the record lacks the command:\n%s", out)
	}
	// An at: entry is a runs: entry for its prefix.
	if out := m.ok("", "run", "start", "/watch/at", "--wait"); !strings.Contains(out, "output: 2") {
		t.Errorf("under at:/home the listing gave %s", out)
	}
}

// A command is written out and takes what a job of the controller's
// takes, and a job that writes client: is told a job takes command:. A
// submit of a tree built from a version the tree has left is refused with
// the reason, and the flow reads the tree again.
func Test_machine_jobs_command_is_written_out_and_refused_when_stale(t *testing.T) {
	m, _ := working(t, "all")
	job := func(rest string) string { return "flow: f\nstages:\n  s:\n    job:\n" + rest }
	dir := files(t, map[string]string{
		"home/hall.yaml":    "flow: hall\nstages:\n  say: { job: { script: ./hall.js } }\noutput: ${stages.say.output}\n",
		"home/hall.js":      `return "dark"`,
		"b/change.yaml":     changer,
		"b/build.js":        changerBuild,
		"b/unknown.yaml":    job("      command: remove\n      input: { at: /home }\n"),
		"b/expression.yaml": job("      command: \"${input.command}\"\n"),
		"b/memory.yaml":     job("      command: ls\n      input: { at: /home }\n      memory: 64MB\n"),
		"b/two.yaml":        job("      command: ls\n      call: change\n"),
		"b/hook.yaml":       "flow: f\nhooks:\n  h: { before: { command: ls, input: { at: /home } } }\nstages:\n  s: { job: { call: change } }\n",
		"b/client.yaml":     job("      client: ls\n      input: { at: /home }\n"),
		"b/relative.yaml":   job("      command: export\n      input: { at: home }\n      allow: [at:/home]\n"),
		"b/rooted.yaml": `flow: rooted
stages:
  read: { job: { command: export, input: { at: /home }, allow: [at:/home] } }
  build: { job: { script: ./rooted.js, input: { tree: "${stages.read.output}" }, timeout: 20s } }
`,
		"b/rooted.js": `input.tree.files["/a.yaml"] = input.tree.files["hall.yaml"]; return trees.build(input.tree, { files: {} })`,
		"b/stale.yaml": `flow: stale
stages:
  read: { job: { command: export, input: { at: /home }, allow: [at:/home] } }
  build: { job: { script: ./build.js, input: { tree: "${stages.read.output}", files: { "one.md": "one" } } } }
  other: { follows: [build], job: { call: change, input: { at: /home, files: { "two.md": "two" } }, allow: ["send:/b/change"] } }
  submit:
    follows: [other]
    job: { command: submit, input: { at: /home, tree: "${stages.build.output.tree}" }, allow: [at:/home] }
`,
	})
	m.ok("", "run", "submit", filepath.Join(dir, "home"))
	status, out, said := m.run("", "run", "submit", filepath.Join(dir, "b"))
	for _, want := range []string{`"remove": a command is written out, and is one of export, submit, ls, show`, `a command is written out`,
		"a command takes input, timeout, approve, meta, allow and deny: it has no restart, memory, tags or files",
		"a job writes one of script:, machine:, call:, send: and command:", "a hook is a script, a machine, a call or a send, and no command",
		`"client" is not a field that belongs here: a job takes script, files, machine, send, call, key, command,`,
		"a job writes one of script:, machine:, call:, send: and command:, and this one writes none"} {
		if status == 0 || !strings.Contains(out+said, want) {
			t.Errorf("the submit ended %d and lacks %q:\n%s%s", status, want, out, said)
		}
	}
	if status, out, said := m.run("", "run", "start", "/b/relative", "--wait"); status == 0 || !strings.Contains(out+said, `input.at: not a name a store can hold: the location "home" does not start with /`) {
		t.Errorf("a prefix not written in full ended %d: %s%s", status, out, said)
	}
	for _, name := range []string{"sub/.git/config", "sub/.corbie/config", ".git/config", ".GIT/config", "sub/.Corbie/config"} {
		input, _ := json.Marshal(map[string]any{"at": "/home", "files": map[string]any{name: "x"}})
		if status, out, said := m.run("", "run", "start", "/b/change", "--input", string(input), "--wait"); status == 0 || !strings.Contains(out+said, "is not the path of a file in a tree") {
			t.Errorf("a tree built with %s ended %d: %s%s", name, status, out, said)
		}
	}
	if status, out, said := m.run("", "run", "start", "/b/rooted", "--wait"); status == 0 || !strings.Contains(out+said, `"/a.yaml" is not the path of a file in a tree`) {
		t.Errorf("a tree given with the path /a.yaml ended %d: %s%s", status, out, said)
	}
	if status, out, said := m.run("", "run", "start", "/b/stale", "--wait"); status == 0 || !strings.Contains(out+said, "and the submit was built from version ") || !strings.Contains(out+said, ": export the tree again") {
		t.Fatalf("the stale submit ended %d: %s%s", status, out, said)
	}
	copied := filepath.Join(t.TempDir(), "copy")
	if out := m.ok("", "run", "export", "/home", copied); !strings.Contains(out, "two.md") || strings.Contains(out, "one.md") {
		t.Errorf("after the stale submit the tree holds:\n%s", out)
	}
}
