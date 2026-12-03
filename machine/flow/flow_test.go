package flow

import (
	"encoding/json/v2"
	"fmt"
	"testing"
	"time"

	"github.com/zummed/corbie/machine"
)

// A flow that fails at an item's failure names that item's job as the job
// that failed it, whichever item's failure arrived first.
func Test_client_a_flow_names_the_job_that_failed_it(t *testing.T) {
	draft, err := machine.Parse([]byte("flow: f\nstages:\n  t: { each: [0, 1], job: { script: ./t.js } }\n"),
		machine.Given(map[string]string{"t.js": "return 1"}))
	if err != nil {
		t.Fatal(err)
	}
	in := &machine.StepIn{Definition: draft.Definition, Events: []machine.Event{{Name: machine.Start}},
		Input: map[string]any{}, Time: time.Unix(0, 0), Seed: []byte("s")}
	out, err := flowType{}.Step(in)
	if err != nil {
		t.Fatal(err)
	}
	if in.State, err = json.Marshal(out.State); err != nil {
		t.Fatal(err)
	}
	failed := func(from, text string) machine.Event {
		return machine.Event{Name: machine.Failed, From: from, Data: map[string]any{"error": text, "status": "error"}}
	}
	in.Events = []machine.Event{failed("t.1", "one"), failed("t.0", "zero")}
	if out, err = (flowType{}).Step(in); err != nil {
		t.Fatal(err)
	}
	var e *machine.Error
	for _, r := range out.Requests {
		if r.End != nil {
			e = r.End.Error
		}
	}
	if e == nil || e.Error != "t item 0: zero" || e.Job != "t.0" {
		t.Fatalf("the flow ended with %+v", e)
	}
}

// A stage waits for each stage its expressions read, those it follows and
// the one whose items it takes, and each wait says why.
func TestStageWaitsSayWhy(t *testing.T) {
	draft, err := machine.Parse([]byte(`flow: fan
stages:
  fetch: { job: ./w.js }
  sum: { each: "${stages.fetch.output}", job: ./w.js }
  send: { follows: [sum], when: "${!stages.fetch.failed}", job: ./w.js }
  heat:
    job:
      send: { to: { at: devices/boiler }, event: set, data: { target: "${stages.fetch.output.celsius}" } }
`), machine.Given(map[string]string{"w.js": "return 1"}))
	if err != nil {
		t.Fatal(err)
	}
	var f Flow
	if err := json.Unmarshal(draft.Definition.Body, &f); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"fetch": "[]",
		"sum":   "[{fetch [reads fetch.output]}]",
		"send":  "[{fetch [reads fetch.failed]} {sum [follows: [sum]]}]",
		"heat":  "[{fetch [reads fetch.output]}]",
	}
	for name, w := range want {
		if got := fmt.Sprint(f.Stages[name].Waits()); got != w {
			t.Errorf("%s waits for %s, not %s", name, got, w)
		}
	}
}
