package client

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/zummed/corbie/blob"
	"github.com/zummed/corbie/identity"
	"github.com/zummed/corbie/machine"
	"github.com/zummed/corbie/run"
	"github.com/zummed/corbie/store"
)

// A Run is a run as it is shown, wherever it is shown: the same shape and
// the same words at the command line, over HTTP and to an application.
type Run struct {
	ID      string `json:"id"`
	Machine string `json:"machine,omitzero"`
	Type    string `json:"type,omitzero"`
	// Status is waiting (to start), running, done, failed or cancelled.
	Status string `json:"status"`
	// Failure says why a failed run failed: error, timeout or denied.
	Failure string `json:"failure,omitzero"`
	Error   string `json:"error,omitzero"`
	// Thrown is where the script of the job that failed the run threw its
	// error, as the job logged it: line 2, column 7, or lib.js line 2,
	// column 9 in a file the script loads.
	Thrown string `json:"thrown,omitzero"`
	// A denial says what was refused, which layer refused it and what
	// would fix it.
	Refused string `json:"refused,omitzero"`
	Layer   string `json:"layer,omitzero"`
	Fix     string `json:"fix,omitzero"`

	// Title, Input and Output are shown only to a client that reads the
	// run's record.
	Title  string `json:"title,omitzero"`
	Input  any    `json:"input,omitzero"`
	Output any    `json:"output,omitzero"`
	// Used lists the permissions the run used: those of every job in it
	// and below it.
	Used []string `json:"used,omitzero"`
	// State is a running run's state after its latest step: a flow's
	// stages, a statechart's active states or an agent's turn, and the
	// outputs so far.
	State machine.Shown `json:"state,omitzero"`

	Step int `json:"step,omitzero"`
	// Stepped is when the latest step was written.
	Stepped time.Time `json:"stepped,omitzero"`
	Started time.Time `json:"started,omitzero"`
	Ended   time.Time `json:"ended,omitzero"`
	Parent  string    `json:"parent,omitzero"`
	// Location is where the run's machine lives, Key is the run's key at a
	// keyed location, and Cause what started it: a step of another run, or
	// a client's message.
	Location string    `json:"location,omitzero"`
	Key      string    `json:"key,omitzero"`
	Cause    run.Cause `json:"cause,omitzero"`
	// Called is, for a start of a location in a tree another client owns,
	// the run the call started there. The client is shown only its status
	// and its output or error, from the call's result.
	Called  string            `json:"called,omitzero"`
	Jobs    int               `json:"jobs,omitzero"`
	Timers  int               `json:"timers,omitzero"`
	Tickets []string          `json:"tickets,omitzero"`
	Labels  map[string]string `json:"labels,omitzero"`
	// readers are the clients the run's head lists, as a listing read them.
	readers []string
}

// Ended says whether the run has ended.
func (r *Run) HasEnded() bool { return r.Status != run.Waiting && r.Status != run.Running }

// ErrNoRun is a run that does not exist: it was never started, or it is
// past keeping and gone.
var ErrNoRun = run.ErrNoRun

// ErrNeverTaken is a run whose start stopped being good before a controller
// took it up.
var ErrNeverTaken = fmt.Errorf("%w: its start was never taken up", ErrNoRun)

// ErrNoRecord is a run with nothing in its record to read yet: it is
// waiting to start, or its start was refused.
var ErrNoRecord = errors.New("the run has no record to read")

// ErrOthers is a run in a tree of another client, whose file's read: does
// not list this client: to this client it is no run.
var ErrOthers = run.ErrOthers

// others says a run is in a tree of another client, naming the client.
func others(id string) error { return run.Others(id) }

// ErrCalled is a run this client started as a call into a tree of another
// client: only the call's result is shown.
var ErrCalled = errors.New("the run is a call into a tree of another client, and only the call's result is shown")

func runOf(head *run.Head) *Run {
	return &Run{ID: head.Name, Machine: head.Machine, Type: head.Type, Status: head.Status, Failure: head.Failure,
		Step: head.Step, Stepped: head.Stepped, Started: head.Started, Ended: head.Ended, Parent: head.Parent, Jobs: head.Jobs,
		Location: head.Location, Key: head.Key, Cause: head.Cause, Timers: head.Timers, Tickets: head.Tickets, Labels: head.Labels, readers: head.Readers}
}

// mine says whether a run is in one of the client's trees.
func (c *Client) mine(id string) bool {
	return c.reads(id, nil)
}

// name is the name of the client whose runs this Client reads.
func (c *Client) name() string {
	if c.as != "" || c.ID == nil {
		return c.as
	}
	return c.ID.Name
}

// reads says whether the client may read what is inside a run: one of its
// own, or one whose head lists it among the clients its file's read: names.
func (c *Client) reads(id string, head *run.Head) bool {
	return c.ID != nil && run.Reads(id, head, c.name(), c.as == "")
}

// readable gives no error for a run the client may read what is inside of,
// and says whose run it is otherwise.
func (c *Client) readable(ctx context.Context, id string) error {
	if c.mine(id) {
		return nil
	}
	head, _, err := run.ReadHead(ctx, c.Store, c.Controller, id)
	if err != nil || c.reads(id, head) {
		return err
	}
	return others(id)
}

// Reads says whether the client reads what is inside a run: one of its own
// trees', or one whose head lists it among the clients its file's read:
// names, whose steps its key opens. A client whose key was replaced is
// shown such a run's head alone, as Show gives it.
func (c *Client) Reads(ctx context.Context, id string) bool { return c.adapter().reads(ctx, id) }

func (a storeAdapter) reads(ctx context.Context, id string) bool {
	c := a.c
	if c.ID == nil || c.readable(ctx, id) != nil {
		return false
	}
	_, err := run.Current(ctx, c.Store, c.Controller, c.ID, id)
	return !errors.Is(err, identity.ErrNotForUs)
}

// ReadsRun says the same of a run as a listing gave it, and reads nothing.
func (c *Client) ReadsRun(r *Run) bool {
	return c.reads(r.ID, &run.Head{Readers: r.readers})
}

// Show gives one run: where it stands and, once it has ended, how. It is
// shown from its record: the head may be a moment behind, or not there yet.
func (c *Client) Show(ctx context.Context, id string) (*Run, error) { return c.adapter().show(ctx, id) }

// show reads a run from its head and its record.
func (a storeAdapter) show(ctx context.Context, id string) (*Run, error) {
	c := a.c
	if err := store.CheckRun(id); err != nil {
		return nil, err
	}
	head, _, err := run.ReadHead(ctx, c.Store, c.Controller, id)
	if err != nil {
		return nil, err
	}
	if !c.reads(id, head) {
		if head == nil {
			return nil, others(id)
		}
		return runOf(head), nil
	}
	got, from := &Run{ID: id}, 1
	if head != nil {
		got, from = runOf(head), head.Step
	}
	latest, err := run.Latest(ctx, c.Store, c.Controller, c.ID, id, from)
	switch {
	case head != nil && errors.Is(err, identity.ErrNotForUs):
		return got, nil // sealed to a key this client no longer has
	case err != nil:
		return nil, err
	case latest == nil && head == nil:
		early, err := c.unstarted(ctx, id)
		if early != nil || err != nil {
			return early, err
		}
		// Its start was taken. The first step is written before the receipt
		// that says so: a start taken between the look at the record and
		// the look at the receipt has its step by now, and one that has
		// none is past keeping and gone.
		if latest, err = run.Latest(ctx, c.Store, c.Controller, c.ID, id, from); err != nil {
			return nil, err
		}
		if latest == nil {
			return nil, ErrNoRun
		}
	case latest == nil:
		return got, nil
	}
	st := &latest.State
	got.Machine, got.Type, got.Started, got.Parent, got.Labels = st.Machine, st.Type, st.Started, st.Above.Parent, st.Labels
	got.Location, got.Key, got.Cause, got.Title = st.Location, st.Key, st.Above.Cause, st.Title
	// A blob in the output is shown as its type, its size and the path to
	// ask for it by: its key is left out here, where the one shape is made.
	got.Status, got.Step, got.Stepped, got.Output, got.Used, got.Ended = st.Status, latest.Number, latest.Time, blob.Show(st.Output), st.Used, st.Ended
	// A blob in the input is shown with a path that begins input/.
	input, err := shown("input", &st.Input)
	if err != nil {
		return nil, err
	}
	got.Input = *input
	got.Jobs, got.Timers, got.Tickets = 0, len(st.Timers), nil
	for _, r := range st.Jobs {
		if r.Runner != "" {
			got.Jobs++
		}
	}
	for _, ticket := range st.Tickets {
		if !slices.Contains(got.Tickets, ticket.Name) {
			got.Tickets = append(got.Tickets, ticket.Name)
		}
	}
	slices.Sort(got.Tickets)
	if got.Status == run.Running {
		entry, err := stepEntry(id, latest)
		if err != nil {
			return nil, err
		}
		got.State = entry.Shown
	}
	if st.Error != nil {
		got.Error, got.Refused, got.Layer, got.Fix = st.Error.Error, st.Error.Refused, st.Error.Layer, st.Error.Fix
		if st.Status == run.Failed {
			got.Failure = st.Error.Status
			if got.Thrown, err = c.thrown(ctx, id, latest); err != nil {
				return nil, err
			}
		}
	}
	return got, nil
}

// thrown gives where the script of the job whose failure ended a run, or
// of the hook that failed the job, threw its error, as its last log line
// gives it, or "" where it logged none. Where the job is a machine or a call, it is where the run the job
// started gives it, when this client may read that run.
func (c *Client) thrown(ctx context.Context, id string, latest *run.Step) (string, error) {
	if latest.State.Error == nil || latest.State.Error.Job == "" {
		return "", nil
	}
	// The script sent last for the job is its own or that of one of its
	// hooks: a hook after a job runs once the job has ended done. The
	// error names the job without its attempt, and the last attempt
	// failed the run.
	job := latest.State.Error.Job
	sent, number, started, err := c.sentAs(ctx, id, func(ask *run.Ask) bool {
		return ask.Job != nil && (ask.Job.Name == job || ask.Job.Hook != "" && ask.Job.Name == job+"."+ask.Job.Hook)
	}, latest.Number)
	if err != nil {
		return "", err
	}
	if started != "" {
		// A run in another client's tree that this client may not read
		// gives nothing.
		if err := c.readable(ctx, started); err != nil {
			if errors.Is(err, ErrOthers) {
				err = nil
			}
			return "", err
		}
		below, err := run.Latest(ctx, c.Store, c.Controller, c.ID, started, 1)
		if err != nil || below == nil {
			if errors.Is(err, identity.ErrNotForUs) {
				err = nil
			}
			return "", err
		}
		return c.thrown(ctx, started, below)
	}
	if sent.name == "" {
		return "", nil
	}
	names, err := store.Names(c.Store.List(ctx, store.Emits(c.ctl(), id), 0))
	if err != nil {
		return "", err
	}
	last := 0
	for _, name := range names {
		if j, n, ok := store.EmitOf(c.ctl(), id, name); ok && j == number {
			last = max(last, n)
		}
	}
	if last == 0 {
		return "", nil
	}
	emit, err := c.emit(ctx, id, sent, number, last)
	if err != nil || emit == nil || len(emit.Values) == 0 {
		return "", err
	}
	logged := emit.Values[len(emit.Values)-1]
	text, _ := logged.Data.(string)
	if place, ok := strings.CutPrefix(text, "thrown at "); ok && logged.Name == run.EmitLog {
		return place, nil
	}
	return "", nil
}

// unstarted says where a run with no head and no step stands: refused
// before it started, waiting to start, never taken up, or no run at all.
// For one whose start was taken it gives nothing: that run has a record.
func (c *Client) unstarted(ctx context.Context, id string) (*Run, error) {
	receipt, err := c.receipt(ctx, startMessage(id))
	if err != nil {
		return nil, err
	}
	if receipt != nil && !receipt.Taken {
		r := &Run{ID: id, Status: run.Failed, Failure: machine.StatusError, Error: receipt.Refused}
		if d := receipt.Denied; d != nil {
			r.Failure, r.Refused, r.Layer, r.Fix = d.Status, d.Refused, d.Layer, d.Fix
		}
		if len(receipt.Problems) > 0 {
			r.Error += ":\n" + receipt.Problems.Error()
		}
		return r, nil
	}
	if receipt != nil && receipt.Run != "" && receipt.Run != id {
		return c.call(ctx, id, receipt.Run)
	}
	if receipt != nil {
		return nil, nil
	}
	// A start's input is written into the run's record before the start is
	// sent, so a name with nothing in its record was never sent.
	uploaded, err := store.Names(c.Store.List(ctx, store.Blobs(c.ctl(), id), 1))
	if err != nil {
		return nil, err
	}
	if len(uploaded) == 0 {
		return nil, ErrNoRun
	}
	// The store does not let a client see its own start, so how long the
	// start is good for is reckoned from the time in the run's name. A name
	// dated further ahead than clocks may differ is no start of this
	// client's.
	named, _ := store.RunTime(id)
	if age := c.Now().Sub(named); age > Taking(0) || age < -identity.ClockAllowance {
		return nil, ErrNeverTaken
	}
	return &Run{ID: id, Status: run.Waiting}, nil
}

// Wait stays until a run has ended and gives it. It looks again when the
// store reports a write, and otherwise at the interval; a look that
// cannot reach the store is made again. A wait that is cut short, by the
// context's limit or by its caller going away, gives the run as it stands.
func (c *Client) Wait(ctx context.Context, id string, interval time.Duration) (*Run, error) {
	notice, stop := c.adapter().notice()
	defer stop()
	for {
		r, err := c.Show(ctx, id)
		switch {
		case ctx.Err() != nil:
			return c.Show(context.WithoutCancel(ctx), id)
		case err == nil && r.HasEnded():
			return r, nil
		case err != nil && !errors.Is(err, store.ErrUnreachable):
			return nil, err
		}
		if !pause(ctx, interval, notice) {
			return c.Show(context.WithoutCancel(ctx), id)
		}
	}
}

// Taken stays until a run this client started has been taken up: it is no
// longer waiting to start. A run is waited for while a controller may take
// its start: for the life it was sent with, a few minutes if none, and the
// allowance for clocks.
func (c *Client) Taken(ctx context.Context, id string, life, interval time.Duration) error {
	return c.taken(ctx, id, c.Now().Add(Taking(life)), interval)
}

// Started stays until a run a submit started has been taken up. The
// controller's start of it is good for ever, as a singleton started again
// waits for the runs it replaces to end, and so the wait has no limit.
func (c *Client) Started(ctx context.Context, id string, interval time.Duration) error {
	return c.taken(ctx, id, time.Time{}, interval)
}

// taken stays until a run is no longer waiting to start, and gives up once
// its start is past a time, where it is given one. A run the controller
// starts has nothing in its record until then.
func (c *Client) taken(ctx context.Context, id string, until time.Time, interval time.Duration) error {
	notice, stop := c.adapter().notice()
	defer stop()
	for {
		r, err := c.Show(ctx, id)
		switch {
		case err == nil && r.Status != run.Waiting:
			return nil
		case (err == nil || errors.Is(err, ErrNoRun)) && !until.IsZero() && c.Now().After(until):
			return ErrNeverTaken
		case err != nil && !errors.Is(err, store.ErrUnreachable) && !errors.Is(err, ErrNoRun):
			return err
		}
		if !pause(ctx, interval, notice) {
			return ctx.Err()
		}
	}
}

// pause stays until something was written, the interval has passed, or the
// context has ended, which it reports as false.
func pause(ctx context.Context, interval time.Duration, notice <-chan struct{}) bool {
	timer := time.NewTimer(interval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-notice:
	case <-timer.C:
	}
	return true
}

// current gives the latest step of a run this client may read. A run with
// no step is no run, a call, or has no record to read yet.
func (c *Client) current(ctx context.Context, id string) (*run.Step, error) {
	if err := c.identity(); err != nil {
		return nil, err
	}
	if err := store.CheckRun(id); err != nil {
		return nil, err
	}
	if err := c.readable(ctx, id); err != nil {
		return nil, err
	}
	latest, err := run.Current(ctx, c.Store, c.Controller, c.ID, id)
	if err != nil || latest != nil {
		return latest, err
	}
	r, err := c.Show(ctx, id)
	if err != nil {
		return nil, err
	}
	if r.Called != "" {
		return nil, ErrCalled
	}
	return nil, fmt.Errorf("%w: it is %s", ErrNoRecord, r.Status)
}

// Tickets gives the tickets a run is waiting on, each name with its value.
// The value is the whole right to answer; it is in the record, which only
// the client of the run's tree and the clients its file's read: lists can
// read.
func (c *Client) Tickets(ctx context.Context, id string) (map[string]string, error) {
	return c.adapter().tickets(ctx, id)
}

func (a storeAdapter) tickets(ctx context.Context, id string) (map[string]string, error) {
	latest, err := a.c.current(ctx, id)
	if err != nil {
		return nil, err
	}
	tickets := map[string]string{}
	for _, ticket := range latest.State.Tickets {
		tickets[ticket.Name] = ticket.Value
	}
	return tickets, nil
}

// call shows a start that was a call into another client's tree: running
// until its result is beside its receipt, and then as the result says.
func (c *Client) call(ctx context.Context, id, called string) (*Run, error) {
	r := &Run{ID: id, Status: run.Running, Called: called}
	result, err := c.result(ctx, id)
	if err != nil || result == nil {
		return r, err
	}
	r.Status, r.Output = result.Status, blob.Show(result.Output)
	if e := result.Error; e != nil {
		r.Error, r.Refused, r.Layer, r.Fix = e.Error, e.Refused, e.Layer, e.Fix
		if result.Status == run.Failed {
			r.Failure = e.Status
		}
	}
	return r, nil
}

// result reads what became of a run this client called, beside the call's
// receipt: nil while the run is running.
func (c *Client) result(ctx context.Context, id string) (*run.CallResult, error) {
	at := store.Result(c.ctl(), c.name(), startMessage(id))
	data, mark, err := c.Store.Read(ctx, at)
	if err != nil || mark == store.None {
		return nil, err
	}
	var result run.CallResult
	if _, err := identity.Read(data, at, c.Controller, c.ID, &result); err != nil {
		return nil, fmt.Errorf("the result of the call %s: %w", id, err)
	}
	return &result, nil
}
