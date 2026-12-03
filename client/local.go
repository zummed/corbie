package client

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zummed/corbie/controller"
	"github.com/zummed/corbie/identity"
	"github.com/zummed/corbie/machine"
	"github.com/zummed/corbie/permission"
	"github.com/zummed/corbie/role"
	"github.com/zummed/corbie/run"
	"github.com/zummed/corbie/runner"
	"github.com/zummed/corbie/secret"
	"github.com/zummed/corbie/store"
)

// Local is every role in one process with the store in memory: a
// controller, a runner and a client that trust each other. It is the same
// loop as on a computer, and each role works under its own row of
// the table of who may read and write what. Nothing is set up beforehand and
// nothing is left behind.
type Local struct {
	*Client
	Memory     *store.Memory
	Controller *controller.Controller
	Runner     *runner.Runner
	stop       context.CancelFunc
	done       chan struct{}
	// passing is held through each pass of the controller, so that what
	// is still is read between two passes.
	passing sync.Mutex
	// ahead is how far every role's clock is ahead of the computer's, and
	// moved wakes the controller when it changes.
	ahead atomic.Int64
	moved chan struct{}
}

// NewLocal starts a controller and a runner in this process. The ceiling
// is what jobs may do on this computer. report is told of each pass of a
// role that failed.
func NewLocal(ctx context.Context, ceiling permission.Layer, report func(role string, err error)) (*Local, error) {
	mem := store.NewMemory()
	ctl, err1 := identity.New("controller", identity.Controller)
	runnerID, err2 := identity.New("runner", identity.Runner)
	cli, err3 := identity.New("client", identity.Client)
	for _, err := range []error{err1, err2, err3} {
		if err != nil {
			return nil, err
		}
	}
	as := func(kind store.Kind, name string) store.Store {
		return mem.As(store.Party{Kind: kind, Name: name, Controller: ctl.Name})
	}
	ctlStore := as(store.Controller, ctl.Name)
	if err := store.SetUp(ctx, ctlStore); err != nil {
		return nil, err
	}
	// The client may submit a tree at any prefix.
	clientCeiling := ceiling
	clientCeiling.Allow = append(slices.Clone(ceiling.Allow), permission.At+":/**")
	for _, t := range []identity.Trust{{Card: runnerID.Card}, {Card: cli.Card, Ceiling: clientCeiling}} {
		if err := identity.WriteTrust(ctx, ctlStore, ctl, t); err != nil {
			return nil, err
		}
	}
	l := &Local{Memory: mem, done: make(chan struct{}), moved: make(chan struct{}, 1)}
	l.Controller = controller.New(ctl, ctlStore, Reads())
	l.Runner = runner.New(runnerID, runner.Served{Controller: ctl.Card, Ceiling: ceiling, Store: as(store.Runner, runnerID.Name)})
	l.Client = New(cli, ctl.Card, as(store.Client, cli.Name))
	l.Client.Interval = LocalInterval
	l.Controller.Now, l.Runner.Now, l.Client.Now = l.Now, l.Now, l.Now

	ctx, l.stop = context.WithCancel(ctx)
	inbox, stopInbox := ctlStore.Notice(store.Inbox(ctl.Name))
	jobs, stopJobs := ctlStore.Notice(store.Inbox(runnerID.Name))
	woken := make(chan struct{}, 1)
	go func() {
		defer close(l.done)
		defer stopInbox()
		defer stopJobs()
		go wakeOn(ctx, woken, inbox, l.moved)
		role.Run(ctx, l.Now, report,
			role.Role{Name: "controller", Pass: l.pass, Interval: LocalInterval, Notice: woken},
			role.Role{Name: "runner", Pass: l.Runner.Pass, Interval: LocalInterval, Notice: jobs})
	}()
	return l, nil
}

// wakeOn passes on to woken each notice of either channel, until the
// context ends.
func wakeOn(ctx context.Context, woken chan<- struct{}, a, b <-chan struct{}) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-a:
		case <-b:
		}
		select {
		case woken <- struct{}{}:
		default:
		}
	}
}

// Now is the clock of every role in this process: the computer's, moved on
// as SetClock and MoveClock say.
func (l *Local) Now() time.Time { return time.Now().Add(time.Duration(l.ahead.Load())) }

// SetClock sets the clock of every role in this process to a time, from
// which it goes on.
func (l *Local) SetClock(at time.Time) { l.MoveClock(at.Sub(l.Now())) }

// MoveClock moves the clock of every role in this process on, and wakes the
// controller to act on what is due.
func (l *Local) MoveClock(by time.Duration) {
	l.ahead.Add(int64(by))
	select {
	case l.moved <- struct{}{}:
	default:
	}
}

// pass is one pass of the controller.
func (l *Local) pass(ctx context.Context) (time.Time, error) {
	l.passing.Lock()
	defer l.passing.Unlock()
	return l.Controller.Pass(ctx)
}

// Idle and Timed say, between two passes of the controller, whether
// nothing but a message can move any run, and whether no job runs and
// nothing but the clock or a message can move any run.
func (l *Local) Idle(ctx context.Context) (bool, error) {
	l.passing.Lock()
	defer l.passing.Unlock()
	return l.Controller.Idle(ctx)
}

func (l *Local) Timed(ctx context.Context) (bool, error) {
	l.passing.Lock()
	defer l.passing.Unlock()
	return l.Controller.Timed(ctx)
}

// ErrStill is the cause of a context WhileMoving gave, once nothing can
// move any run.
var ErrStill = errors.New("each run still running waits on an event that nothing in this process sends")

// Still says whether nothing can move any run in the store: the controller
// has nothing to do but housekeeping, and no run waits on a ticket. Only a
// client sends an event or an answer from outside the runs, and this
// process's client sends none after its start; each job on the runner has
// a wake for when its result is due.
func (l *Local) Still(ctx context.Context) (bool, error) {
	l.passing.Lock()
	defer l.passing.Unlock()
	idle, err := l.Controller.Idle(ctx)
	if err != nil || !idle {
		return false, err
	}
	runs, err := l.List(ctx, Filter{})
	if err != nil {
		return false, err
	}
	for _, r := range runs {
		if len(r.Tickets) > 0 {
			return false, nil
		}
	}
	return true, nil
}

// WhileMoving gives a context that ends once nothing can move any run, with
// ErrStill as its cause, or once a look at the store fails, with its error.
func (l *Local) WhileMoving(ctx context.Context) (context.Context, context.CancelFunc) {
	moving, cancel := context.WithCancelCause(ctx)
	go func() {
		for {
			select {
			case <-moving.Done():
				return
			case <-time.After(LocalInterval):
			}
			switch still, err := l.Still(moving); {
			case moving.Err() != nil:
				return
			case err != nil:
				cancel(err)
				return
			case still:
				cancel(ErrStill)
				return
			}
		}
	}()
	return moving, func() { cancel(nil) }
}

// LocalInterval is how long a role in one process sleeps when nothing is
// due and nothing wakes it.
var LocalInterval = time.Second

// SetSecret sets a secret at a location, as the controller's owner does.
func (l *Local) SetSecret(ctx context.Context, at, name, value string) error {
	return secret.Set(ctx, l.Controller.Store, l.Controller.ID, at, name, value)
}

// SetValue sets a value at a location, as the controller's owner does.
func (l *Local) SetValue(ctx context.Context, at, name, value string) error {
	return secret.SetValue(ctx, l.Controller.Store, l.Controller.ID, at, name, value)
}

// Run submits a definition as a tree of one file, at a prefix of its own
// that begins with the machine's name, and gives the run RunTree gives.
func (l *Local) Run(ctx context.Context, draft *machine.Draft, start Start) (string, error) {
	random := make([]byte, 3)
	rand.Read(random)
	at := "/" + draft.Definition.Name + "-" + hex.EncodeToString(random)
	return l.RunTree(ctx, &Tree{Prefix: at, Machines: []*Machine{{Path: draft.Definition.Name + ".yaml", Location: at, Draft: draft}}}, at, start)
}

// RunTree submits a tree and gives the run at one of its locations: the one
// the submit starts for a singleton, and otherwise one started there with
// what start carries. A start that carries anything but its life to a
// singleton is an error.
func (l *Local) RunTree(ctx context.Context, tree *Tree, at string, start Start) (string, error) {
	sent, err := l.Submit(ctx, tree, start.Life)
	if err != nil {
		return "", err
	}
	receipt, err := sent.Wait(ctx)
	var refused *Refused
	switch {
	case errors.As(err, &refused):
		return "", fmt.Errorf("%w: the submit was refused: %s", ErrStart, refused.Receipt.Refused)
	case err != nil:
		return "", err
	}
	return l.RunAt(ctx, receipt.Tree, at, start)
}

// RunAt gives the run at a location of a tree a submit recorded: the one
// the submit started for a singleton, once its start is taken, and
// otherwise one started there with what start carries. A start that
// carries anything but its life to a singleton is an error.
func (l *Local) RunAt(ctx context.Context, done *run.Submitted, at string, start Start) (string, error) {
	if id := StartedAt(done, at); id != "" {
		carried := start
		carried.Life = 0
		if !reflect.DeepEqual(carried, Start{}) {
			return "", fmt.Errorf("%w: the submit started the singleton at %s, and a start carries nothing to it", ErrStart, at)
		}
		// The singleton has nothing to read until its start is taken.
		return id, l.Started(ctx, id, LocalInterval)
	}
	start.At = at
	sent, err := l.Start(ctx, start)
	return sent.Run, err
}

// StartedAt gives the run a submit started at a location, a singleton's:
// none where it started none there.
func StartedAt(done *run.Submitted, at string) string {
	for _, row := range done.Locations {
		if row.Location == at && row.Run != "" {
			return row.Run
		}
	}
	return ""
}

// Close stops the roles and waits for them.
func (l *Local) Close() {
	l.stop()
	<-l.done
}
