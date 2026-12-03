package machine

import (
	"reflect"
	"testing"
	"time"
)

// A call of a tool that names a machine gives the machine the arguments as
// they were given, with the input the tool fixes over them; a tool written
// in place fills its job with the arguments.
func TestToolStartGivesTheArgumentsWithTheFixedInputOver(t *testing.T) {
	eval := NewEvaluator(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), nil, Run{})
	scope := Scope{"input": map[string]any{"repo": "corbie"}}
	named := ToolSpec{Machine: "read.yaml", Job: &JobSpec{Machine: "read.yaml", Input: map[string]any{"repo": "${input.repo}"}}}
	job, err := named.Start(eval, scope, "tools.read", "read", map[string]any{"path": "a.go", "repo": "other"})
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]any{"path": "a.go", "repo": "corbie"}; !reflect.DeepEqual(job.Input, want) {
		t.Errorf("a named tool's job is given %v, not %v", job.Input, want)
	}
	inPlace := ToolSpec{Description: "Reads.", Job: &JobSpec{Script: "read.js", Input: map[string]any{"file": "${args.path}"}}}
	job, err = inPlace.Start(eval, scope, "tools.read", "read", map[string]any{"path": "a.go"})
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]any{"file": "a.go"}; !reflect.DeepEqual(job.Input, want) {
		t.Errorf("a tool in place's job is given %v, not %v", job.Input, want)
	}
	if _, set := scope["args"]; set {
		t.Error("Start set args in its caller's scope")
	}
}
