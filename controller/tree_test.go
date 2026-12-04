package controller_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zummed/corbie/blob"
	"github.com/zummed/corbie/client"
	"github.com/zummed/corbie/controller"
	"github.com/zummed/corbie/identity"
	"github.com/zummed/corbie/machine"
	"github.com/zummed/corbie/permission"
	"github.com/zummed/corbie/run"
	"github.com/zummed/corbie/secret"
	"github.com/zummed/corbie/store"
)

// waiting is a singleton that runs until it is sent end, and then gives the
// value HOST as its output.
const waiting = `
	statechart: waiting
	lifetime: singleton
	initial: w
	states:
	  w: { on: { end: over } }
	  over: { end: done, output: "${values.HOST}" }
`

// tree makes a tree of definitions written in the test, each by its
// location, from a directory.
func (w *world) tree(prefix, dir string, files map[string]string, scripts map[string]string) *client.Tree {
	w.t.Helper()
	t := &client.Tree{Prefix: prefix, Directory: dir}
	for _, location := range sortedNames(files) {
		draft, err := machine.ParseAt(path.Base(location)+".yaml", []byte(dedent(files[location])), func(path string) ([]byte, error) {
			if contents, ok := scripts[path]; ok {
				return []byte(dedent(contents)), nil
			}
			return nil, fmt.Errorf("no such file")
		}, false)
		if err != nil {
			w.t.Fatalf("%s does not pass:\n%v", location, err)
		}
		t.Machines = append(t.Machines, &client.Machine{Path: location + ".yaml", Location: location, Draft: draft})
	}
	return t
}

func sortedNames(m map[string]string) []string {
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// submitTree sends a tree from a client and runs the controller until it
// comes to rest. It gives the receipt.
func (w *world) submitTree(c *client.Client, tree *client.Tree) *run.Receipt {
	w.t.Helper()
	message, err := c.Submit(ctx, tree, 0)
	if err != nil {
		w.t.Fatal(err)
	}
	w.settle()
	r, err := message.Receipt(ctx)
	if err != nil || r == nil {
		w.t.Fatalf("the submit has no receipt: %v", err)
	}
	return r
}

// at gives the root runs at a location, each with its status.
func (w *world) at(location string) map[string]string {
	runs := map[string]string{}
	for _, name := range append(w.list(store.Running("ctl")), w.list(store.Finished("ctl"))...) {
		head := w.head(store.RunOf("ctl", name))
		if head != nil && head.Location == location && head.Parent == "" {
			runs[head.Name] = head.Status
		}
	}
	return runs
}

// A client submits a tree only at a prefix an at: entry of its ceiling
// matches, and the refusal gives the line that allows it.
func Test_controller_submit_needs_an_at_entry(t *testing.T) {
	w := newWorld(t)
	c2 := w.party("c2", identity.Client)
	w.enrol(c2, permission.Layer{Allow: []string{"network"}}, nil)
	tree := w.tree("/home", "/srv/house", map[string]string{"/home/m": waiting}, nil)
	r := w.submitTree(w.clientOf(c2), tree)
	if r.Taken || !strings.Contains(r.Refused, `at:/home was refused by the ceiling of the client "c2"`) ||
		!strings.Contains(r.Refused, "corbie controller enrol c2 --allow at:/home") {
		t.Fatalf("the submit gave %+v", r)
	}
	if runs := w.at("/home/m"); len(runs) > 0 {
		t.Fatalf("a refused submit started %v", runs)
	}
	w.enrol(c2, permission.Layer{Allow: []string{"network", "at:/home"}}, nil)
	if r := w.submitTree(w.clientOf(c2), tree); !r.Taken {
		t.Fatalf("with at:/home the submit was refused: %s", r.Refused)
	}
}

// Trees do not nest, a tree belongs to the client that first submitted it,
// / is never a tree, and a location has nothing below it.
func Test_controller_submit_is_refused_naming_the_tree(t *testing.T) {
	w := newWorld(t)
	c2 := w.party("c2", identity.Client)
	w.enrol(c2, permission.Layer{Allow: []string{"all"}}, nil)
	// A tree of the locations given, or of one file at its prefix.
	at := func(prefix string, locations ...string) *client.Tree {
		if len(locations) == 0 {
			locations = []string{prefix}
		}
		files := map[string]string{}
		for _, location := range locations {
			files[location] = waiting
		}
		return w.tree(prefix, "", files, nil)
	}
	for _, prefix := range []string{"/home", "/a/b"} {
		if r := w.submitTree(w.client, at(prefix)); !r.Taken {
			t.Fatalf("%s: %s", prefix, r.Refused)
		}
	}
	for refused, try := range map[string]func() *run.Receipt{
		"/home/x is inside the tree /home":                 func() *run.Receipt { return w.submitTree(w.client, at("/home/x")) },
		"the tree /a/b is inside /a":                       func() *run.Receipt { return w.submitTree(w.client, at("/a", "/a/c")) },
		"the tree /home belongs to the client c1":          func() *run.Receipt { return w.submitTree(w.clientOf(c2), at("/home")) },
		"/ is never a tree":                                func() *run.Receipt { return w.submitTree(w.client, at("/", "/m")) },
		"the location /h/a/b is below /h/a":                func() *run.Receipt { return w.submitTree(w.client, at("/h", "/h/a", "/h/a/b")) },
		"the location /elsewhere/m is not in the tree /in": func() *run.Receipt { return w.submitTree(w.client, at("/in", "/elsewhere/m")) },
		"the location /r/m is below /r":                    func() *run.Receipt { return w.submitTree(w.client, at("/r", "/r", "/r/m")) },
	} {
		if r := try(); r.Taken || !strings.Contains(r.Refused, refused) {
			t.Errorf("want %q, the submit gave %+v", refused, r)
		}
	}
	// On a file system that ignores case, /Home's entry is /home's.
	data, _, err := w.owner.Read(ctx, store.Tree("ctl", "/home"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.owner.Write(ctx, store.Tree("ctl", "/Home"), bytes.NewReader(data), store.Overwrite); err != nil {
		t.Fatal(err)
	}
	if r := w.submitTree(w.client, at("/Home")); r.Taken || !strings.Contains(r.Refused, "the tree /home is kept in the same file as /Home") {
		t.Errorf("a tree of another case gave %+v", r)
	}
	// A submit taken after a later one of the same tree is refused.
	var messages []string
	for range 2 {
		_, err := w.client.Submit(ctx, at("/home"), 0)
		if err != nil {
			t.Fatal(err)
		}
		messages = append(messages, store.Message("ctl", "c1", w.inboxed(w.c1)))
	}
	earlier, _, err := w.owner.Read(ctx, messages[0])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.owner.Delete(ctx, messages[0], store.Overwrite); err != nil {
		t.Fatal(err)
	}
	w.settle()
	if _, err := w.owner.Write(ctx, messages[0], bytes.NewReader(earlier), store.OnlyIfNew); err != nil {
		t.Fatal(err)
	}
	w.settle()
	if r := w.receipt(path.Base(messages[0])); r == nil || r.Taken || !strings.Contains(r.Refused, "a later submit of the tree /home was taken before this one") {
		t.Errorf("the earlier submit gave %+v", r)
	}
}

// The receipt says what the submit did at each location, the directory
// submitted there before when it was another, the secrets and values the
// files use that are not set at their locations or above, and the clients
// a read: lists that the controller does not trust.
func Test_controller_submit_receipt_names_what_it_did(t *testing.T) {
	w := newWorld(t)
	uses := `
		flow: uses
		read: [client:c1, client:ghost]
		stages:
		  s: { job: { script: ./work.js, allow: ["secret:TOKEN@net:${values.HOST}:443"] } }
	`
	files := map[string]string{"/h/uses": uses, "/h/waiting": waiting}
	r := w.submitTree(w.client, w.tree("/h", "/srv/a", files, map[string]string{"work.js": "return 1"}))
	done := r.Tree
	if !r.Taken || done.Before != "" || len(done.Locations) != 2 || done.Locations[1].What != "started" ||
		done.Locations[0] != (run.Recorded{Location: "/h/uses", Lifetime: "transient", What: "recorded"}) {
		t.Fatalf("the first submit gave %+v %+v", r, done)
	}
	if want := []string{"secret TOKEN for /h/uses", "value HOST for /h/uses", "value HOST for /h/waiting"}; !slices.Equal(done.Missing, want) {
		t.Fatalf("the reminder is %q", done.Missing)
	}
	if want := []string{"client:ghost for /h/uses"}; !slices.Equal(done.Untrusted, want) {
		t.Fatalf("the clients not trusted are %q", done.Untrusted)
	}
	if err := secret.Set(ctx, w.ctrl.Store, w.ctl, "/h", "TOKEN", "t"); err != nil {
		t.Fatal(err)
	}
	if err := secret.SetValue(ctx, w.ctrl.Store, w.ctl, "/", "HOST", "hub.lan"); err != nil {
		t.Fatal(err)
	}
	done = w.submitTree(w.client, w.tree("/h", "/srv/b", files, map[string]string{"work.js": "return 1"})).Tree
	if done.Before != "/srv/a" || len(done.Missing) > 0 || done.Locations[1].What != "recorded" {
		t.Fatalf("the second submit gave %+v", done)
	}
}

// A singleton is started by the submit once, and not again while it runs.
// Once it has ended, the next submit starts it again.
func Test_controller_singleton_is_started_once(t *testing.T) {
	w := newWorld(t)
	tree := w.tree("/s", "", map[string]string{"/s": waiting}, nil)
	first := w.submitTree(w.client, tree).Tree.Locations[0].Run
	w.submitTree(w.client, tree)
	if runs := w.at("/s"); len(runs) != 1 || runs[first] != "running" {
		t.Fatalf("the runs at /s are %v", runs)
	}
	if _, err := w.client.Cancel(ctx, first, 0); err != nil {
		t.Fatal(err)
	}
	w.settle()
	again := w.submitTree(w.client, tree).Tree.Locations[0]
	if again.What != "started" || again.Run == first || w.at("/s")[again.Run] != "running" {
		t.Fatalf("after the run ended the submit did %+v: %v", again, w.at("/s"))
	}
}

// A singleton started again on a changed file starts only once the run it
// replaces has ended: the old run's finished head is written before the
// new run's first step.
func Test_controller_singleton_restart_has_no_overlap(t *testing.T) {
	w := newWorld(t)
	first := w.submitTree(w.client, w.tree("/s", "", map[string]string{"/s": waiting}, nil)).Tree.Locations[0].Run
	w.noted()
	changed := strings.Replace(waiting, "initial: w", "initial: w\n\ttitle: changed", 1)
	message, err := w.client.Submit(ctx, w.tree("/s", "", map[string]string{"/s": changed}, nil), 0)
	if err != nil {
		t.Fatal(err)
	}
	for range 6 {
		w.settle()
		w.tick(time.Second)
	}
	done := w.sentReceipt(message).Tree
	second := done.Locations[0].Run
	if done.Locations[0].What != "restarted" || !slices.Equal(done.Cancelled, []string{first}) {
		t.Fatalf("the submit did %+v", done)
	}
	ended, began := -1, -1
	for i, op := range w.noted() {
		switch {
		case op.Access == store.AccessAdd && op.Done && op.Name == store.FinishedHead("ctl", first):
			ended = i
		case op.Access == store.AccessAdd && op.Done && op.Name == store.Step("ctl", second, 1):
			began = i
		}
	}
	if ended < 0 || began < ended {
		t.Fatalf("the old run ended at write %d and the new one began at %d", ended, began)
	}
	if runs := w.at("/s"); runs[first] != "cancelled" || runs[second] != "running" || w.latest(second).State.Title != "changed" {
		t.Fatalf("the runs at /s are %v", runs)
	}
	// Started again twice before the running run has ended, the second
	// start waits for that run too, and the first is left.
	var messages []client.Sent
	for _, title := range []string{"twice", "thrice"} {
		message, err := w.client.Submit(ctx, w.tree("/s", "", map[string]string{"/s": strings.Replace(changed, "changed", title, 1)}, nil), 0)
		if err != nil {
			t.Fatal(err)
		}
		messages = append(messages, message)
	}
	for range 6 {
		w.settle()
		w.tick(time.Second)
	}
	left, third := w.sentReceipt(messages[0]).Tree.Locations[0].Run, w.sentReceipt(messages[1]).Tree.Locations[0].Run
	ended, began = -1, -1
	for i, op := range w.noted() {
		switch {
		case op.Access == store.AccessAdd && op.Done && op.Name == store.FinishedHead("ctl", second):
			ended = i
		case op.Access == store.AccessAdd && op.Done && op.Name == store.Step("ctl", third, 1):
			began = i
		}
	}
	if ended < 0 || began < ended {
		t.Fatalf("the running run ended at write %d and the third began at %d", ended, began)
	}
	if runs := w.at("/s"); len(runs) != 3 || runs[second] != "cancelled" || runs[third] != "running" || w.head(left) != nil {
		t.Fatalf("the runs at /s are %v", runs)
	}
}

// A file whose machine is the same, written on other lines, is recorded
// with its new lines and leaves its runs as they were.
func TestAMovedLineIsRecorded(t *testing.T) {
	w := newWorld(t)
	transient := strings.Replace(waiting, "lifetime: singleton", "update: restart", 1)
	w.submitTree(w.client, w.tree("/m", "", map[string]string{"/m": transient}, nil))
	start := func() string {
		id, err := w.client.Start(ctx, client.Start{At: "/m"})
		if err != nil {
			t.Fatal(err)
		}
		w.settle()
		return id.Run
	}
	line := func(id string) string {
		def, err := machine.Load(ctx, w.owner, w.latest(id).State.Definition)
		if err != nil {
			t.Fatal(err)
		}
		return def.Lines["initial"]
	}
	before := start()
	done := w.submitTree(w.client, w.tree("/m", "", map[string]string{"/m": "# moved\n" + dedent(transient)}, nil)).Tree
	if done.Locations[0].What != "recorded" || len(done.Cancelled) > 0 || w.head(before).Status != "running" {
		t.Fatalf("the submit did %+v", done)
	}
	after := start()
	if line(before) == line(after) {
		t.Fatalf("both runs have initial: at %s", line(after))
	}
	// A changed transient file with update: restart is changed, and its
	// runs are cancelled and not started again.
	done = w.submitTree(w.client, w.tree("/m", "", map[string]string{"/m": transient + "\ttitle: changed\n"}, nil)).Tree
	if done.Locations[0] != (run.Recorded{Location: "/m", Lifetime: "transient", What: "changed"}) || len(done.Cancelled) != 2 {
		t.Fatalf("the changed file's submit did %+v", done)
	}
}

// A file gone from the tree cancels the root runs at its location, and a
// child running at it ends with its parent.
func Test_controller_removal_cancels_only_root_runs(t *testing.T) {
	w := newWorld(t)
	parent := `
		statechart: parent
		lifetime: singleton
		initial: w
		states:
		  w:
		    job: { machine: { statechart: child, initial: c, states: { c: { on: { never: d } }, d: { end: done } } } }
	`
	root := w.submitTree(w.client, w.tree("/r", "", map[string]string{"/r/p": parent, "/r/q": waiting}, nil)).Tree.Locations[0].Run
	child := ""
	for _, name := range w.list(store.Running("ctl")) {
		if head := w.head(store.RunOf("ctl", name)); head.Parent == root {
			child = head.Name
			if head.Location != "/r/p" {
				t.Fatalf("the child runs at %q", head.Location)
			}
		}
	}
	done := w.submitTree(w.client, w.tree("/r", "", map[string]string{"/r/q": waiting}, nil)).Tree
	if !slices.Equal(done.Cancelled, []string{root}) || done.Locations[0].What != "removed" {
		t.Fatalf("the submit did %+v", done)
	}
	if w.head(root).Status != "cancelled" || w.head(child).Status != "cancelled" {
		t.Fatalf("the root is %s and its child %s", w.head(root).Status, w.head(child).Status)
	}
	if names := w.list(store.LocationDir("ctl", "/r/p")); len(names) > 0 {
		t.Fatalf("the location is still there: %v", names)
	}
}

// A client starts a transient location in a tree it owns, and no other
// location: a singleton starts at a submit and a keyed run at a send.
func Test_controller_client_starts_its_own_transient_locations(t *testing.T) {
	w := newWorld(t)
	c2 := w.party("c2", identity.Client)
	w.enrol(c2, permission.Layer{Allow: []string{"all"}}, nil)
	transient := strings.Replace(waiting, "lifetime: singleton", "", 1)
	keyed := strings.Replace(waiting, "lifetime: singleton", "lifetime: keyed", 1)
	held := "flow: held\nstages:\n  s: { job: { script: ./work.js, approve: true } }\n"
	done := w.submitTree(w.client, w.tree("/t", "", map[string]string{"/t/a": transient, "/t/s": waiting, "/t/k": keyed, "/t/held": held},
		map[string]string{"work.js": "return 1"})).Tree
	if done.Locations[1] != (run.Recorded{Location: "/t/held", Lifetime: "transient", What: "recorded"}) {
		t.Fatalf("a file whose marked job has no hook before it: %+v", done.Locations)
	}
	start := func(c *client.Client, at string) string {
		started, err := c.Start(ctx, client.Start{At: at})
		if err != nil {
			t.Fatal(err)
		}
		id := started.Run
		w.settle()
		r, err := started.Receipt(ctx)
		if err != nil || r == nil {
			t.Fatalf("no receipt for %s: %v", id, err)
		}
		return r.Refused
	}
	if refused := start(w.client, "/t/a"); refused != "" {
		t.Fatalf("the start of /t/a was refused: %s", refused)
	}
	for at, want := range map[string]string{
		"/t/s":    "is a singleton: its run starts when its tree is submitted",
		"/t/k":    "is keyed: a run starts there when an event is sent to a key",
		"/t/none": "nothing is recorded at /t/none",
		"/t/held": "the definition failed its check",
	} {
		if refused := start(w.client, at); !strings.Contains(refused, want) {
			t.Errorf("the start of %s gave %q", at, refused)
		}
	}
	// Another client's start is a call, which /t/a's receive: refuses.
	if refused := start(w.clientOf(c2), "/t/a"); !strings.Contains(refused, "/t/a does not receive a call from client:c2") {
		t.Fatalf("another client's start gave %q", refused)
	}
}

// A location's file sealed to another receiver is passed over, as one that
// does not check is: a start there finds nothing recorded, and a submit
// again records the file afresh.
func TestLocationFileSealedToAnotherIsPassedOver(t *testing.T) {
	w := newWorld(t)
	tree := w.tree("/t", "", map[string]string{"/t/a": strings.Replace(waiting, "lifetime: singleton", "", 1)}, nil)
	if r := w.submitTree(w.client, tree); !r.Taken {
		t.Fatalf("the submit was refused: %s", r.Refused)
	}
	at := store.LocationFile("ctl", "/t/a")
	raw, _, err := w.owner.Read(ctx, at)
	if err != nil {
		t.Fatal(err)
	}
	var file map[string]any
	if _, err := identity.Read(raw, at, w.ctl.Card, w.ctl, &file); err != nil {
		t.Fatal(err)
	}
	sealed, err := w.ctl.Write(at, w.clock(), time.Time{}, file, w.c1.Card)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.owner.Write(ctx, at, bytes.NewReader(sealed), store.Overwrite); err != nil {
		t.Fatal(err)
	}

	started, err := w.client.Start(ctx, client.Start{At: "/t/a"})
	if err != nil {
		t.Fatal(err)
	}
	w.settle()
	if r, err := started.Receipt(ctx); err != nil || r == nil || r.Refused != "nothing is recorded at /t/a" {
		t.Fatalf("the start gave %+v: %v", r, err)
	}
	if r := w.submitTree(w.client, tree); !r.Taken {
		t.Fatalf("the submit again was refused: %s", r.Refused)
	}
	raw, _, err = w.owner.Read(ctx, at)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := identity.Read(raw, at, w.ctl.Card, w.ctl, &file); err != nil {
		t.Fatalf("submitted again, the location's file: %v", err)
	}
}

// A run reads the values set at its location or above once, at its first
// step, and keeps them; a value set nearer wins. A value not set fails what
// reads it, naming the value and the location.
func Test_controller_values_are_read_at_the_first_step(t *testing.T) {
	w := newWorld(t)
	set := func(at, value string) {
		if err := secret.SetValue(ctx, w.ctrl.Store, w.ctl, at, "HOST", value); err != nil {
			t.Fatal(err)
		}
	}
	transient := strings.Replace(waiting, "lifetime: singleton", "", 1)
	w.submitTree(w.client, w.tree("/v", "", map[string]string{"/v/m": transient}, nil))
	start := func() string {
		name, err := w.client.Start(ctx, client.Start{At: "/v/m"})
		if err != nil {
			t.Fatal(err)
		}
		w.settle()
		return name.Run
	}
	end := func(name string) *run.State {
		if _, err := w.client.Send(ctx, w.to(name), "end", nil, 0); err != nil {
			t.Fatal(err)
		}
		w.settle()
		return &w.latest(name).State
	}
	unset := start()
	if st := end(unset); st.Status != "failed" || !strings.Contains(st.Error.Error, "the value HOST is not set at /v/m or above") {
		t.Fatalf("with no value the run ended %s: %v", st.Status, st.Error)
	}
	set("/", "far")
	set("/v", "near")
	name := start()
	set("/v", "later")
	if st := end(name); st.Status != "done" || st.Output != "near" {
		t.Fatalf("the run ended %s with %v: %v", st.Status, st.Output, st.Error)
	}
	// A child takes its parent's values.
	parent := `
		flow: parent
		stages:
		  kid: { job: { machine: { statechart: kid, initial: e, states: { e: { end: done, output: "${values.HOST}" } } } } }
		output: "${stages.kid.output}"
	`
	w.submitTree(w.client, w.tree("/p", "", map[string]string{"/p/m": parent}, nil))
	set("/p", "parent's")
	started, err := w.client.Start(ctx, client.Start{At: "/p/m"})
	if err != nil {
		t.Fatal(err)
	}
	id := started.Run
	w.settle()
	if st := w.latest(id).State; st.Status != "done" || st.Output != "parent's" {
		t.Fatalf("the parent ended %s with %v: %v", st.Status, st.Output, st.Error)
	}
}

// A value fills an allow scope, and a secret set nearest the run's location
// is the one its job is sent.
func Test_controller_values_and_secrets_by_location(t *testing.T) {
	w := newWorld(t)
	r1 := w.party("r1", identity.Runner)
	w.enrol(r1, permission.Layer{Allow: []string{"all"}}, nil)
	for at, value := range map[string]string{"/": "far", "/w": "near"} {
		if err := secret.Set(ctx, w.ctrl.Store, w.ctl, at, "K", value); err != nil {
			t.Fatal(err)
		}
	}
	if err := secret.SetValue(ctx, w.ctrl.Store, w.ctl, "/", "HOST", "hub.lan"); err != nil {
		t.Fatal(err)
	}
	uses := `
		flow: uses
		allow: ["net:${values.HOST}:443"]
		stages:
		  s: { job: { script: ./work.js, allow: ["secret:K@net:${values.HOST}:443"] } }
	`
	w.submitTree(w.client, w.tree("/w", "", map[string]string{"/w/m": uses}, map[string]string{"work.js": "return 1"}))
	if _, err := w.client.Start(ctx, client.Start{At: "/w/m"}); err != nil {
		t.Fatal(err)
	}
	w.settle()
	jobs := w.list(store.Inbox("r1"))
	if len(jobs) != 1 {
		t.Fatalf("the runner was sent %v", jobs)
	}
	data, _, _ := w.owner.Read(ctx, jobs[0])
	var msg run.Message
	if _, err := identity.Read(data, jobs[0], w.ctl.Card, r1, &msg); err != nil {
		t.Fatal(err)
	}
	own := msg.Job.Layers[0].Allow
	if msg.Job.Secrets["K"] != "near" || !slices.Equal(own, []string{"net:hub.lan:443", "secret:K@net:hub.lan:443"}) {
		t.Fatalf("the job was sent the secret %q and the list %v", msg.Job.Secrets["K"], own)
	}
}

// What a submit leaves in the store: its tree's entry, its locations and
// their runs, and nothing waiting.
func (w *world) trees() string {
	var b strings.Builder
	for _, name := range w.list(store.Locations("ctl")) {
		if location, entry, ok := store.ParseLocation("ctl", name); ok && !strings.HasPrefix(entry, "blobs/") && !strings.HasPrefix(entry, "source/") {
			fmt.Fprintf(&b, "%s %s\n", location, entry)
		}
	}
	for _, location := range []string{"/x/kept", "/x/gone", "/x/plain"} {
		var statuses []string
		for _, status := range w.at(location) {
			statuses = append(statuses, status)
		}
		slices.Sort(statuses)
		fmt.Fprintf(&b, "%s runs: %v\n", location, statuses)
	}
	fmt.Fprintf(&b, "waiting: %v uploads: %v\n", w.list(store.Inbox("ctl")), w.list("ctl/uploads"))
	return b.String()
}

// story submits a tree, then the same tree changed with a file gone, and
// stops the controller after a number of writes in the second; a controller
// that has never run before carries on, late by as much as is given. It
// gives what is left, the second receipt, and whether the stop happened.
func submitStory(t *testing.T, stopAfter int64, late time.Duration) (string, *run.Receipt, bool) {
	w := newWorld(t)
	plain := "flow: plain\nstages:\n  s: { job: { script: ./one.js } }\n"
	gone := strings.Replace(waiting, "statechart: waiting", "statechart: gone", 1)
	w.submitTree(w.client, withFiles(w.tree("/x", "/srv/a", map[string]string{"/x/kept": waiting, "/x/gone": gone, "/x/plain": plain}, map[string]string{"one.js": "return 1"}),
		map[string]string{"kept.yaml": "kept", "gone.yaml": "gone", "notes": "one"}))
	changed := strings.Replace(waiting, "initial: w", "initial: w\n\ttitle: changed", 1)
	message, err := w.client.Submit(ctx, withFiles(w.tree("/x", "/srv/b", map[string]string{"/x/kept": changed, "/x/plain": plain + "title: p\n"}, map[string]string{"one.js": "return 1"}),
		map[string]string{"kept.yaml": "kept", "notes": "two", "new": "new"}), 0)
	if err != nil {
		t.Fatal(err)
	}
	inner := w.ctrl.Store
	s := &stopping{Store: inner}
	s.left.Store(stopAfter)
	w.ctrl = controller.New(w.ctl, s, controller.Reads{})
	w.ctrl.Now = w.clock
	for range 6 {
		if _, err := w.ctrl.Pass(ctx); err != nil {
			break
		}
		w.tick(400 * time.Millisecond)
	}
	w.tick(late)
	w.afresh(inner)
	for range 6 {
		w.settle()
		w.tick(time.Second)
	}
	_, files := w.export(w.client, w.c1, "/x", "")
	return w.trees() + fmt.Sprintf("files: %v kept under %d names\n", files, len(w.list(store.Source("ctl", "/x")))), w.sentReceipt(message), s.stopped.Load()
}

// A controller stopped after any single write of a submit leaves what a
// controller never stopped leaves: one entry for the tree, each file at its
// location, one singleton running on the changed file, the removed file's
// run cancelled, and the same receipt. So does one that comes back after
// the message would have been too late: the tree's entry, written first,
// says the submit was taken.
func Test_controller_submit_stopped_after_every_write(t *testing.T) {
	want, wantReceipt, _ := submitStory(t, 1<<40, 0)
	if !strings.Contains(want, "/x/kept runs: [cancelled running]") || !strings.Contains(want, "/x/gone runs: [cancelled]") ||
		!strings.Contains(want, "waiting: [] uploads: []") || strings.Contains(want, "/x/gone file") ||
		!strings.Contains(want, "files: map[kept.yaml:kept new:new notes:two] kept under 3 names") {
		t.Fatalf("the submit never stopped left:\n%s", want)
	}
	tooLate := run.MessageLife + identity.ClockAllowance + time.Minute
	for _, late := range []time.Duration{0, tooLate} {
		for n := int64(0); ; n++ {
			got, receipt, stopped := submitStory(t, n, late)
			if !stopped {
				if n < 10 {
					t.Fatalf("the submit made only %d writes", n)
				}
				break
			}
			if late > 0 && n == 0 {
				// Stopped before its first write, the submit was never taken.
				if receipt == nil || receipt.Taken || !strings.Contains(receipt.Refused, "the message came too late") {
					t.Fatalf("taken late before any write, the receipt is %+v", receipt)
				}
				continue
			}
			if got != want {
				t.Fatalf("stopped after %d writes and late by %s, the submit left:\n%s\nnever stopped:\n%s", n, late, got, want)
			}
			if receipt == nil || !receipt.Taken || len(receipt.Tree.Locations) != len(wantReceipt.Tree.Locations) ||
				len(receipt.Tree.Cancelled) != len(wantReceipt.Tree.Cancelled) || len(receipt.Tree.Cancelled) != 2 {
				t.Fatalf("stopped after %d writes and late by %s, the receipt is %+v", n, late, receipt)
			}
			for i, done := range receipt.Tree.Locations {
				if done.What != wantReceipt.Tree.Locations[i].What {
					t.Fatalf("stopped after %d writes and late by %s, the receipt says %+v", n, late, receipt.Tree.Locations)
				}
			}
		}
	}
}

// A submit's files are read only from its own uploads, and what the
// controller keeps of a tree and its locations is sealed to it.
func Test_controller_submit_reads_only_its_own_uploads(t *testing.T) {
	w := newWorld(t)
	w.submitTree(w.client, w.tree("/k", "", map[string]string{"/k": waiting}, nil))
	for _, name := range []string{store.Tree("ctl", "/k"), store.LocationFile("ctl", "/k")} {
		data, _, err := w.owner.Read(ctx, name)
		if err != nil || data == nil {
			t.Fatalf("%s: %v", name, err)
		}
		var v any
		if _, err := identity.Read(data, name, w.ctl.Card, w.c1, &v); err == nil {
			t.Fatalf("the client opens %s", name)
		}
	}
	// A definition in a record of the client's own, named in a submit.
	id := w.submit(waiting, nil, nil)
	w.settle()
	ref := w.latest(id).State.Definition
	name := "20261010T120000.000000Z-000001"
	msg := &run.Message{Kind: run.KindSubmit, Submit: &run.Submit{Prefix: "/o",
		Files: map[string]run.SubmitFile{"/o": {Definition: ref, Hash: "h"}}}}
	at := store.Message("ctl", "c1", name)
	data, err := w.c1.Write(at, w.clock(), w.clock().Add(time.Minute), msg, w.ctl.Card)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.client.Store.Write(ctx, at, bytes.NewReader(data), store.OnlyIfNew); err != nil {
		t.Fatal(err)
	}
	w.settle()
	if r := w.receipt(name); r == nil || r.Taken || !strings.Contains(r.Refused, "the file at /o is not among the submit's uploads") {
		t.Fatalf("the submit gave %+v", r)
	}
	// A definition among the uploads that names a script in that record.
	name = "20261010T120000.000000Z-000002"
	elsewhere := store.Blob("ctl", id, blob.NewName())
	draft := w.tree("/o", "", map[string]string{"/o": "flow: plain\nstages:\n  s: { job: { script: ./one.js } }\n"},
		map[string]string{"one.js": "return 1"}).Machines[0].Draft
	def, err := draft.Write(ctx, func(typ string, contents []byte) (blob.Ref, error) {
		if typ != blob.Definition {
			return blob.Write(ctx, w.client.Store, elsewhere, typ, blob.NewKey(), bytes.NewReader(contents))
		}
		contents = bytes.Replace(contents, []byte(`"`+path.Base(elsewhere)+`"`), []byte(`"`+elsewhere+`"`), 1)
		return blob.Write(ctx, w.client.Store, store.Upload("ctl", "c1", name, blob.NewName()), typ, blob.NewKey(), bytes.NewReader(contents))
	})
	if err != nil {
		t.Fatal(err)
	}
	msg = &run.Message{Kind: run.KindSubmit, Submit: &run.Submit{Prefix: "/o",
		Files: map[string]run.SubmitFile{"/o": {Definition: def, Hash: "h"}}}}
	at = store.Message("ctl", "c1", name)
	if data, err = w.c1.Write(at, w.clock(), w.clock().Add(time.Minute), msg, w.ctl.Card); err != nil {
		t.Fatal(err)
	}
	if _, err := w.client.Store.Write(ctx, at, bytes.NewReader(data), store.OnlyIfNew); err != nil {
		t.Fatal(err)
	}
	w.settle()
	if r := w.receipt(name); r == nil || r.Taken || !strings.Contains(r.Refused, "the file at /o names a blob that is not among the submit's uploads") {
		t.Fatalf("the submit gave %+v", r)
	}
}

// stopAfter is a store that stops once a value is written under a name, as
// a controller stopped just after that write leaves it.
type stopAfter struct {
	stopping
	name string
}

func (s *stopAfter) Write(ctx context.Context, name string, value io.Reader, how store.How) (bool, error) {
	done, err := s.stopping.Write(ctx, name, value, how)
	if name == s.name {
		s.stopped.Store(true)
	}
	return done, err
}

// readThen is a store through which a copy reads a name, and something else
// happens before it goes on.
type readThen struct {
	store.Store
	name string
	once sync.Once
	then func()
}

func (r *readThen) Read(ctx context.Context, name string) ([]byte, store.Mark, error) {
	data, mark, err := r.Store.Read(ctx, name)
	if name == r.name {
		r.once.Do(r.then)
	}
	return data, mark, err
}

// Two copies take an earlier and a later submit of one tree at once. One
// writes the earlier submit's entry and stops; the other, whose write of
// that entry lost, comes to the later submit. It waits for the earlier one
// to be carried out, and so the restart the earlier one was to make is
// made.
func Test_controller_submit_waits_for_an_earlier_one_carried_out(t *testing.T) {
	w := newWorld(t)
	old := w.submitTree(w.client, w.tree("/s", "", map[string]string{"/s": waiting}, nil)).Tree.Locations[0].Run
	changed := strings.Replace(waiting, "initial: w", "initial: w\n\ttitle: changed", 1)
	var messages []client.Sent
	for range 2 {
		w.tick(time.Second)
		message, err := w.client.Submit(ctx, w.tree("/s", "", map[string]string{"/s": changed}, nil), 0)
		if err != nil {
			t.Fatal(err)
		}
		messages = append(messages, message)
	}
	entry := store.Tree("ctl", "/s")
	a := &stopAfter{stopping: stopping{Store: w.ctrl.Store}, name: entry}
	a.left.Store(1 << 40)
	first := controller.New(w.ctl, a, controller.Reads{})
	first.Now = w.clock
	b := &readThen{Store: w.ctrl.Store, name: entry, then: func() {
		_, _ = first.Pass(ctx)
	}}
	second := controller.New(w.ctl, b, controller.Reads{})
	second.Now = w.clock
	if _, err := second.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	if !a.stopped.Load() {
		t.Fatal("the first copy did not write the entry")
	}
	for range 6 {
		w.settle()
		w.tick(time.Second)
	}
	for i, message := range messages {
		if r := w.sentReceipt(message); !r.Taken {
			t.Fatalf("submit %d was refused: %s", i, r.Refused)
		}
	}
	runs := w.at("/s")
	var running string
	for id, status := range runs {
		if status == run.Running {
			running = id
		}
	}
	if runs[old] != run.Cancelled || running == "" || w.latest(running).State.Title != "changed" {
		t.Fatalf("the runs at /s are %v", runs)
	}
}

// A transient file changed to a singleton cancels every run at its location,
// and the singleton starts only once all of them have ended.
func Test_controller_singleton_waits_for_every_run_it_replaces(t *testing.T) {
	w := newWorld(t)
	transient := strings.Replace(waiting, "lifetime: singleton", "", 1)
	w.submitTree(w.client, w.tree("/s", "", map[string]string{"/s": transient}, nil))
	one, two := w.startAt(w.client, "/s", client.Start{}), w.startAt(w.client, "/s", client.Start{})
	w.settle()
	message, err := w.client.Submit(ctx, w.tree("/s", "", map[string]string{"/s": waiting}, nil), 0)
	if err != nil {
		t.Fatal(err)
	}
	// The cancel of the second run is not seen for a while.
	inner := w.ctrl.Store
	w.afresh(&hiding{Store: inner, hide: func(name string) bool {
		return strings.Contains(name, store.JobMessage(two, "")) && strings.HasSuffix(name, ".cancel")
	}})
	for range 4 {
		w.pass()
		w.tick(time.Second)
	}
	r := w.sentReceipt(message)
	if r == nil || !r.Taken || len(r.Tree.Cancelled) != 2 {
		t.Fatalf("the submit gave %+v", r)
	}
	// While a run it replaces is running, the start reads that run's head
	// and lists no other.
	w.noted()
	w.pass()
	for _, op := range w.noted() {
		if op.Party.Kind == store.Controller && op.Access == store.AccessList && strings.HasPrefix(op.Name, store.Running("ctl")) {
			t.Fatalf("with a run it replaces running, the start listed %s", op.Name)
		}
	}
	single := r.Tree.Locations[0].Run
	if w.head(one).Status != run.Cancelled || w.head(two).Status != run.Running || w.head(single) != nil {
		t.Fatalf("with one run still running the runs at /s are %v", w.at("/s"))
	}
	w.afresh(inner)
	for range 4 {
		w.settle()
		w.tick(time.Second)
	}
	if runs := w.at("/s"); runs[two] != run.Cancelled || runs[single] != run.Running {
		t.Fatalf("the runs at /s are %v", runs)
	}
}

// A singleton started again waits for every run at its location to end,
// the children of the run it replaces included.
func Test_controller_singleton_waits_for_the_children_of_the_run_it_replaces(t *testing.T) {
	w := newWorld(t)
	holder := `
		statechart: holder
		lifetime: singleton
		initial: w
		states:
		  w: { job: { machine: { statechart: inner, initial: x, states: { x: { on: { go: x } } } } } }
	`
	old := w.submitTree(w.client, w.tree("/s", "", map[string]string{"/s": holder}, nil)).Tree.Locations[0].Run
	w.settle()
	var child string
	for _, name := range w.list(store.Running("ctl")) {
		if head := w.head(store.RunOf("ctl", name)); head != nil && head.Parent == old {
			child = head.Name
		}
	}
	if child == "" {
		t.Fatal("the singleton started no child")
	}
	message, err := w.client.Submit(ctx, w.tree("/s", "", map[string]string{"/s": strings.Replace(holder, "initial: w", "initial: w\n\t\ttitle: changed", 1)}, nil), 0)
	if err != nil {
		t.Fatal(err)
	}
	// The cancel of the child is not seen for a while.
	inner := w.ctrl.Store
	w.afresh(&hiding{Store: inner, hide: func(name string) bool {
		return strings.Contains(name, "/inbox/") && strings.HasSuffix(name, ".cancel") && w.cancels(name, child)
	}})
	for range 4 {
		w.pass()
		w.tick(time.Second)
	}
	r := w.sentReceipt(message)
	if r == nil || !r.Taken {
		t.Fatalf("the submit gave %+v", r)
	}
	single := r.Tree.Locations[0].Run
	if w.head(old).Status != run.Cancelled || w.head(child).Status != run.Running || w.head(single) != nil {
		t.Fatalf("with the child still running the new singleton is %+v", w.head(single))
	}
	// The controller's start of the singleton is good for ever: a client
	// waiting for it to be taken up goes on waiting, however long the child
	// takes to end.
	looked := make(chan struct{})
	var once sync.Once
	own := w.client.Store
	w.client.Store = &reading{Store: own, read: func() { once.Do(func() { close(looked) }) }}
	within, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	ended := make(chan error, 1)
	go func() { ended <- w.client.Started(within, single, time.Millisecond) }()
	<-looked
	w.tick(time.Hour)
	w.pass()
	if err := <-ended; !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a wait for the singleton to be taken up, an hour on, gave %v", err)
	}
	w.client.Store = own
	w.afresh(inner)
	for range 4 {
		w.settle()
		w.tick(time.Second)
	}
	if w.head(child).Status != run.Cancelled || w.head(single) == nil || w.head(single).Status != run.Running {
		t.Fatalf("the runs at /s are %v", w.at("/s"))
	}
	if err := w.client.Started(ctx, single, time.Millisecond); err != nil {
		t.Fatalf("a wait for the singleton to be taken up gave %v", err)
	}
}

// A singleton started again while an earlier start still waits, stopped
// between its key's file and its start, still waits for every run the
// earlier start waited for.
func Test_controller_singleton_restart_stopped_between_its_key_file_and_its_start(t *testing.T) {
	w := newWorld(t)
	holder := `
		statechart: holder
		lifetime: singleton
		initial: w
		states:
		  w: { job: { machine: { statechart: inner, initial: x, states: { x: { on: { go: x } } } } } }
	`
	old := w.submitTree(w.client, w.tree("/s", "", map[string]string{"/s": holder}, nil)).Tree.Locations[0].Run
	w.settle()
	var child string
	for _, name := range w.list(store.Running("ctl")) {
		if head := w.head(store.RunOf("ctl", name)); head != nil && head.Parent == old {
			child = head.Name
		}
	}
	// The cancel of the child is not seen for a while, so the first start
	// waits.
	inner := w.ctrl.Store
	hidden := &hiding{Store: inner, hide: func(name string) bool {
		return strings.Contains(name, "/inbox/") && strings.HasSuffix(name, ".cancel") && w.cancels(name, child)
	}}
	w.afresh(hidden)
	submit := func(title string) client.Sent {
		message, err := w.client.Submit(ctx, w.tree("/s", "", map[string]string{"/s": strings.Replace(holder, "initial: w", "initial: w\n\t\ttitle: "+title, 1)}, nil), 0)
		if err != nil {
			t.Fatal(err)
		}
		return message
	}
	submit("one")
	for range 4 {
		w.pass()
		w.tick(time.Second)
	}
	// The second start's key's file is written, and the controller stops
	// before its start is.
	second := submit("two")
	s := &stopAtStart{stopping: stopping{Store: hidden}}
	s.left.Store(1 << 40)
	w.afresh(s)
	for range 4 {
		if _, err := w.ctrl.Pass(ctx); err != nil {
			break
		}
	}
	if !s.stopped.Load() {
		t.Fatal("the controller wrote no start")
	}
	w.afresh(hidden)
	for range 4 {
		w.pass()
		w.tick(time.Second)
	}
	single := w.sentReceipt(second).Tree.Locations[0].Run
	if w.head(child).Status != run.Running || w.head(single) != nil {
		t.Fatalf("with the child still running the new singleton is %+v", w.head(single))
	}
	w.afresh(inner)
	for range 4 {
		w.settle()
		w.tick(time.Second)
	}
	if w.head(child).Status != run.Cancelled || w.head(single) == nil || w.head(single).Status != run.Running {
		t.Fatalf("the runs at /s are %v", w.at("/s"))
	}
}

// stopAtStart is a store through which the controller stops as it writes
// a singleton's start.
type stopAtStart struct{ stopping }

func (s *stopAtStart) Write(ctx context.Context, name string, value io.Reader, how store.How) (bool, error) {
	if strings.HasPrefix(name, store.Inbox("ctl")) && strings.HasSuffix(name, ".start") {
		s.stopped.Store(true)
	}
	return s.stopping.Write(ctx, name, value, how)
}

// reading calls read before each read of a store.
type reading struct {
	store.Store
	read func()
}

func (r *reading) Read(ctx context.Context, name string) ([]byte, store.Mark, error) {
	r.read()
	return r.Store.Read(ctx, name)
}

// cancels says whether a message in the controller's inbox cancels a run.
func (w *world) cancels(name, id string) bool {
	data, _, err := w.owner.Read(ctx, name)
	if err != nil || data == nil {
		return false
	}
	var msg run.Message
	if _, err := identity.Read(data, name, w.ctl.Card, w.ctl, &msg); err != nil {
		return false
	}
	return msg.Kind == run.KindCancel && msg.Run == id
}
