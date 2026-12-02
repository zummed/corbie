package flow

import (
	"encoding/json/v2"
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
