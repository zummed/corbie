package controller_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zummed/corbie/client"
	"github.com/zummed/corbie/machine"
	"github.com/zummed/corbie/run"
	"github.com/zummed/corbie/store"
)

// teller is the transient flow at /t/tell. Its first stage sends said to a
// chat at /t/room, and its second to /t/lost, where no singleton runs. Its
// output reads why the second failed.
const teller = `
	flow: tell
	allow: ["send:**"]
	stages:
	  tell: { job: { send: { to: { at: room, key: "chat:1" }, event: said, data: { text: hello } } } }
	  lost: { job: { send: { to: { at: lost }, event: said, data: { text: lost } } } }
	output: { told: true, lost: "${stages.lost.error}" }
`

// sentNamed gives the ask of a run's record that sends to an address for
// the job of a name.
func (w *world) sentNamed(id, job string) *run.Ask {
	w.t.Helper()
	for _, ask := range w.sentBy(id) {
		if ask.Name == job {
			return &ask
		}
	}
	w.t.Fatalf("the run %s sent nothing for the job %s", id, job)
	return nil
}

// failedBy gives the error of the failure a run took for a job, and the
// message it came in.
func (w *world) failedBy(id, job string) (text, source string) {
	w.t.Helper()
	for _, step := range w.steps(id) {
		for _, event := range step.Events {
			if event.Name == machine.Failed && event.From == job {
				data, _ := event.Data.(map[string]any)
				text, _ = data["error"].(string)
				return text, event.Source
			}
		}
	}
	return "", ""
}

// A send job ends done, with no output, once its event is written.
func Test_controller_send_job_is_done_once_written(t *testing.T) {
	w := newWorld(t)
	w.rooms(map[string]string{"/t/tell": teller})
	w.noted()
	id := w.startAt(w.client, "/t/tell", client.Start{})
	w.settle()
	if head := w.head(id); head.Status != run.Done {
		t.Fatalf("the flow is %s: %+v", head.Status, w.latest(id).State.Error)
	}
	rooms := w.runsOf("talk")
	if len(rooms) != 1 || !slices.Equal(w.told(rooms[0]), []string{"hello"}) {
		t.Fatalf("the rooms are %v", rooms)
	}
	sent := w.sentNamed(id, "tell")
	if sent.To != rooms[0] || sent.Undelivered {
		t.Fatalf("the record names the send %+v", sent)
	}
	done := false
	for _, step := range w.steps(id) {
		for _, event := range step.Events {
			if event.Name == machine.Done && event.Data == nil && event.From == "tell" {
				done = true
			}
		}
	}
	if !done {
		t.Fatal("the stage did not end done with no output")
	}
	// The event is written before the job's result.
	event, result := -1, -1
	for i, op := range w.noted() {
		switch {
		case op.Access != store.AccessAdd || !op.Done:
		case op.Name == store.Message("ctl", "ctl", sent.Message):
			event = i
		case op.Name == store.Message("ctl", "ctl", sent.Message+".done"):
			result = i
		}
	}
	if event < 0 || result < event {
		t.Fatalf("the event was written at %d and the result at %d", event, result)
	}
}

// A send job whose event is not delivered fails, with the reason, under
// the name of the event's message with .failed: nothing is written to the
// address.
func Test_controller_send_job_not_delivered_fails_with_the_reason(t *testing.T) {
	w := newWorld(t)
	w.rooms(map[string]string{"/t/tell": teller})
	id := w.startAt(w.client, "/t/tell", client.Start{})
	w.settle()
	lost := w.sentNamed(id, "lost")
	if !lost.Undelivered || lost.Text != "nothing is recorded at /t/lost" {
		t.Fatalf("the record names the lost send %+v", lost)
	}
	want := "the event said sent to /t/lost was not delivered: nothing is recorded at /t/lost"
	text, source := w.failedBy(id, "lost")
	if text != want || source != store.Message("ctl", "ctl", lost.Message+".failed") {
		t.Fatalf("the job failed with %q, from %s", text, source)
	}
	if output, _ := w.latest(id).State.Output.(map[string]any); output["lost"] != want {
		t.Fatalf("the flow's output is %v", w.latest(id).State.Output)
	}
}

// A send job whose event is too large to write fails, saying so, and
// nothing reaches the receiver: no run, and no file for the key.
func Test_controller_send_job_too_large_to_write_fails(t *testing.T) {
	w := newWorld(t)
	w.rooms(map[string]string{"/t/tell": `
		flow: tell
		allow: ["send:**"]
		stages:
		  big: { job: { send: { to: { at: room, key: "chat:1" }, event: said, data: { text: "${'x'.repeat(300000)}" } } } }
	`})
	id := w.startAt(w.client, "/t/tell", client.Start{})
	w.settle()
	last := w.latest(id)
	if head := w.head(id); head.Status != run.Failed || last.State.Error == nil ||
		!strings.Contains(last.State.Error.Error, "the event said sent to /t/room#chat:1 was not delivered: it is too large") {
		t.Fatalf("the flow is %s with %+v", head.Status, last.State.Error)
	}
	if rooms := w.runsOf("talk"); len(rooms) != 0 {
		t.Fatalf("the event started the rooms %v", rooms)
	}
	if entry := w.entry("/t/room", "chat:1"); entry != nil {
		t.Fatalf("the key's file is %+v", entry)
	}
}

// A flow's approve: [send:…] marks a send job to that location, which waits
// for its hook: the event is written once the hook says yes, and never when
// it says no.
func Test_controller_approve_send_holds_a_send_job(t *testing.T) {
	const tell = `
		flow: tell
		allow: ["send:**"]
		approve: ["send:/t/room"]
		hooks: { ask: { before: ./ask.js, when: "${job.approve}" } }
		stages:
		  tell: { job: { send: { to: { at: room, key: "chat:1" }, event: said, data: { text: hello } } } }
	`
	for _, approve := range []bool{true, false} {
		w := newWorld(t)
		r1 := w.newRunner()
		w.roomsWith(map[string]string{"/t/tell": tell}, map[string]string{"ask.js": "return input"})
		id := w.startAt(w.client, "/t/tell", client.Start{})
		w.settle()
		var holds int
		for _, step := range w.steps(id) {
			for _, ask := range step.Asks {
				if ask.Kind == run.AskHold && ask.Job.IsSend() {
					holds++
				}
			}
		}
		if holds != 1 || len(w.sentBy(id)) != 0 || len(w.runsOf("talk")) != 0 {
			t.Fatalf("the send job was held %d times and sent %v", holds, w.sentBy(id))
		}
		w.result(r1, id, "tell.ask", run.Result{Status: run.Done, Output: map[string]any{"ok": approve}})
		w.settle()
		rooms := w.runsOf("talk")
		if !approve {
			if head := w.head(id); len(w.sentBy(id)) != 0 || len(rooms) != 0 || head.Status != run.Failed {
				t.Fatalf("not approved, the job sent %v, reached %v and the flow is %s", w.sentBy(id), rooms, head.Status)
			}
			continue
		}
		if head := w.head(id); head.Status != run.Done {
			t.Fatalf("after the hook the flow is %s: %+v", head.Status, w.latest(id).State.Error)
		}
		if len(rooms) != 1 || !slices.Equal(w.told(rooms[0]), []string{"hello"}) {
			t.Fatalf("after the hook the rooms are %v", rooms)
		}
	}
}

// A send job that names no location declares nothing: with approve:
// [send:room] and allow: [send:room], its send to a client is not held, and
// it fails, not delivered.
func Test_controller_approve_send_holds_no_send_job_without_a_location(t *testing.T) {
	const tell = `
		flow: tell
		allow: ["send:room"]
		approve: ["send:room"]
		hooks: { ask: { before: ./ask.js, when: "${job.approve}" } }
		stages:
		  tell: { job: { send: { to: "${({ client: 'c2' })}", event: said, data: { text: hello } } } }
	`
	w := newWorld(t)
	w.roomsWith(map[string]string{"/t/tell": tell}, map[string]string{"ask.js": "return { ok: false }"})
	id := w.startAt(w.client, "/t/tell", client.Start{})
	w.settle()
	var sent []run.Ask
	for _, step := range w.steps(id) {
		for _, ask := range step.Asks {
			switch ask.Kind {
			case run.AskHold:
				t.Fatalf("the send to a client was held: %+v", ask.Job)
			case run.AskEvent:
				sent = append(sent, ask)
			}
		}
	}
	if head := w.head(id); head.Status != run.Failed || len(sent) != 1 || !sent[0].Undelivered {
		t.Fatalf("the flow is %s and sent %+v", head.Status, sent)
	}
}

// busy is a keyed chat that keeps what is said while it works, until it is
// told free.
const busy = `
	statechart: talk
	lifetime: keyed
	initial: open
	states:
	  open: { on: { said: working } }
	  working:
	    defer: [said]
	    on: { free: open }
`

// Events a cancelled chart kept under defer: are noted as undelivered in
// the record of each run that sent one.
func Test_controller_kept_events_of_a_cancelled_chart_are_noted(t *testing.T) {
	w := newWorld(t)
	sender := w.rooms(map[string]string{"/t/room": busy})
	for _, text := range []string{"one", "two", "three"} {
		w.say(sender, "say", 1, text)
		w.settle()
	}
	room := w.runsOf("talk")[0]
	if _, err := w.client.Cancel(ctx, room, 0); err != nil {
		t.Fatal(err)
	}
	w.settle()
	if head := w.head(room); head.Status != run.Cancelled {
		t.Fatalf("the chat is %s", head.Status)
	}
	var kept []string
	for _, note := range w.keyNotes(sender) {
		if strings.Contains(note, "was cancelled while it kept the event under defer:") {
			kept = append(kept, note)
		}
	}
	if len(kept) != 2 || !strings.Contains(kept[0], "the event said sent to the run "+room+" at /t/room") {
		t.Fatalf("the sender's record says %v", w.keyNotes(sender))
	}
}

// An event a parent sent down that its cancelled child chart kept is noted
// as undelivered in the parent's record.
func Test_controller_kept_events_a_parent_sent_are_noted_to_it(t *testing.T) {
	w := newWorld(t)
	id := w.submit(`
		statechart: parent
		initial: s
		states:
		  s:
		    job:
		      machine:
		        statechart: kid
		        initial: k
		        states:
		          k:
		            defer: [poke]
		            on: { go: j }
		          j: { on: { poke: j } }
		    on: { poke: { send: { to: s, event: poke } }, failed: t, done: t }
		  t: { on: { never: t } }
	`, nil, nil)
	w.settle()
	kid := w.below(id)
	if _, err := w.client.Send(ctx, w.to(id), "poke", nil, 0); err != nil {
		t.Fatal(err)
	}
	w.settle()
	if _, err := w.client.Cancel(ctx, kid, 0); err != nil {
		t.Fatal(err)
	}
	w.settle()
	if head := w.head(kid); head.Status != run.Cancelled {
		t.Fatalf("the child is %s", head.Status)
	}
	notes := w.keyNotes(id)
	if len(notes) != 1 || !strings.Contains(notes[0], "the event poke sent to the run "+kid) ||
		!strings.Contains(notes[0], "was cancelled while it kept the event under defer:") {
		t.Fatalf("the parent's record says %v", notes)
	}
}

// desk is a singleton that keeps rang while it works.
const desk = `
	statechart: desk
	lifetime: singleton
	initial: open
	states:
	  open: { on: { rang: working } }
	  working:
	    defer: [rang]
	    on: { free: open }
`

// A singleton whose file changed is cancelled and started again on the new
// file, and the events it kept are noted to their senders.
func Test_controller_restart_starts_a_singleton_again_and_notes_kept_events(t *testing.T) {
	w := newWorld(t)
	sender := w.rooms(map[string]string{"/t/desk": desk})
	old := w.runsOf("desk")[0]
	for range 3 {
		w.tell(sender, "ring", map[string]any{"at": "desk"})
		w.settle()
	}
	changed := strings.Replace(desk, "initial: open", "title: changed\n\tinitial: open", 1)
	r := w.submitTree(w.client, w.tree("/t", "/srv/t", map[string]string{"/t/router": router, "/t/room": talk, "/t/desk": changed}, nil))
	var did run.Recorded
	for _, done := range r.Tree.Locations {
		if done.Location == "/t/desk" {
			did = done
		}
	}
	if did.What != "restarted" || !slices.Equal(r.Tree.Cancelled, []string{old}) {
		t.Fatalf("the submit did %+v, cancelling %v", did, r.Tree.Cancelled)
	}
	w.settle()
	if runs := w.at("/t/desk"); runs[old] != run.Cancelled || runs[did.Run] != run.Running || w.latest(did.Run).State.Title != "changed" {
		t.Fatalf("the runs at /t/desk are %v", runs)
	}
	var kept []string
	for _, note := range w.keyNotes(sender) {
		if strings.Contains(note, "kept the event under defer:") {
			kept = append(kept, note)
		}
	}
	if len(kept) != 2 {
		t.Fatalf("the sender's record says %v", w.keyNotes(sender))
	}
}

// pokedAfterEnd runs the flow at /t/poke, whose send job gives said to the
// busy chat for chat:1, which keeps it; once the flow has ended, the chat
// is cancelled. It gives the flow's run.
func (w *world) pokedAfterEnd() string {
	w.t.Helper()
	sender := w.rooms(map[string]string{
		"/t/room": busy,
		"/t/poke": `
			flow: poke
			allow: ["send:**"]
			stages:
			  poke: { job: { send: { to: { at: room, key: "chat:1" }, event: said, data: { text: hi } } } }
		`,
	})
	w.say(sender, "say", 1, "one")
	w.settle()
	id := w.startAt(w.client, "/t/poke", client.Start{})
	w.settle()
	if head := w.head(id); head.Status != run.Done {
		w.t.Fatalf("the flow is %s", head.Status)
	}
	if _, err := w.client.Cancel(ctx, w.runsOf("talk")[0], 0); err != nil {
		w.t.Fatal(err)
	}
	w.settle()
	return id
}

// A send job's event that the receiver kept and did not take is noted in
// the flow's record, though the flow ended once the event was written: the
// note is written after its end, and the flow stays done.
func Test_controller_undelivered_note_reaches_an_ended_sender(t *testing.T) {
	w := newWorld(t)
	id := w.pokedAfterEnd()
	if head := w.head(id); head.Status != run.Done {
		t.Fatalf("the flow is %s", head.Status)
	}
	notes := w.keyNotes(id)
	if len(notes) != 1 || !strings.Contains(notes[0], "the event said sent to the run ") || !strings.Contains(notes[0], "kept the event under defer:") {
		t.Fatalf("the ended flow's record says %v", notes)
	}
	steps := w.steps(id)
	if last := steps[len(steps)-1]; last.State.Status != run.Done {
		t.Fatalf("the note's step left the flow %s", last.State.Status)
	}
}

// An ended run whose record has a note after its end takes what arrives
// later as any ended run does: a cancel and an event are refused, a second
// note is written after the first, and the head follows the latest step.
func Test_controller_ended_run_with_a_note_takes_what_comes_later(t *testing.T) {
	w := newWorld(t)
	id := w.pokedAfterEnd()
	if notes := w.keyNotes(id); len(notes) != 1 {
		t.Fatalf("the ended flow's record says %v", notes)
	}
	if _, err := w.client.Cancel(ctx, id, 0); err != nil {
		t.Fatal(err)
	}
	w.settle()
	w.put(w.ctl, "second.note", &run.Message{Kind: run.KindNote, Run: id, From: id, Note: "a second note"}, w.ctl.Card, time.Time{})
	w.settle()
	if _, err := w.client.Send(ctx, machine.Address{Run: id}, "late", nil, 0); err != nil {
		t.Fatal(err)
	}
	w.settle()
	// The same note written again, as a carry-out done again writes it once
	// the run has taken and deleted the first, is recorded once.
	w.put(w.ctl, "second.note", &run.Message{Kind: run.KindNote, Run: id, From: id, Note: "a second note"}, w.ctl.Card, time.Time{})
	w.settle()
	notes := w.keyNotes(id)
	if len(notes) != 2 || notes[1] != "a second note" {
		t.Fatalf("the ended flow's record says %v", notes)
	}
	steps := w.steps(id)
	last := steps[len(steps)-1]
	if head := w.head(id); head.Status != run.Done || head.Step != last.Number || last.State.Status != run.Done {
		t.Fatalf("the head is at step %d and %s; the latest step is %d and %s", head.Step, head.Status, last.Number, last.State.Status)
	}
}

// A hook reads a held call or send job as what it is: the location a call
// starts, or where a send goes, its event and its data.
func Test_controller_hook_reads_a_held_call_or_send(t *testing.T) {
	const tell = `
		flow: tell
		allow: ["send:**"]
		approve: ["send:**"]
		hooks: { ask: { before: ./ask.js, when: "${job.approve}" } }
		stages:
		  c: { job: { call: lookup, input: { n: 5 } } }
		  s: { job: { send: { to: { at: room, key: "chat:1" }, event: said, data: { text: hello } } } }
	`
	w := newWorld(t)
	r1 := w.newRunner()
	w.roomsWith(map[string]string{"/t/tell": tell, "/t/lookup": lookup}, map[string]string{"ask.js": "return input"})
	w.startAt(w.client, "/t/tell", client.Start{})
	w.settle()
	got := map[string]map[string]any{}
	for _, msg := range w.inboxOf(r1) {
		if in, _ := msg.Job.Input.(map[string]any); in["job"] != nil {
			j := in["job"].(map[string]any)
			got[j["name"].(string)] = j
		}
	}
	send, _ := got["s"]["send"].(map[string]any)
	to, _ := send["to"].(map[string]any)
	if got["c"]["call"] != "/t/lookup" || got["c"]["script"] != nil || to["at"] != "/t/room" || to["key"] != "chat:1" || send["event"] != "said" || got["s"]["script"] != nil {
		t.Fatalf("the hooks read %v", got)
	}
}

// A run's list of what it used holds send: and the location of each send
// job, call and send action it made, and not that of a send job a hook
// refused.
func Test_permission_a_send_is_among_what_a_run_used(t *testing.T) {
	const caller = `
		flow: caller
		allow: ["send:**"]
		stages:
		  look: { job: { call: nowhere } }
	`
	const held = `
		flow: held
		allow: ["send:**"]
		approve: ["send:/t/room"]
		hooks: { ask: { before: ./ask.js, when: "${job.approve}" } }
		stages:
		  tell: { job: { send: { to: { at: room, key: "chat:1" }, event: said, data: { text: hello } } } }
	`
	w := newWorld(t)
	r1 := w.newRunner()
	router := w.roomsWith(map[string]string{"/t/tell": teller, "/t/caller": caller, "/t/held": held}, map[string]string{"ask.js": "return input"})
	used := func(id string) []string {
		w.settle()
		return w.latest(id).State.Used
	}
	if got := used(router); len(got) != 0 {
		t.Errorf("a router that sent nothing used %v", got)
	}
	w.say(router, "say", 1, "hello")
	if got := used(router); !slices.Equal(got, []string{"send:/t/room"}) {
		t.Errorf("a send action: the run used %v", got)
	}
	if got := used(w.startAt(w.client, "/t/tell", client.Start{})); !slices.Equal(got, []string{"send:/t/lost", "send:/t/room"}) {
		t.Errorf("two send jobs: the run used %v", got)
	}
	if got := used(w.startAt(w.client, "/t/caller", client.Start{})); !slices.Equal(got, []string{"send:/t/nowhere"}) {
		t.Errorf("a call: the run used %v", got)
	}
	id := w.startAt(w.client, "/t/held", client.Start{})
	w.settle()
	w.result(r1, id, "tell.ask", run.Result{Status: run.Done, Output: map[string]any{"ok": false}})
	if got := used(id); len(got) != 0 {
		t.Errorf("a send job its hook refused: the run used %v", got)
	}
}
