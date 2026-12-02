package statechart

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zummed/corbie/machine"
)

var entered = time.Date(2026, 10, 13, 17, 0, 0, 0, time.UTC) // a Tuesday

// chart is a chart under test, stepped by hand.
type chart struct {
	t     *testing.T
	def   *machine.Definition
	state jsontext.Value
	step  int
	at    time.Time
	input map[string]any
	out   *machine.StepOut // the latest step's
}

func parse(t *testing.T, src string) (*machine.Definition, error) {
	draft, err := machine.Parse([]byte(strings.ReplaceAll(src, "\t", "  ")), func(path string) ([]byte, error) {
		return []byte("return 1"), nil
	})
	if err != nil {
		return nil, err
	}
	return draft.Definition, nil
}

func newChart(t *testing.T, src string) *chart {
	t.Helper()
	def, err := parse(t, src)
	if err != nil {
		t.Fatalf("the chart does not pass:\n%v", err)
	}
	return &chart{t: t, def: def, at: entered}
}

// give takes one step with the events and tells what the chart asked for,
// one word for each request.
func (c *chart) give(events ...machine.Event) []string {
	c.t.Helper()
	c.step++
	input := c.input
	if input == nil {
		input = map[string]any{"n": 1.0}
	}
	out, err := chartType{}.Step(&machine.StepIn{Definition: c.def, State: c.state, Events: events,
		Input: input, Time: c.at, Seed: []byte(fmt.Sprint("seed", c.step))})
	if err != nil {
		c.t.Fatal(err)
	}
	c.state, _ = json.Marshal(out.State)
	c.out = out
	var told []string
	for _, r := range out.Requests {
		switch {
		case r.Job != nil:
			told = append(told, "job "+r.Job.Name)
		case r.Cancel != "":
			told = append(told, "cancel "+r.Cancel)
		case r.Send != nil && r.Send.At != nil:
			told = append(told, fmt.Sprintf("send %s to %s", r.Send.Event, addressText(r.Send.At)))
		case r.Send != nil:
			told = append(told, fmt.Sprintf("send %s to %s", r.Send.Event, r.Send.To))
		case r.Timer != nil:
			told = append(told, "timer "+r.Timer.Name)
		case r.Clear != "":
			told = append(told, "clear "+r.Clear)
		case r.Ticket != nil:
			told = append(told, "ticket "+r.Ticket.ID)
		case r.Drop != "":
			told = append(told, "drop "+r.Drop)
		case r.End != nil && r.End.Error != nil:
			told = append(told, "fail")
		case r.End != nil:
			told = append(told, fmt.Sprintf("end %v", r.End.Output))
		}
	}
	for _, i := range out.Ignored {
		told = append(told, "ignored "+events[i].Name)
	}
	return told
}

// kept gives the names of the events the chart keeps.
func (c *chart) kept() []string {
	var st state
	if err := json.Unmarshal(c.state, &st); err != nil {
		c.t.Fatal(err)
	}
	var names []string
	for _, e := range st.Kept {
		names = append(names, e.Name)
	}
	return names
}

// input gives the input of the job of a name the latest step asked for.
func (c *chart) jobInput(name string) any {
	c.t.Helper()
	for _, r := range c.out.Requests {
		if r.Job != nil && r.Job.Name == name {
			return r.Job.Input
		}
	}
	c.t.Fatalf("the latest step asked for no job named %q", name)
	return nil
}

func (c *chart) active() []string {
	var st state
	if err := json.Unmarshal(c.state, &st); err != nil {
		c.t.Fatal(err)
	}
	return st.Active
}

func (c *chart) want(got []string, want ...string) {
	c.t.Helper()
	if len(got) == 0 && len(want) == 0 {
		return
	}
	if !reflect.DeepEqual(got, want) {
		c.t.Fatalf("the chart asked for\n  %q\nwant\n  %q", got, want)
	}
}

func start() machine.Event { return machine.Event{Name: machine.Start} }
func done(job string, v any) machine.Event {
	return machine.Event{Name: machine.Done, From: job, Data: v}
}
func failed(job string) machine.Event {
	return machine.Event{Name: machine.Failed, From: job, Data: map[string]any{"status": "error", "error": "it broke"}}
}

const nested = `
statechart: nested
initial: outer
states:
	outer:
		initial: inner
		timers: { too_long: 10m }
		on:
		  done: finished
		  failed: recovering
		  too_long: gave_up
		states:
			inner:
				job: ./work.js
				on:
				  done: inner_final
				  deeper: second
			second:
				job: ./work.js
			inner_final: { end: done, output: "${states.inner.output}" }
	recovering:
		job: ./work.js
		on: { done: finished }
	finished: { end: done, output: { from: "${event.from}", was: "${event.data}" } }
	gave_up: { end: failed, output: late }
`

func Test_statechart_finishes_innermost_first_and_once(t *testing.T) {
	c := newChart(t, nested)
	c.want(c.give(start()), "timer too_long.outer", "job inner")
	// The job's finish enters the final state inside, which finishes the
	// holder, whose done: ends the chart: each once, innermost first.
	c.want(c.give(done("inner", 7.0)), "cancel inner", "clear too_long.outer", "end map[from:outer was:7]")
}

func Test_statechart_move_inward_keeps_holder(t *testing.T) {
	moved := strings.Replace(nested, "\n\t\t\t\t  deeper: second", "", 1)
	c := newChart(t, moved)
	def, err := parse(t, strings.Replace(moved, "failed: recovering", "failed: recovering\n\t\t  deeper: second", 1))
	if err != nil {
		t.Fatal(err)
	}
	c.def = def
	c.give(start())
	// A move from the holder's rule to a state inside it leaves what was
	// active inside and does not leave the holder: its timer stands.
	c.want(c.give(machine.Event{Name: "deeper"}), "cancel inner", "job second")
	if got := c.active(); !reflect.DeepEqual(got, []string{"outer", "second"}) {
		t.Fatalf("the chart is in %v", got)
	}
}

func TestFailureOfferedOutward(t *testing.T) {
	c := newChart(t, nested)
	c.give(start())
	// inner has no failed: rule; the state that holds it does.
	c.want(c.give(failed("inner")), "cancel inner", "clear too_long.outer", "job recovering")
	// A failure nobody takes fails the chart.
	c.want(c.give(failed("recovering")), "fail")
}

func Test_statechart_failed_final_fails_chart_from_any_depth(t *testing.T) {
	c := newChart(t, `
statechart: deep
initial: a
states:
	a:
		initial: b
		on: { done: fine }
		states:
			b:
				initial: c
				states:
					c: { on: { next: bad } }
					bad: { end: failed, output: { why: deep } }
	fine: { end: done }
`)
	c.give(start())
	c.want(c.give(machine.Event{Name: "next"}), "fail")
}

func Test_statechart_sends_in_one_move_go_in_fixed_order(t *testing.T) {
	c := newChart(t, `
statechart: order
initial: a
states:
	a:
		initial: a1
		exit: { send: { to: parent, event: leave_a } }
		states:
			a1:
				exit: { send: [{ to: parent, event: leave_a1 }, { to: parent, event: leave_a1_again }] }
				on: { next: { go: b1, send: { to: parent, event: moving } } }
	b:
		initial: b1
		entry: { send: { to: parent, event: enter_b } }
		states:
			b1:
				entry: { send: { to: parent, event: enter_b1 } }
`)
	c.give(start())
	c.want(c.give(machine.Event{Name: "next"}),
		"send leave_a1 to parent", "send leave_a1_again to parent", "send leave_a to parent",
		"send moving to parent", "send enter_b to parent", "send enter_b1 to parent")
}

func Test_statechart_entry_send_reads_own_ticket(t *testing.T) {
	c := newChart(t, `
statechart: tickets
initial: outer
states:
	outer:
		ticket: withdraw
		initial: inner
		entry: { send: { to: parent, event: outer_ticket, data: "${tickets.withdraw}" } }
		on: { withdraw: outer_done }
		states:
			inner:
				ticket: answer
				entry: { send: { to: parent, event: inner_ticket, data: "${tickets.answer}" } }
				on: { answer: inner_done }
			inner_done: { end: done }
	outer_done: { end: done, output: outer }
`)
	c.step++
	out, err := chartType{}.Step(&machine.StepIn{Definition: c.def, Events: []machine.Event{start()}, Time: entered, Seed: []byte("s")})
	if err != nil {
		t.Fatal(err)
	}
	c.state, _ = json.Marshal(out.State)
	tickets := map[string]string{}
	sent := map[string]string{}
	for _, r := range out.Requests {
		if r.Ticket != nil {
			tickets[r.Ticket.ID] = r.Ticket.Value
		}
		if r.Send != nil {
			sent[r.Send.Event], _ = r.Send.Data.(string)
		}
	}
	// Each state has its own ticket, which exists before its entry send
	// reads it.
	if tickets["outer"] == "" || tickets["inner"] == "" || tickets["outer"] == tickets["inner"] ||
		sent["outer_ticket"] != tickets["outer"] || sent["inner_ticket"] != tickets["inner"] {
		t.Fatalf("tickets %v, sent %v", tickets, sent)
	}
	// The outer state's answer is offered to the outer state.
	c.want(c.give(machine.Event{Name: "withdraw", From: "outer", Data: true, Answer: true}), "drop inner", "drop outer", "end outer")
}

// An event with a ticket's name is taken only as that ticket's answer, and
// one with a timer's name only as the timer being due: the same name from
// the client, the parent, or the state's own job, which has the state's
// name, finds no rule.
func TestEventWithATicketsOrATimersNameIsOnlyItsOwn(t *testing.T) {
	c := newChart(t, `
statechart: one_way
initial: waiting
states:
	waiting:
		ticket: verdict
		timers: { too_long: 1h }
		job: ./work.js
		on: { verdict: decided, too_long: decided }
	decided: { end: done }
`)
	c.give(start())
	for _, from := range []string{"client", "parent", "waiting"} {
		c.want(c.give(machine.Event{Name: "verdict", From: from, Data: true}), "ignored verdict")
		c.want(c.give(machine.Event{Name: "too_long", From: from, Data: true}), "ignored too_long")
	}
	c.want(c.give(machine.Event{Name: "verdict", From: "waiting", Data: true, Answer: true}),
		"cancel waiting", "clear too_long.waiting", "drop waiting", "end <nil>")
}

func TestSeveralNamedJobs(t *testing.T) {
	c := newChart(t, `
statechart: both
initial: working
states:
	working:
		jobs:
			left: ./work.js
			right: ./work.js
		on:
		  done: finished
		  failed: broken
	finished: { end: done, output: "${states.working.output}" }
	broken: { end: done, output: "${event.from}" }
`)
	c.want(c.give(start()), "job left", "job right")
	// Done when all of them are done; the output is each one's by name.
	c.want(c.give(done("right", "r")))
	c.want(c.give(done("left", "l")), "cancel left", "cancel right", "end map[left:l right:r]")

	// Failed as soon as one fails; the others are cancelled as the state
	// is left.
	c = newChart(t, `
statechart: both
initial: working
states:
	working:
		jobs:
			left: ./work.js
			right: ./work.js
		on: { failed: broken }
	broken: { end: done, output: "${event.from}" }
`)
	c.give(start())
	c.want(c.give(failed("left")), "cancel left", "cancel right", "end left")
}

func Test_statechart_event_not_offered_to_reentered_state(t *testing.T) {
	c := newChart(t, `
statechart: loop
initial: working
states:
	working:
		job: ./work.js
		on:
		  done:
		    - { go: finished, when: "${event.data >= 3}" }
		    - working
	finished: { end: done, output: "${states.working.output}" }
`)
	c.want(c.give(start()), "job working")
	// Two results arrive in one step: the first leaves the state and
	// enters it again, and the second, which was for the job that was
	// cancelled, is not given to the new one.
	c.want(c.give(done("working", 1.0), done("working", 5.0)), "cancel working", "job working")
	c.want(c.give(done("working", 3.0)), "cancel working", "end 3")
}

func TestChainThatDoesNotComeToRestFailsTheChart(t *testing.T) {
	c := newChart(t, `
statechart: spinning
initial: a
states:
	a:
		on: { done: a }
		states:
			only: { end: done }
`)
	c.want(c.give(start()), "fail")
}

func TestEventsNobodyTakes(t *testing.T) {
	c := newChart(t, nested)
	c.give(start())
	c.want(c.give(machine.Event{Name: "unknown", From: "client"}), "ignored unknown")
}

func refused(t *testing.T, src, want string) {
	t.Helper()
	_, err := parse(t, src)
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("want a refusal holding %q, got: %v", want, err)
	}
}

func TestChartsRefused(t *testing.T) {
	head := "statechart: bad\n"
	refused(t, head+"states:\n\ta: { end: done }\n\tb: { end: done }\n", "initial has to name")
	refused(t, head+"initial: a\nstates:\n\ta: { states: { x: { end: done } }, on: { done: b } }\n\tb: { states: { x: { end: done } } }\n", "two states named")
	refused(t, head+"initial: a\nstates:\n\ta: { job: ./w.js, states: { x: { end: done } } }\n", "has no job of its own")
	refused(t, head+"initial: a\nstates:\n\ta: { job: ./w.js, jobs: { p: ./w.js } }\n", "not both")
	refused(t, head+"initial: a\nstates:\n\ta: { on: { next: nowhere } }\n", "no state named")
	refused(t, head+"initial: a\nstates:\n\ta: { set: { x: 1 } }\n", "not a field that belongs here")
	refused(t, head+"initial: a\nstates:\n\ta: { entry: { send: { to: sibling, event: x } } }\n", "is not the parent or a child")
	refused(t, head+"initial: a\nstates:\n\ta: { job: ./w.js, entry: { send: { to: a, event: x } } }\n", "runs a script")
	refused(t, head+"initial: a\nstates:\n\ta: { job: { machine: { statechart: kid, states: { k: { end: done } } } }, exit: { send: { to: a, event: bye } } }\n", "on leaving a state cannot go to that state's own child")
	refused(t, head+"initial: a\nstates:\n\ta: { on: { next: { go: a, when: '${nothing.here}' } } }\n", `reads "nothing"`)
	refused(t, head+"initial: a\nstates:\n\ta: { end: finished }\n", "ends as done or as failed")
	refused(t, head+"initial: a\nstates:\n\ta: { end: done, on: { x: a } }\n", "a final state only ends")
	refused(t, head+"initial: a\nstates:\n\ta: { output: 1, job: ./a.js }\n", "only a final state or a state with no job gives an output")
	refused(t, head+"initial: a\nstates:\n\ta: { output: 1, initial: b, states: { b: { end: done } } }\n", "only a final state or a state with no job gives an output")
	refused(t, head+"initial: a\nstates:\n\ta: { on: { timer: a } }\n", "cannot be named under on")
	refused(t, head+"initial: a\nstates:\n\ta: { ticket: x, on: { x: b } }\n\tb: { ticket: x, on: { x: a } }\n", "a ticket's name is used once")
	refused(t, head+"initial: a\nstates:\n\ta: { on: { x: b } }\n\tb: { ticket: x, on: { x: a } }\n", `the state "a" can never receive "x". "x" is the ticket of the state "b"`)
	refused(t, head+"initial: a\nstates:\n\ta: { on: { t: b } }\n\tb: { timers: { t: 1h }, on: { t: a } }\n", `the state "a" can never receive "t". "t" is a timer of the state "b"`)
	refused(t, head+"initial: a\nstates:\n\ta: { job: ./w.js, defer: [done], on: { done: a } }\n", `"done" cannot be deferred`)
	refused(t, head+"initial: a\nstates:\n\ta: { job: ./w.js, defer: [x], on: { done: b } }\n\tb: { ticket: x, on: { x: a } }\n", `"x" cannot be deferred`)
	refused(t, head+"initial: a\nstates:\n\ta: { job: ./w.js, defer: [t], on: { done: b } }\n\tb: { timers: { t: 1h }, on: { t: a } }\n", `"t" cannot be deferred`)
	refused(t, head+"initial: a\nstates:\n\ta: { job: ./w.js, defer: ['${input.x}'], on: { done: a } }\n", "cannot be deferred")
	refused(t, head+"initial: a\nstates:\n\ta: { job: ./w.js, defer: [said], on: { done: a } }\n", `no state has a rule for "said"`)
	refused(t, head+"initial: a\nstates:\n\ta: { on: { said: b } }\n\tb: { end: done, defer: [said] }\n", "a final state only ends")
}

const chat = `
statechart: chat
initial: idle
states:
	idle:
		on: { said: answering }
	answering:
		job: { script: ./answer.js, input: { text: "${event.data}" } }
		defer: [said]
		on: { done: idle }
`

func said(text string) machine.Event {
	return machine.Event{Name: "said", Data: text, Sender: &machine.Address{Client: "panel"}}
}

func Test_statechart_kept_events_go_before_later_ones(t *testing.T) {
	c := newChart(t, chat)
	c.give(start())
	c.want(c.give(said("a")), "job answering")
	c.want(c.give(said("b")))
	c.want(c.kept(), "said")
	// The answer to a and c arrive in one step: b is answered first, and c
	// is kept behind it.
	c.want(c.give(done("answering", nil), said("c")), "cancel answering", "job answering")
	if got := c.jobInput("answering"); !reflect.DeepEqual(got, map[string]any{"text": "b"}) {
		t.Fatalf("the second answer is to %v, want b", got)
	}
	c.want(c.kept(), "said")
	c.want(c.give(done("answering", nil)), "cancel answering", "job answering")
	if got := c.jobInput("answering"); !reflect.DeepEqual(got, map[string]any{"text": "c"}) {
		t.Fatalf("the third answer is to %v, want c", got)
	}
	c.want(c.give(done("answering", nil)), "cancel answering")
	c.want(c.kept())
	c.want(c.active(), "idle")
}

func TestKeptEventOfAnotherNameGoesAhead(t *testing.T) {
	c := newChart(t, `
statechart: worker
initial: ready
states:
	ready:
		on: { work: busy }
	busy:
		job: ./work.js
		defer: [work, stop]
		on: { done: holding }
	holding:
		job: ./work.js
		defer: [work]
		on:
		  stop: { send: { to: parent, event: stopping } }
		  done: ready
`)
	c.give(start())
	c.give(machine.Event{Name: "work", From: "client"})
	c.want(c.give(machine.Event{Name: "work", From: "client"}, machine.Event{Name: "stop", From: "client"}))
	c.want(c.kept(), "work", "stop")
	// holding defers work and not stop: stop is offered and work stays.
	c.want(c.give(done("busy", nil)), "cancel busy", "job holding", "send stopping to parent")
	c.want(c.kept(), "work")
	c.want(c.give(done("holding", nil)), "cancel holding", "job busy")
	c.want(c.kept())
}

func TestKeptEventNoRuleTakesIsDropped(t *testing.T) {
	c := newChart(t, `
statechart: worker
initial: ready
states:
	ready:
		on: { work: busy }
	busy:
		job: ./work.js
		defer: [extra]
		on: { done: ready }
	elsewhere:
		on: { extra: ready }
`)
	c.give(start())
	c.give(machine.Event{Name: "work", From: "client"})
	c.want(c.give(machine.Event{Name: "extra", From: "client"}))
	c.want(c.kept(), "extra")
	c.want(c.give(done("busy", nil)), "cancel busy")
	c.want(c.kept())
	c.want(c.active(), "ready")
	// The step says which event it dropped, so a call among them is failed.
	if len(c.out.Dropped) != 1 || c.out.Dropped[0].Name != "extra" {
		t.Fatalf("the step dropped %v, want extra", c.out.Dropped)
	}
}

// Kept events are offered in the step in which the last state keeping them
// is left, so a state entered in that step is given one before its own job's
// result or its own timer.
func Test_statechart_kept_event_goes_before_the_entered_states_job_and_timer(t *testing.T) {
	c := newChart(t, `
statechart: worker
initial: busy
states:
	busy:
		job: ./work.js
		defer: [work]
		on: { done: ready }
	ready:
		job: ./work.js
		timers: { wait: 1m }
		on: { work: taken, done: finished, wait: finished }
	taken: { end: done, output: work }
	finished: { end: done, output: ready }
`)
	c.give(start())
	c.want(c.give(machine.Event{Name: "work", From: "client"}))
	c.want(c.kept(), "work")
	c.want(c.give(done("busy", nil)), "cancel busy", "timer wait.ready", "job ready", "cancel ready", "clear wait.ready", "end work")
}

func TestHoldersRuleIsTakenBeforeADefer(t *testing.T) {
	c := newChart(t, `
statechart: nested
initial: outer
states:
	outer:
		on: { said: other }
		states:
			answering:
				job: ./work.js
				defer: [said]
	other:
		job: ./work.js
`)
	c.give(start())
	c.want(c.give(said("a")), "cancel answering", "job other")
	c.want(c.kept())
}

func Test_statechart_kept_events_are_bounded(t *testing.T) {
	c := newChart(t, chat)
	c.give(start())
	c.give(said("first"))
	var events []machine.Event
	for i := range maxKept + 1 {
		events = append(events, said(fmt.Sprint(i)))
	}
	c.want(c.give(events...), "ignored said")
	if !slices.Equal(c.out.Ignored, []int{maxKept}) || len(c.kept()) != maxKept {
		t.Fatalf("ignored %v and kept %d; want the last ignored and %d kept", c.out.Ignored, len(c.kept()), maxKept)
	}
}

func TestChainLimitIsForOneEvent(t *testing.T) {
	c := newChart(t, `
statechart: flipping
initial: a
states:
	a: { on: { flip: b } }
	b: { on: { flip: a } }
`)
	c.give(start())
	var events []machine.Event
	for range maxMoves + 1 {
		events = append(events, machine.Event{Name: "flip", From: "client"})
	}
	c.want(c.give(events...))
	c.want(c.active(), "b")
}

func Test_statechart_timers_refused(t *testing.T) {
	head := "statechart: bad\ninitial: a\nstates:\n\tb: { end: done }\n\ta:\n"
	refused(t, head+"\t\ttimers: { late: \"25:00\" }\n\t\ton: { late: b }\n", "not a length of time or a time of day")
	refused(t, head+"\t\ttimers: { late: 1h }\n", "nothing goes anywhere when the timer is due")
	refused(t, head+"\t\ttimers: { done: 1h }\n\t\ton: { done: b }\n", `cannot be named "done"`)
	refused(t, head+"\t\tticket: late\n\t\ttimers: { late: 1h }\n\t\ton: { late: b }\n", `"late" is the name of the ticket of the state "a", and a timer cannot take a ticket's name`)
	refused(t, head+"\t\ttimers: { late: 1h }\n\t\ton: { late: b }\n\tc: { ticket: late, on: { late: a } }\n", `"late" is the name of the ticket of the state "c", and a timer cannot take a ticket's name`)
}

func Test_statechart_zone_named_and_local_refused(t *testing.T) {
	if _, err := parseAt("09:00 Europe/London"); err != nil {
		t.Fatal(err)
	}
	if _, err := parseAt("09:00 Local"); err == nil {
		t.Fatal("a zone that means wherever the controller runs was taken")
	}
	if _, err := parseAt("09:00 Nowhere/Atall"); err == nil {
		t.Fatal("a zone that does not exist was taken")
	}
}

// A timer's time may come from input. It is filled in when the state is
// entered, and a filled time that is not a length of time or a time of day
// fails the chart.
func TestTimerTimeComesFromInput(t *testing.T) {
	const src = `
statechart: reminder
initial: waiting
states:
	waiting:
		timers: { t: "${input.due}", z: "${input.due} Europe/London" }
		on: { t: done, z: done }
	done: { end: done }
`
	c := newChart(t, src)
	c.input = map[string]any{"due": "18:00"}
	c.give(start())
	if at, _ := c.timer("t.waiting"); !at.Equal(time.Date(2026, 10, 13, 18, 0, 0, 0, time.UTC)) {
		t.Fatalf("18:00 from input is due %v", at)
	}
	if at, _ := c.timer("z.waiting"); !at.Equal(time.Date(2026, 10, 14, 17, 0, 0, 0, time.UTC)) {
		t.Fatalf("18:00 London from input, entered at 18:00 London, is due %v", at)
	}
	_, err := chartType{}.Step(&machine.StepIn{Definition: c.def, Events: []machine.Event{start()},
		Input: map[string]any{"due": "soon"}, Time: entered, Seed: []byte("seed")})
	if err == nil || !strings.Contains(err.Error(), "states.waiting.timers.t: ") || !strings.Contains(err.Error(), "not a length of time") {
		t.Fatalf("want the chart to fail naming the timer, got: %v", err)
	}
	refused(t, strings.Replace(src, "${input.due}", "${nothing.here}", 1), `reads "nothing"`)
}

func due(t *testing.T, at string, from time.Time) time.Time {
	t.Helper()
	w, err := parseAt(at)
	if err != nil {
		t.Fatal(err)
	}
	return w.next(from)
}

func TestTimeOfDay(t *testing.T) {
	day := func(d, h, m int) time.Time { return time.Date(2026, 10, d, h, m, 0, 0, time.UTC) }
	// A length of time counts from entry.
	if got := due(t, "48h", entered); !got.Equal(entered.Add(48 * time.Hour)) {
		t.Fatalf("48h is due %v", got)
	}
	// A time of day is due at its next occurrence after entry.
	if got := due(t, "18:00", day(13, 17, 0)); !got.Equal(day(13, 18, 0)) {
		t.Fatalf("18:00 entered at 17:00 is due %v", got)
	}
	if got := due(t, "18:00", day(13, 19, 0)); !got.Equal(day(14, 18, 0)) {
		t.Fatalf("18:00 entered at 19:00 is due %v", got)
	}
	// A weekday: entered on a Tuesday, Monday at 09:00 is the following Monday.
	if got := due(t, "mon 09:00", day(13, 17, 0)); !got.Equal(day(19, 9, 0)) {
		t.Fatalf("Monday 09:00 entered on a Tuesday is due %v", got)
	}
	// A zone: 09:00 in London in July is 08:00 UTC.
	july := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	if got := due(t, "09:00 Europe/London", july); !got.Equal(july.Add(8 * time.Hour)) {
		t.Fatalf("09:00 London in July is due %v", got)
	}
}

// timer gives when a timer the chart holds is due, and the event that
// arrives then.
func (c *chart) timer(name string) (time.Time, machine.Event) {
	c.t.Helper()
	var st state
	if err := json.Unmarshal(c.state, &st); err != nil {
		c.t.Fatal(err)
	}
	at, ok := st.Timers[name]
	if !ok {
		c.t.Fatalf("the chart holds no timer %s", name)
	}
	return at, machine.Event{Name: machine.Timer, From: name, Data: at.UTC().Format(time.RFC3339Nano)}
}

// A length of time counts from the entry the timer was started by: a state
// left and entered again waits its whole time again.
func TestTimerOfAStateEnteredAgainCountsFromTheSecondEntry(t *testing.T) {
	c := newChart(t, `
statechart: patient
initial: waiting
states:
	waiting:
		timers: { too_long: 48h }
		on:
		  too_long: gave_up
		  out: away
	away:
		on: { back: waiting }
	gave_up: { end: done, output: late }
`)
	c.want(c.give(start()), "timer too_long.waiting")
	first, old := c.timer("too_long.waiting")
	if !first.Equal(entered.Add(48 * time.Hour)) {
		t.Fatalf("entered at %v, the timer is due %v", entered, first)
	}
	c.at = entered.Add(time.Hour)
	c.want(c.give(machine.Event{Name: "out", From: "client"}), "clear too_long.waiting")
	c.want(c.give(machine.Event{Name: "back", From: "client"}), "timer too_long.waiting")
	second, again := c.timer("too_long.waiting")
	if !second.Equal(entered.Add(49 * time.Hour)) {
		t.Fatalf("entered again an hour later, the timer is due %v, want 48 hours after the second entry", second)
	}
	// The first entry's timer, come due, is not this entry's.
	c.at = first
	c.want(c.give(old))
	c.at = second
	c.want(c.give(again), "end late")
}

// A transition to the state that has the rule, or to a state holding it,
// enters that state again: its timer counts from the new entry. A rule with
// no go: stays, and the timer keeps its first due time.
func TestTransitionToItsOwnStateStartsItsTimersAgain(t *testing.T) {
	c := newChart(t, `
statechart: poked
initial: open
states:
	open:
		timers: { idle: 30m }
		on:
		  poke: open
		  look: { send: { to: parent, event: seen } }
		  idle: over
		initial: inside
		states:
			inside: { on: { nudge: open } }
	over: { end: done }
`)
	c.want(c.give(start()), "timer idle.open")
	c.at = entered.Add(10 * time.Minute)
	c.want(c.give(machine.Event{Name: "poke", From: "client"}), "clear idle.open", "timer idle.open")
	if at, _ := c.timer("idle.open"); !at.Equal(entered.Add(40 * time.Minute)) {
		t.Fatalf("poked at 10m, the timer is due %v after entry, want 40m", at.Sub(entered))
	}
	c.at = entered.Add(20 * time.Minute)
	c.want(c.give(machine.Event{Name: "nudge", From: "client"}), "clear idle.open", "timer idle.open")
	if at, _ := c.timer("idle.open"); !at.Equal(entered.Add(50 * time.Minute)) {
		t.Fatalf("nudged at 20m, the timer is due %v after entry, want 50m", at.Sub(entered))
	}
	c.at = entered.Add(30 * time.Minute)
	c.want(c.give(machine.Event{Name: "look", From: "client"}), "send seen to parent")
	at, due := c.timer("idle.open")
	if !at.Equal(entered.Add(50 * time.Minute)) {
		t.Fatalf("after a rule with no go: the timer is due %v after entry, want 50m", at.Sub(entered))
	}
	c.at = at
	c.want(c.give(due), "end <nil>")
	// The state entered again has a new ticket.
	c = newChart(t, `
statechart: ticketed
initial: open
states:
	open:
		ticket: answer
		on: { poke: open }
`)
	ticket := func() string {
		var st state
		if err := json.Unmarshal(c.state, &st); err != nil {
			t.Fatal(err)
		}
		return st.Tickets["open"]
	}
	c.want(c.give(start()), "ticket open")
	first := ticket()
	c.want(c.give(machine.Event{Name: "poke", From: "client"}), "drop open", "ticket open")
	if second := ticket(); first == "" || second == "" || second == first {
		t.Fatalf("entered again, the state's ticket went from %q to %q", first, second)
	}
}

// A recurring job is a chart that waits on a timer and starts its work as
// a child. Over three days it starts three, each at nine.
func TestRecurringJobStartsItsWorkAtItsTimeEachDay(t *testing.T) {
	c := newChart(t, `
statechart: nightly
initial: waiting
states:
	waiting:
		timers: { morning: "09:00" }
		on: { morning: working }
	working:
		job: { machine: { statechart: report, states: { written: { end: done } } } }
		on: { done: waiting }
`)
	c.want(c.give(start()), "timer morning.waiting")
	for day := 14; day <= 16; day++ {
		at, fires := c.timer("morning.waiting")
		if want := time.Date(2026, 10, day, 9, 0, 0, 0, time.UTC); !at.Equal(want) {
			t.Fatalf("the job is next due %v, want %v", at, want)
		}
		c.at = at
		c.want(c.give(fires), "job working")
		c.at = at.Add(20 * time.Minute)
		c.want(c.give(done("working", nil)), "cancel working", "timer morning.waiting")
	}
}

func Test_statechart_time_of_day_is_strictly_after_entry(t *testing.T) {
	at := time.Date(2026, 10, 13, 18, 0, 0, 0, time.UTC)
	if got := due(t, "18:00", at); !got.Equal(at.Add(24 * time.Hour)) {
		t.Fatalf("entered at exactly its time, it is due %v", got)
	}
}

func Test_statechart_time_of_day_in_skipped_hour_fires_at_the_jump(t *testing.T) {
	// In London the clock goes from 01:00 to 02:00 on 29 March 2026.
	before := time.Date(2026, 3, 28, 12, 0, 0, 0, time.UTC)
	want := time.Date(2026, 3, 29, 1, 0, 0, 0, time.UTC)
	if got := due(t, "01:30 Europe/London", before); !got.Equal(want) {
		t.Fatalf("a time the clock skips is due %v, want the jump at %v", got, want)
	}
	// Samoa skipped 30 December 2011 whole: its clock went from the end of
	// the 29th to the start of the 31st at 10:00 UTC.
	before = time.Date(2011, 12, 29, 18, 0, 0, 0, time.UTC)
	want = time.Date(2011, 12, 30, 10, 0, 0, 0, time.UTC)
	if got := due(t, "07:30 Pacific/Apia", before); !got.Equal(want) {
		t.Fatalf("a time on a day the clock skips is due %v, want the jump at %v", got, want)
	}
}

func Test_statechart_time_of_day_in_repeated_hour_fires_at_the_first(t *testing.T) {
	// The clock shows 01:30 twice in London on 25 October 2026 and in New
	// York on 1 November, and 02:30 twice in Sydney on 5 April. Go's own
	// choice is the second in London and Sydney and the first in New York.
	for _, c := range []struct{ at, first string }{
		{"01:30 Europe/London", "2026-10-25T00:30:00Z"},
		{"01:30 America/New_York", "2026-11-01T05:30:00Z"},
		{"02:30 Australia/Sydney", "2026-04-04T15:30:00Z"},
	} {
		want, _ := time.Parse(time.RFC3339, c.first)
		if got := due(t, c.at, want.Add(-12*time.Hour)); !got.Equal(want) {
			t.Errorf("%s, which the clock shows twice, is due %v, want the first at %v", c.at, got, want)
		}
	}
	// Entered at 01:00 UTC, between the two, it waits for the next day.
	entered := time.Date(2026, 10, 25, 1, 0, 0, 0, time.UTC)
	if got, want := due(t, "01:30 Europe/London", entered), time.Date(2026, 10, 26, 1, 30, 0, 0, time.UTC); !got.Equal(want) {
		t.Errorf("entered between the two, it is due %v, want the next day at %v", got, want)
	}
}

func Test_statechart_state_does_not_grow_with_use(t *testing.T) {
	c := newChart(t, `
statechart: standing
initial: ready
states:
	ready:
		on: { work: working }
	working:
		job: ./work.js
		on:
		  done: ready
		  failed: ready
`)
	c.give(start())
	size := 0
	for i := range 1000 {
		c.give(machine.Event{Name: "work", From: "client", Data: map[string]any{"n": float64(i)}})
		c.give(done("working", "the same size of output"))
		if i == 0 {
			size = len(c.state)
		}
	}
	if len(c.state) > size {
		t.Fatalf("after a thousand pieces of work the state is %d bytes; after the first it was %d", len(c.state), size)
	}
}

func TestShortFormsGiveOneFullForm(t *testing.T) {
	forms := []string{"on: { done: waiting }", "on: { done: { go: waiting } }", "on: { done: [{ go: waiting }] }"}
	var stored []string
	for _, form := range forms {
		def, err := parse(t, "statechart: forms\ninitial: a\nstates:\n\ta:\n\t\tjob: ./w.js\n\t\t"+form+"\n\twaiting: { end: done }\n")
		if err != nil {
			t.Fatal(err)
		}
		stored = append(stored, string(def.Body))
	}
	if stored[0] != stored[1] || stored[1] != stored[2] {
		t.Fatalf("three ways of writing one rule give different stored forms:\n%s", strings.Join(stored, "\n"))
	}
}

// A ticket's value is handed to a person, who writes it as it is after a
// command or into an address: it holds letters and digits and nothing a
// command line or an address reads as something else, whatever the seed.
func TestTicketValueIsLettersAndDigits(t *testing.T) {
	def, err := parse(t, "statechart: asks\ninitial: waiting\nstates:\n\twaiting:\n\t\tticket: answer\n\t\ton: { answer: answered }\n\tanswered: { end: done }\n")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for i := range 2000 {
		out, err := chartType{}.Step(&machine.StepIn{Definition: def, Events: []machine.Event{start()}, Time: entered, Seed: []byte(fmt.Sprint("seed", i))})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range out.Requests {
			if r.Ticket == nil {
				continue
			}
			value := r.Ticket.Value
			plain := strings.IndexFunc(value, func(r rune) bool {
				return (r < '0' || r > '9') && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z')
			}) < 0
			if !plain || len(value) < 32 {
				t.Fatalf("with the seed %d the key's value is %q", i, value)
			}
			seen[value] = true
		}
	}
	if len(seen) != 2000 {
		t.Fatalf("2000 seeds gave %d different keys", len(seen))
	}
}

// addressText writes an address as a record shows it: the location, then
// #key or ~run, or client:name.
func addressText(a *machine.Address) string {
	switch {
	case a.Client != "":
		return "client:" + a.Client
	case a.Run != "":
		return a.At + "~" + a.Run
	case a.Key != nil:
		return a.At + "#" + *a.Key
	}
	return a.At
}

// Each form of address is filled in from the event as the send is made: a
// location, a key, a run, and one expression that gives a whole address.
func Test_statechart_send_fills_each_address_form(t *testing.T) {
	c := newChart(t, `
statechart: router
initial: a
states:
	a:
		on:
			go:
				send:
					- { to: { at: devices/boiler }, event: set }
					- { to: { at: rooms/room, key: "${event.data.room}" }, event: set }
					- { to: { at: /work/jobs, run: "${event.data.run}" }, event: set }
					- { to: "${event.data.back}", event: set }
					- { to: "${event.data.from}", event: set }
`)
	c.give(start())
	// An address with both a key and a run, as event.from is for a keyed
	// run, goes to the run.
	c.want(c.give(machine.Event{Name: "go", Data: map[string]any{"room": "kitchen", "run": "c1/20261013T170000.000Z-ab12",
		"back": map[string]any{"at": "/t/x", "key": "k"}, "from": map[string]any{"at": "/t/y", "key": "k", "run": "c1/20261013T170000.000Z-cd34"}}}),
		"send set to devices/boiler", "send set to rooms/room#kitchen", "send set to /work/jobs~c1/20261013T170000.000Z-ab12", "send set to /t/x#k",
		"send set to /t/y~c1/20261013T170000.000Z-cd34")
}

// A reply to ${event.from} goes to the address of the run or the client that
// sent the event.
func Test_statechart_reply_to_event_from_gives_the_senders_address(t *testing.T) {
	c := newChart(t, `
statechart: room
initial: a
states:
	a:
		on:
			knock: { send: { to: "${event.from}", event: opened, data: { at: "${event.from.at}" } } }
`)
	c.give(start())
	key := "kitchen"
	c.want(c.give(machine.Event{Name: "knock", Sender: &machine.Address{At: "/t/clerk", Run: "c1/20261013T170000.000Z-ab12", Key: &key}}),
		"send opened to /t/clerk~c1/20261013T170000.000Z-ab12")
	if data := c.out.Requests[0].Send.Data; !reflect.DeepEqual(data, map[string]any{"at": "/t/clerk"}) {
		t.Fatalf("the reply's data is %v", data)
	}
	c.want(c.give(machine.Event{Name: "knock", Sender: &machine.Address{Client: "panel"}}), "send opened to client:panel")
}

// An event no run sent keeps its from: the job, the state of a timer or a
// ticket, or parent.
func Test_statechart_event_from_is_unchanged_for_jobs_timers_tickets_and_parent(t *testing.T) {
	c := newChart(t, `
statechart: froms
initial: a
states:
	a:
		job: ./w.js
		on:
			done: { go: a, send: { to: parent, event: was, data: "${event.from}" } }
			poke: { go: a, send: { to: parent, event: was, data: "${event.from}" } }
`)
	sent := func() any {
		for _, r := range c.out.Requests {
			if r.Send != nil {
				return r.Send.Data
			}
		}
		return nil
	}
	c.give(start())
	c.give(done("a", nil))
	if data := sent(); data != "a" {
		t.Fatalf("a job's done came from %v", data)
	}
	c.give(machine.Event{Name: "poke", From: machine.Parent})
	if data := sent(); data != machine.Parent {
		t.Fatalf("the parent's event came from %v", data)
	}
}

// Of a job's failed, event.from is the job's name, which is no address: a
// reply to it fails the step, naming the rule's event in its place.
func Test_statechart_reply_to_a_name_fails_naming_its_rule(t *testing.T) {
	c := newChart(t, `
statechart: worker
initial: working
states:
	working:
		job: ./w.js
		on:
			failed: { go: working, send: { to: "${event.from}", event: result } }
`)
	c.give(start())
	_, err := chartType{}.Step(&machine.StepIn{Definition: c.def, State: c.state, Events: []machine.Event{failed("working")},
		Input: map[string]any{}, Time: c.at, Seed: []byte("seed")})
	if err == nil || !strings.Contains(err.Error(), "states.working.on.failed[0].send[0].to: ${event.from} gives text") {
		t.Fatalf("a reply to a job's name gave %v", err)
	}
}

// A chart owns the names of its timers and tickets: no sender may take one.
func Test_statechart_owns_its_timer_and_ticket_names(t *testing.T) {
	def, err := parse(t, `
statechart: owner
initial: a
states:
	a: { timers: { tick: 1m }, on: { tick: b } }
	b: { ticket: ok, on: { ok: a, hello: a } }
`)
	if err != nil {
		t.Fatal(err)
	}
	for name, owns := range map[string]bool{"tick": true, "ok": true, "hello": false} {
		if machine.Owns(def, name) != owns {
			t.Fatalf("the chart owns %q: %v", name, !owns)
		}
	}
}

// A send's address is checked where it is written: a key with no location,
// a key and a run both, a location that climbs, an expression that is not
// the whole address, and an empty name in a location are refused.
func Test_statechart_send_to_is_checked(t *testing.T) {
	head := "statechart: bad\ninitial: a\nstates:\n\ta: { on: { x: { send: { to: %s, event: y } } } }\n"
	for to, says := range map[string]string{
		"{ key: k }":                      "an address names its location with at",
		"{ at: room, key: k, run: r }":    "an address names a key or a run, not both",
		"{ at: ../x }":                    "has no . or .. in it",
		"{ at: room, machine: ./m.yaml }": `"machine" is not a field`,
		`"x ${event.from}"`:               "exactly one expression that gives one",
		"{ at: a//b }":                    "a location has no empty name",
	} {
		refused(t, fmt.Sprintf(head, to), says)
	}
}

// A state with no job gives its output as it is entered and is done. With
// no rule for done it stays, and takes a later event, inside a holder with a
// rule for done too; entered again, it reads its own earlier output.
func Test_statechart_state_with_no_job_gives_an_output(t *testing.T) {
	c := newChart(t, `statechart: gathers
initial: listening
states:
	listening:
		on: { message: gathering, stop: finished }
	gathering:
		output: "${(states.gathering.output ?? []).concat(event.data)}"
		on: { done: listening }
	holding:
		output: { held: "${event.data}" }
		ticket: go
		on: { go: finished }
	finished:
		end: done
		output: { gathered: "${states.gathering.output}", held: "${states.holding.output}" }
`)
	c.give(start())
	c.give(machine.Event{Name: "message", Data: "a"})
	c.give(machine.Event{Name: "message", Data: "b"})
	if got := c.active(); !slices.Equal(got, []string{"listening"}) {
		t.Fatalf("after two messages the chart is in %v, want listening", got)
	}
	var st state
	if err := json.Unmarshal(c.state, &st); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(st.Outputs["gathering"]); got != "[a b]" {
		t.Fatalf("the gathering state's output is %s, want [a b]", got)
	}

	// A state that gives an output and has no rule for done stays, with its
	// ticket, until another event moves it.
	c = newChart(t, `statechart: holds
initial: holding
states:
	holding:
		output: { n: "${input.n}" }
		ticket: go
		on: { go: finished }
	finished:
		end: done
		output: "${states.holding.output}"
`)
	if told := c.give(start()); !slices.Equal(c.active(), []string{"holding"}) || len(told) != 1 {
		t.Fatalf("a state with an output and no rule for done is in %v and asked for %v", c.active(), told)
	}
	if err := json.Unmarshal(c.state, &st); err != nil {
		t.Fatal(err)
	}
	ticket := st.Tickets["holding"]
	c.give(machine.Event{Name: "go", From: "holding", Answer: true, Data: ticket})
	var ending *machine.Ending
	for _, r := range c.out.Requests {
		if r.End != nil {
			ending = r.End
		}
	}
	if ending == nil || fmt.Sprint(ending.Output) != "map[n:1]" {
		t.Fatalf("the chart ended with %+v, want the held output", ending)
	}

	// Inside a holder with a rule for done, the state stays: the holder's
	// rule is taken when a final state inside it is reached.
	c = newChart(t, `statechart: held
initial: open
states:
	open:
		initial: paid
		on: { done: delivered }
		states:
			paid:
				output: { paid: true }
				on: { pack: packed }
			packed:
				end: done
				output: { packed: "${states.paid.output.paid}" }
	delivered:
		end: done
		output: "${event.data}"
`)
	c.want(c.give(start()))
	if got := c.active(); !slices.Equal(got, []string{"open", "paid"}) {
		t.Fatalf("inside a holder with a rule for done the chart is in %v, want open and paid", got)
	}
	c.want(c.give(machine.Event{Name: "pack"}), "end map[packed:true]")
}
