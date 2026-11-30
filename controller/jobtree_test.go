package controller_test

import (
	"bytes"
	"encoding/json/v2"
	"path"
	"strings"
	"testing"

	"github.com/zummed/corbie/blob"
	"github.com/zummed/corbie/client"
	"github.com/zummed/corbie/identity"
	"github.com/zummed/corbie/instance"
	"github.com/zummed/corbie/permission"
	"github.com/zummed/corbie/store"
)

// submitter is a flow whose one job names the tree /x and is allowed it.
const submitter = `
	flow: submitter
	stages:
	  change: { job: { script: ./change.js, trees: [/x], allow: [at:/x] } }
`

// treeJob is a world whose client owns the tree /x, with a run of submitter
// as far as its job, which the runner r1 was sent. It gives the job, and
// what the job was sent of the tree.
func treeJob(t *testing.T) (*world, *identity.Identity, string, *instance.Job, *instance.TreeIndex) {
	t.Helper()
	w := newWorld(t)
	r1 := w.party("r1", identity.Runner)
	w.enrol(r1, permission.Layer{}, nil)
	if r := w.submitTree(w.client, withFiles(w.tree("/x", "/srv/x", map[string]string{"/x/m": waiting}, nil), map[string]string{"m.yaml": "kept", "notes": "one"})); !r.Taken {
		t.Fatalf("the tree gave %+v", r)
	}
	run := w.submit(submitter, map[string]string{"change.js": "return 1"}, nil)
	w.settle()
	jobs := w.inboxOf(r1)
	if len(jobs) != 1 {
		t.Fatalf("the runner was sent %d jobs: the run is %+v", len(jobs), w.latest(run).State.Error)
	}
	var job *instance.Job
	for _, msg := range jobs {
		job = msg.Job
	}
	index := &instance.TreeIndex{}
	if ref, named := job.Trees["/x"]; named {
		data, err := blob.ReadAll(ctx, w.owner, ref, ref.Size)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(data, index); err != nil {
			t.Fatal(err)
		}
	}
	return w, r1, run, job, index
}

// wrote writes a blob into a run's record, as the runner of one of its jobs
// does.
func (w *world) wrote(r *identity.Identity, run, contents string) blob.Ref {
	w.t.Helper()
	as := w.mem.As(store.Party{Kind: store.Runner, Name: r.Name, Controller: "ctl"})
	ref, err := blob.Write(ctx, as, store.Blob("ctl", run, blob.NewName()), "text/plain", blob.NewKey(), bytes.NewReader([]byte(contents)))
	if err != nil {
		w.t.Fatal(err)
	}
	return ref
}

// failed gives why a run failed, and how.
func (w *world) failed(run string) (status, text string) {
	w.t.Helper()
	step := w.latest(run)
	if step.State.Error == nil {
		return step.State.Status, ""
	}
	return step.State.Error.Status, step.State.Error.Error
}

// A job that names a tree is sent the tree's version and each of its files,
// copied into the record of its instance. The tree a script submits with
// its result is recorded as a submit from the client that owns the
// instance's tree, which named no directory.
func Test_ctl_job_is_sent_a_tree_and_its_submit_is_recorded(t *testing.T) {
	w, r1, run, job, index := treeJob(t)
	_, files := w.export(w.client, w.c1, "/x", "")
	if len(index.Version) != 64 || len(index.Files) != 2 || len(files) != 2 {
		t.Fatalf("the job was sent %+v", index)
	}
	for name, file := range index.Files {
		contents, err := blob.ReadAll(ctx, w.owner, file.File, file.File.Size)
		if err != nil || string(contents) != files[name] || path.Dir(file.File.At) != store.Blobs("ctl", run) {
			t.Fatalf("the job was sent %s as %q at %s: %v", name, contents, file.File.At, err)
		}
	}
	changed := map[string]instance.SourceFile{"m.yaml": index.Files["m.yaml"], "notes": {File: w.wrote(r1, run, "two"), Hash: "two"}}
	w.result(r1, run, job.Name, instance.Result{Attempt: job.Attempt, Status: instance.Done, Output: 1,
		Trees: []*instance.Submit{{Prefix: "/x", From: index.Version, Source: changed, Directory: "/srv/x", Remove: true}}})
	w.settle()
	if head := w.head(run); head == nil || head.Status != instance.Done {
		t.Fatalf("the run ended %+v: %v", head, w.latest(run).State.Error)
	}
	after, files := w.export(w.client, w.c1, "/x", "")
	if after.Tree.Version == index.Version || files["notes"] != "two" || files["m.yaml"] != "kept" || len(w.at("/x/m")) == 0 {
		t.Fatalf("the tree is at %s with %v", after.Tree.Version, files)
	}
	// The submit named no file at /x/m, so its machine went, and it named
	// no directory, whatever the job's process said.
	if w.has(store.LocationFile("ctl", "/x/m")) {
		t.Errorf("the location /x/m is still recorded")
	}
	if r := w.submitTree(w.client, withFiles(w.tree("/x", "/srv/x", map[string]string{"/x/m": waiting}, nil), map[string]string{"notes": "mine"})); r.Taken || !strings.Contains(r.Refused, "corbie run export /x /srv/x") {
		t.Fatalf("the directory's submit gave %+v", r)
	}
	if left := w.list(store.Inbox("ctl")); len(left) != 0 {
		t.Errorf("the submit left %v", left)
	}
}

// Nothing a job's process says of a tree is taken on trust. A tree the job
// does not name, a file outside the record of the job's instance, and a
// tree submitted again after the job was sent each fail the job, and the
// tree is as it was.
func Test_ctl_job_submit_is_checked_again(t *testing.T) {
	for name, wrong := range map[string]struct {
		submit func(w *world, r1 *identity.Identity, run string, index *instance.TreeIndex) *instance.Submit
		status string
		says   string
	}{
		"a tree the job does not name": {func(w *world, r1 *identity.Identity, run string, index *instance.TreeIndex) *instance.Submit {
			return &instance.Submit{Prefix: "/y", Source: map[string]instance.SourceFile{"notes": {File: w.wrote(r1, run, "two"), Hash: "two"}}}
		}, "denied", "which it does not name once in trees:"},
		"a file outside the record": {func(w *world, r1 *identity.Identity, run string, index *instance.TreeIndex) *instance.Submit {
			other := w.submit(waiting, nil, nil)
			w.settle()
			return &instance.Submit{Prefix: "/x", From: index.Version, Source: map[string]instance.SourceFile{"notes": {File: w.latest(other).State.Definition, Hash: "h"}}}
		}, "denied", "is not among the blobs of the job's record"},
		"a tree submitted again": {func(w *world, r1 *identity.Identity, run string, index *instance.TreeIndex) *instance.Submit {
			w.submitTree(w.client, withFiles(w.tree("/x", "/srv/x", map[string]string{"/x/m": waiting}, nil), map[string]string{"m.yaml": "kept", "notes": "theirs"}))
			return &instance.Submit{Prefix: "/x", From: index.Version, Source: map[string]instance.SourceFile{"notes": {File: w.wrote(r1, run, "two"), Hash: "two"}}}
		}, "error", "was submitted again after the job was sent its files"},
	} {
		w, r1, run, job, index := treeJob(t)
		_, before := w.export(w.client, w.c1, "/x", "")
		given := wrong.submit(w, r1, run, index)
		if name == "a tree submitted again" {
			_, before = w.export(w.client, w.c1, "/x", "")
		}
		w.result(r1, run, job.Name, instance.Result{Attempt: job.Attempt, Status: instance.Done, Trees: []*instance.Submit{given}})
		w.settle()
		if status, text := w.failed(run); status != wrong.status || !strings.Contains(text, wrong.says) {
			t.Errorf("%s: the run failed as %s: %s", name, status, text)
		}
		if _, after := w.export(w.client, w.c1, "/x", ""); after["notes"] != before["notes"] || len(after) != len(before) {
			t.Errorf("%s: the tree holds %v, and held %v", name, after, before)
		}
		if w.has(store.Tree("ctl", "/y")) {
			t.Errorf("%s: a tree is recorded at /y", name)
		}
	}
}

// A job is sent a tree only where every layer holds at: for its prefix, the
// client's ceiling among them, and the tree is the client's own. A job that
// is refused is not sent.
func Test_ctl_job_is_sent_only_a_tree_it_may_submit(t *testing.T) {
	w := newWorld(t)
	r1 := w.party("r1", identity.Runner)
	w.enrol(r1, permission.Layer{}, nil)
	w.submitTree(w.client, withFiles(w.tree("/x", "", map[string]string{"/x/m": waiting}, nil), map[string]string{"notes": "ours"}))
	other := func(name string, ceiling ...string) *client.Client {
		id := w.party(name, identity.Client)
		w.enrol(id, permission.Layer{Allow: ceiling}, nil)
		return w.clientOf(id)
	}
	start := func(c *client.Client, src string) string {
		at, _ := w.place(c, src, map[string]string{"change.js": "return 1"})
		run := w.startAt(c, at, client.Start{})
		w.settle()
		return run
	}
	for name, try := range map[string]struct {
		c    *client.Client
		src  string
		says string
	}{
		"another client's tree":        {other("c2", "all"), submitter, "the tree /x belongs to the client c1"},
		"a ceiling with no at: for it": {other("c3", "at:/submitter-*", "at:/c3"), submitter, `at:/x was refused by the ceiling of the client "c3"`},
		"a job with no at: for it":     {w.client, strings.Replace(submitter, ", allow: [at:/x]", "", 1), `at:/x was refused by the job "change"`},
		"a prefix inside a tree":       {w.client, strings.ReplaceAll(submitter, "/x", "/x/inner"), "/x/inner is inside the tree /x"},
	} {
		run := start(try.c, try.src)
		if status, text := w.failed(run); status != "denied" || !strings.Contains(text, try.says) {
			t.Errorf("%s: the run failed as %s: %s", name, status, text)
		}
	}
	if sent := w.inboxOf(r1); len(sent) != 0 {
		t.Errorf("the runner was sent %d jobs", len(sent))
	}
}
