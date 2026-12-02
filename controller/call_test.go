package controller_test

import (
	"encoding/json/v2"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zummed/corbie/blob"
	"github.com/zummed/corbie/client"
	"github.com/zummed/corbie/controller"
	"github.com/zummed/corbie/identity"
	"github.com/zummed/corbie/machine"
	"github.com/zummed/corbie/permission"
	"github.com/zummed/corbie/run"
	"github.com/zummed/corbie/store"
)

// caller is the transient flow at /t/caller: it calls /t/lookup with its
// input, and its output is what the call gave.
const caller = `
	flow: caller
	allow: ["send:lookup"]
	stages:
	  look: { job: { call: lookup, input: "${input}" } }
	output: ${stages.look.output}
`

// lookup is the transient chart at /t/lookup: it ends at once with what it
// was given.
const lookup = `
	statechart: lookup
	initial: a
	states:
	  a: { end: done, output: { got: "${input}" } }
`

// calls submits the tree /t with the caller and the lookup, and any other
// files by their location, and runs the caller with an input. It gives the
// caller's run.
func (w *world) calls(files map[string]string, input any) string {
	w.t.Helper()
	all := map[string]string{"/t/caller": caller, "/t/lookup": lookup}
	for at, src := range files {
		all[at] = src
	}
	if r := w.submitTree(w.client, w.tree("/t", "/srv/t", all, nil)); !r.Taken {
		w.t.Fatalf("the tree was refused: %s", r.Refused)
	}
	id := w.startAt(w.client, "/t/caller", client.Start{Input: input})
	w.settle()
	return id
}

// called gives the runs a run's call jobs started, as its record names them.
func (w *world) called(id string) []string {
	w.t.Helper()
	var runs []string
	for _, step := range w.steps(id) {
		for _, ask := range step.Asks {
			if ask.Kind == run.AskCall && !ask.Undelivered {
				runs = append(runs, ask.Run)
			}
		}
	}
	return runs
}

// failure gives the error a run ended with.
func (w *world) failure(id string) string {
	w.t.Helper()
	st := w.latest(id).State
	if st.Error == nil {
		return ""
	}
	return st.Error.Status + ": " + st.Error.Error
}

// A call job starts a run of a transient location and waits; its output is
// that run's result. The called run is a root of the location's tree client,
// one level below its caller, and its head names the caller's step as its
// cause.
func Test_controller_call_returns_the_runs_result(t *testing.T) {
	w := newWorld(t)
	id := w.calls(nil, map[string]any{"n": "seven"})
	if head := w.head(id); head.Status != run.Done {
		t.Fatalf("the caller is %s: %s", head.Status, w.failure(id))
	}
	got, _ := w.latest(id).State.Output.(map[string]any)
	if inner, _ := got["got"].(map[string]any); inner["n"] != "seven" {
		t.Fatalf("the caller's output is %v", w.latest(id).State.Output)
	}
	callee := w.called(id)
	if len(callee) != 1 {
		t.Fatalf("the caller's record names the runs %v", callee)
	}
	head := w.head(callee[0])
	if head == nil || head.Parent != "" || head.Cause.Run != id || head.Cause.Step == 0 || head.Location != "/t/lookup" || store.RunClient(callee[0]) != "c1" {
		t.Fatalf("the called run's head is %+v", head)
	}
	if st := w.latest(callee[0]).State; st.Above.Depth != 1 || st.Above.CallJob == "" {
		t.Fatalf("the called run is at depth %d for the job %q", st.Above.Depth, st.Above.CallJob)
	}
}

// What a call gives and what its result names are copied: the input's blobs
// into the called run's record, and its output's into the caller's.
func Test_controller_call_copies_blobs_both_ways(t *testing.T) {
	w := newWorld(t)
	id := w.calls(nil, map[string]any{"file": client.InputFile{Name: "a.txt", Contents: strings.NewReader("hello")}})
	if head := w.head(id); head.Status != run.Done {
		t.Fatalf("the caller is %s: %s", head.Status, w.failure(id))
	}
	callee := w.called(id)[0]
	given := blob.Refs(w.latest(callee).State.Input)
	back := blob.Refs(w.latest(id).State.Output)
	if len(given) != 1 || !strings.HasPrefix(given[0].At, store.Record("ctl", callee)+"/") {
		t.Fatalf("the called run's input names %v", given)
	}
	if len(back) != 1 || !strings.HasPrefix(back[0].At, store.Record("ctl", id)+"/") {
		t.Fatalf("the caller's output names %v", back)
	}
	data, err := blob.ReadAll(ctx, w.owner, back[0], 1<<20)
	if err != nil || string(data) != "hello" {
		t.Fatalf("the file came back as %q, %v", data, err)
	}
}

// A call fails its job when a keyed location is called with no key, when nothing is
// recorded there, when the run's own layers do not hold send: for it, when
// the receiver's receive: does not list the caller, and when the called
// run fails. A call not delivered fails with the reason, under the name of
// the call's message with .failed. Nothing of a run is written for a call
// that no run takes.
func Test_controller_call_fails_its_job(t *testing.T) {
	for name, c := range map[string]struct {
		files       map[string]string
		denied      bool
		want        string
		undelivered bool
	}{
		"keyed": {files: map[string]string{"/t/lookup": strings.Replace(lookup, "statechart: lookup", "statechart: lookup\n\tlifetime: keyed", 1)},
			want: "the call to /t/lookup was not delivered: /t/lookup is keyed: a send to it names a key, as /t/lookup#<key>", undelivered: true},
		"nothing": {files: map[string]string{"/t/caller": strings.Replace(strings.Replace(caller, "call: lookup", "call: other", 1), "send:lookup", "send:**", 1)},
			want: "the call to /t/other was not delivered: nothing is recorded at /t/other", undelivered: true},
		"send": {files: map[string]string{"/t/caller": strings.Replace(caller, `allow: ["send:lookup"]`, `allow: ["send:elsewhere"]`, 1)},
			denied: true, want: "send:/t/lookup"},
		"receive": {files: map[string]string{"/t/lookup": strings.Replace(lookup, "statechart: lookup", "statechart: lookup\n\treceive: [nobody]", 1)},
			want: "the call to /t/lookup was not delivered: /t/lookup does not receive a call from the run ", undelivered: true},
		"failed": {files: map[string]string{"/t/lookup": strings.Replace(lookup, "end: done", "end: failed", 1)},
			want: "end: failed"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			id := w.calls(c.files, map[string]any{"n": 1})
			failure := w.failure(id)
			if head := w.head(id); head.Status != run.Failed || !strings.Contains(failure, c.want) {
				t.Fatalf("the caller is %s: %s", head.Status, failure)
			}
			if c.denied != strings.HasPrefix(failure, machine.StatusDenied) {
				t.Fatalf("the caller failed %s", failure)
			}
			if c.undelivered {
				var message string
				for _, step := range w.steps(id) {
					for _, ask := range step.Asks {
						if ask.Kind == run.AskCall && ask.Undelivered {
							message = ask.Message
						}
					}
				}
				if _, source := w.failedBy(id, "look"); message == "" || source != store.Message("ctl", "ctl", message+".failed") {
					t.Fatalf("the call %q failed from %s", message, source)
				}
			}
			runs := w.runsOf("lookup")
			if name == "failed" {
				if len(runs) != 1 || w.head(runs[0]).Status != run.Failed {
					t.Fatalf("the called runs are %v", runs)
				}
			} else if len(runs) != 0 && name != "singleton" {
				t.Fatalf("a call no run took left the runs %v", runs)
			}
		})
	}
}

// A called run fails as it starts when it is one level more than its own
// file's depth limit allows, and its caller's job fails with it.
func Test_controller_call_counts_one_level_below_its_caller(t *testing.T) {
	w := newWorld(t)
	id := w.calls(map[string]string{"/t/lookup": strings.Replace(lookup, "initial: a", "limits: { depth: 0 }\n\tinitial: a", 1)}, nil)
	if failure := w.failure(id); !strings.Contains(failure, "depth limit reached") {
		t.Fatalf("the caller failed %q", failure)
	}
}

// waiter is a transient chart that ends with its input when it is told go.
const waiter = `
	statechart: lookup
	limits: { timeout: 72h }
	initial: w
	states:
	  w: { on: { go: over } }
	  over: { end: done, output: "${input}" }
`

// Cancelling the caller cancels the job and the run it called.
func Test_controller_cancelling_a_call_cancels_the_run(t *testing.T) {
	w := newWorld(t)
	id := w.calls(map[string]string{"/t/lookup": waiter}, nil)
	callee := w.called(id)
	if len(callee) != 1 || w.head(callee[0]).Status != run.Running {
		t.Fatalf("the caller called %v", callee)
	}
	if _, err := w.client.Cancel(ctx, id, time.Hour); err != nil {
		t.Fatal(err)
	}
	w.settle()
	if a, b := w.head(id).Status, w.head(callee[0]).Status; a != run.Cancelled || b != run.Cancelled {
		t.Fatalf("the caller is %s and the called run %s", a, b)
	}
}

// Removing a caller once it is past keeping leaves the run it called, which
// is no child of it, and is kept as its own file says.
func Test_controller_removing_a_caller_leaves_the_run_it_called(t *testing.T) {
	w := newWorld(t)
	id := w.calls(map[string]string{"/t/caller": strings.Replace(caller, "flow: caller", "flow: caller\n\tkeep: 1h", 1)}, nil)
	callee := w.called(id)
	if len(callee) != 1 || w.head(callee[0]).Status != run.Done {
		t.Fatalf("the caller called %v", callee)
	}
	w.tick(2 * time.Hour)
	w.settle()
	if w.head(id) != nil || w.head(callee[0]) == nil {
		t.Fatalf("after the caller's keep the caller is %v and the called run %v", w.head(id), w.head(callee[0]))
	}
}

// A called run's marked jobs wait for its own file's hooks, and one with none
// is refused as it starts, though its caller has a hook.
func Test_controller_called_run_takes_only_its_own_files_hooks(t *testing.T) {
	held := `
		flow: lookup
		HOOKS
		stages:
		  s: { job: { script: ./work.js, approve: true } }
	`
	asking := strings.Replace(caller, "flow: caller", "flow: caller\n\thooks: { ask: { before: ./ask.js, when: \"${job.approve}\" } }", 1)
	scripts := map[string]string{"work.js": "return 1", "ask.js": "return { ok: false }"}
	for _, own := range []bool{true, false} {
		w := newWorld(t)
		w.newRunner()
		hooks := ""
		if own {
			hooks = "hooks: { ask: { before: ./ask.js, when: \"${job.approve}\" } }"
		}
		all := map[string]string{"/t/caller": asking, "/t/lookup": strings.Replace(held, "HOOKS", hooks, 1)}
		if r := w.submitTree(w.client, w.tree("/t", "/srv/t", all, scripts)); !r.Taken {
			t.Fatalf("the tree was refused: %s", r.Refused)
		}
		id := w.startAt(w.client, "/t/caller", client.Start{})
		w.settle()
		if !own {
			if failure := w.failure(id); !strings.Contains(failure, "no hook runs before it") {
				t.Fatalf("with no hook of its own the call gave %q", failure)
			}
			continue
		}
		callee := w.called(id)[0]
		var asked []string
		for _, step := range w.steps(callee) {
			for _, a := range step.Asks {
				if a.Kind == run.AskScript {
					asked = append(asked, a.Job.Name+" "+a.Job.Found.In)
				}
			}
		}
		if !slices.Equal(asked, []string{"s.ask lookup"}) {
			t.Fatalf("the called run sent %v", asked)
		}
	}
}

// A caller's approve: [send:…] marks a call job, which is held for its hook;
// a statechart's send action with the same list is never held.
func Test_controller_approve_send_holds_a_call(t *testing.T) {
	w := newWorld(t)
	held := strings.Replace(caller, "flow: caller", "flow: caller\n\tapprove: [\"send:**\"]\n\thooks: { ask: { before: ./ask.js, when: \"${job.approve}\" } }", 1)
	all := map[string]string{"/t/caller": held, "/t/lookup": lookup, "/t/room": talk,
		"/t/router": strings.Replace(router, "statechart: router", "statechart: router\n\tapprove: [\"send:**\"]\n\thooks: { ask: { before: ./ask.js, when: \"${job.approve}\" } }", 1)}
	if r := w.submitTree(w.client, w.tree("/t", "/srv/t", all, map[string]string{"ask.js": "return { ok: false }"})); !r.Taken {
		t.Fatalf("the tree was refused: %s", r.Refused)
	}
	id := w.startAt(w.client, "/t/caller", client.Start{})
	w.settle()
	var holds int
	for _, step := range w.steps(id) {
		for _, ask := range step.Asks {
			if ask.Kind == run.AskHold && ask.Job.IsCall() {
				holds++
			}
		}
	}
	if holds != 1 || len(w.called(id)) != 0 {
		t.Fatalf("the call was held %d times and called %v", holds, w.called(id))
	}
	sender := w.router()
	w.say(sender, "say", 1, "not held")
	w.settle()
	if runs := w.runsOf("talk"); len(runs) != 1 || !slices.Equal(w.told(runs[0]), []string{"not held"}) {
		t.Fatalf("the send action gave the runs %v", runs)
	}
}

// A call declares only a send to the location it calls, whatever else the
// definition's allow: lists: approve: [send:lookup] holds the call to the
// lookup and not the call to the other location beside it.
func Test_controller_approve_send_holds_only_a_call_to_a_listed_location(t *testing.T) {
	w := newWorld(t)
	both := `
	flow: caller
	allow: ["send:lookup", "send:other"]
	approve: ["send:lookup"]
	hooks: { ask: { before: ./ask.js, when: "${job.approve}" } }
	stages:
	  look: { job: { call: lookup, input: 1 } }
	  tell: { job: { call: other, input: 2 } }
	output: ${stages.tell.output}
`
	all := map[string]string{"/t/caller": both, "/t/lookup": lookup, "/t/other": lookup}
	if r := w.submitTree(w.client, w.tree("/t", "/srv/t", all, map[string]string{"ask.js": "return { ok: false }"})); !r.Taken {
		t.Fatalf("the tree was refused: %s", r.Refused)
	}
	id := w.startAt(w.client, "/t/caller", client.Start{})
	w.settle()
	var held []string
	for _, step := range w.steps(id) {
		for _, ask := range step.Asks {
			if ask.Kind == run.AskHold {
				held = append(held, ask.Job.Name)
			}
		}
	}
	if !slices.Equal(held, []string{"look"}) || len(w.called(id)) != 1 {
		t.Fatalf("held %v, and called %v", held, w.called(id))
	}
}

// A client calls a location in a tree it does not own by starting it. The
// receipt says the call was taken, naming the run, while the run is running,
// and is kept while it runs; when the run ends its result is beside the
// receipt, with the blobs it names, and the two go a day after the result
// was written. The client is shown the call's status and output.
func Test_controller_taken_call_receipt_waits_for_its_result(t *testing.T) {
	w := newWorld(t)
	tree := w.tree("/t", "/srv/t", map[string]string{"/t/lookup": strings.Replace(waiter, "initial: w", "receive: [client:c2]\n\tinitial: w", 1)}, nil)
	if r := w.submitTree(w.client, tree); !r.Taken {
		t.Fatalf("the tree was refused: %s", r.Refused)
	}
	c2 := w.other("c2", "send:/t/**")
	id, err := c2.Start(ctx, client.Start{At: "/t/lookup", Input: map[string]any{"file": client.InputFile{Name: "a.txt", Contents: strings.NewReader("marker")}}})
	if err != nil {
		t.Fatal(err)
	}
	w.settle()
	message := strings.SplitN(id, "/", 2)[1]
	r, err := c2.Receipt(ctx, message)
	if err != nil || r == nil || !r.Taken || r.Run == "" || store.RunClient(r.Run) != "c1" {
		t.Fatalf("the call's receipt is %+v, %v", r, err)
	}
	callee := r.Run
	if shown, err := c2.Show(ctx, id); err != nil || shown.Status != run.Running || shown.Called != callee {
		t.Fatalf("the call is shown as %+v, %v", shown, err)
	}
	w.tick(48 * time.Hour)
	w.settle()
	if r, _ := c2.Receipt(ctx, message); r == nil {
		t.Fatal("the receipt of a call whose run is running went after a day")
	}
	if w.clientSend(w.client, callee, "go", nil); w.head(callee).Status != run.Done {
		t.Fatalf("the called run is %s", w.head(callee).Status)
	}
	shown, err := c2.Show(ctx, id)
	if err != nil || shown.Status != run.Done {
		t.Fatalf("the call is shown as %+v, %v", shown, err)
	}
	reader, _, err := c2.Fetch(ctx, id, "file")
	if err != nil {
		t.Fatalf("the call's file: %v", err)
	}
	if data, err := io.ReadAll(reader); string(data) != "marker" {
		t.Fatalf("the call's file holds %q: %v", data, err)
	}
	if beside := w.list(store.ReceiptBlobs("ctl", "c2", message)); len(beside) != 1 {
		t.Fatalf("beside the receipt are the blobs %v", beside)
	}
	// c1 cannot open the result.
	if data, _, _ := w.owner.Read(ctx, store.Result("ctl", "c2", message)); strings.Contains(string(data), "marker") || data == nil {
		t.Fatalf("the result read raw is %q", data)
	}
	w.tick(23 * time.Hour)
	w.settle()
	if r, _ := c2.Receipt(ctx, message); r == nil {
		t.Fatal("the receipt went within a day of the result")
	}
	w.tick(2 * time.Hour)
	w.settle()
	if left := w.list(store.Receipts("ctl", "c2")); len(left) != 0 {
		t.Fatalf("a day after the result is written there is still %v", left)
	}
}

// A client's call is refused in its receipt when its ceiling has no send:
// for the location, when the location is not transient, and when it gives
// labels or an allow list, which are for the runs of its own trees.
func Test_controller_client_call_is_refused(t *testing.T) {
	w := newWorld(t)
	tree := w.tree("/t", "/srv/t", map[string]string{
		"/t/lookup": strings.Replace(lookup, "initial: a", "receive: [client:c2]\n\tinitial: a", 1),
		"/t/s":      strings.Replace(lookup, "initial: a", "lifetime: singleton\n\treceive: [client:c2]\n\tinitial: a", 1),
		"/t/held":   "flow: held\nreceive: [client:c2]\nstages:\n  s: { job: { script: ./work.js, approve: true } }\n"},
		map[string]string{"work.js": "return 1"})
	if r := w.submitTree(w.client, tree); !r.Taken {
		t.Fatalf("the tree was refused: %s", r.Refused)
	}
	refused := func(c *client.Client, start client.Start) string {
		id, err := c.Start(ctx, start)
		if err != nil {
			t.Fatal(err)
		}
		w.settle()
		r, err := c.Receipt(ctx, strings.SplitN(id, "/", 2)[1])
		if err != nil || r == nil {
			t.Fatalf("no receipt: %v", err)
		}
		return r.Refused
	}
	if why := refused(w.other("c2", "network"), client.Start{At: "/t/lookup"}); !strings.Contains(why, "send:/t/lookup") {
		t.Fatalf("a call with no send: gave %q", why)
	}
	// Refused by the client's own ceiling, the call is denied, with what was
	// refused, the layer and the fix.
	c2 := w.other("c2", "network")
	id, err := c2.Start(ctx, client.Start{At: "/t/lookup"})
	if err != nil {
		t.Fatal(err)
	}
	w.settle()
	if shown, err := c2.Show(ctx, id); err != nil || shown.Status != run.Failed || shown.Failure != machine.StatusDenied ||
		shown.Refused != "send:/t/lookup" || !strings.Contains(shown.Layer, `the ceiling of the client "c2"`) || !strings.Contains(shown.Fix, "--allow send:/t/lookup") {
		t.Fatalf("a call its client's ceiling refuses is shown as %+v, %v", shown, err)
	}
	c2 = w.other("c2", "send:/t/**")
	if why := refused(c2, client.Start{At: "/t/s"}); !strings.Contains(why, "only by calling a transient location") {
		t.Fatalf("a call of a singleton gave %q", why)
	}
	if why := refused(c2, client.Start{At: "/t/lookup", Labels: map[string]string{"a": "b"}}); !strings.Contains(why, "labels and an allow list") {
		t.Fatalf("a call with labels gave %q", why)
	}
	if why := refused(c2, client.Start{At: "/t/lookup", Allow: &permission.Layer{}}); !strings.Contains(why, "labels and an allow list") {
		t.Fatalf("a call with an allow list gave %q", why)
	}
	// A run that is refused as it starts tells the client in the receipt.
	if why := refused(c2, client.Start{At: "/t/held"}); !strings.Contains(why, "failed its check") {
		t.Fatalf("a call of a location whose run is refused as it starts gave %q", why)
	}
	if why := refused(c2, client.Start{At: "/t/lookup"}); why != "" {
		t.Fatalf("a call was refused: %s", why)
	}
}

// What is at a location is not secret: a client whose ceiling allows it no
// send there learns from a refused start whether a file is recorded, its
// lifetime and the client whose tree it is in.
func Test_controller_refused_start_says_what_is_at_a_location(t *testing.T) {
	w := newWorld(t)
	tree := w.tree("/t", "/srv/t", map[string]string{
		"/t/s": strings.Replace(lookup, "initial: a", "lifetime: singleton\n\treceive: [client:nobody]\n\tinitial: a", 1)}, nil)
	if r := w.submitTree(w.client, tree); !r.Taken {
		t.Fatalf("the tree was refused: %s", r.Refused)
	}
	c3 := w.other("c3", "network", "send:/t/**")
	c4 := w.other("c4", "network")
	for _, c := range []struct {
		c        *client.Client
		at, want string
	}{
		{c3, "/t/s", "/t/s is in a tree of the client c1, and is singleton"},
		{c3, "/t/none", "nothing is recorded at /t/none"},
		{c4, "/t/none", "nothing is recorded at /t/none"},
		{c4, "/t/s", "send:/t/s"},
	} {
		id, err := c.c.Start(ctx, client.Start{At: c.at})
		if err != nil {
			t.Fatal(err)
		}
		w.settle()
		r, err := c.c.Receipt(ctx, strings.SplitN(id, "/", 2)[1])
		if err != nil || r == nil || !strings.Contains(r.Refused, c.want) {
			t.Fatalf("a start of %s gave %+v, %v", c.at, r, err)
		}
		if c.c == c4 && strings.Contains(r.Refused, "singleton") {
			t.Fatalf("a client its ceiling refuses was told the lifetime: %s", r.Refused)
		}
	}
}

// A call's receipt goes when its client is removed from trust while the
// run is running, or when the controller no longer holds the client at all:
// a day after the result, or when the run ends with no one to write it to.
func Test_controller_taken_call_receipt_goes_when_its_client_is_gone(t *testing.T) {
	for _, gone := range []string{"removed", "unknown"} {
		t.Run(gone, func(t *testing.T) {
			w := newWorld(t)
			tree := w.tree("/t", "/srv/t", map[string]string{"/t/lookup": strings.Replace(waiter, "initial: w", "receive: [client:c2]\n\tinitial: w", 1)}, nil)
			if r := w.submitTree(w.client, tree); !r.Taken {
				t.Fatalf("the tree was refused: %s", r.Refused)
			}
			id := w.party("c2", identity.Client)
			w.enrol(id, permission.Layer{Allow: []string{"send:/t/**"}}, nil)
			c2 := w.clientOf(id)
			call, err := c2.Start(ctx, client.Start{At: "/t/lookup", Input: map[string]any{"file": client.InputFile{Name: "a.txt", Contents: strings.NewReader("marker")}}})
			if err != nil {
				t.Fatal(err)
			}
			w.settle()
			message := strings.SplitN(call, "/", 2)[1]
			r, err := c2.Receipt(ctx, message)
			if err != nil || r == nil || r.Run == "" {
				t.Fatalf("the call's receipt is %+v, %v", r, err)
			}
			if gone == "removed" {
				if err := identity.WriteTrust(ctx, w.ctrl.Store, w.ctl, identity.Trust{Card: id.Card, Removed: true}); err != nil {
					t.Fatal(err)
				}
			} else if _, err := w.owner.Delete(ctx, store.Trust("ctl", "c2"), store.Overwrite); err != nil {
				t.Fatal(err)
			}
			if w.clientSend(w.client, r.Run, "go", nil); w.head(r.Run).Status != run.Done {
				t.Fatalf("the called run is %s", w.head(r.Run).Status)
			}
			w.tick(50 * time.Hour)
			w.settle()
			if left := w.list(store.Receipts("ctl", "c2")); len(left) != 0 {
				t.Fatalf("two days after the run ended there is still %v", left)
			}
		})
	}
}

// callsStopped runs a call job and a client's call to their ends, with the
// controller stopped after a number of writes and a fresh one carrying on.
// It tells what came of both, and says whether the stop happened.
func callsStopped(t *testing.T, stopAfter int64) (string, bool) {
	w := newWorld(t)
	all := map[string]string{"/t/caller": caller, "/t/lookup": strings.Replace(lookup, "initial: a", "receive: [caller, client:c2]\n\tinitial: a", 1)}
	if r := w.submitTree(w.client, w.tree("/t", "/srv/t", all, nil)); !r.Taken {
		t.Fatalf("the tree was refused: %s", r.Refused)
	}
	w.settle()
	id := w.startAt(w.client, "/t/caller", client.Start{Input: map[string]any{"file": client.InputFile{Name: "a.txt", Contents: strings.NewReader("one")}}})
	c2 := w.other("c2", "send:/t/**")
	call, err := c2.Start(ctx, client.Start{At: "/t/lookup", Input: map[string]any{"file": client.InputFile{Name: "b.txt", Contents: strings.NewReader("two")}}})
	if err != nil {
		t.Fatal(err)
	}
	inner := w.ctrl.Store
	s := &stopping{Store: inner}
	s.left.Store(stopAfter)
	w.ctrl = controller.New(w.ctl, s, controller.Reads{})
	w.ctrl.Now = w.clock
	for range 12 {
		if _, err := w.ctrl.Pass(ctx); err != nil {
			break
		}
		w.tick(400 * time.Millisecond)
	}
	w.ctrl = controller.New(w.ctl, inner, controller.Reads{})
	w.ctrl.Now = w.clock
	for range 8 {
		w.settle()
		w.tick(500 * time.Millisecond)
	}
	var b strings.Builder
	read := func(ref blob.Ref) string {
		data, err := blob.ReadAll(ctx, w.owner, ref, 1<<20)
		if err != nil {
			return err.Error()
		}
		return string(data)
	}
	head := w.head(id)
	fmt.Fprintf(&b, "caller: %s %s\n", head.Status, w.failure(id))
	for _, ref := range blob.Refs(w.latest(id).State.Output) {
		fmt.Fprintf(&b, "  output file: %s\n", read(ref))
	}
	called := w.called(id)
	runs := w.runsOf("lookup")
	fmt.Fprintf(&b, "runs of lookup: %d, the caller's record names %d\n", len(runs), len(called))
	var lines []string
	for _, r := range runs {
		lines = append(lines, fmt.Sprintf("  %s, steps %d, called by the job %v\n", w.head(r).Status, w.head(r).Step, slices.Contains(called, r)))
	}
	slices.Sort(lines)
	b.WriteString(strings.Join(lines, ""))
	message := strings.SplitN(call, "/", 2)[1]
	r, err := c2.Receipt(ctx, message)
	if err != nil || r == nil {
		fmt.Fprintf(&b, "client's receipt: %+v %v\n", r, err)
	} else {
		fmt.Fprintf(&b, "client's receipt: taken %v, names one of the runs %v, refused %q\n", r.Taken, slices.Contains(runs, r.Run), r.Refused)
	}
	shown, err := c2.Show(ctx, call)
	if err != nil {
		fmt.Fprintf(&b, "client's call: %v\n", err)
	} else {
		fmt.Fprintf(&b, "client's call: %s\n", shown.Status)
	}
	beside := w.list(store.ReceiptBlobs("ctl", "c2", message))
	fmt.Fprintf(&b, "beside the receipt: %d blobs\n", len(beside))
	if data, _, err := c2.Fetch(ctx, call, "got.file"); err == nil {
		got, _ := io.ReadAll(data)
		fmt.Fprintf(&b, "  %s\n", got)
	} else {
		fmt.Fprintf(&b, "  %v\n", err)
	}
	failed := 0
	for _, op := range w.noted() {
		if strings.HasSuffix(op.Name, ".failed") && op.Act == store.ActAdd && op.Done {
			failed++
		}
	}
	left := append(w.list(store.Inbox("ctl")), w.wakes()...)
	fmt.Fprintf(&b, "failed written: %d; left waiting: %d %v\n", failed, len(left), left)
	return b.String(), s.stopped.Load()
}

// A controller stopped after any one write of a call job's or a client's
// call carries on to the same end: one called run for each, one receipt,
// one result, the files copied, and no failure written.
func Test_controller_call_stopped_after_every_write(t *testing.T) {
	want, _ := callsStopped(t, 1<<40)
	for _, line := range []string{"caller: done", "output file: one", "runs of lookup: 2, the caller's record names 1", "taken true, names one of the runs true", "client's call: done", "beside the receipt: 1 blobs", "  two\n", "failed written: 0; left waiting: 0"} {
		if !strings.Contains(want, line) {
			t.Fatalf("the calls never stopped did not end well (no %q):\n%s", line, want)
		}
	}
	for n := int64(0); ; n++ {
		got, stopped := callsStopped(t, n)
		if !stopped {
			if n < 10 {
				t.Fatalf("the workload made only %d writes", n)
			}
			return
		}
		if got != want {
			t.Fatalf("stopped after %d writes, the calls went otherwise.\nstopped:\n%s\nnever stopped:\n%s", n, got, want)
		}
	}
}

// A call job's restart: calls again when the called run fails, and each
// attempt starts a run of its own.
func Test_controller_call_restarts(t *testing.T) {
	w := newWorld(t)
	id := w.calls(map[string]string{
		"/t/caller": strings.Replace(caller, `input: "${input}" }`, `input: "${input}", restart: { limit: 1 } }`, 1),
		"/t/lookup": strings.Replace(lookup, "end: done", "end: failed", 1),
	}, nil)
	w.tick(time.Hour)
	w.settle()
	if head := w.head(id); head.Status != run.Failed {
		t.Fatalf("the caller is %s", head.Status)
	}
	if callee := w.called(id); len(callee) != 2 || callee[0] == callee[1] {
		t.Fatalf("the caller called %v", callee)
	}
}

// A step counts its calls against limits: { runs } as it counts its sends:
// of three calls in one step to a location with limits: { runs: 1 }, the
// first starts a run and the others fail with the reason.
func Test_controller_limit_runs_counts_calls_in_one_step(t *testing.T) {
	w := newWorld(t)
	id := w.calls(map[string]string{
		"/t/caller": `
	flow: caller
	allow: ["send:lookup"]
	stages:
	  look: { each: [1, 2, 3], job: { call: lookup, input: "${item}" } }
	output: ${stages.look.output}
`,
		"/t/lookup": strings.Replace(waiter, "limits: { timeout: 72h }", "limits: { timeout: 72h, runs: 1 }", 1),
	}, nil)
	var failed []string
	for _, step := range w.steps(id) {
		for _, ask := range step.Asks {
			if ask.Kind == run.AskCall && ask.Undelivered {
				failed = append(failed, ask.Text)
			}
		}
	}
	if len(w.called(id)) != 1 || len(failed) != 2 || !strings.Contains(failed[0], "/t/lookup is at its limit of 1 runs") {
		t.Fatalf("the caller called %v, and failed %q", w.called(id), failed)
	}
	if runs := w.runsOf("lookup"); len(runs) != 1 {
		t.Fatalf("the runs of the lookup are %v", runs)
	}
}

// kv is the keyed chart at /t/kv. A call with an n above 0 is answered with
// twice n, and one with n 0 has a rule and no answer. A call with n below 0
// has no rule.
const kv = `
	statechart: kv
	lifetime: keyed
	initial: open
	states:
	  open:
	    on:
	      call:
	        - { when: "${event.data.n > 0}", send: { to: "${event.from}", event: answer, data: { twice: "${event.data.n * 2}" } } }
	        - { when: "${event.data.n == 0}", go: open }
	      twice:
	        send:
	          - { to: "${event.data}", event: one, data: 1 }
	          - { to: "${event.data}", event: two, data: 2 }
`

// keyCaller calls the run for the key k at /t/kv with its input.
const keyCaller = `
	flow: caller
	allow: ["send:kv"]
	stages:
	  look: { job: { call: kv, key: k, input: "${input}", timeout: 10s } }
	output: ${stages.look.output}
`

// calledTo gives the runs a run's calls of keyed locations and singletons
// were given to.
func (w *world) calledTo(id string) []string {
	w.t.Helper()
	var runs []string
	for _, step := range w.steps(id) {
		for _, ask := range step.Asks {
			if ask.Kind == run.AskCall && ask.To != "" {
				runs = append(runs, ask.To)
			}
		}
	}
	return runs
}

// A call of a keyed location gives the run for the key the event call, its
// data the input and its sender the calling job, and the data of that run's
// first send to the sender is the job's output. The answer needs no send:
// entry, and the run goes on running. A call the run has no rule for fails
// at once, and one it takes and does not answer fails at the job's timeout.
func Test_controller_call_of_a_keyed_run_is_answered(t *testing.T) {
	w := newWorld(t)
	id := w.calls(map[string]string{"/t/caller": keyCaller, "/t/kv": kv}, map[string]any{"n": 3})
	if head := w.head(id); head.Status != run.Done {
		t.Fatalf("the caller is %s: %s", head.Status, w.failure(id))
	}
	if got, _ := w.latest(id).State.Output.(map[string]any); got["twice"] != 6.0 {
		t.Fatalf("the caller's output is %v", w.latest(id).State.Output)
	}
	to := w.calledTo(id)
	if len(to) != 1 || w.head(to[0]).Status != run.Running || w.head(to[0]).Location != "/t/kv" {
		t.Fatalf("the call went to %v", to)
	}
	var sender *machine.Address
	for _, step := range w.steps(to[0]) {
		for _, e := range step.Events {
			if e.Event.Name == machine.Call {
				sender = e.Event.Sender
			}
		}
	}
	if sender == nil || sender.Run != id || sender.Job != "look" || sender.At != "/t/caller" {
		t.Fatalf("the call's sender is %+v", sender)
	}
	if st := w.latest(to[0]).State; len(st.Callers) != 0 {
		t.Fatalf("the run keeps the callers %v", st.Callers)
	}

	id = w.startAt(w.client, "/t/caller", client.Start{Input: map[string]any{"n": -1}})
	w.settle()
	if failure := w.failure(id); !strings.Contains(failure, "has no rule for call in the state it is in") {
		t.Fatalf("a call with no rule failed with %q", failure)
	}

	id = w.startAt(w.client, "/t/caller", client.Start{Input: map[string]any{"n": 0}})
	w.settle()
	if head := w.head(id); head.Status != run.Running {
		t.Fatalf("a call with no answer is %s", head.Status)
	}
	w.tick(11 * time.Second)
	w.settle()
	if failure := w.failure(id); !strings.Contains(failure, "look: no answer came within the job's time (10s)") {
		t.Fatalf("a call with no answer failed with %q", failure)
	}
	if head := w.head(to[0]); head.Status != run.Running {
		t.Fatalf("the keyed run is %s after its caller timed out", head.Status)
	}
}

// A second send to a caller's address is not delivered: the call has had
// its answer, and the sender's record notes it, as every send not
// delivered is.
func Test_controller_call_is_answered_once(t *testing.T) {
	w := newWorld(t)
	waits := `
		statechart: waits
		allow: ["send:kv"]
		initial: a
		states:
		  a:
		    job: { call: kv, key: k, input: { n: 0 } }
		    on: { done: b }
		  b: { end: done, output: "${event.data}" }
	`
	id := w.calls(map[string]string{"/t/caller": waits, "/t/kv": kv}, nil)
	to := w.calledTo(id)
	if len(to) != 1 {
		t.Fatalf("the call went to %v", to)
	}
	from := w.latest(to[0]).State.Callers
	if len(from) != 1 {
		t.Fatalf("the keyed run keeps the callers %v", from)
	}
	address := map[string]any{"at": from[0].At, "run": from[0].Run, "job": from[0].Job}
	key := "k"
	if _, err := w.client.Send(ctx, machine.Address{At: "/t/kv", Key: &key}, "twice", address, time.Hour); err != nil {
		t.Fatal(err)
	}
	w.settle()
	if out := w.latest(id).State.Output; out != 1.0 {
		t.Fatalf("the caller's output is %v", out)
	}
	undelivered := 0
	for _, step := range w.steps(to[0]) {
		for _, ask := range step.Asks {
			if ask.Undelivered && strings.Contains(ask.Text, "waits for no answer from this run") {
				undelivered++
			}
		}
	}
	if undelivered != 1 {
		t.Fatalf("%d answers were not delivered", undelivered)
	}
	var notes []string
	for _, step := range w.steps(to[0]) {
		for _, ask := range step.Asks {
			if ask.Kind == run.AskNote {
				notes = append(notes, ask.Text)
			}
		}
	}
	want := fmt.Sprintf("the event two sent to /t/caller was not delivered: the job a of the run %s waits for no answer from this run", id)
	if !slices.Equal(notes, []string{want}) {
		t.Fatalf("the record notes %q", notes)
	}
}

// A run keeps at most MaxCallers calls it has not answered: past it, the
// oldest call's job fails.
func Test_controller_a_run_keeps_at_most_256_unanswered_calls(t *testing.T) {
	w := newWorld(t)
	many := fmt.Sprintf(`
		flow: many
		allow: ["send:kv"]
		stages:
		  look: { each: "${Array.from({ length: %d }, (_, i) => i)}", job: { call: kv, key: k, input: { n: 0 } } }
	`, run.MaxCallers+1)
	id := w.calls(map[string]string{"/t/caller": many, "/t/kv": kv}, nil)
	to := w.calledTo(id)
	if len(to) == 0 {
		t.Fatal("no call was made")
	}
	if st := w.latest(to[0]).State; len(st.Callers) != run.MaxCallers {
		t.Fatalf("the keyed run keeps %d callers", len(st.Callers))
	}
	if failure := w.failure(id); !strings.Contains(failure, "calls it has not answered, and fails the oldest") {
		t.Fatalf("the caller failed with %q", failure)
	}
}

// answeredStopped runs two calls of a keyed run, one answered and one with
// no rule, through a controller that stops after a number of writes and is
// then started again. It says what came of them, and whether it stopped.
func answeredStopped(t *testing.T, stopAfter int64) (string, bool) {
	w := newWorld(t)
	two := `
		flow: two
		allow: ["send:kv"]
		stages:
		  yes: { job: { call: kv, key: k, input: { n: 3 } } }
		  no: { job: { call: kv, key: k, input: { n: -1 } } }
		  after: { when: "${stages.no.failed}", job: { call: kv, key: k, input: { n: 4 } } }
		output: { yes: "${stages.yes.output}", no: "${stages.no.error}", after: "${stages.after.output}" }
	`
	all := map[string]string{"/t/two": two, "/t/kv": kv}
	if r := w.submitTree(w.client, w.tree("/t", "/srv/t", all, nil)); !r.Taken {
		t.Fatalf("the tree was refused: %s", r.Refused)
	}
	w.settle()
	id := w.startAt(w.client, "/t/two", client.Start{})
	inner := w.ctrl.Store
	s := &stopping{Store: inner}
	s.left.Store(stopAfter)
	w.ctrl = controller.New(w.ctl, s, controller.Reads{})
	w.ctrl.Now = w.clock
	for range 12 {
		if _, err := w.ctrl.Pass(ctx); err != nil {
			break
		}
	}
	w.ctrl = controller.New(w.ctl, inner, controller.Reads{})
	w.ctrl.Now = w.clock
	w.settle()
	var b strings.Builder
	fmt.Fprintf(&b, "caller: %s %s\n", w.head(id).Status, w.failure(id))
	runs := w.runsOf("kv")
	out, _ := json.Marshal(w.latest(id).State.Output, json.Deterministic(true))
	text := string(out)
	for _, r := range runs {
		text = strings.ReplaceAll(text, r, "<kv>")
	}
	fmt.Fprintf(&b, "output: %s\n", text)
	fmt.Fprintf(&b, "runs of kv: %d\n", len(runs))
	for _, r := range runs {
		fmt.Fprintf(&b, "  %s, callers %d\n", w.head(r).Status, len(w.latest(r).State.Callers))
	}
	return b.String(), s.stopped.Load()
}

// A call of a keyed run, its answer and the failure of one with no rule, carried out
// again after a stop at any write, leave what one never stopped leaves.
func Test_controller_answered_call_stopped_after_every_write(t *testing.T) {
	want, _ := answeredStopped(t, 1<<40)
	for _, line := range []string{"caller: done", `"yes":{"twice":6}`, `"after":{"twice":8}`, "has no rule for call", "runs of kv: 1", "running, callers 0"} {
		if !strings.Contains(want, line) {
			t.Fatalf("the calls never stopped did not end well (no %q):\n%s", line, want)
		}
	}
	for n := int64(0); ; n++ {
		got, stopped := answeredStopped(t, n)
		if !stopped {
			if n < 10 {
				t.Fatalf("the workload made only %d writes", n)
			}
			return
		}
		if got != want {
			t.Fatalf("stopped after %d writes, the calls went otherwise.\nstopped:\n%s\nnever stopped:\n%s", n, got, want)
		}
	}
}

// A send job to a caller's address answers the call, as a send action does,
// and ends done.
func Test_controller_call_is_answered_by_a_send_job(t *testing.T) {
	w := newWorld(t)
	byJob := `
		statechart: kv
		lifetime: keyed
		initial: open
		states:
		  open: { on: { call: answering } }
		  answering:
		    job: { send: { to: "${event.from}", event: answer, data: { n: "${event.data.n}" } } }
		    on: { done: open }
	`
	id := w.calls(map[string]string{"/t/caller": keyCaller, "/t/kv": byJob}, map[string]any{"n": 5})
	if got, _ := w.latest(id).State.Output.(map[string]any); got["n"] != 5.0 {
		t.Fatalf("the caller ended %s with %v: %s", w.head(id).Status, w.latest(id).State.Output, w.failure(id))
	}
	to := w.calledTo(id)
	if st := w.latest(to[0]).State; st.Status != run.Running || len(st.Jobs) != 0 || len(st.Callers) != 0 {
		t.Fatalf("the keyed run is %s with the jobs %v and the callers %v", st.Status, st.Jobs, st.Callers)
	}
}

// A call that is refused or not delivered is not made again, whatever its
// job's restart: says, at a transient location and at a keyed one alike. A
// call whose run ran and failed is made again, as Test_controller_call_restarts
// has it.
func Test_controller_refused_call_is_not_restarted(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"a transient location": {
			"/t/caller": strings.Replace(caller, `input: "${input}" }`, `input: "${input}", restart: { limit: 3 } }`, 1),
			"/t/lookup": strings.Replace(lookup, "statechart: lookup", "statechart: lookup\n\treceive: [client:nobody]", 1),
		},
		"a keyed location": {
			"/t/caller": strings.Replace(keyCaller, `timeout: 10s }`, `timeout: 10s, restart: { limit: 3 } }`, 1),
			"/t/kv":     strings.Replace(kv, "statechart: kv", "statechart: kv\n\treceive: [client:nobody]", 1),
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			id := w.calls(files, map[string]any{"n": 3})
			w.tick(time.Hour)
			w.settle()
			if head := w.head(id); head.Status != run.Failed {
				t.Fatalf("the caller is %s", head.Status)
			}
			calls := 0
			for _, step := range w.steps(id) {
				for _, ask := range step.Asks {
					if ask.Kind == run.AskCall {
						calls++
					}
				}
			}
			if calls != 1 {
				t.Fatalf("the refused call was made %d times: %s", calls, w.failure(id))
			}
		})
	}
}

// A call whose run does not start, found once the call was sent, fails its
// job one way: `the call to <address> was not delivered: <reason>`, under
// the name of the call's message with .failed.
func Test_controller_call_refused_after_it_was_sent_fails_one_way(t *testing.T) {
	w := newWorld(t)
	if r := w.submitTree(w.client, w.tree("/t", "/srv/t", map[string]string{"/t/caller": caller, "/t/lookup": lookup}, nil)); !r.Taken {
		t.Fatalf("the tree was refused: %s", r.Refused)
	}
	id := w.startAt(w.client, "/t/caller", client.Start{Input: 1})
	var message string
	for range 4 {
		w.pass()
		for _, step := range w.steps(id) {
			for _, ask := range step.Asks {
				if ask.Kind == run.AskCall {
					message = ask.Message
				}
			}
		}
		if message != "" {
			break
		}
	}
	if message == "" || len(w.runsOf("lookup")) > 0 {
		t.Fatalf("the caller called %q, and the runs are %v", message, w.runsOf("lookup"))
	}
	// The file at /t/lookup loses its definition before the called run
	// begins.
	file := store.LocationFile("ctl", "/t/lookup")
	raw, _, err := w.owner.Read(ctx, file)
	if err != nil {
		t.Fatal(err)
	}
	var recorded map[string]any
	if _, err := identity.Read(raw, file, w.ctl.Card, w.ctl, &recorded); err != nil {
		t.Fatal(err)
	}
	def, ok := blob.AsRef(recorded["definition"])
	if !ok {
		t.Fatalf("the file at /t/lookup is %v", recorded)
	}
	if _, err := w.owner.Delete(ctx, def.At, store.Overwrite); err != nil {
		t.Fatal(err)
	}
	w.settle()
	text, source := w.failedBy(id, "look")
	if text != "the call to /t/lookup was not delivered: the file at /t/lookup is no longer in the store" ||
		source != store.Message("ctl", "ctl", message+".failed") {
		t.Fatalf("the call failed with %q from %s", text, source)
	}
}
