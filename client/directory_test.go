package client_test

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zummed/corbie/client"
	"github.com/zummed/corbie/run"
)

// keptMachine is a singleton that runs until it is told to end.
const keptMachine = `
	statechart: kept
	lifetime: singleton
	initial: running
	states:
	  running:
	    on: { end: over }
	  over: { end: done }
`

// A tree's singleton is started by the submit, a transient file is recorded,
// and a file with no type has no location.
func Test_client_tree_starts_its_singletons(t *testing.T) {
	l := local(t, "all")
	dir := house(t, map[string]string{
		"on/kept.yaml": keptMachine,
		"plain.yaml":   "flow: plain\nstages:\n  s: { job: { script: ./one.js } }\noutput: ${stages.s.output}\n",
		"one.js":       "return 1",
		"base.yaml":    "allow: [env:HOME]\n",
	})
	done := submitTree(t, l, dir, "/house")
	want := []run.Recorded{
		{Location: "/house/on/kept", Lifetime: "singleton", What: "started", Run: done.Locations[0].Run},
		{Location: "/house/plain", Lifetime: "transient", What: "recorded"},
	}
	if !reflect.DeepEqual(done.Locations, want) || done.Locations[0].Run == "" {
		t.Fatalf("the submit did %+v", done.Locations)
	}
	shown := show(t, l, done.Locations[0].Run)
	if shown.Status != "running" || shown.Input != nil {
		t.Fatalf("the singleton is %s, with input %v", shown.Status, shown.Input)
	}
	if runs := roots(t, l, done.Locations[0].Run); len(runs) != 1 {
		t.Fatalf("there are %d runs", len(runs))
	}
	// The transient file runs when its tree's client starts it.
	id, err := l.Start(ctx, client.Start{At: "/house/plain"})
	if err != nil {
		t.Fatal(err)
	}
	if r := wait(t, l, id.Run); r.Status != "done" || r.Output != float64(1) {
		t.Fatalf("the run of /house/plain ended %s with %v: %s", r.Status, r.Output, r.Error)
	}
}

func Test_client_second_submit_starts_nothing(t *testing.T) {
	l := local(t, "all")
	dir := house(t, map[string]string{"kept.yaml": keptMachine})
	first := submitTree(t, l, dir, "").Locations[0].Run
	again := submitTree(t, l, dir, "")
	if again.Locations[0].What != "recorded" || len(again.Cancelled) > 0 || again.Before != "" {
		t.Fatalf("the second submit did %+v", again)
	}
	if runs := roots(t, l, first); len(runs) != 1 || runs[0].ID != first {
		t.Fatalf("the runs are %v", runs)
	}
}

// A changed singleton is cancelled and started again on the new file.
func Test_client_changed_singleton_started_again(t *testing.T) {
	l := local(t, "all")
	dir := house(t, map[string]string{"kept.yaml": keptMachine})
	first := submitTree(t, l, dir, "").Locations[0].Run
	write(t, dir, "kept.yaml", dedent(keptMachine)+"title: changed\n")
	done := submitTree(t, l, dir, "")
	second := done.Locations[0].Run
	if done.Locations[0].What != "restarted" || !slices.Equal(done.Cancelled, []string{first}) || second == first {
		t.Fatalf("the submit did %+v", done)
	}
	old, now := show(t, l, first), show(t, l, second)
	if old.Status != "cancelled" || now.Status != "running" || now.Title != "changed" {
		t.Fatalf("the old run is %s, and the new one %s, titled %q", old.Status, now.Status, now.Title)
	}
}

// A file gone from the tree cancels every run at its location.
func Test_client_removed_file_cancels_its_runs(t *testing.T) {
	l := local(t, "all")
	dir := house(t, map[string]string{"kept.yaml": keptMachine, "other.yaml": "flow: other\nstages:\n  s: { job: { script: ./one.js } }\n", "one.js": "return 1"})
	first := submitTree(t, l, dir, "/a").Locations[0].Run
	if err := os.Remove(filepath.Join(dir, "kept.yaml")); err != nil {
		t.Fatal(err)
	}
	done := submitTree(t, l, dir, "/a")
	if got := show(t, l, first).Status; got != "cancelled" || done.Locations[0] != (run.Recorded{Location: "/a/kept", Lifetime: "singleton", What: "removed"}) {
		t.Fatalf("the run is %s, and the submit did %+v", got, done.Locations)
	}
	if _, err := l.Start(ctx, client.Start{At: "/a/kept"}); err != nil {
		t.Fatal(err)
	}
	// A file whose type is removed after a submit is no machine, as a
	// removed file is.
	typed := house(t, map[string]string{"kept.yaml": keptMachine})
	second := submitTree(t, l, typed, "/b").Locations[0].Run
	write(t, typed, "kept.yaml", strings.Replace(dedent(keptMachine), "statechart: kept\n", "", 1))
	done = submitTree(t, l, typed, "/b")
	if got := show(t, l, second).Status; got != "cancelled" || len(done.Locations) != 1 || done.Locations[0] != (run.Recorded{Location: "/b/kept", Lifetime: "singleton", What: "removed"}) {
		t.Fatalf("the run of the file with no type is %s, and the submit did %+v", got, done.Locations)
	}
}

// A transient file changed with update: drain leaves its running runs on the
// definition they started with, and the next run gets the new one.
func Test_client_drain_leaves_runs_on_their_definition(t *testing.T) {
	l := local(t, "all")
	waits := "statechart: waits\ninitial: w\nstates:\n  w: { on: { go: over } }\n  over: { end: done, output: %s }\n"
	dir := house(t, map[string]string{"waits.yaml": strings.Replace(waits, "%s", "old", 1)})
	submitTree(t, l, dir, "/d")
	old, err := l.Start(ctx, client.Start{At: "/d/waits"})
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Taken(ctx, old.Run, 0, interval); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "waits.yaml", strings.Replace(waits, "%s", "new", 1))
	if done := submitTree(t, l, dir, "/d"); len(done.Cancelled) > 0 || done.Locations[0].What != "changed" {
		t.Fatalf("a drain did %+v, and cancelled %v", done.Locations, done.Cancelled)
	}
	fresh, err := l.Start(ctx, client.Start{At: "/d/waits"})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{old.Run, fresh.Run} {
		if err := l.Taken(ctx, id, 0, interval); err != nil {
			t.Fatal(err)
		}
		if _, err := l.Send(ctx, addressOf(t, l.Client, id), "go", nil, 0); err != nil {
			t.Fatal(err)
		}
	}
	if a, b := wait(t, l, old.Run), wait(t, l, fresh.Run); a.Output != "old" || b.Output != "new" {
		t.Fatalf("the runs gave %v and %v", a.Output, b.Output)
	}
}

// A file with a problem is reported, and its location keeps what was
// recorded before and its run; the rest of the tree is done.
func Test_client_file_with_a_problem_keeps_its_location(t *testing.T) {
	l := local(t, "all")
	dir := house(t, map[string]string{"kept.yaml": keptMachine})
	first := submitTree(t, l, dir, "/p").Locations[0].Run
	write(t, dir, "kept.yaml", "statechart: kept\nlifetime: singleton\nnot a field: 1\n")
	write(t, dir, "new.yaml", dedent(keptMachine))
	done := submitTree(t, l, dir, "/p")
	if done.Locations[0].What != "problem" || done.Locations[1].What != "started" || len(done.Cancelled) > 0 {
		t.Fatalf("the submit did %+v", done)
	}
	if got := show(t, l, first).Status; got != "running" {
		t.Fatalf("the run of the file with a problem is %s", got)
	}
}

// A run reads the tree's directory as run.context and its location as
// run.location, and so does a machine it runs as a child.
func Test_client_context_is_read_by_a_run_and_its_children(t *testing.T) {
	l := local(t, "all")
	dir := house(t, map[string]string{
		"on/top.yaml": `
			flow: top
			stages:
			  first: { job: { script: ./one.js, input: { at: "${run.context}" } } }
			  kid: { job: { machine: kid.yaml } }
			output: { first: "${stages.first.output}", mine: "${run.context}", at: "${run.location}", tree: "${run.tree}", kid: "${stages.kid.output}" }
		`,
		"kid.yaml":  "flow: kid\nstages:\n  a: { job: { script: ./one.js } }\noutput: [\"${run.context}\", \"${run.location}\", \"${run.tree}\"]\n",
		"on/one.js": "return input && input.at",
		"one.js":    "return 1",
	})
	submitTree(t, l, dir, "/c")
	id, err := l.Start(ctx, client.Start{At: "/c/on/top"})
	if err != nil {
		t.Fatal(err)
	}
	real, _ := filepath.EvalSymlinks(dir)
	r := wait(t, l, id.Run)
	if want := map[string]any{"first": real, "mine": real, "at": "/c/on/top", "tree": "/c", "kid": []any{real, "/c/on/top", "/c"}}; !reflect.DeepEqual(r.Output, want) {
		t.Fatalf("the output is %v: %s", r.Output, r.Error)
	}
}

// --at is / and the directory's own name by default, and . is read as the
// directory's real name.
func Test_client_tree_is_at_its_name_by_default(t *testing.T) {
	dir := house(t, map[string]string{"house/kept.yaml": keptMachine})
	tree, err := client.ReadTree(filepath.Join(dir, "house"), "")
	if err != nil || tree.Prefix != "/house" || tree.Machines[0].Location != "/house/kept" {
		t.Fatalf("read %+v, %v", tree, err)
	}
	t.Chdir(filepath.Join(dir, "house"))
	if tree, err = client.ReadTree(".", ""); err != nil || tree.Prefix != "/house" {
		t.Fatalf("read . as %+v, %v", tree, err)
	}
	if _, err := client.ReadTree(".", "/"); err == nil {
		t.Fatal("a tree at / was read")
	}
}

// A file beside a directory of the same name, or with a name no location can
// have, is reported among the files with problems, and the rest of the tree
// is done.
func Test_client_tree_locations_are_leaves(t *testing.T) {
	for name, c := range map[string]struct {
		files map[string]string
		bad   []string
	}{
		"beside": {map[string]string{"boiler.yaml": keptMachine, "boiler/x.yaml": keptMachine}, []string{"boiler.yaml", "boiler/x.yaml"}},
		"plus":   {map[string]string{"+.yaml": keptMachine}, []string{"+.yaml"}},
		"hash":   {map[string]string{"a#b.yaml": keptMachine}, []string{"a#b.yaml"}},
		"star":   {map[string]string{"a*.yaml": keptMachine}, []string{"a*.yaml"}},
	} {
		c.files["good.yaml"] = keptMachine
		tree, err := client.ReadTree(house(t, c.files), "/x")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var bad []string
		for _, m := range tree.Machines {
			if m.Problem != nil {
				bad = append(bad, m.Path)
			} else if m.Path != "good.yaml" {
				t.Errorf("%s: %s has no problem", name, m.Path)
			}
		}
		slices.Sort(bad)
		if !slices.Equal(bad, c.bad) {
			t.Errorf("%s: the files with problems are %v", name, bad)
		}
	}
	l := local(t, "all")
	done := submitTree(t, l, house(t, map[string]string{"boiler.yaml": keptMachine, "boiler/x.yaml": keptMachine, "good.yaml": keptMachine}), "/leaf")
	var what []string
	for _, row := range done.Locations {
		what = append(what, row.Location+" "+row.What)
	}
	if want := []string{"/leaf/boiler problem", "/leaf/boiler/x problem", "/leaf/good started"}; !slices.Equal(what, want) {
		t.Fatalf("the submit did %v", what)
	}
}

// A file that is not YAML is reported with the same words whether it is read
// alone or in a directory.
func TestNotYAMLSaidOnce(t *testing.T) {
	dir := house(t, map[string]string{"bad.yaml": "flow: w\n# c\n# c\ninput: { days: number? }\n"})
	tree, err := client.ReadTree(dir, "/x")
	if err != nil || len(tree.Machines) != 1 || tree.Machines[0].Problem == nil {
		t.Fatalf("read %+v, %v", tree, err)
	}
	_, alone := client.ReadMachine(dir, "bad.yaml")
	want := "this is not YAML that can be read: line 4: "
	if got := tree.Machines[0].Problem.Error(); !strings.HasPrefix(got, want) || alone == nil || !strings.HasPrefix(alone.Error(), want) {
		t.Fatalf("in a directory %q, alone %v", got, alone)
	}
}

func Test_client_links_stay_in_the_context(t *testing.T) {
	dir := house(t, map[string]string{
		"outside/m.yaml":  "statechart: m\ninitial: e\nstates:\n  e: { end: done }\n",
		"outside/s.js":    "return 1",
		"house/a.yaml":    "flow: a\nstages:\n  s: { job: { script: ./s.js } }\n",
		"house/real.js":   "return 1",
		"house/near.yaml": "flow: near\nstages:\n  s: { job: { script: ./near.js } }\n",
	})
	for link, target := range map[string]string{"house/x.yaml": "../outside/m.yaml", "house/s.js": "../outside/s.js", "house/near.js": "real.js"} {
		if err := os.Symlink(target, filepath.Join(dir, link)); err != nil {
			t.Fatal(err)
		}
	}
	tree, err := client.ReadTree(filepath.Join(dir, "house"), "")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, m := range tree.Machines {
		got[m.Path] = m.Problem == nil
	}
	if want := map[string]bool{"a.yaml": false, "x.yaml": false, "near.yaml": true}; !reflect.DeepEqual(got, want) {
		t.Fatalf("read %v", got)
	}
	// A script read alone is a file of the directory too.
	for _, script := range []string{"../outside/s.js", "s.js"} {
		if _, err := client.ReadFile(filepath.Join(dir, "house"), script, "/alone", client.ScriptJob{}); err == nil || !strings.Contains(err.Error(), script+" is outside the directory") {
			t.Errorf("the script %s outside the directory was read: %v", script, err)
		}
	}
	if alone, err := client.ReadFile(filepath.Join(dir, "house"), "near.js", "/alone", client.ScriptJob{}); err != nil || alone.Machines[0].Problem != nil {
		t.Errorf("the script near.js was not read: %v", err)
	}
}

// A tree reached by a link reads as the directory it names.
func TestLinkedContextReads(t *testing.T) {
	dir := house(t, map[string]string{"real/m.yaml": "statechart: m\ninitial: e\nstates:\n  e: { end: done }\n"})
	link := filepath.Join(dir, "link")
	if err := os.Symlink("real", link); err != nil {
		t.Fatal(err)
	}
	tree, err := client.ReadTree(link, "")
	if err != nil || len(tree.Machines) != 1 || tree.Machines[0].Path != "m.yaml" || tree.Machines[0].Problem != nil || tree.Prefix != "/real" {
		t.Fatalf("read %+v, %v", tree, err)
	}
}

// A *.yaml file is a machine when it names its type, in itself or in a file
// it includes. Every other one has no location and no problem, and is given
// as a file with no type. A file that is not YAML, or whose include cannot
// be read, is a machine with that problem. A file read alone must name its
// type.
func Test_client_a_file_with_a_type_is_a_machine(t *testing.T) {
	data := map[string]string{"notes.yaml": "# for later\n", "empty.yaml": "", "list.yaml": "- a\n", "people.yaml": "people: {}\n",
		"toolkits/orders/toolkit.yaml": "description: The orders app.\n", "docker-compose.yaml": "services: {}\n",
		"shared/flow.yaml": "flow: placed\nstages:\n  s: { job: { script: ./s.js } }\n", "shared/s.js": "return 1",
		"placed.yaml": "include: shared/flow.yaml\n", "two.yaml": "flow: a\nstatechart: b\n",
		"lost.yaml": "include: shared/missing.yaml\n", "broken.yaml": "a: [\n"}
	dir := house(t, data)
	tree, err := client.ReadTree(dir, "/x")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, m := range tree.Machines {
		got[m.Path] = ""
		if m.Problem != nil {
			got[m.Path] = m.Problem.Error()
		}
	}
	if lost := got["lost.yaml"]; !strings.HasPrefix(lost, `line 1: include: "shared/missing.yaml" cannot be read: `) || !strings.Contains(lost, "no such file") {
		t.Fatalf("the file whose include is missing read %q", lost)
	}
	delete(got, "lost.yaml")
	want := map[string]string{"broken.yaml": "this is not YAML that can be read: line 2: did not find expected node content", "placed.yaml": "", "shared/flow.yaml": "", "two.yaml": "it gives more than one type, flow: a at line 1, statechart: b at line 2: a machine has one"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("read %q", got)
	}
	if want := []string{"docker-compose.yaml", "empty.yaml", "list.yaml", "notes.yaml", "people.yaml", "toolkits/orders/toolkit.yaml"}; !slices.Equal(tree.NoType, want) {
		t.Fatalf("no type: %v", tree.NoType)
	}
	noType := "it gives no type: a machine writes one of agent:, decision:, flow:, statechart:, toolkit: with its name, or takes it from a file it includes"
	alone, err := client.ReadFile(dir, "toolkits/orders/toolkit.yaml", "/x", client.ScriptJob{})
	if err != nil || alone.Machines[0].Problem.Error() != noType {
		t.Fatalf("read alone %+v, %v", alone, err)
	}
}

// A file with no type has no location, and no file under a directory whose
// name starts with a dot has one, whatever it holds. A machine still reads
// them: by include:, as a child, and as a job's files:. A send to such a path
// is to no location.
func Test_client_file_with_no_type_has_no_location(t *testing.T) {
	dir := house(t, map[string]string{
		"shared/base.yaml":    "stages:\n  s: { job: { script: ./s.js, files: [rules.yaml] } }\n",
		"shared/s.js":         `return require("../rules.yaml").who`,
		".drafts/broken.yaml": "flow: [\n",
		".parts/child.yaml":   "flow: child\nstages:\n  a: { job: ./a.js }\noutput: ${stages.a.output}\n",
		".parts/a.js":         "return 'child'",
		"rules.yaml":          "who: alice\n",
		"top.yaml": `
			flow: top
			include: shared/base.yaml
			stages:
			  kid: { job: { machine: .parts/child.yaml } }
			output: ["${stages.s.output}", "${stages.kid.output}"]
		`,
		"teller.yaml": "flow: teller\nallow: [send:rules]\nstages:\n  tell: { job: { send: { to: { at: rules }, event: go } } }\n",
	})
	tree, err := client.ReadTree(dir, "/untyped")
	if err != nil {
		t.Fatal(err)
	}
	var at []string
	for _, m := range tree.Machines {
		if m.Problem != nil {
			t.Fatalf("%s: %v", m.Path, m.Problem)
		}
		at = append(at, m.Location)
	}
	if !slices.Equal(at, []string{"/untyped/teller", "/untyped/top"}) {
		t.Fatalf("the locations are %v", at)
	}
	if want := []string{"rules.yaml", "shared/base.yaml"}; !slices.Equal(tree.NoType, want) {
		t.Fatalf("no type: %v", tree.NoType)
	}
	if _, empty := tree.Unsent(); !reflect.DeepEqual(empty, map[string][]string{"/untyped/rules": {"teller.yaml stages.tell.job.send.to"}}) {
		t.Fatalf("a send to a file with no type: %v", empty)
	}
	l := local(t, "all")
	submitTree(t, l, dir, "/untyped")
	child, err := l.Start(ctx, client.Start{At: "/untyped/.parts/child"})
	if err != nil {
		t.Fatal(err)
	}
	if r := wait(t, l, child.Run); r.Status != "failed" || !strings.Contains(r.Error, "nothing is recorded at /untyped/.parts/child") {
		t.Fatalf("a start of a file under a dot directory ended %s: %s", r.Status, r.Error)
	}
	id, err := l.Start(ctx, client.Start{At: "/untyped/top"})
	if err != nil {
		t.Fatal(err)
	}
	if r := wait(t, l, id.Run); r.Status != "done" || !reflect.DeepEqual(r.Output, []any{"alice", "child"}) {
		t.Fatalf("the run ended %s with %v: %s", r.Status, r.Output, r.Error)
	}
}

// A file of one line places the machine a file under a dot directory holds:
// the location is the placed file's, and the type, the name and the rest are
// the included file's. Two placements are two locations. Read alone from the
// top of the tree, a placed file runs.
func Test_machine_one_line_placement(t *testing.T) {
	dir := house(t, map[string]string{
		".packs/slack/chat/post.yaml": "flow: post\nreceive: [bot]\nstages:\n  s: { job: { script: ./post.js, input: \"${input}\" } }\noutput: ${stages.s.output}\n",
		".packs/slack/chat/post.js":   "return 'posted ' + input.text",
		"bot/chat/post.yaml":          "include: .packs/slack/chat/post.yaml\n",
		"ops/chat/post.yaml":          "include: .packs/slack/chat/post.yaml\nreceive: [ops]\n",
	})
	tree, err := client.ReadTree(dir, "/x")
	if err != nil {
		t.Fatal(err)
	}
	if len(tree.NoType) != 0 || len(tree.Machines) != 2 {
		t.Fatalf("read %+v", tree)
	}
	for i, want := range []struct{ at, receive string }{{"/x/bot/chat/post", "bot"}, {"/x/ops/chat/post", "ops"}} {
		m := tree.Machines[i]
		if m.Problem != nil {
			t.Fatalf("%s: %v", m.Path, m.Problem)
		}
		def := m.Draft.Definition
		if m.Location != want.at || def.Type != "flow" || def.Name != "post" || !reflect.DeepEqual(def.Receive, map[string][]string{"": {want.receive}}) {
			t.Fatalf("%s is a %s named %q at %s, receiving %v", m.Path, def.Type, def.Name, m.Location, def.Receive)
		}
		if _, ok := def.Scripts["./.packs/slack/chat/post.js"]; !ok {
			t.Fatalf("%s names %v", m.Path, def.Scripts)
		}
		if got := string(m.Draft.WrittenOut()); !strings.HasPrefix(got, "flow: post") {
			t.Fatalf("%s is written out as\n%s", m.Path, got)
		}
	}
	l := local(t, "all")
	alone, err := client.ReadFile(dir, "bot/chat/post.yaml", "/alone", client.ScriptJob{})
	if err != nil || alone.Machines[0].Problem != nil {
		t.Fatalf("read alone: %v, %v", err, alone.Machines[0].Problem)
	}
	submit, err := l.Submit(ctx, alone, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := submit.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	id, err := l.Start(ctx, client.Start{At: "/alone", Input: map[string]any{"text": "hi"}})
	if err != nil {
		t.Fatal(err)
	}
	if r := wait(t, l, id.Run); r.Status != "done" || r.Output != "posted hi" {
		t.Fatalf("the placed file ended %s with %v: %s", r.Status, r.Output, r.Error)
	}
}

// A bare path reads from the tree's directory and ./ from the file's
// directory, in any file at any depth. ../ is refused however it is written,
// and so is a path from the top of the disk.
func Test_machine_paths_read_from_the_context(t *testing.T) {
	dir := house(t, map[string]string{
		"outside.js":                 "return 1",
		"house/lib/s.js":             "return 1",
		"house/lib/base.yaml":        "stages:\n  s: { job: { script: ./s.js } }\n",
		"house/deep/down/a.yaml":     "flow: a\nstages:\n  s: { job: { script: lib/s.js } }\n  t: { job: { script: ./near.js } }\n",
		"house/deep/down/near.js":    "return 1",
		"house/deep/included.yaml":   "flow: included\ninclude: lib/base.yaml\n",
		"house/up.yaml":              "flow: up\nstages:\n  s: { job: { script: ../outside.js } }\n",
		"house/hidden.yaml":          "flow: hidden\nstages:\n  s: { job: { script: ./lib/../../outside.js } }\n",
		"house/deep/stays.yaml":      "flow: stays\nstages:\n  s: { job: { script: ./x/../lib/s.js } }\n",
		"house/deep/climb.yaml":      "flow: climb\nstages:\n  s: { job: { script: ../lib/s.js } }\n",
		"house/deep/machine.yaml":    "flow: machine\nstages:\n  s: { job: { machine: ../up.yaml } }\n",
		"house/deep/include-up.yaml": "flow: includeup\ninclude: ../lib/base.yaml\n",
		"house/.git/old.yaml":        "flow: old\nnot a field: 1\n",
		"house/data.yaml":            "people: {}\n",
	})
	if err := os.WriteFile(filepath.Join(dir, "house/top.yaml"), []byte("flow: top\nstages:\n  s: { job: { script: "+filepath.Join(dir, "outside.js")+" } }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tree, err := client.ReadTree(filepath.Join(dir, "house"), "")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, m := range tree.Machines {
		got[m.Path] = m.Problem == nil
	}
	want := map[string]bool{"deep/down/a.yaml": true, "deep/included.yaml": true, "up.yaml": false, "hidden.yaml": false,
		"deep/stays.yaml": false, "deep/climb.yaml": false, "deep/machine.yaml": false, "deep/include-up.yaml": false, "top.yaml": false}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("read %v", got)
	}
}

// A file loaded with require is found from the file that loads it, whichever way
// the job names it, and a file with no type is read so.
func Test_machine_require_finds_what_a_job_names(t *testing.T) {
	l := local(t)
	dir := house(t, map[string]string{
		"rules.yaml":      "who: alice\n",
		"blocks/who.yaml": "flow: who\nstages:\n  s: { job: { script: ./who.js, files: [rules.yaml, ./near.js] } }\noutput: ${stages.s.output}\n",
		"blocks/who.js":   `return [require("../rules.yaml").who, require("./near.js").value]`,
		"blocks/near.js":  "exports.value = 'near'",
		"on/start.yaml":   "flow: start\nstages:\n  s: { job: { machine: blocks/who.yaml } }\noutput: ${stages.s.output}\n",
	})
	submitTree(t, l, dir, "/require")
	id, err := l.Start(context.Background(), client.Start{At: "/require/on/start"})
	if err != nil {
		t.Fatal(err)
	}
	r, err := l.Wait(context.Background(), id.Run, interval)
	if err != nil {
		t.Fatal(err)
	}
	if r.Status != "done" || !reflect.DeepEqual(r.Output, []any{"alice", "near"}) {
		t.Fatalf("the run ended %s with %v: %s", r.Status, r.Output, r.Error)
	}
}

const interval = 20 * time.Millisecond

// submitTree submits a directory as a tree, and stays until each run it
// cancelled has ended and each it started has been taken up, as corbie run
// submit does.
func submitTree(t *testing.T, l *client.Local, dir, at string) *run.Submitted {
	t.Helper()
	tree, err := client.ReadTree(dir, at)
	if err != nil {
		t.Fatal(err)
	}
	message, err := l.Submit(ctx, tree, 0)
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := message.Wait(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !receipt.Taken {
		t.Fatalf("the submit was refused: %s", receipt.Refused)
	}
	for _, id := range receipt.Tree.Cancelled {
		wait(t, l, id)
	}
	for _, done := range receipt.Tree.Locations {
		if done.Run != "" {
			if err := l.Taken(ctx, done.Run, 0, interval); err != nil {
				t.Fatal(err)
			}
		}
	}
	return receipt.Tree
}

// write writes a file of a directory.
func write(t *testing.T, dir, name, text string) {
	t.Helper()
	full := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// roots gives the root runs, finished ones too.
func roots(t *testing.T, l *client.Local, listed ...string) []*client.Run {
	t.Helper()
	// A run's head is written a moment after its record, so the runs
	// started are waited for before the roots are counted.
	deadline := time.Now().Add(20 * time.Second)
	for {
		runs, err := l.List(ctx, client.Filter{Finished: true})
		if err != nil {
			t.Fatal(err)
		}
		var out []*client.Run
		var ids []string
		for _, r := range runs {
			if r.Parent == "" {
				out = append(out, r)
				ids = append(ids, r.ID)
			}
		}
		all := true
		for _, id := range listed {
			all = all && slices.Contains(ids, id)
		}
		if all || time.Now().After(deadline) {
			return out
		}
		time.Sleep(interval)
	}
}

// show gives a run as it stands.
func show(t *testing.T, l *client.Local, id string) *client.Run {
	t.Helper()
	r, err := l.Show(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// house writes files into a new directory.
func house(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		write(t, dir, name, dedent(text))
	}
	return dir
}

// .corbieignore lists the paths a submit does not send: a name at any
// depth, a path from the top, a directory by a line ending in /. A listed
// file is no machine, and a machine that reads one has a problem.
func Test_client_corbieignore_lists_what_a_submit_does_not_send(t *testing.T) {
	dir := house(t, map[string]string{
		".corbieignore":               "# not sent\nnode_modules/\n.env\n*.log\nbuild/out/\n\n",
		"hello.yaml":                  "flow: hello\nstages:\n  a: { job: ./a.js }\n",
		"a.js":                        "return 1",
		"node_modules/x/index.js":     "x",
		"lib/node_modules/y/index.js": "y",
		".env":                        "KEY=secret",
		"lib/.env":                    "KEY=secret",
		"run.log":                     "log",
		"build/out/z.yaml":            "flow: z\nstages:\n  a: { job: ./a.js }\n",
		"build/keep.txt":              "kept",
		"out/kept.txt":                "kept",
		"reads.yaml":                  "flow: reads\nstages:\n  a: { job: { script: ./a.js, files: [.env] } }\n",
	})
	tree, err := client.ReadTree(dir, "/ignored")
	if err != nil {
		t.Fatal(err)
	}
	var sent []string
	for name := range tree.Files {
		sent = append(sent, name)
	}
	slices.Sort(sent)
	if want := []string{".corbieignore", "a.js", "build/keep.txt", "hello.yaml", "out/kept.txt", "reads.yaml"}; !slices.Equal(sent, want) {
		t.Fatalf("sent %v", sent)
	}
	for _, m := range tree.Machines {
		switch m.Path {
		case "hello.yaml":
			if m.Problem != nil {
				t.Fatalf("hello.yaml: %v", m.Problem)
			}
		case "reads.yaml":
			if m.Problem == nil || !strings.Contains(m.Problem.Error(), ".env is listed in .corbieignore") {
				t.Fatalf("a machine that reads a listed file: %v", m.Problem)
			}
		default:
			t.Fatalf("%s is a machine", m.Path)
		}
	}
	for _, line := range []string{"[a", "a//b"} {
		if err := os.WriteFile(filepath.Join(dir, ".corbieignore"), []byte("ok/\n"+line+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := client.ReadTree(dir, "/ignored"); err == nil || !strings.Contains(err.Error(), ".corbieignore line 2: "+line+" is no pattern") {
			t.Fatalf("%s: %v", line, err)
		}
	}
}
