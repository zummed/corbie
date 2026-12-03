package drawing

import (
	"slices"
	"strings"

	"github.com/zummed/corbie/machine/flow"
)

// flowOf gives a flow's stages, by name, each with the stages it waits for.
func flowOf(f *flow.Flow, run *Run, w *walker) *Flow {
	out := &Flow{Stages: []Stage{}}
	stages := run.latest().Stages
	for _, n := range sortedKeys(f.Stages) {
		s := f.Stages[n]
		st := Stage{Card: Card{Name: n, Title: titleOf("", s.When), Line: lineOf(w.lines, "stages."+n)}, After: []string{}, Why: map[string]string{}, When: s.When != "", Stack: s.Each != nil || s.Emits != "" || s.Blob != nil}
		for _, wait := range s.Waits() {
			if _, ok := f.Stages[wait.Stage]; ok && wait.Stage != n {
				st.After = append(st.After, wait.Stage)
				st.Why[wait.Stage] = strings.Join(wait.Why, "\n")
			}
		}
		w.describe(&st.Card, n, s.Job)
		if run != nil {
			st.Mark = stageMark(n, stages[n], run)
		}
		out.Stages = append(out.Stages, st)
	}
	return out
}

// stageMark is how a stage's status is marked. A stage still running when
// its run ended is marked by how the run ended, and one whose job is held
// for a hook is marked held.
func stageMark(name, status string, run *Run) string {
	switch {
	case status == "running" && run.Failed:
		return "failed"
	case status == "running" && run.Ended:
		return "cancelled"
	case status == "running" && slices.Contains(run.Held, name):
		return "held"
	case status == "running":
		return "now"
	}
	switch status {
	case "done", "failed", "skipped":
		return status
	}
	return "never"
}
