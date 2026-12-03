package controller_test

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/zummed/corbie/identity"
	"github.com/zummed/corbie/machine"
	"github.com/zummed/corbie/permission"
	"github.com/zummed/corbie/run"
	"github.com/zummed/corbie/store"
)

// leave writes a message into the controller's inbox as a party.
func (w *world) leave(as *identity.Identity, name string, msg *run.Message) {
	w.t.Helper()
	at := store.Message("ctl", as.Name, name)
	data, err := as.Write(at, w.clock(), w.clock().Add(time.Hour), msg, w.ctl.Card)
	if err != nil {
		w.t.Fatal(err)
	}
	if _, err := w.owner.Write(ctx, at, bytes.NewReader(data), store.OnlyIfNew); err != nil {
		w.t.Fatal(err)
	}
}

const oneJob = `
	statechart: one-job
	initial: working
	states:
	  working:
	    job: { script: ./work.js, timeout: 1m }
	    on:
	      done: finished
	      failed: broken
	  finished: { end: done, output: "${states.working.output}" }
	  broken: { end: done, output: "${event.data.status}" }
`

// A message that does not carry the part its kind says it does is no
// message: it is deleted, and the pass goes on.
func TestMessageWithoutItsPartIsDropped(t *testing.T) {
	w := newWorld(t)
	id := w.submit(door, nil, map[string]any{"greeting": "x"})
	w.settle()
	for i, kind := range []string{run.KindResult, run.KindEmit, run.KindAnswer, run.KindEvent, run.KindStart, "nonsense"} {
		w.leave(w.c1, "20991231T000000.00000"+string(rune('0'+i))+"Z-bad", &run.Message{Kind: kind, Run: id})
	}
	w.settle()
	if got := w.list(store.Inbox("ctl")); len(got) != 0 {
		t.Fatalf("malformed messages were left in the inbox: %v", got)
	}
	if head := w.head(id); head.Status != run.Running || head.Step != 1 {
		t.Fatalf("a malformed message moved the run: %+v", head)
	}
}

// A result from a runner the job was not sent to is dropped, and the job's
// due time still ends the wait.
func TestWrongRunnersResultDoesNotCancelTheDueTime(t *testing.T) {
	w := newWorld(t)
	r1, r2 := w.party("r1", identity.Runner), w.party("r2", identity.Runner)
	w.enrol(r1, permission.Layer{}, []string{"main"})
	w.enrol(r2, permission.Layer{}, nil)
	id := w.submit(strings.Replace(oneJob, "timeout: 1m", "timeout: 1m, tags: [main]", 1), map[string]string{"work.js": "return 1"}, nil)
	w.settle()
	if jobs := w.list(store.Inbox("r1")); len(jobs) != 1 {
		t.Fatalf("the job was not sent to r1: %v", jobs)
	}
	// r2, which was sent no such job, writes a well-formed result for it.
	w.leave(r2, "20261010T120001.000000Z-forged", &run.Message{Kind: run.KindResult, Run: id,
		Result: &run.Result{Job: "working", Attempt: 1, Status: run.Done, Output: "forged"}})
	w.tick(2 * time.Minute)
	w.settle()
	head := w.head(id)
	last := w.latest(id)
	if head.Status != run.Done || last.State.Output != machine.StatusTimeout {
		t.Fatalf("after the due time the run is %s with %v", head.Status, last.State.Output)
	}
	// A cancel went to the runner the job was sent to.
	found := false
	for _, name := range w.list(store.Inbox("r1")) {
		found = found || strings.HasSuffix(name, ".cancel")
	}
	if !found {
		t.Fatal("no cancel was left for the runner whose job timed out")
	}
}

// A result that has arrived wins over its own due time, however late the
// controller is in looking.
func TestWaitingResultBeatsItsDueWake(t *testing.T) {
	w := newWorld(t)
	r1 := w.party("r1", identity.Runner)
	w.enrol(r1, permission.Layer{}, nil)
	id := w.submit(oneJob, map[string]string{"work.js": "return 1"}, nil)
	w.settle()
	w.leave(r1, "20261010T120030.000000Z-result", &run.Message{Kind: run.KindResult, Run: id,
		Result: &run.Result{Job: "working", Attempt: 1, Status: run.Done, Output: "in time"}})
	w.tick(time.Hour) // the controller looks an hour later: both are waiting
	w.settle()
	if last := w.latest(id); last.State.Status != run.Done || last.State.Output != "in time" {
		t.Fatalf("the run ended %s with %v", last.State.Status, last.State.Output)
	}
	if n := len(w.steps(id)); n != 2 {
		t.Fatalf("the record holds %d steps: a timeout was written beside the result", n)
	}
}

// A timer set again for the same moment as the one it replaces is still
// delivered.
func Test_controller_wake_set_again_survives_delete_of_used_one(t *testing.T) {
	w := newWorld(t)
	id := w.submit(`
		statechart: daily
		initial: waiting
		states:
		  waiting:
		    timers: { evening: "18:00" }
		    on:
		      evening: working
		      again: waiting
		  working: { end: done, output: fired }
	`, nil, nil)
	w.settle()
	// Leave the state and enter it again before its time: the timer is
	// cleared and set again for the very same moment.
	w.tick(time.Hour)
	if _, err := w.client.Send(ctx, w.to(id), "again", nil, 0); err != nil {
		t.Fatal(err)
	}
	w.settle()
	if head := w.head(id); head.Step != 2 || head.Timers != 1 {
		t.Fatalf("after entering again the head is %+v", head)
	}
	w.tick(6 * time.Hour) // past 18:00
	w.settle()
	if head := w.head(id); head.Status != run.Done {
		t.Fatalf("the timer set again was never delivered: %+v", head)
	}
	if left := w.wakes(); len(left) != 0 {
		t.Fatalf("wakes left behind: %v", left)
	}
}

// A timer cleared and set again in the step that set it keeps its wake, and
// is delivered.
func Test_controller_wake_set_again_in_one_step_survives(t *testing.T) {
	// A keyed chart whose first state enters itself again on the event that
	// starts the run: the start sets the timer, the event sets it again.
	t.Run("on the starting event", func(t *testing.T) {
		w := newWorld(t)
		router := w.rooms(map[string]string{"/t/room": `
			statechart: talk
			lifetime: keyed
			initial: open
			states:
			  open: { timers: { idle: 1h }, on: { said: open, idle: over } }
			  over: { end: done }
		`})
		w.say(router, "say", 1, "one")
		w.settle()
		id := w.runsOf("talk")[0]
		if n := len(w.wakes()); n != 1 {
			t.Fatalf("the run waits on its timer with %d wakes in the store", n)
		}
		w.tick(time.Hour)
		w.settle()
		if head := w.head(id); head.Status != run.Done {
			t.Fatalf("the timer was never delivered: %+v", head)
		}
	})
	// Two events taken in one step, each entering the state again.
	t.Run("twice in one step", func(t *testing.T) {
		w := newWorld(t)
		id := w.submit(`
			statechart: talk
			initial: open
			states:
			  open: { timers: { idle: 1h }, on: { said: open, idle: over } }
			  over: { end: done }
		`, nil, nil)
		w.settle()
		w.tick(10 * time.Minute)
		if _, err := w.client.Send(ctx, w.to(id), "said", "a", 0); err != nil {
			t.Fatal(err)
		}
		if _, err := w.client.Send(ctx, w.to(id), "said", "b", 0); err != nil {
			t.Fatal(err)
		}
		w.settle()
		if n := len(w.steps(id)); n != 2 {
			t.Fatalf("the two events were taken in %d steps, want one after the start", n-1)
		}
		if n := len(w.wakes()); n != 1 {
			t.Fatalf("the run waits on its timer with %d wakes in the store", n)
		}
		w.tick(time.Hour)
		w.settle()
		if head := w.head(id); head.Status != run.Done {
			t.Fatalf("the timer was never delivered: %+v", head)
		}
	})
}

// What a step refuses is answered only once the step's entry is the one
// that was written: the receipt follows the entry.
func Test_controller_loser_of_step_carries_out_winners_entry(t *testing.T) {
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
	c2 := w.party("c2", identity.Client)
	w.enrol(c2, permission.Layer{}, nil)
	other := w.clientOf(c2)
	first, _ := w.client.Reply(ctx, id, ticket, 42, 0)
	second, _ := other.Reply(ctx, id, ticket, 42, 0)
	w.mu.Lock()
	w.ops = nil
	w.mu.Unlock()
	w.settle()
	if r := w.sentReceipt(first); r == nil || !r.Taken {
		t.Fatalf("the first answer's receipt: %+v", r)
	}
	if r, _ := second.Receipt(ctx); r == nil || r.Taken || !strings.Contains(r.Refused, "already answered") {
		t.Fatalf("the second answer's receipt: %+v", r)
	}
	stepAt, receiptAt := -1, -1
	w.mu.Lock()
	for i, op := range w.ops {
		if op.Access != store.AccessAdd || !op.Done {
			continue
		}
		if strings.Contains(op.Name, "/steps/") && stepAt < 0 {
			stepAt = i
		}
		if strings.Contains(op.Name, "/receipts/c2/") {
			receiptAt = i
		}
	}
	w.mu.Unlock()
	if stepAt < 0 || receiptAt < stepAt {
		t.Fatalf("the refusal's receipt was written at %d, the step at %d", receiptAt, stepAt)
	}
}

// A client's event sent again after it was taken gets the same answer and
// no second step.
func TestEventSentTwiceIsTakenOnce(t *testing.T) {
	w := newWorld(t)
	id := w.submit(kept, nil, nil)
	w.settle()
	_, _ = w.client.Send(ctx, w.to(id), "tick", nil, 0)
	message := w.inboxed(w.c1)
	w.settle()
	if head := w.head(id); head.Step != 2 {
		t.Fatalf("the event was not taken: %+v", head)
	}
	// The very same message is written again.
	w.leave(w.c1, message, &run.Message{Kind: run.KindEvent, Run: id, Event: &machine.Event{Name: "tick"}})
	w.settle()
	if head := w.head(id); head.Step != 2 {
		t.Fatalf("the event sent again led to a second step: %+v", head)
	}
	if got := w.list(store.Inbox("ctl")); len(got) != 0 {
		t.Fatalf("the repeated message was left in the inbox: %v", got)
	}
}
