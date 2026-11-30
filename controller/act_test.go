package controller_test

import (
	"encoding/json/v2"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/zummed/corbie/blob"
	"github.com/zummed/corbie/client"
	"github.com/zummed/corbie/controller"
	"github.com/zummed/corbie/identity"
	"github.com/zummed/corbie/instance"
	"github.com/zummed/corbie/permission"
	"github.com/zummed/corbie/store"
)

// exporter is a flow whose one job exports the tree its input names.
const exporter = `
	flow: exporter
	input: { at: string }
	stages:
	  read: { job: { client: export, input: { at: "${input.at}" }, allow: ["at:${input.at}"] } }
	output: ${stages.read.output}
`

// submitter is a flow whose one job submits, at /x, the tree its input
// gives.
const submitter = `
	flow: submitter
	input: { tree: blob }
	stages:
	  submit: { job: { client: submit, input: { at: /x, tree: "${input.tree}" }, allow: [at:/x] } }
	output: ${stages.submit.output}
`

// failed gives why a run failed, and how.
func (w *world) failed(run string) (status, text string) {
	w.t.Helper()
	step := w.latest(run)
	if step.State.Error == nil {
		return step.State.Status, ""
	}
	return step.State.Error.Status, step.State.Error.Error
}

// xTree has the world's client submit the tree /x from the directory
// /srv/x: one machine, and the files m.yaml and notes.
func (w *world) xTree() {
	w.t.Helper()
	if r := w.submitTree(w.client, withFiles(w.tree("/x", "/srv/x", map[string]string{"/x/m": waiting}, nil), map[string]string{"m.yaml": "kept", "notes": "one"})); !r.Taken {
		w.t.Fatalf("the tree gave %+v", r)
	}
}

// exported runs exporter for a client at a prefix and gives the run and its
// output: the tree's version and its files.
func (w *world) exported(c *client.Client, at string) (run string, version string, files map[string]blob.Ref) {
	w.t.Helper()
	place, _ := w.place(c, exporter, nil)
	run = w.startAt(c, place, client.Start{Input: map[string]any{"at": at}})
	w.settle()
	out, _ := w.latest(run).State.Output.(map[string]any)
	version, _ = out["version"].(string)
	files = map[string]blob.Ref{}
	given, _ := out["files"].(map[string]any)
	for name, value := range given {
		files[name], _ = blob.AsRef(value)
	}
	return run, version, files
}

// built starts submitter with a tree as a job's process would have built
// it: the files given are written into the run's record, and the tree is
// the run's input. change may alter the tree first. place is where
// submitter is, if it is submitted already. It gives the run.
func (w *world) built(place, from string, files map[string]string, change func(run string, tree *instance.Submit)) string {
	w.t.Helper()
	if place == "" {
		place, _ = w.place(w.client, submitter, nil)
	}
	run, err := w.client.NewRun()
	if err != nil {
		w.t.Fatal(err)
	}
	tree := &instance.Submit{Prefix: "/x", From: from, Source: map[string]instance.SourceFile{}}
	for name, contents := range files {
		ref, err := blob.Write(ctx, w.owner, store.Blob("ctl", run, blob.NewName()), "text/plain", blob.NewKey(), strings.NewReader(contents))
		if err != nil {
			w.t.Fatal(err)
		}
		tree.Source[name] = instance.SourceFile{File: ref, Hash: contents}
	}
	if change != nil {
		change(run, tree)
	}
	data, err := json.Marshal(tree)
	if err != nil {
		w.t.Fatal(err)
	}
	w.startAt(w.client, place, client.Start{Run: run, Input: map[string]any{"tree": client.InputFile{Name: "tree.json", Contents: strings.NewReader(string(data))}}})
	return run
}

// A job exports a tree: the output gives the tree's version and each file,
// copied into the record of the job's run. A job then submits a tree built
// from that version, and its output gives the new version once the tree is
// recorded. The submit is a client's plain one whatever the tree a job's
// process built says: from no directory, and no removal.
func Test_ctl_job_exports_and_submits_a_tree(t *testing.T) {
	w := newWorld(t)
	w.xTree()
	run, version, files := w.exported(w.client, "/x")
	receipt, held := w.export(w.client, w.c1, "/x", "")
	if head := w.head(run); head == nil || head.Status != instance.Done || version != receipt.Tree.Version || len(files) != 2 {
		t.Fatalf("the export ended %+v with %s and %v: %v", head, version, files, w.latest(run).State.Error)
	}
	for name, ref := range files {
		contents, err := blob.ReadAll(ctx, w.owner, ref, ref.Size)
		if err != nil || string(contents) != held[name] || !strings.HasPrefix(ref.At, store.Blobs("ctl", run)+"/") {
			t.Fatalf("the job was given %s as %q at %s: %v", name, contents, ref.At, err)
		}
	}
	if used := w.latest(run).State.Used; len(used) != 1 || used[0] != "at:/x" {
		t.Errorf("the export used %v", used)
	}
	// A prefix with no tree exports no file and an empty version.
	if run, version, files := w.exported(w.client, "/none"); w.head(run).Status != instance.Done || version != "" || len(files) != 0 {
		t.Fatalf("an export where no tree is gave %s and %v: %v", version, files, w.latest(run).State.Error)
	}

	run = w.built("", version, map[string]string{"m.yaml": "kept", "notes": "two"}, func(run string, tree *instance.Submit) {
		tree.Directory, tree.Remove, tree.Job = "/srv/x", true, "another"
	})
	w.settle()
	out, _ := w.latest(run).State.Output.(map[string]any)
	after, held := w.export(w.client, w.c1, "/x", "")
	if head := w.head(run); head == nil || head.Status != instance.Done || out["version"] != after.Tree.Version || after.Tree.Version == version || out["missing"] == nil {
		t.Fatalf("the submit ended %+v with %v, and the tree is at %s: %v", head, out, after.Tree.Version, w.latest(run).State.Error)
	}
	if held["notes"] != "two" || held["m.yaml"] != "kept" {
		t.Fatalf("the tree holds %v", held)
	}
	// The built tree named no machine at /x/m, so that machine went, and it
	// named no directory, whatever the job's process said.
	if w.has(store.LocationFile("ctl", "/x/m")) {
		t.Errorf("the location /x/m is still recorded")
	}
	if r := w.submitTree(w.client, withFiles(w.tree("/x", "/srv/x", map[string]string{"/x/m": waiting}, nil), map[string]string{"notes": "mine"})); r.Taken || !strings.Contains(r.Refused, "corbie run export /x /srv/x") {
		t.Fatalf("the directory's submit gave %+v", r)
	}
	if left := w.list(store.Inbox("ctl")); len(left) != 0 {
		t.Errorf("the acts left %v", left)
	}
}

// Nothing a job's process says of a tree is taken on trust. A tree built
// for another prefix, a tree or a file outside the record of the job's
// run, and a tree built from another version than the tree is at each fail
// the job with the reason, and the tree is as it was.
func Test_ctl_job_submit_is_checked_again(t *testing.T) {
	for name, wrong := range map[string]struct {
		change func(w *world, run string, tree *instance.Submit)
		from   string
		status string
		says   string
	}{
		"a tree built for another prefix": {func(w *world, run string, tree *instance.Submit) { tree.Prefix = "/y" }, "", "denied", "the tree was built for /y, and the job submits /x"},
		"a file outside the record": {func(w *world, run string, tree *instance.Submit) {
			other := w.submit(waiting, nil, nil)
			w.settle()
			tree.Source["notes"] = instance.SourceFile{File: w.latest(other).State.Definition, Hash: "h"}
		}, "", "error", "the file notes is not among the submit's uploads"},
		"a tree built from another version": {nil, strings.Repeat("0", 64), "error", "and the submit was built from version " + strings.Repeat("0", 64) + ": export the tree again"},
		"a tree built where none was":       {nil, "none", "error", "and the submit was built from a prefix with no tree: export the tree again"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.xTree()
			before, _ := w.export(w.client, w.c1, "/x", "")
			from := before.Tree.Version
			switch wrong.from {
			case "":
			case "none":
				from = ""
			default:
				from = wrong.from
			}
			run := w.built("", from, map[string]string{"notes": "two"}, func(run string, tree *instance.Submit) {
				if wrong.change != nil {
					wrong.change(w, run, tree)
				}
			})
			w.settle()
			status, text := w.failed(run)
			if status != wrong.status || !strings.Contains(text, wrong.says) {
				t.Fatalf("the run ended %s: %s", status, text)
			}
			after, files := w.export(w.client, w.c1, "/x", "")
			if after.Tree.Version != before.Tree.Version || files["notes"] != "one" {
				t.Errorf("the tree is at %s with %v", after.Tree.Version, files)
			}
			if left := w.list(store.Inbox("ctl")); len(left) != 0 {
				t.Errorf("the refused submit left %v", left)
			}
		})
	}
}

// A job does a client's act only where every layer holds the permission it
// needs: the job's own list, a start's list and the client's ceiling. It
// acts as the client that owns its run's tree, so a tree and a run of
// another client are refused it.
func Test_ctl_act_needs_every_layer(t *testing.T) {
	w := newWorld(t)
	w.xTree()
	c2id := w.party("c2", identity.Client)
	w.enrol(c2id, permission.Layer{Allow: []string{"all"}}, nil)
	c2 := w.clientOf(c2id)
	narrowID := w.party("narrow", identity.Client)
	w.enrol(narrowID, permission.Layer{Allow: []string{"at:/narrow", "at:/exporter-*"}}, nil)

	unallowed := strings.Replace(exporter, `, allow: ["at:${input.at}"]`, "", 1)
	shower := `
		flow: shower
		input: { run: string }
		stages:
		  show: { job: { client: show, input: { run: "${input.run}" }, allow: ["runs:/x"] } }
		output: ${stages.show.output}
	`
	lister := `
		flow: lister
		stages:
		  ls: { job: { client: ls, input: { at: /x }, allow: ["runs:/x"] } }
		output: ${stages.ls.output}
	`
	own := ""
	for id := range w.at("/x/m") {
		own = id
	}
	if own == "" {
		t.Fatal("the tree /x has no run")
	}
	start := func(c *client.Client, src string, s client.Start) string {
		place, _ := w.place(c, src, nil)
		run := w.startAt(c, place, s)
		w.settle()
		return run
	}
	for name, tried := range map[string]struct {
		run    string
		status string
		says   string
	}{
		"no at: in the job's list":   {start(w.client, unallowed, client.Start{Input: map[string]any{"at": "/x"}}), "denied", "at:/x"},
		"no at: in the start's list": {start(w.client, exporter, client.Start{Input: map[string]any{"at": "/x"}, Allow: &permission.Layer{Allow: []string{"network"}}}), "denied", "at:/x"},
		"another client's tree":      {start(c2, exporter, client.Start{Input: map[string]any{"at": "/x"}}), "denied", "the tree /x belongs to the client c1"},
		"another client's run":       {start(c2, shower, client.Start{Input: map[string]any{"run": own}}), "error", "no such run of this client's: the run is in a tree of the client c1"},
		"no runs: in the job's list": {start(w.client, strings.Replace(shower, `, allow: ["runs:/x"]`, "", 1), client.Start{Input: map[string]any{"run": own}}), "denied", "runs:/x/m"},
		"a run that is none":         {start(w.client, shower, client.Start{Input: map[string]any{"run": "c1/20261010T120000.000Z-0000000000"}}), "error", "there is no such run"},
	} {
		if status, text := w.failed(tried.run); status != tried.status || !strings.Contains(text, tried.says) {
			t.Errorf("%s: the run ended %s: %s", name, status, text)
		}
	}
	// A ceiling that lacks the tree's prefix refuses the act.
	narrow := w.clientOf(narrowID)
	if status, text := w.failed(start(narrow, exporter, client.Start{Input: map[string]any{"at": "/x"}})); status != "denied" || !strings.Contains(text, "the ceiling of the client") {
		t.Errorf("under a narrow ceiling the run ended %s: %s", status, text)
	}
	// The tree's client is shown its run and lists it; another client's
	// listing holds none of them.
	shown := start(w.client, shower, client.Start{Input: map[string]any{"run": own}})
	if out, _ := w.latest(shown).State.Output.(map[string]any); out["id"] != own || out["location"] != "/x/m" || out["status"] != "running" {
		t.Errorf("the run was shown as %v: %v", out, w.latest(shown).State.Error)
	}
	listed := func(c *client.Client) []any {
		run := start(c, lister, client.Start{})
		out, _ := w.latest(run).State.Output.(map[string]any)
		runs, ok := out["runs"].([]any)
		if !ok {
			t.Fatalf("the listing gave %v: %v", out, w.latest(run).State.Error)
		}
		return runs
	}
	if mine, theirs := listed(w.client), listed(c2); len(mine) != 1 || len(theirs) != 0 {
		t.Errorf("the tree's client listed %v and another client %v", mine, theirs)
	}
	if used := w.latest(shown).State.Used; len(used) != 1 || used[0] != "runs:/x/m" {
		t.Errorf("the show used %v", used)
	}
}

// actStory has a job export the tree /x and a job submit it changed, and
// stops the controller after a number of writes; a controller that has
// never run before carries on. It gives how the runs ended and what the
// tree holds, and whether the stop happened.
func actStory(t *testing.T, stopAfter int64) (string, bool) {
	w := newWorld(t)
	w.xTree()
	before, _ := w.export(w.client, w.c1, "/x", "")
	place, _ := w.place(w.client, exporter, nil)
	submitAt, _ := w.place(w.client, submitter, nil)
	inner := w.ctrl.Store
	s := &stopping{Store: inner}
	s.left.Store(stopAfter)
	w.ctrl = controller.New(w.ctl, s)
	w.ctrl.Now = w.clock
	read := w.startAt(w.client, place, client.Start{Input: map[string]any{"at": "/x"}})
	submit := w.built(submitAt, before.Tree.Version, map[string]string{"m.yaml": "kept", "notes": "two"}, nil)
	for range 8 {
		if _, err := w.ctrl.Pass(ctx); err != nil {
			break
		}
		w.tick(400 * time.Millisecond)
	}
	w.afresh(inner)
	for range 6 {
		w.settle()
		w.tick(time.Second)
	}
	after, files := w.export(w.client, w.c1, "/x", "")
	out, _ := w.latest(read).State.Output.(map[string]any)
	given, _ := out["files"].(map[string]any)
	submitted, _ := w.latest(submit).State.Output.(map[string]any)
	return fmt.Sprintf("export: %s with %d files and a version: %v\nsubmit: %s at the version after: %v\nfiles: %v\nwaiting: %v\n",
		w.latest(read).State.Status, len(given), out["version"] == before.Tree.Version || out["version"] == after.Tree.Version,
		w.latest(submit).State.Status, submitted["version"] == after.Tree.Version && after.Tree.Version != before.Tree.Version, files, w.list(store.Inbox("ctl"))), s.stopped.Load()
}

// A controller stopped after any single write of a job's export and a
// job's submit leaves what a controller never stopped leaves: both jobs
// done, each with its result, and the tree recorded once.
func Test_ctl_acts_stopped_after_every_write(t *testing.T) {
	want, _ := actStory(t, 1<<40)
	if !strings.Contains(want, "export: done with 2 files and a version: true") || !strings.Contains(want, "submit: done at the version after: true") ||
		!strings.Contains(want, "files: map[m.yaml:kept notes:two]") || !strings.Contains(want, "waiting: []") {
		t.Fatalf("the acts never stopped left:\n%s", want)
	}
	for n := int64(0); ; n++ {
		got, stopped := actStory(t, n)
		if !stopped {
			if n < 10 {
				t.Fatalf("the workload made only %d writes", n)
			}
			return
		}
		if got != want {
			t.Fatalf("stopped after %d writes, the acts left:\n%s\nnever stopped:\n%s", n, got, want)
		}
	}
}

// A machine made while running does no act of a client: one whose job
// names one fails, and no tree is read.
func Test_ctl_made_machine_does_no_act(t *testing.T) {
	const job = `
		flow: maker
		stages:
		  make: { job: { script: ./make.js } }
		  go: { job: { machine: "${stages.make.output}", allow: [all] } }
	`
	w := newWorld(t)
	w.xTree()
	r1 := w.newRunner()
	at, _ := w.place(w.client, job, map[string]string{"make.js": "return 1"})
	run := w.startAt(w.client, at, client.Start{})
	w.settle()
	w.made(r1, run, `
		flow: made
		stages:
		  read: { job: { client: export, input: { at: /x }, allow: [at:/x] } }
	`)
	w.settle()
	st := w.latest(w.child(run)).State
	if st.Status != instance.Failed || !strings.Contains(st.Error.Error, "does no act of a client") {
		t.Fatalf("the machine is %s: %+v", st.Status, st.Error)
	}
}
