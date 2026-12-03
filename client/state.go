package client

import (
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/zummed/corbie/blob"
	"github.com/zummed/corbie/identity"
	"github.com/zummed/corbie/machine"
	"github.com/zummed/corbie/run"
)

// A State is what a client that reads a run is given of the run after one
// of its steps, beside the step's entry: how it stood, what is fixed of it
// from its first step, and the jobs going and the timers set. It holds no
// value a job gave, so no blob's key is in it but the place of the run's
// definition, which a caller reads the stored definition by and never
// shows.
type State struct {
	Step   int
	Status string
	// Error is why a failed run failed, in words.
	Error string
	// Events are the events the step took, as its entry shows them.
	Events []run.Arrived
	// Shown is a flow's stages, a statechart's active states or an agent's
	// turn, with every blob as it is shown.
	Shown machine.Shown
	// TimeoutAt is when the run passes its timeout, if it has one.
	TimeoutAt time.Time
	// Title, Tree and Lifetime are fixed at the run's first step: what its
	// title filled in to, the prefix of its tree, and the lifetime of the
	// file a root was started from.
	Title    string
	Tree     string
	Lifetime string
	// Job is the job of its parent's that a child is, Called says a call
	// started the run, and Made that it or a machine above it was made
	// while running.
	Job    string
	Called bool
	Made   bool
	// Definition is where the definition the run started with is stored.
	Definition blob.Ref
	// Jobs are the jobs going, in the order of the names that asked for
	// them, and Timers the timers set, in the order of their names.
	Jobs   []Job
	Timers []Timer
}

// A Job is a job going after a step.
type Job struct {
	// Name is the name that asked for the job, and Full that name with its
	// ask's and attempt's numbers.
	Name string
	Full string
	// Hook names the hook the job is.
	Hook string
	// Held says the job waits for the hooks before it.
	Held bool
	// Call is the address a call job calls, with #key at a key.
	Call string
	// Command is the command the job runs.
	Command string
	// Runner is the runner the job was sent to.
	Runner   string
	Attempt  int
	Restarts int
	// Began is when this attempt was sent, Due when its result is due, and
	// Again when the job restarts.
	Began time.Time
	Due   time.Time
	Again time.Time
}

// A Timer is a timer set after a step: its name, and when it is due.
type Timer struct {
	Name string
	At   time.Time
}

// In gives the states a run is in and the stages it is running.
func (s *State) In() []string {
	names := slices.Clone(s.Shown.States)
	for _, name := range slices.Sorted(maps.Keys(s.Shown.Stages)) {
		if s.Shown.Stages[name] == run.Running {
			names = append(names, name)
		}
	}
	return names
}

// Latest gives a run's state after its latest step, reading on from a
// step's number. It gives none for a run with no step there, and for one
// whose steps are sealed to a key the client does not have. A client that
// sends to a gateway, or has no identity, is given none.
func (c *Client) Latest(ctx context.Context, id string, from int) (*State, error) {
	return c.adapter().latest(ctx, id, from)
}

func (a storeAdapter) latest(ctx context.Context, id string, from int) (*State, error) {
	c := a.c
	if c.ID == nil {
		return nil, nil
	}
	step, err := run.Latest(ctx, c.Store, c.Controller, c.ID, id, from)
	return stateOf(step, err)
}

// StateAt gives a run's state after one step, by the step's number. It
// gives none where the record holds no such step, and for one sealed to a
// key the client does not have.
func (c *Client) StateAt(ctx context.Context, id string, number int) (*State, error) {
	return c.adapter().stateAt(ctx, id, number)
}

func (a storeAdapter) stateAt(ctx context.Context, id string, number int) (*State, error) {
	c := a.c
	if c.ID == nil {
		return nil, nil
	}
	step, err := run.ReadStep(ctx, c.Store, c.Controller, c.ID, id, number)
	return stateOf(step, err)
}

// stateOf gives a step as a State, with every blob in what it shows as it
// is shown.
func stateOf(step *run.Step, err error) (*State, error) {
	if errors.Is(err, identity.ErrNotForUs) {
		return nil, nil
	}
	if err != nil || step == nil {
		return nil, err
	}
	st := &step.State
	out := &State{Step: step.Number, Status: st.Status, TimeoutAt: st.TimeoutAt, Title: st.Title, Tree: st.Tree, Lifetime: st.Lifetime,
		Job: st.Above.Job, Called: st.Above.CallJob != "" || st.Above.CallReceipt != nil, Made: st.Above.Made, Definition: st.Definition}
	if st.Error != nil {
		out.Error = st.Error.Error
	}
	entry, err := stepEntry("", step)
	if err != nil {
		return nil, err
	}
	out.Shown, out.Events = entry.Shown, entry.Events
	for _, key := range slices.Sorted(maps.Keys(st.Jobs)) {
		j := st.Jobs[key]
		job := Job{Name: j.Name, Full: j.Full(), Hook: j.Hook, Held: j.Held, Command: j.Command, Runner: j.Runner, Attempt: j.Attempt, Restarts: j.Restarts,
			Began: j.Began, Due: j.Due, Again: j.Again}
		if j.Call != nil {
			job.Call = j.Call.At
			if j.Call.Key != nil {
				job.Call += "#" + *j.Call.Key
			}
		}
		out.Jobs = append(out.Jobs, job)
	}
	for _, name := range slices.Sorted(maps.Keys(st.Timers)) {
		out.Timers = append(out.Timers, Timer{Name: name, At: st.Timers[name].At})
	}
	return out, nil
}
