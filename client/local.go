package client

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"reflect"
	"strings"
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
	if err := identity.TrustOwn(ctx, ctlStore, ctl, runnerID.Card, cli.Card, ceiling); err != nil {
		return nil, err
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

// NewTest starts a controller and a runner in this process for a test of a
// definition: the ceilings allow everything, and the controller sends a job
// to any runner, whatever tags it names. The definition's own permissions
// still apply.
func NewTest(ctx context.Context, report func(role string, err error)) (*Local, error) {
	l, err := NewLocal(ctx, permission.Layer{Allow: []string{"all"}}, report)
	if err != nil {
		return nil, err
	}
	l.Controller.AnyRunner = true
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
// nothing but the clock or a message can move any run. Each job on the
// runner has a wake for when its result is due. A run that waits on a
// ticket is idle: only a client answers one.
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

// WhileMoving gives a context that ends once nothing can move any run, with
// ErrStill as its cause, or once a look at the store fails, with its error.
// Where answer is given and nothing but a ticket's answer can move the runs,
// it is given each ticket a running run waits on, and the runs go on; an
// error it gives ends the context with that error.
func (l *Local) WhileMoving(ctx context.Context, answer func(context.Context, []Ticket) error) (context.Context, context.CancelFunc) {
	moving, cancel := context.WithCancelCause(ctx)
	go func() {
		for {
			select {
			case <-moving.Done():
				return
			case <-time.After(LocalInterval):
			}
			idle, err := l.Idle(moving)
			var tickets []Ticket
			if err == nil && idle && answer != nil {
				tickets, err = l.waitedOn(moving)
			}
			if err == nil && len(tickets) > 0 {
				err = answer(moving, tickets)
			}
			switch {
			case moving.Err() != nil:
				return
			case err != nil:
				cancel(err)
				return
			case idle && len(tickets) == 0:
				cancel(ErrStill)
				return
			}
		}
	}()
	return moving, func() { cancel(nil) }
}

// A Ticket is a ticket a running run waits on: the run's ID, and the
// ticket's name and value.
type Ticket struct {
	Run, Name, Value string
}

// waitedOn gives each ticket a running run waits on.
func (l *Local) waitedOn(ctx context.Context) ([]Ticket, error) {
	runs, err := l.List(ctx, Filter{Status: run.Running})
	if err != nil {
		return nil, err
	}
	var tickets []Ticket
	for _, r := range runs {
		if len(r.Tickets) == 0 {
			continue
		}
		values, err := l.Tickets(ctx, r.ID)
		if err != nil {
			return nil, err
		}
		for _, name := range r.Tickets {
			if value, ok := values[name]; ok {
				tickets = append(tickets, Ticket{Run: r.ID, Name: name, Value: value})
			}
		}
	}
	return tickets, nil
}

// Stopped is what corbie test prints once its runs stop.
type Stopped struct {
	// Others are the runs worth printing beside the test's own: each that
	// failed, each the submit or a send started at a singleton or keyed
	// location, and, once nothing can move them, each still running.
	Others []*Run
	// Why is, once nothing can move the runs, a line for each send not
	// delivered and each ticket a run waits on.
	Why []string
	// SentInTree says that a send not delivered went to a location of the
	// tree.
	SentInTree bool
}

// Stopped gives what corbie test prints beside the run id at a location of
// a tree, once its runs stop. still says that nothing can move any run.
func (l *Local) Stopped(ctx context.Context, tree *Tree, id string, still bool) (Stopped, error) {
	var s Stopped
	lifetimes := map[string]string{}
	for _, m := range tree.Machines {
		lifetimes[m.Location] = m.Draft.Definition.Lifetime
	}
	runs, err := l.List(ctx, Filter{Finished: true})
	if err != nil {
		return Stopped{}, err
	}
	for _, other := range runs {
		lifetime := lifetimes[other.Location]
		started := other.Parent == "" && (lifetime == machine.LifetimeSingleton || lifetime == machine.LifetimeKeyed)
		stuck := still && other.Status == run.Running
		if other.ID == id || !started && !stuck && other.Status != run.Failed {
			continue
		}
		shown, err := l.Show(ctx, other.ID)
		if err != nil {
			return Stopped{}, err
		}
		s.Others = append(s.Others, shown)
	}
	if !still {
		return s, nil
	}
	if s.Why, s.SentInTree, err = l.notDeliveredLines(ctx, tree.Prefix); err != nil {
		return Stopped{}, err
	}
	for _, r := range runs {
		if r.Status != run.Running {
			continue
		}
		for _, ticket := range r.Tickets {
			s.Why = append(s.Why, fmt.Sprintf("the run %s waits on the ticket %s: corbie test asks for its answer at a terminal, and a test file gives it with reply: %s", r.ID, ticket, ticket))
		}
	}
	return s, nil
}

// notDeliveredLines gives a line for each send of the runs that was not
// delivered, and whether one went to a location under a tree's prefix.
func (l *Local) notDeliveredLines(ctx context.Context, prefix string) ([]string, bool, error) {
	sends, err := l.Undelivered(ctx)
	if err != nil {
		return nil, false, err
	}
	var lines []string
	inTree := false
	for _, send := range sends {
		lines = append(lines, send.Text)
		inTree = inTree || strings.HasPrefix(send.Location, prefix+"/")
	}
	return lines, inTree, nil
}

// Indented gives each line on a line of its own, indented two spaces, to
// follow another line.
func Indented(lines []string) string {
	text := ""
	for _, line := range lines {
		text += "\n  " + line
	}
	return text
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
	switch {
	case errors.Is(err, ErrRefused):
		return "", fmt.Errorf("%w: the submit was %w", ErrStart, err)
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
