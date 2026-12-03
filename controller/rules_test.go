package controller_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zummed/corbie/client"
	"github.com/zummed/corbie/controller"
	"github.com/zummed/corbie/identity"
	"github.com/zummed/corbie/machine"
	"github.com/zummed/corbie/permission"
	"github.com/zummed/corbie/run"
	"github.com/zummed/corbie/secret"
	"github.com/zummed/corbie/store"
)

// events tells the names of a step's events, in order.
func events(step *run.Step) string {
	var names []string
	for _, e := range step.Events {
		names = append(names, e.Name)
	}
	return strings.Join(names, " ")
}

func Test_controller_start_taken_alone_before_other_messages(t *testing.T) {
	w := newWorld(t)
	id := w.submit(kept, nil, nil)
	// Events are waiting with the start, before any pass.
	if _, err := w.client.Send(ctx, w.to(id), "tick", nil, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := w.client.Send(ctx, w.to(id), "tick", nil, 0); err != nil {
		t.Fatal(err)
	}
	w.settle()
	steps := w.steps(id)
	if len(steps) != 2 || events(steps[0]) != "start" || events(steps[1]) != "tick tick" {
		t.Fatalf("the steps took %q and then %q", events(steps[0]), events(steps[len(steps)-1]))
	}
}

func Test_controller_events_on_one_link_arrive_in_order_sent(t *testing.T) {
	w := newWorld(t)
	id := w.submit(`
		statechart: ordered
		initial: s
		states:
		  s: { on: { a: s, b: s, c: s } }
	`, nil, nil)
	w.settle()
	for _, name := range []string{"a", "b", "c", "b", "a"} {
		if _, err := w.client.Send(ctx, w.to(id), name, nil, 0); err != nil {
			t.Fatal(err)
		}
	}
	w.settle()
	if got := events(w.latest(id)); got != "a b c b a" {
		t.Fatalf("the events arrived as %q", got)
	}
}

func Test_controller_cancel_or_timeout_beats_events_in_one_step(t *testing.T) {
	w := newWorld(t)
	id := w.submit(kept, nil, nil)
	w.settle()
	event, _ := w.client.Send(ctx, w.to(id), "tick", nil, 0) // sorts ahead of the cancel
	if _, err := w.client.Cancel(ctx, id, 0); err != nil {
		t.Fatal(err)
	}
	w.settle()
	steps := w.steps(id)
	last := steps[len(steps)-1]
	if len(steps) != 2 || last.State.Status != run.Cancelled || len(last.Events) != 1 {
		t.Fatalf("after an event and a cancel there are %d steps, the last %s with %q", len(steps), last.State.Status, events(last))
	}
	if r := w.sentReceipt(event); r == nil || r.Taken {
		t.Fatalf("the event that sorted ahead of the cancel got %+v", r)
	}
}

func Test_controller_cancel_reaches_child_not_yet_started(t *testing.T) {
	w := newWorld(t)
	id := w.submit(family, nil, nil)
	w.pass() // the parent's first step: the child's start is in the inbox
	if got := w.list(store.Inbox("ctl")); len(got) != 1 {
		t.Fatalf("after the parent's first step the inbox holds %v", got)
	}
	if _, err := w.client.Cancel(ctx, id, 0); err != nil {
		t.Fatal(err)
	}
	// Take the parent's cancel before the child has taken its start.
	w.settle()
	var child string
	for _, at := range w.list(store.Finished("ctl")) {
		if other := store.RunOf("ctl", at); other != id {
			child = other
		}
	}
	if child == "" || w.head(child).Status != run.Cancelled || w.head(id).Status != run.Cancelled {
		t.Fatalf("the child (%q) was not cancelled with its parent", child)
	}
	if left := append(w.list(store.Inbox("ctl")), w.list(store.Running("ctl"))...); len(left) != 0 {
		t.Fatalf("left behind: %v", left)
	}
}

func Test_controller_first_step_without_head_is_finished(t *testing.T) {
	want, _ := play(t, 1<<40)
	// Stopped straight after writing the first step, before any head.
	if got, _ := play(t, 1); got != want {
		t.Fatalf("stopped after the first step's entry, the run went otherwise:\n%s", got)
	}
}

func Test_controller_unfinished_step_finished_before_next_is_written(t *testing.T) {
	want, _ := play(t, 1<<40)
	for _, n := range []int64{2, 3, 4, 5, 6, 7} {
		if got, _ := play(t, n); got != want {
			t.Fatalf("stopped partway through carrying out a step (after %d writes), the run went otherwise:\n%s", n, got)
		}
	}
}

func Test_controller_message_past_its_time_named_by_step_still_finishes_it(t *testing.T) {
	w := newWorld(t)
	id := w.submit(kept, nil, nil)
	inner := w.ctrl.Store
	s := &stopping{Store: inner}
	s.left.Store(2) // the copy of the location's file, the step's entry, and nothing after
	w.ctrl = controller.New(w.ctl, s, controller.Reads{})
	w.ctrl.Now = w.clock
	_, _ = w.ctrl.Pass(ctx)
	// Away for longer than the start is good for.
	w.tick(2 * time.Hour)
	w.ctrl = controller.New(w.ctl, inner, controller.Reads{})
	w.ctrl.Now = w.clock
	w.settle()
	if head := w.head(id); head == nil || head.Status != run.Running || head.Step != 1 {
		t.Fatalf("the unfinished first step was not finished: %+v", head)
	}
	if r := w.receipt(id[strings.IndexByte(id, '/')+1:]); r == nil || !r.Taken {
		t.Fatalf("the start's receipt is %+v", r)
	}
}

func Test_controller_message_to_self_outlives_absent_controller(t *testing.T) {
	w := newWorld(t)
	id := w.submit(family, nil, nil)
	w.pass() // the child's start is written
	w.tick(72 * time.Hour)
	for range 6 {
		w.settle()
		w.tick(time.Second)
	}
	if head := w.head(id); head.Status != run.Done {
		t.Fatalf("after three days away the run is %+v", head)
	}
}

func Test_controller_wake_for_something_no_longer_waited_on_does_nothing(t *testing.T) {
	w := newWorld(t)
	id := w.submit(kept, nil, nil)
	w.settle()
	// Wakes nobody set: for a timer, a job and an attempt it never had.
	for _, what := range []string{"timer.0.waiting~1", "due.work~1", "again.work~1", "nonsense"} {
		if _, err := w.owner.Write(ctx, store.Wake("ctl", w.clock().Add(-time.Second), id, what), strings.NewReader("\n"), store.OnlyIfNew); err != nil {
			t.Fatal(err)
		}
	}
	w.settle()
	if n := len(w.steps(id)); n != 1 {
		t.Fatalf("a wake for nothing led to a step: %d steps", n)
	}
	if left := w.wakes(); len(left) != 0 {
		t.Fatalf("wakes for nothing were left: %v", left)
	}
}

func Test_controller_message_for_removed_run_dropped(t *testing.T) {
	w := newWorld(t)
	gone := "c1/20200101T000000.000Z-0000000000"
	r1 := w.party("r1", identity.Runner)
	w.enrol(r1, permission.Layer{}, nil)
	w.leave(r1, "20261010T120000.000000Z-late", &run.Message{Kind: run.KindResult, Run: gone,
		Result: &run.Result{Job: "x", Status: run.Done}})
	if _, err := w.owner.Write(ctx, store.Wake("ctl", w.clock().Add(-time.Second), gone, "timer.x~1"), strings.NewReader("\n"), store.OnlyIfNew); err != nil {
		t.Fatal(err)
	}
	message, _ := w.client.Send(ctx, machine.Address{At: "/nowhere", Run: gone}, "tick", nil, 0)
	w.settle()
	if left := append(w.list(store.Inbox("ctl")), w.wakes()...); len(left) != 0 {
		t.Fatalf("messages and wakes for a run that is gone were left: %v", left)
	}
	if r := w.sentReceipt(message); r == nil || r.Taken || !strings.Contains(r.Refused, "no such run") {
		t.Fatalf("the client's message for a run that is gone got %+v", r)
	}
}

func Test_controller_refusal_receipt_written_before_message_deleted(t *testing.T) {
	w := newWorld(t)
	id := w.submit(kept, nil, nil)
	w.settle()
	if _, err := w.client.Send(ctx, w.to(id), "stop", nil, 0); err != nil {
		t.Fatal(err)
	}
	w.settle()
	w.mu.Lock()
	w.ops = nil
	w.mu.Unlock()
	_, _ = w.client.Send(ctx, w.to(id), "tick", nil, 0) // for a run that has ended
	message := w.inboxed(w.c1)
	w.settle()
	receiptAt, deleteAt := -1, -1
	w.mu.Lock()
	for i, op := range w.ops {
		if op.Done && op.Access == store.AccessAdd && op.Name == store.Receipt("ctl", "c1", message) {
			receiptAt = i
		}
		// The client's event is routed to the run as the controller's own
		// message, which is refused.
		if op.Done && op.Access == store.AccessDelete && strings.HasSuffix(op.Name, "/inbox/ctl/client.c1."+message) {
			deleteAt = i
		}
	}
	w.mu.Unlock()
	if receiptAt < 0 || deleteAt < receiptAt {
		t.Fatalf("the receipt was written at %d and the message deleted at %d", receiptAt, deleteAt)
	}
}

func TestRepeatedMessageRecognisedByFreshController(t *testing.T) {
	w := newWorld(t)
	id := w.submit(kept, nil, nil)
	w.settle()
	_, _ = w.client.Send(ctx, w.to(id), "tick", nil, 0)
	message := w.inboxed(w.c1)
	w.settle()
	// A controller started afresh, which remembers nothing, is given the
	// same message again; and the same start again.
	w.ctrl = controller.New(w.ctl, w.ctrl.Store, controller.Reads{})
	w.ctrl.Now = w.clock
	w.leave(w.c1, message, &run.Message{Kind: run.KindEvent, Run: id, Event: &machine.Event{Name: "tick"}})
	w.leave(w.c1, id[strings.IndexByte(id, '/')+1:], &run.Message{Kind: run.KindStart, Run: id,
		Start: &run.Start{Location: w.latest(id).State.Location, Seed: []byte("another")}})
	w.settle()
	if head := w.head(id); head.Step != 2 {
		t.Fatalf("a repeated message led to another step: %+v", head)
	}
	if r := w.receipt(message); r == nil || !r.Taken {
		t.Fatalf("the receipt no longer reads as it did: %+v", r)
	}
}

// failingLists is a store that cannot list the trusted parties.
type failingLists struct {
	store.Store
	fail atomic.Bool
}

func (f *failingLists) List(ctx context.Context, under string, most int) ([]store.Listed, error) {
	if f.fail.Load() && strings.HasSuffix(under, "/trust") {
		return nil, fmt.Errorf("%w: turned away", store.ErrUnreachable)
	}
	return f.Store.List(ctx, under, most)
}

func Test_controller_unreadable_runner_ends_pass_not_run(t *testing.T) {
	w := newWorld(t)
	r1 := w.party("r1", identity.Runner)
	w.enrol(r1, permission.Layer{}, nil)
	f := &failingLists{Store: w.ctrl.Store}
	f.fail.Store(true)
	w.ctrl = controller.New(w.ctl, f, controller.Reads{})
	w.ctrl.Now = w.clock
	id := w.submit(oneJob, map[string]string{"work.js": "return 1"}, nil)
	if _, err := w.ctrl.Pass(ctx); err == nil {
		t.Fatal("a pass that could not read the runners ended as if nothing was wrong")
	}
	if w.head(id) != nil || len(w.steps(id)) != 0 {
		t.Fatal("something was written for a step that could not reach the store")
	}
	// The store answers again: the run goes on as it would have.
	f.fail.Store(false)
	w.settle()
	if head := w.head(id); head == nil || head.Status != run.Running || head.Jobs != 1 {
		t.Fatalf("after the store answered again the run is %+v", head)
	}
	if jobs := w.list(store.Inbox("r1")); len(jobs) != 1 {
		t.Fatalf("the job was not sent: %v", jobs)
	}
}

func Test_controller_step_that_cannot_reach_store_is_not_a_failed_step(t *testing.T) {
	want, _ := play(t, 1<<40)
	for n := int64(0); n < 12; n++ {
		got, _ := play(t, n)
		if strings.Contains(got, "failed") || got != want {
			t.Fatalf("a store out of reach after %d writes left the run otherwise:\n%s", n, got)
		}
	}
}

// counting counts how many requests a store has open at once.
type counting struct {
	store.Store
	open, most atomic.Int64
}

func (c *counting) Write(ctx context.Context, name string, value io.Reader, how store.How) (bool, error) {
	n := c.open.Add(1)
	defer c.open.Add(-1)
	for {
		most := c.most.Load()
		if n <= most || c.most.CompareAndSwap(most, n) {
			break
		}
	}
	time.Sleep(50 * time.Microsecond)
	return c.Store.Write(ctx, name, value, how)
}

func TestThousandJobsSentInBoundedBatches(t *testing.T) {
	w := newWorld(t)
	r1 := w.party("r1", identity.Runner)
	w.enrol(r1, permission.Layer{}, nil)
	c := &counting{Store: w.ctrl.Store}
	w.ctrl = controller.New(w.ctl, c, controller.Reads{})
	w.ctrl.Now = w.clock
	// The flow type is not in this package's tests: a chart with many
	// named jobs asks for them all in one step.
	var runs strings.Builder
	for i := range 1000 {
		fmt.Fprintf(&runs, "\t      r%d: ./work.js\n", i)
	}
	id := w.submit("\tstatechart: many\n\tinitial: s\n\tstates:\n\t  s:\n\t    jobs:\n"+runs.String(), map[string]string{"work.js": "return 1"}, nil)
	w.settle()
	if jobs := w.list(store.Inbox("r1")); len(jobs) != 1000 {
		t.Fatalf("%d jobs were sent", len(jobs))
	}
	if head := w.head(id); head.Jobs != 1000 {
		t.Fatalf("the head counts %d jobs", head.Jobs)
	}
	if most := c.most.Load(); most > int64(w.ctrl.SideBySide) || most < 2 {
		t.Fatalf("a thousand jobs were written %d at a time; the bound is %d", most, w.ctrl.SideBySide)
	}
	// Carried out again, nothing is sent twice.
	before := w.list("r1")
	w.settle()
	if after := w.list("r1"); len(after) != len(before) {
		t.Fatalf("a second pass changed what the runner was sent: %d then %d", len(before), len(after))
	}
}

func TestUndeliveredEventIsNamedInRecord(t *testing.T) {
	w := newWorld(t)
	id := w.submit(`
		statechart: lonely
		initial: a
		states:
		  a:
		    on: { poke: { send: { to: b, event: hello } } }
		  b:
		    job: { machine: { statechart: kid, states: { k: { end: done } } } }
	`, nil, nil)
	w.settle()
	if _, err := w.client.Send(ctx, w.to(id), "poke", nil, 0); err != nil {
		t.Fatal(err)
	}
	w.settle()
	found := false
	for _, ask := range w.latest(id).Asks {
		if ask.Kind == run.AskEvent && ask.Undelivered && ask.Event.Name == "hello" && ask.Name == "b" {
			found = true
		}
	}
	if !found || w.head(id).Status != run.Running {
		t.Fatalf("an event for a child that is not running: noted %v, the chart is %s", found, w.head(id).Status)
	}
}

func Test_machine_ticket_not_derivable_from_public_names(t *testing.T) {
	w := newWorld(t)
	id := w.submit(door, nil, map[string]any{"greeting": "x"})
	w.settle()
	if _, err := w.client.Send(ctx, w.to(id), "open", nil, 0); err != nil {
		t.Fatal(err)
	}
	w.settle()
	var ticket string
	for _, k := range w.latest(id).State.Tickets {
		ticket = k.Value
	}
	if len(ticket) < 20 {
		t.Fatalf("the ticket is %q", ticket)
	}
	for _, name := range w.list("") {
		raw, _, _ := w.owner.Read(ctx, name)
		if strings.Contains(name, ticket) || strings.Contains(string(raw), ticket) {
			t.Fatalf("the ticket shows in %s, which whoever runs the store can read", name)
		}
	}
	// Two runs of one chart get different tickets.
	other := w.submit(door, nil, map[string]any{"greeting": "x"})
	w.settle()
	if _, err := w.client.Send(ctx, w.to(other), "open", nil, 0); err != nil {
		t.Fatal(err)
	}
	w.settle()
	for _, k := range w.latest(other).State.Tickets {
		if k.Value == ticket {
			t.Fatal("two runs of one chart got the same ticket")
		}
	}
}

func Test_machine_emit_delivered_twice_is_taken_once(t *testing.T) {
	w := newWorld(t)
	r1 := w.party("r1", identity.Runner)
	w.enrol(r1, permission.Layer{}, nil)
	id := w.submit(`
		statechart: listens
		initial: working
		states:
		  working:
		    job: { script: ./work.js }
		    on: { page: { send: { to: parent, event: saw } } }
	`, map[string]string{"work.js": "return 1"}, nil)
	w.settle()
	note := &run.Message{Kind: run.KindEmit, Run: id, Emit: &run.EmitNote{Job: "working", Name: "page", Index: 1, Data: "p1"}}
	w.leave(r1, "20261010T120001.000000Z-a", note)
	w.settle()
	// The message about it arrives again, under another name.
	w.leave(r1, "20261010T120002.000000Z-b", note)
	w.settle()
	saw := 0
	for _, step := range w.steps(id) {
		for _, ask := range step.Asks {
			if ask.Kind == run.AskEvent && ask.Event.Name == "saw" {
				saw++
			}
		}
	}
	if saw != 1 {
		t.Fatalf("an emitted value delivered twice was taken %d times", saw)
	}
}

// A value an attempt emits is given to the machine once, and one from an
// attempt that another has followed is not given at all. The next attempt's
// values count from the first, and are given again.
func Test_controller_later_attempt_emits_not_delivered_twice(t *testing.T) {
	w := newWorld(t)
	r1 := w.party("r1", identity.Runner)
	w.enrol(r1, permission.Layer{}, nil)
	id := w.submit(`
		statechart: listens
		initial: working
		states:
		  working:
		    job: { script: ./work.js, restart: { limit: 1 } }
		    on: { page: { send: { to: parent, event: saw, data: "${event.data}" } } }
	`, map[string]string{"work.js": "return 1"}, nil)
	w.settle()
	emit := func(name, job string, index int, data string) {
		w.leave(r1, name, &run.Message{Kind: run.KindEmit, Run: id, Emit: &run.EmitNote{Job: job, Name: "page", Index: index, Data: data}})
		w.settle()
	}
	emit("20261010T120001.000000Z-a", "working", 1, "first, once")
	w.leave(r1, "20261010T120002.000000Z-b", &run.Message{Kind: run.KindResult, Run: id,
		Result: &run.Result{Job: "working", Attempt: 1, Status: machine.StatusError, Error: &machine.Error{Status: machine.StatusError, Error: "broke"}}})
	w.settle()
	for i := 0; i < 60 && w.latest(id).State.Jobs["working"].Runner == ""; i++ {
		w.tick(time.Second)
		w.settle()
	}
	if job := w.latest(id).State.Jobs["working"]; job == nil || job.Attempt != 2 {
		t.Fatalf("the job is %+v", job)
	}
	emit("20261010T120003.000000Z-c", "working", 2, "first, late")
	emit("20261010T120004.000000Z-d", "working@2", 1, "second")
	emit("20261010T120005.000000Z-e", "working@2", 1, "second")
	var saw []any
	for _, step := range w.steps(id) {
		for _, ask := range step.Asks {
			if ask.Kind == run.AskEvent && ask.Event.Name == "saw" {
				saw = append(saw, ask.Event.Data)
			}
		}
	}
	if !slices.Equal(saw, []any{"first, once", "second"}) {
		t.Fatalf("the machine was given %v", saw)
	}
}

// A job that cannot be built, whether it is a script or a child, fails,
// and the machine is told as it is of any failure: nothing is sent, and
// nothing is left waiting.
func Test_controller_job_that_cannot_be_built_fails(t *testing.T) {
	w := newWorld(t)
	w.enrol(w.party("r1", identity.Runner), permission.Layer{Allow: []string{"all"}}, nil)
	const chart = `
		statechart: unbuilt
		initial: s
		states:
		  s:
		    job: JOB
		    on: { done: end }
		  end: { end: done }
	`
	for job, want := range map[string]string{
		`{ script: ./work.js, allow: ["secret:NONE@net:api.example"] }`:                                  `NONE is not set at /unbuilt-`,
		`{ machine: { statechart: kid, states: { k: { end: done } } }, input: "${'x'.repeat(300000)}" }`: "give large values as blobs",
		`{ send: { to: { at: devices/boiler }, event: set } }`:                                           `was refused by the job "s"`,
		`{ call: services/weather, input: { days: 2 }, allow: ["send:**"] }`:                             "nothing is recorded at /unbuilt-",
	} {
		id := w.submit(strings.Replace(chart, "JOB", job, 1), map[string]string{"work.js": "return 1"}, nil)
		w.settle()
		last := w.latest(id)
		if head := w.head(id); head.Status != run.Failed || last.State.Error == nil || !strings.Contains(last.State.Error.Error, want) {
			t.Fatalf("%s\n is %s with %v, want %q; step %d, events %s", job, head.Status, last.State.Error, want, last.Number, events(last))
		}
		if jobs := w.list(store.Inbox("r1")); len(jobs) != 0 {
			t.Fatalf("%d jobs were sent", len(jobs))
		}
	}
}

// A job that names two secrets, neither set, fails naming both, each with
// the command that sets it, and a third that is set is not named.
func Test_secret_every_unset_secret_is_named(t *testing.T) {
	w := newWorld(t)
	w.enrol(w.party("r1", identity.Runner), permission.Layer{Allow: []string{"all"}}, nil)
	w.secret("SET", "v", "/")
	id := w.submit(`
		statechart: two
		initial: s
		states:
		  s:
		    job: { script: ./work.js, allow: ["secret:TOK@net:a.example", "secret:SET@net:a.example", "secret:OTHER@net:a.example"] }
		    on: { done: end }
		  end: { end: done }
	`, map[string]string{"work.js": "return 1"}, nil)
	w.settle()
	last := w.latest(id)
	if last.State.Error == nil {
		t.Fatalf("the run did not fail: %s", events(last))
	}
	said := last.State.Error.Error
	for _, want := range []string{"TOK is not set at /two-", "corbie controller secret set TOK --at /two-", "OTHER is not set at /two-", "corbie controller secret set OTHER --at /two-"} {
		if !strings.Contains(said, want) {
			t.Errorf("the error does not say %q: %s", want, said)
		}
	}
	if strings.Contains(said, "SET is not set") {
		t.Errorf("the error names a secret that is set: %s", said)
	}
	if jobs := w.list(store.Inbox("r1")); len(jobs) != 0 {
		t.Fatalf("%d jobs were sent", len(jobs))
	}
}

func Test_permission_layers_travel_apart(t *testing.T) {
	w := newWorld(t)
	r1 := w.party("r1", identity.Runner)
	w.enrol(r1, permission.Layer{Allow: []string{"all"}}, nil)
	at, _ := w.place(w.client, `
		statechart: parent
		initial: s
		states:
		  s:
		    job:
		      allow: ["fs.read:/srv/reports/**"]
		      machine:
		        statechart: kid
		        initial: k
		        states:
		          k:
		            job: { script: ./work.js, allow: ["fs.read:/srv/**"], deny: ["fs.read:/srv/private/**"] }
		            on: { done: end }
		          end: { end: done }
		    on: { done: end }
		  end: { end: done }
	`, map[string]string{"work.js": "return 1"})
	w.startAt(w.client, at, client.Start{Allow: &permission.Layer{Allow: []string{"disk"}}})
	w.settle()
	jobs := w.list(store.Inbox("r1"))
	if len(jobs) != 1 {
		t.Fatalf("%d jobs were sent", len(jobs))
	}
	data, _, _ := w.owner.Read(ctx, jobs[0])
	value, err := identity.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	var msg run.Message
	if err := value.Open(r1, &msg); err != nil {
		t.Fatal(err)
	}
	// Each layer is there as it was written, under its own name, in the
	// order they were laid down; none has been narrowed by another.
	var got []string
	for _, layer := range msg.Job.Layers {
		got = append(got, fmt.Sprintf("%s: allow %v deny %v", layer.Name, layer.Allow, layer.Deny))
	}
	want := []string{
		"the job \"k\" in the definition of \"kid\": allow [fs.read:/srv/**] deny [fs.read:/srv/private/**]",
		"the list the run was started with: allow [disk] deny []",
		"the job \"s\" in the definition of \"parent\": allow [fs.read:/srv/reports/**] deny []",
		"the ceiling of the client \"c1\": allow [all] deny []",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("the job carries\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

// A controller secret is kept sealed, and a job that names it is sent the
// value set last at the run's location or the nearest above it. One that is
// not set there or above fails the job before anything is sent, naming the
// location.
func TestControllerSecret(t *testing.T) {
	w := newWorld(t)
	r1 := w.party("r1", identity.Runner)
	w.enrol(r1, permission.Layer{Allow: []string{"all"}}, nil)
	at, _ := w.place(w.client, `
		statechart: uses
		initial: s
		states:
		  s:
		    job: { script: ./work.js, allow: ["secret:K@net:api.example"], restart: { limit: 2 } }
		    on: { done: end }
		  end: { end: done }
	`, map[string]string{"work.js": "return 1"})
	uses := func() (failure string, sent []string) {
		id := w.startAt(w.client, at, client.Start{})
		w.settle()
		if e := w.latest(id).State.Error; e != nil {
			failure = e.Error
		}
		for _, name := range w.list(store.Inbox("r1")) {
			data, _, _ := w.owner.Read(ctx, name)
			var msg run.Message
			if _, err := identity.Read(data, name, w.ctl.Card, r1, &msg); err != nil {
				t.Fatal(err)
			}
			sent = append(sent, msg.Job.Secrets["K"])
			if _, err := w.owner.Delete(ctx, name, store.Overwrite); err != nil {
				t.Fatal(err)
			}
		}
		return failure, sent
	}
	unset := "K is not set at " + at + " or above"
	if failure, sent := uses(); !strings.Contains(failure, unset) || len(sent) != 0 {
		t.Fatalf("with the secret not set: %q, %d jobs sent", failure, len(sent))
	}
	for _, value := range []string{"the first value", "the second"} {
		w.secret("K", value, "/")
		if failure, sent := uses(); failure != "" || !slices.Equal(sent, []string{value}) {
			t.Fatalf("with the secret set to %q: %q, and the job was sent %q", value, failure, sent)
		}
	}
	// Set at the tree's prefix, nearer than /, that value is the one sent;
	// set at the run's own location too, that nearer value is.
	prefix := path.Dir(at)
	w.secret("K", "the prefix's", prefix)
	if failure, sent := uses(); failure != "" || !slices.Equal(sent, []string{"the prefix's"}) {
		t.Fatalf("with the secret set at %s too: %q, and the job was sent %q", prefix, failure, sent)
	}
	w.secret("K", "the nearest", at)
	if failure, sent := uses(); failure != "" || !slices.Equal(sent, []string{"the nearest"}) {
		t.Fatalf("with the secret set at %s too: %q, and the job was sent %q", at, failure, sent)
	}
	kept, _, _ := w.owner.Read(ctx, store.Secret("ctl", "/", "K"))
	var value string
	if _, err := identity.Read(kept, store.Secret("ctl", "/", "K"), w.ctl.Card, r1, &value); bytes.Contains(kept, []byte("the second")) || err == nil {
		t.Fatalf("the secret is kept in the clear, or a runner's key opens it (%v)", err)
	}
	if err := secret.Remove(ctx, w.ctrl.Store, w.ctl, at, "K"); err != nil {
		t.Fatal(err)
	}
	if failure, sent := uses(); failure != "" || !slices.Equal(sent, []string{"the prefix's"}) {
		t.Fatalf("with the nearest secret removed: %q, and the job was sent %q", failure, sent)
	}
	if err := secret.Remove(ctx, w.ctrl.Store, w.ctl, prefix, "K"); err != nil {
		t.Fatal(err)
	}
	if failure, sent := uses(); failure != "" || !slices.Equal(sent, []string{"the second"}) {
		t.Fatalf("with the nearer secrets removed: %q, and the job was sent %q", failure, sent)
	}
	if err := secret.Remove(ctx, w.ctrl.Store, w.ctl, "/", "K"); err != nil {
		t.Fatal(err)
	}
	if failure, sent := uses(); !strings.Contains(failure, unset) || len(sent) != 0 {
		t.Fatalf("with the secret removed: %q, %d jobs sent", failure, len(sent))
	}
}

func Test_controller_wake_time_fixed_by_entry(t *testing.T) {
	w := newWorld(t)
	id := w.submit(`
		statechart: timed
		keep: 1d
		limits: { timeout: 2h }
		initial: waiting
		states:
		  waiting:
		    timers: { an_hour: 1h }
		    on:
		      an_hour: over
		      tick: { send: { to: parent, event: ticked } }
		  over: { end: done }
	`, nil, nil)
	w.settle()
	first := w.list(store.Wakes("ctl"))
	// The first step asked for three wakes: its timer, its timeout, and
	// the one for its history.
	asked := 0
	for _, ask := range w.latest(id).Asks {
		if ask.Kind == run.AskWake {
			asked++
			if _, mark, _ := w.owner.Read(ctx, store.Wake("ctl", ask.At, id, ask.What)); mark == store.None {
				t.Fatalf("the wake %s is not under the time its entry gives, %s", ask.What, ask.At)
			}
		}
	}
	if asked != 3 || len(first) != 4 {
		t.Fatalf("the step asked for %d wakes and the store holds %v", asked, first)
	}
	// The step is carried out again ten minutes later: its start is in the
	// inbox again, so a controller started afresh finishes it again.
	w.tick(10 * time.Minute)
	w.afresh(w.ctrl.Store)
	w.leave(w.c1, id[strings.IndexByte(id, '/')+1:], &run.Message{Kind: run.KindStart, Run: id,
		Start: &run.Start{Location: w.latest(id).State.Location}})
	w.settle()
	if again := w.list(store.Wakes("ctl")); !slices.Equal(again, first) {
		t.Fatalf("carried out again later, the wakes are\n%v\nand were\n%v", again, first)
	}

	// The wake for its history comes due, and is acted on twice, hours
	// apart: the next one is set once.
	trims := func() (names []string) {
		for _, name := range w.list(store.Wakes("ctl")) {
			if strings.HasSuffix(name, "/trim") {
				names = append(names, name)
			}
		}
		return names
	}
	w = newWorld(t)
	w.submit(kept, nil, nil)
	w.settle()
	due := trims()
	w.tick(24*time.Hour + time.Minute)
	w.settle()
	next := trims()
	if len(due) != 1 || len(next) != 1 || next[0] == due[0] {
		t.Fatalf("the wake for its history was %v and after a day is %v", due, next)
	}
	if _, err := w.owner.Write(ctx, due[0], strings.NewReader("\n"), store.OnlyIfNew); err != nil {
		t.Fatal(err)
	} // as if stopped before it was deleted
	w.tick(3 * time.Hour)
	w.afresh(w.ctrl.Store)
	w.settle()
	if again := trims(); !slices.Equal(again, next) {
		t.Fatalf("acted on a second time three hours later, the wakes for its history are %v, and were %v", again, next)
	}
}

// meanwhile is a store in which something else happens just before one
// write lands: another copy does its work between this copy's look and its
// write.
type meanwhile struct {
	store.Store
	at   func(name string, how store.How) bool
	then func()
	once sync.Once
}

func (m *meanwhile) Write(ctx context.Context, name string, value io.Reader, how store.How) (bool, error) {
	if m.at(name, how) {
		m.once.Do(m.then)
	}
	return m.Store.Write(ctx, name, value, how)
}

func TestHeadWriteThatFindsAChangeReadsAgain(t *testing.T) {
	// One copy has written step 2 and is about to bring the head to it.
	// Before its write lands, another copy brings the head to step 2 and
	// then to step 3.
	w := newWorld(t)
	id := w.submit(kept, nil, nil)
	w.settle()
	other := controller.New(w.ctl, w.ctrl.Store, controller.Reads{})
	other.Now = w.clock
	slow := &meanwhile{Store: w.ctrl.Store,
		at: func(name string, how store.How) bool {
			return name == store.RunningHead("ctl", id) && how != store.OnlyIfNew
		},
		then: func() {
			if _, err := w.client.Send(ctx, w.to(id), "tick", nil, 0); err != nil {
				t.Fatal(err)
			}
			for range 3 {
				if _, err := other.Pass(ctx); err != nil {
					t.Error(err)
				}
			}
			if head := w.head(id); head.Step != 3 {
				t.Errorf("the other copy brought the head to %+v", head)
			}
		}}
	w.afresh(slow)
	if _, err := w.client.Send(ctx, w.to(id), "tick", nil, 0); err != nil {
		t.Fatal(err)
	}
	w.pass() // routed to the run
	w.noted()
	w.pass()
	if head := w.head(id); head.Step != 3 {
		t.Fatalf("the copy that was behind put the head back to step %d", head.Step)
	}
	changed := 0
	for _, op := range w.noted() {
		if op.Name == store.RunningHead("ctl", id) && op.Access == store.AccessRewrite && !op.Done {
			changed++
		}
	}
	if changed != 1 {
		t.Fatalf("the slow copy's write of the head was answered \"changed\" %d times", changed)
	}

	// A copy is about to write the first head of a new run. Before its
	// write lands, another copy takes the run to its end: its head is
	// among the finished and gone from the running.
	w = newWorld(t)
	id = w.submit(kept, nil, nil)
	other = controller.New(w.ctl, w.ctrl.Store, controller.Reads{})
	other.Now = w.clock
	slow = &meanwhile{Store: w.ctrl.Store,
		at: func(name string, how store.How) bool { return name == store.RunningHead("ctl", id) },
		then: func() {
			if _, err := w.client.Cancel(ctx, id, 0); err != nil {
				t.Fatal(err)
			}
			for range 3 {
				if _, err := other.Pass(ctx); err != nil {
					t.Error(err)
				}
			}
			if head := w.head(id); head == nil || head.Status != run.Cancelled || len(w.list(store.Running("ctl"))) != 0 {
				t.Errorf("the other copy left the head as %+v", head)
			}
		}}
	w.afresh(slow)
	w.pass()
	if left := w.list(store.Running("ctl")); len(left) != 0 {
		t.Fatalf("a head written after the run had ended is left among the running: %v", left)
	}
	if head := w.head(id); head.Status != run.Cancelled || head.Step != 2 {
		t.Fatalf("the head is %+v", head)
	}
}

// A job is sent the value of a secret it names only where every layer
// the controller knows of lets that secret travel at all. Where one does
// not, by having no entry for it or by denying it everywhere, nothing is
// sent and the job is denied: the machine is told which layer refused and
// what would fix it, as for any refusal.
func TestSecretALayerDoesNotAllowIsNotSentAndItsJobIsDenied(t *testing.T) {
	const alone = `
		statechart: uses
		initial: s
		states:
		  s:
		    job: { script: ./work.js, allow: ["net:api.example", "SECRET"]DENY }
		    on:
		      done: end
		      failed: refused
		  end: { end: done }
		  refused: { end: done }
	`
	const below = `
		statechart: parent
		initial: s
		states:
		  s:
		    job:
		      allow: ["network"]
		      machine:
		        statechart: uses
		        initial: s
		        states:
		          s:
		            job: { script: ./work.js, allow: ["net:api.example", "SECRET"] }
		            on:
		              done: end
		              failed: refused
		          end: { end: done }
		          refused: { end: done }
	`
	all := []string{"all"}
	groups := []string{"network", "disk", "exec", "env"}
	for _, c := range []struct {
		name            string
		chart           string
		entry, deny     string   // the job's own entry for the secret, and its deny list
		ceiling, denied []string // the client's ceiling
		start           []string // the list the run is started with
		layer, fix      string   // the layer that refuses and what it says to do; none where the value is sent
	}{
		{name: "every layer allows it", chart: alone, entry: "secret:K@net:api.example", ceiling: []string{"network", "secret:K@*"}},
		{name: "a ceiling of all", chart: alone, entry: "secret:K@*", ceiling: all},
		{name: "a layer covers it by a pattern", chart: alone, entry: "secret:K@net:api.example", ceiling: []string{"network", "secret:*@net:*.example"}},
		{name: "a layer denies it to one place only", chart: alone, entry: "secret:K@*", ceiling: all, denied: []string{"secret:K@net:other.example"}},
		{name: "the ceiling has no entry for it", chart: alone, entry: "secret:K@net:api.example", ceiling: []string{"network"},
			layer: "the ceiling of the client \"c1\"", fix: "the controller's owner runs: corbie controller enrol c1 --allow secret:K@net:api.example"},
		{name: "a ceiling of the four groups", chart: alone, entry: "secret:K@*", ceiling: groups,
			layer: "the ceiling of the client \"c1\"", fix: "the controller's owner runs: corbie controller enrol c1 --allow secret:K@*"},
		{name: "the start's list has no entry for it", chart: alone, entry: "secret:K@net:api.example", ceiling: all, start: []string{"network"},
			layer: "the list the run was started with", fix: "start the run with secret:K@net:api.example in its --allow list as well"},
		{name: "a parent's job has no entry for it", chart: below, entry: "secret:K@net:api.example", ceiling: all,
			layer: "the job \"s\" in the definition of \"parent\"", fix: "add the line secret:K@net:api.example to the allow list of the job \"s\" in the definition of \"parent\""},
		{name: "the ceiling denies it everywhere", chart: alone, entry: "secret:K@net:api.example", ceiling: all, denied: []string{"secret:K@*"},
			layer: "the ceiling of the client \"c1\"", fix: "take the deny entry secret:K@* out of the ceiling of the client \"c1\""},
		{name: "the ceiling denies everything", chart: alone, entry: "secret:K@net:api.example", ceiling: all, denied: all,
			layer: "the ceiling of the client \"c1\"", fix: "take the deny entry all out of the ceiling of the client \"c1\""},
		{name: "the job's own deny list stops it everywhere", chart: alone, entry: "secret:K@net:api.example", deny: `, deny: ["secret:*@*"]`, ceiling: all,
			layer: "the job \"s\" in the definition of \"uses\"", fix: "take the deny entry secret:*@* out of the job \"s\" in the definition of \"uses\""},
		{name: "two layers refuse", chart: alone, entry: "secret:K@net:api.example", ceiling: []string{"network"}, start: []string{"all"}, deny: `, deny: ["all"]`,
			layer: "the job \"s\" in the definition of \"uses\" and by the ceiling of the client \"c1\"",
			fix:   "take the deny entry all out of the job \"s\" in the definition of \"uses\"; and the controller's owner runs: corbie controller enrol c1 --allow secret:K@net:api.example"},
	} {
		w := newWorld(t)
		r1 := w.party("r1", identity.Runner)
		w.enrol(r1, permission.Layer{Allow: all}, nil)
		w.secret("K", "the value", "/")
		start := client.Start{}
		if c.start != nil {
			start.Allow = &permission.Layer{Allow: c.start}
		}
		chart := strings.NewReplacer("SECRET", c.entry, "DENY", c.deny).Replace(c.chart)
		// The tree is submitted while the client may submit anywhere; the
		// ceiling under test is the one the run starts under.
		at, _ := w.place(w.client, chart, map[string]string{"work.js": "return 1"})
		w.enrol(w.c1, permission.Layer{Allow: c.ceiling, Deny: c.denied}, nil)
		id := w.startAt(w.client, at, start)
		w.settle()
		if c.chart == below {
			id = w.below(id)
		}
		var sent []string
		for _, name := range w.list(store.Inbox("r1")) {
			msg, _ := w.sent(r1, name)
			sent = append(sent, msg.Job.Secrets["K"])
		}
		if c.layer == "" {
			if !slices.Equal(sent, []string{"the value"}) || w.head(id).Status != run.Running {
				t.Errorf("%s: the run is %s, and its jobs were sent %q", c.name, w.head(id).Status, sent)
			}
			continue
		}
		if len(sent) != 0 {
			t.Errorf("%s: a job was sent, with %q for the secret", c.name, sent)
		}
		// The machine took the refusal as the failure of its job.
		var told map[string]any
		for _, step := range w.steps(id) {
			for _, e := range step.Events {
				if e.Name == machine.Failed && e.From == "s" {
					told, _ = e.Data.(map[string]any)
				}
			}
		}
		want := map[string]any{"status": machine.StatusDenied, "refused": c.entry, "layer": c.layer, "fix": c.fix,
			"error": c.entry + " was refused by " + c.layer + ". To allow it: " + c.fix}
		if fmt.Sprint(told) != fmt.Sprint(want) || w.head(id).Status != run.Done {
			t.Errorf("%s: the run is %s, and the machine was told\n  %v\nwant\n  %v", c.name, w.head(id).Status, told, want)
		}
	}
}

// A start's list that cannot be read is refused by the client's package
// before anything is sent, and by the controller where a client sent it all
// the same: a deny entry that matches nothing would be believed in force.
func Test_controller_start_with_a_list_that_cannot_be_read_is_refused(t *testing.T) {
	w := newWorld(t)
	at, _ := w.place(w.client, waiting, nil)
	bad := &permission.Layer{Allow: []string{"all"}, Deny: []string{"this is no permission"}}
	if _, err := w.client.Start(ctx, client.Start{At: at, Allow: bad}); !errors.Is(err, client.ErrStart) || !strings.Contains(err.Error(), "deny: ") {
		t.Fatalf("the package took the list: %v", err)
	}
	id, msg := w.start("c1", at)
	msg.Start.Allow = bad
	message := id[strings.IndexByte(id, '/')+1:]
	w.leave(w.c1, message, msg)
	w.settle()
	if r := w.receipt(message); r == nil || r.Taken || !strings.Contains(r.Refused, "the list the run was started with: deny: ") {
		t.Fatalf("the controller answered %+v", r)
	}
}
