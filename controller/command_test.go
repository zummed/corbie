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
	  read: { job: { command: export, input: { at: "${input.at}" }, allow: ["at:${input.at}"] } }
	output: ${stages.read.output}
`

// submitter is a flow whose one job submits, at /x, the tree its input
// gives.
const submitter = `
	flow: submitter
	input: { tree: blob }
	stages:
	  submit: { job: { command: submit, input: { at: /x, tree: "${input.tree}" }, allow: [at:/x] } }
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
	if r := w.submitTree(w.client, withFiles(w.tree("/x", "/srv/x", map[string]string{"/x/m": waiting}, nil), map[string]string{"notes": "mine"})); r.Taken || !strings.Contains(r.Refused, "corbie run diff /x /srv/x") {
		t.Fatalf("the directory's submit gave %+v", r)
	}
	if left := w.list(store.Inbox("ctl")); len(left) != 0 {
		t.Errorf("the commands left %v", left)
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
		}, "", "error", "the file notes is not among the blobs of the job's run: the run that builds a tree submits it"},
		"a file under .git": {func(w *world, run string, tree *instance.Submit) {
			tree.Source["sub/.git/config"] = tree.Source["notes"]
		}, "", "error", `"sub/.git/config" is not the path of a file in a tree`},
		"a file under the config directory": {func(w *world, run string, tree *instance.Submit) {
			tree.Source[".corbie/config"] = tree.Source["notes"]
		}, "", "error", `".corbie/config" is not the path of a file in a tree`},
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

// A job runs a command only where every layer holds the permission it
// needs: the job's own list, a start's list and the client's ceiling. It
// acts as the client that owns its run's tree, so a tree and a run of
// another client are refused it. A denial names the command.
func Test_ctl_command_needs_every_layer(t *testing.T) {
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
		  show: { job: { command: show, input: { run: "${input.run}" }, allow: ["runs:/x"] } }
		output: ${stages.show.output}
	`
	lister := `
		flow: lister
		stages:
		  ls: { job: { command: ls, input: { at: /x }, allow: ["runs:/x"] } }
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
		"no at: in the job's list":   {start(w.client, unallowed, client.Start{Input: map[string]any{"at": "/x"}}), "denied", "command export: at:/x was refused by"},
		"no at: in the start's list": {start(w.client, exporter, client.Start{Input: map[string]any{"at": "/x"}, Allow: &permission.Layer{Allow: []string{"network"}}}), "denied", "command export: at:/x was refused by"},
		"another client's tree":      {start(c2, exporter, client.Start{Input: map[string]any{"at": "/x"}}), "denied", "command export: the job names the tree /x: the tree /x belongs to the client c1"},
		"another client's run":       {start(c2, shower, client.Start{Input: map[string]any{"run": own}}), "error", "no such run of this client's: the run is in a tree of the client c1"},
		"no runs: in the job's list": {start(w.client, strings.Replace(shower, `, allow: ["runs:/x"]`, "", 1), client.Start{Input: map[string]any{"run": own}}), "denied", "command show: runs:/x/m was refused by"},
		"a run that is none":         {start(w.client, shower, client.Start{Input: map[string]any{"run": "c1/20261010T120000.000Z-0000000000"}}), "error", "there is no such run"},
	} {
		if status, text := w.failed(tried.run); status != tried.status || !strings.Contains(text, tried.says) {
			t.Errorf("%s: the run ended %s: %s", name, status, text)
		}
	}
	// A ceiling that lacks the tree's prefix refuses the command.
	narrow := w.clientOf(narrowID)
	if status, text := w.failed(start(narrow, exporter, client.Start{Input: map[string]any{"at": "/x"}})); status != "denied" || !strings.Contains(text, "command export: at:/x was refused by the ceiling of the client") {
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

// commandStory has a job export the tree /x and a job submit it changed, and
// stops the controller after a number of writes; a controller that has
// never run before carries on. It gives how the runs ended and what the
// tree holds, and whether the stop happened.
func commandStory(t *testing.T, stopAfter int64) (string, bool) {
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
func Test_ctl_commands_stopped_after_every_write(t *testing.T) {
	want, _ := commandStory(t, 1<<40)
	if !strings.Contains(want, "export: done with 2 files and a version: true") || !strings.Contains(want, "submit: done at the version after: true") ||
		!strings.Contains(want, "files: map[m.yaml:kept notes:two]") || !strings.Contains(want, "waiting: []") {
		t.Fatalf("the commands never stopped left:\n%s", want)
	}
	for n := int64(0); ; n++ {
		got, stopped := commandStory(t, n)
		if !stopped {
			if n < 10 {
				t.Fatalf("the workload made only %d writes", n)
			}
			return
		}
		if got != want {
			t.Fatalf("stopped after %d writes, the commands left:\n%s\nnever stopped:\n%s", n, got, want)
		}
	}
}

// A machine made while running runs no command: one whose job
// names one fails, and no tree is read.
func Test_ctl_made_machine_runs_no_command(t *testing.T) {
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
		  read: { job: { command: export, input: { at: /x }, allow: [at:/x] } }
	`)
	w.settle()
	st := w.latest(w.child(run)).State
	if st.Status != instance.Failed || !strings.Contains(st.Error.Error, "runs no command") {
		t.Fatalf("the machine is %s: %+v", st.Status, st.Error)
	}
}

// A job's submit is good while the job waits for it. One the controller
// takes after the job timed out, or after its run was cancelled, is refused
// and records nothing.
func Test_ctl_job_submit_taken_late_records_nothing(t *testing.T) {
	for _, how := range []string{"timed out", "cancelled"} {
		t.Run(how, func(t *testing.T) {
			w := newWorld(t)
			w.xTree()
			before, _ := w.export(w.client, w.c1, "/x", "")
			place, _ := w.place(w.client, strings.Replace(submitter, "allow: [at:/x] }", "allow: [at:/x], timeout: 2s }", 1), nil)
			run := w.built(place, before.Tree.Version, map[string]string{"m.yaml": "kept", "notes": "two"}, nil)
			// The step asks for the submit, and its message waits in the
			// controller's inbox.
			message := ""
			for range 10 {
				w.pass()
				for _, name := range w.list(store.Inbox("ctl")) {
					if at := strings.LastIndex(name, "-job"); at >= 0 && len(name)-at == len("-job")+16 {
						message = name
					}
				}
				if message != "" {
					break
				}
			}
			if message == "" {
				t.Fatalf("no submit is waiting: %v", w.list(store.Inbox("ctl")))
			}
			want := "failed"
			if how == "timed out" {
				// The message is good until the job's result is due.
				w.tick(3 * time.Second)
				w.settle()
			} else {
				// The message is taken after the run was cancelled.
				want = "cancelled"
				data, _, err := w.owner.Read(ctx, message)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := w.owner.Delete(ctx, message, store.Overwrite); err != nil {
					t.Fatal(err)
				}
				if _, err := w.client.Cancel(ctx, run, time.Hour); err != nil {
					t.Fatal(err)
				}
				w.settle()
				if _, err := w.owner.Write(ctx, message, data, store.OnlyIfNew); err != nil {
					t.Fatal(err)
				}
				w.settle()
			}
			if head := w.head(run); head == nil || head.Status != want {
				t.Fatalf("the run is %+v", head)
			}
			after, files := w.export(w.client, w.c1, "/x", "")
			if after.Tree.Version != before.Tree.Version || files["notes"] != "one" {
				t.Errorf("the tree is at %s with %v", after.Tree.Version, files)
			}
			if left := w.list(store.Inbox("ctl")); len(left) != 0 {
				t.Errorf("the late submit left %v", left)
			}
		})
	}
}

// The controller opens every record with its own key, so a job is given
// only the runs in its own client's trees. A run in another client's tree
// whose file's read: lists that client is shown to the client, which opens
// what was sealed to it, and is refused the job.
func Test_ctl_job_reads_only_runs_in_its_clients_trees(t *testing.T) {
	w := newWorld(t)
	c2id := w.party("c2", identity.Client)
	w.enrol(c2id, permission.Layer{Allow: []string{"all"}}, nil)
	at, run := w.place(w.clientOf(c2id), strings.Replace(waiting, "lifetime: singleton", "lifetime: singleton\n\tread: [client:c1]", 1), nil)
	w.settle()
	if shown, err := w.client.Show(ctx, run); err != nil || shown.Location != at {
		t.Fatalf("the client c1 is shown %+v: %v", shown, err)
	}
	prefix := at[:strings.LastIndexByte(at, '/')]
	shower := fmt.Sprintf(`
		flow: shower
		stages:
		  show: { job: { command: show, input: { run: %q }, allow: ["runs:%s"] } }
		output: ${stages.show.output}
	`, run, prefix)
	lister := fmt.Sprintf(`
		flow: lister
		stages:
		  ls: { job: { command: ls, input: { at: %s }, allow: ["runs:%s"] } }
		output: ${stages.ls.output}
	`, prefix, prefix)
	showAt, _ := w.place(w.client, shower, nil)
	listAt, _ := w.place(w.client, lister, nil)
	show, ls := w.startAt(w.client, showAt, client.Start{}), w.startAt(w.client, listAt, client.Start{})
	w.settle()
	if status, text := w.failed(show); status != "error" || !strings.Contains(text, "no such run of this client's: the run is in a tree of the client c2") {
		t.Errorf("the job's show ended %s: %s", status, text)
	}
	out, _ := w.latest(ls).State.Output.(map[string]any)
	if runs, ok := out["runs"].([]any); !ok || len(runs) != 0 || w.head(ls).Status != instance.Done {
		t.Errorf("the job's ls ended %s with %v", w.head(ls).Status, out)
	}
}

// A client's submits of one tree are ordered by their names, which that
// client's clock gives. A job's submit is named by the controller's clock,
// so no name is compared with it: the version it was built from orders it.
func Test_ctl_job_submit_is_not_ordered_by_names(t *testing.T) {
	w := newWorld(t)
	ahead := w.clientOf(w.c1)
	ahead.Now = func() time.Time { return w.clock().Add(time.Hour) }
	tree := func(text string) *client.Tree {
		return withFiles(w.tree("/x", "", map[string]string{"/x/m": waiting}, nil), map[string]string{"m.yaml": "kept", "notes": text})
	}
	if r := w.submitTree(ahead, tree("one")); !r.Taken {
		t.Fatalf("the client's submit gave %+v", r)
	}
	// The job's submit is named an hour before the client's.
	before, _ := w.export(w.client, w.c1, "/x", "")
	run := w.built("", before.Tree.Version, map[string]string{"m.yaml": "kept", "notes": "two"}, nil)
	w.settle()
	if head := w.head(run); head == nil || head.Status != instance.Done {
		t.Fatalf("the job's submit ended %+v: %v", head, w.latest(run).State.Error)
	}
	// A client's submit named before the job's is taken too.
	behind := w.clientOf(w.c1)
	behind.Now = func() time.Time { return w.clock().Add(-time.Hour) }
	message, err := behind.Submit(ctx, tree("three"), 3*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	w.settle()
	if r := w.receipt(message); r == nil || !r.Taken {
		t.Fatalf("the submit of the client behind gave %+v", r)
	}
	if _, files := w.export(w.client, w.c1, "/x", ""); files["notes"] != "three" {
		t.Errorf("the tree holds %v", files)
	}
}

// An export is refused as a submit at the prefix is: a client whose ceiling
// no longer holds at: for its tree's prefix is given no file of it.
func Test_ctl_export_is_refused_as_a_submit_is(t *testing.T) {
	w := newWorld(t)
	id := w.party("c2", identity.Client)
	w.enrol(id, permission.Layer{Allow: []string{"at:/y"}}, nil)
	c2 := w.clientOf(id)
	if r := w.submitTree(c2, withFiles(w.tree("/y", "", map[string]string{"/y/m": waiting}, nil), map[string]string{"notes": "one"})); !r.Taken {
		t.Fatalf("the submit gave %+v", r)
	}
	if r, files := w.export(c2, id, "/y", ""); !r.Taken || files["notes"] != "one" {
		t.Fatalf("the export gave %+v with %v", r, files)
	}
	w.enrol(id, permission.Layer{Allow: []string{"network"}}, nil)
	if r, files := w.export(c2, id, "/y", ""); r.Taken || len(files) != 0 || !strings.Contains(r.Refused, "at:/y was refused by the ceiling of the client") {
		t.Fatalf("with no at: in its ceiling the export gave %+v with %v", r, files)
	}
	if r, _ := w.export(w.client, w.c1, "/y", ""); r.Taken || !strings.Contains(r.Refused, "the tree /y belongs to the client c2") {
		t.Fatalf("another client's export gave %+v", r)
	}
}

// mover is a flow whose one job exports the tree /x, held by a hook that
// gives it the tree /y to export in its place.
const mover = `
	flow: mover
	hooks:
	  move:
	    before:
	      machine:
	        statechart: says
	        initial: said
	        states:
	          said: { end: done, output: { ok: true, input: { at: /y } } }
	stages:
	  read: { job: { command: export, input: { at: /x }, allow: [at:/x] } }
	output: ${stages.read.output}
`

// The input a hook gives a command is checked as the job's own was: a
// hook that names another tree than the job's lists allow has the job
// denied, and nothing of that tree is given.
func Test_ctl_hook_cannot_move_a_command(t *testing.T) {
	w := newWorld(t)
	w.xTree()
	if r := w.submitTree(w.client, w.tree("/y", "/srv/y", map[string]string{"/y/m": waiting}, nil)); !r.Taken {
		t.Fatalf("the tree gave %+v", r)
	}
	place, _ := w.place(w.client, mover, nil)
	run := w.startAt(w.client, place, client.Start{})
	w.settle()
	status, text := w.failed(run)
	if status != "denied" || !strings.Contains(text, "at:/y") {
		t.Fatalf("the run ended %s: %s", status, text)
	}
	if out := w.latest(run).State.Output; out != nil {
		t.Errorf("the run gave %v", out)
	}
}
