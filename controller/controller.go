// Package controller advances machines. It reads its inbox and its wakes in
// the store, takes one step at a time for each run with something
// waiting, and writes down the result. Everything it does is a write to the
// store.
package controller

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/zummed/corbie/blob"
	"github.com/zummed/corbie/identity"
	"github.com/zummed/corbie/machine"
	"github.com/zummed/corbie/role"
	"github.com/zummed/corbie/run"
	"github.com/zummed/corbie/store"
)

// A Controller brings nothing with it but its key. Who it trusts, its
// trees, the secrets and values set at locations, and every run are in
// the store.
type Controller struct {
	ID    *identity.Identity
	Store store.Store
	// Now is the controller's clock.
	Now func() time.Time
	// SideBySide bounds how many store requests a pass has open at once,
	// however much is owed.
	SideBySide int
	// AnyRunner has a job carried out whatever tags it names, as under
	// corbie test.
	AnyRunner bool
	// Command starts the process of a step taken in a process of its own;
	// by default, this binary.
	Command []string
	// StepTime is how long that process may run.
	StepTime time.Duration
	// Reads shows runs to a job that runs ls or show. Without it, such a
	// job fails.
	Reads Reads
}

// New makes a controller on a store, which shows runs to a job that runs
// ls or show with reads.
func New(id *identity.Identity, s store.Store, reads Reads) *Controller {
	exe, _ := os.Executable()
	return &Controller{ID: id, Store: s, Now: time.Now, SideBySide: store.SideBySide,
		Command: []string{exe, role.Arg, StepArg}, StepTime: StepTime, Reads: reads}
}

// A pass reads the first wakeFirst wakes, then wakeGrows times as many while
// all it read are due, up to wakeBatch, which is the most a store gives at
// once.
const (
	wakeFirst = 10
	wakeGrows = 10
	wakeBatch = 1000
)

// pass is one pass over the store. Nothing outlives it.
type pass struct {
	c   *Controller
	ctx context.Context
	now time.Time
	ctl string
	// store is the controller's store, with the pass's bound on how many
	// requests are open at once.
	store store.Store

	mu     sync.Mutex
	trust  map[string]*identity.Trust // read once in the pass that asks
	all    []identity.Trust           // every party, read when a runner is to be picked
	allSet bool
	defs   map[string]*machine.Definition
	next   time.Time // when the next thing is due, if anything is
	more   bool      // more is due already than this pass has acted on
	// steps holds a place for each step in a process of its own that this
	// pass is taking.
	steps chan struct{}
	// whole is how long the host gave this pass as it began; none where the
	// host sets no limit.
	whole time.Duration
}

// An arrival is a message in the inbox or a wake that has come due.
type arrival struct {
	name  string // its name in the store
	class class

	// For a message.
	message string // its name in the inbox, without the inbox and sender
	mark    store.Mark
	msg     *run.Message
	sender  string
	kind    identity.Kind // what the sender is
	sent    time.Time
	until   time.Time
	value   identity.Value

	// job is, for a submit or an export a job's step asked for, the run
	// of the job: the message is taken as one from the client that owns that
	// run's tree, with a submit's files among the blobs of the
	// run's record.
	job string

	// For a wake.
	id   string
	at   time.Time
	what string
}

// good says whether a message is still good, asked only when it is about
// to be given to a step.
func (a *arrival) good(now time.Time) bool { return a.class == wake || a.value.Good(now) }

// class is what an arrival is, worked out once as it is read.
type class int

const (
	forRun    class = iota // a message for a run that no other class names
	wake                   // a timer, a timeout, a job's result falling due, the next attempt at a job
	forNone                // a client's submit or set, the owner's removal of a tree, or a job's submit or export
	route                  // a client's send to an address, which the controller routes
	sendToRun              // an event the controller carried to { at, run }
	sendToKey              // an event the controller carried to a singleton's { at } or to { at, key }
	sendToNew              // an event the controller carried to a transient location's { at }
)

// Pass looks at the store, does everything that is owed, and stops. It
// says when the next thing is due, if it knows of one.
func (c *Controller) Pass(ctx context.Context) (next time.Time, err error) {
	p := &pass{c: c, ctx: ctx, now: c.Now().UTC(), ctl: c.ID.Name,
		store: store.Bounded(c.Store, c.SideBySide),
		trust: map[string]*identity.Trust{}, defs: map[string]*machine.Definition{},
		steps: make(chan struct{}, stepsAtOnce)}
	if deadline, ok := ctx.Deadline(); ok {
		p.whole = time.Until(deadline)
	}

	// The inbox is read before any wake is acted on: a result that has
	// arrived wins over its own due time.
	names, err := store.Names(p.store.List(ctx, store.Inbox(p.ctl), 0))
	if err != nil {
		return next, err
	}
	// Wakes are named by their times and read soonest first, in batches
	// that grow until one ends with a wake that is not yet due: a pass costs
	// what is due, however many wakes there are. A machine's wake may be due
	// behind housekeeping that waits its turn, so every due wake is read.
	var wakes []string
	for n := wakeFirst; ; n *= wakeGrows {
		if n > wakeBatch {
			if wakes, err = store.Names(p.store.List(ctx, store.Wakes(p.ctl), 0)); err != nil {
				return next, err
			}
			break
		}
		if wakes, err = store.Names(p.store.List(ctx, store.Wakes(p.ctl), n)); err != nil {
			return next, err
		}
		if len(wakes) < n {
			break
		}
		if at, _, _, ok := store.ParseWake(p.ctl, wakes[n-1]); ok && at.After(p.now) {
			break
		}
	}
	messages := make([]*arrival, len(names))
	err = p.each(len(names), func(i int) error {
		a, err := p.open(names[i])
		messages[i] = a
		return err
	})
	if err != nil {
		return next, err
	}
	waiting := map[string][]*arrival{}
	sending := &ahead{to: map[sendingTo]string{}, held: map[sendingTo]bool{}, at: map[sendingAt]map[string]bool{}}
	var order, house []string
	var kept []*arrival // the runs' own wakes for housekeeping, soonest first
	add := func(id string, a *arrival) {
		if _, seen := waiting[id]; !seen {
			order = append(order, id)
		}
		waiting[id] = append(waiting[id], a)
	}
	// Submits, and sets of secrets and values, are taken first, one at a
	// time, each client's in the order it sent them. What a submit starts
	// and cancels is for the next pass.
	for _, a := range messages {
		var err error
		switch {
		case a == nil:
		case a.msg.Kind == run.KindSubmit:
			err = p.submit(a)
		case a.msg.Kind == run.KindSet:
			err = p.setting(a)
		}
		if err != nil {
			return next, err
		}
	}
	// A client's sends to addresses are routed next, each client's in the
	// order it sent them. Each is taken by its run in the next pass.
	for _, a := range messages {
		if a != nil && a.class == route {
			if err := p.route(a); err != nil {
				return next, err
			}
		}
	}
	for _, a := range messages {
		if a != nil && a.class != forNone && a.class != route && !p.behind(a, sending) {
			add(a.msg.Run, a)
		}
	}
	for _, name := range wakes {
		at, id, what, ok := store.ParseWake(p.ctl, name)
		if !ok {
			if _, err := p.store.Delete(ctx, name, store.Overwrite); err != nil {
				return next, err
			}
			continue
		}
		a := &arrival{name: name, class: wake, id: id, at: at, what: what}
		switch {
		case id == store.House(p.ctl):
			house = append(house, name)
		case at.After(p.now):
			p.due(at)
		case what == wakeTrim || what == wakeRemove:
			kept = append(kept, a)
		default:
			add(id, a)
		}
	}
	// Copies that begin at different moments begin at different places in
	// the list, so they seldom work on the same run at once.
	if n := len(order); n > 1 {
		from := int(p.now.UnixNano() % int64(n))
		order = append(order[from:len(order):len(order)], order[:from]...)
	}
	err = p.each(len(order), func(i int) error {
		return p.advance(order[i], waiting[order[i]])
	})
	// What is past keeping goes after the machines have been advanced.
	if err == nil {
		err = p.housekeep(kept, house, len(order) > 0)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.more && err == nil {
		return p.now, nil
	}
	return p.next, err
}

// Idle says whether a pass has nothing to do but housekeeping: no message
// is in the inbox, and every wake set is housekeeping's. Asked between two
// passes, it says that nothing but a message from another party can move
// a run.
func (c *Controller) Idle(ctx context.Context) (bool, error) {
	return c.resting(ctx, false)
}

// Timed says whether a pass has nothing to do until the clock moves on: no
// message is in the inbox, and every wake set is housekeeping's, or a
// timer's, a run's timeout or the timeout of a call that waits for its
// answer, and not yet due. Asked between two passes, it says that no job
// runs and nothing but the clock or a message from another party can move
// a run.
func (c *Controller) Timed(ctx context.Context) (bool, error) {
	return c.resting(ctx, true)
}

// resting says whether a pass has nothing to do but housekeeping, and, if
// timed, what a timer, a timeout, a call's wait for its answer or a
// restart's delay, not yet due, asks for.
func (c *Controller) resting(ctx context.Context, timed bool) (bool, error) {
	ctl := c.ID.Name
	inbox, err := store.Names(c.Store.List(ctx, store.Inbox(ctl), 0))
	if err != nil || len(inbox) > 0 {
		return false, err
	}
	wakes, err := store.Names(c.Store.List(ctx, store.Wakes(ctl), 0))
	if err != nil {
		return false, err
	}
	now := c.Now()
	for _, name := range wakes {
		at, id, what, ok := store.ParseWake(ctl, name)
		switch {
		case !ok || id == store.House(ctl) || what == wakeTrim || what == wakeRemove:
		case timed && at.After(now) && (what == wakeTimeout || strings.HasPrefix(what, run.WakeTimer) || strings.HasPrefix(what, wakeAnswer) ||
			strings.HasPrefix(what, wakeAgain)):
		default:
			return false, nil
		}
	}
	return true, nil
}

// each does n things side by side, a bounded number at a time, and gives
// the first error. One of them may itself do things side by side: what
// bounds the pass is how many requests its store has open.
func (p *pass) each(n int, do func(i int) error) error {
	return store.Each(p.ctx, p.c.SideBySide, n, do)
}

// open reads one message from the inbox. It is checked in order: signed by
// a party the controller trusts, sealed to the controller; nothing it
// carries is read before both hold. One that is not accepted is deleted and
// gets no receipt. It gives nil for a message that is gone or was deleted.
func (p *pass) open(name string) (*arrival, error) {
	data, mark, err := p.store.Read(p.ctx, name)
	if err != nil || mark == store.None {
		return nil, err // listed and gone: another copy took it
	}
	a, err := p.accept(name, data)
	if err != nil {
		return nil, err
	}
	if a == nil {
		_, err := p.store.Delete(p.ctx, name, store.Overwrite)
		return nil, err
	}
	a.mark = mark
	return a, nil
}

// accept says whether a message is one the controller accepts; nil if not.
// An error is the store's.
func (p *pass) accept(name string, data []byte) (*arrival, error) {
	sender, message, ok := store.MessageOf(p.ctl, name)
	if !ok {
		return nil, nil
	}
	v, err := identity.Parse(data)
	if err != nil || v.By != sender {
		return nil, nil
	}
	card, kind := p.c.ID.Card, identity.Controller
	if sender != p.ctl {
		trust, err := p.trusted(sender)
		if err != nil {
			return nil, err
		}
		if !trust.Trusted() {
			return nil, nil
		}
		card, kind = trust.Card, trust.Card.Kind
	}
	if v.Check(card, name) != nil {
		return nil, nil
	}
	var msg run.Message
	if v.Open(p.c.ID, &msg) != nil || !whole(&msg) {
		return nil, nil
	}
	// Only the controller names who sent an event.
	switch kind {
	case identity.Client:
		msg.Sender = &machine.Address{Client: sender}
	case identity.Runner:
		msg.Sender = nil
	}
	sent := v.Sent
	if sent.After(p.now) {
		sent = p.now
	}
	a := &arrival{name: name, message: message, msg: &msg, sender: sender, kind: kind, sent: sent, until: v.Until, value: v}
	switch {
	// A submit, a set and a client's send to an address are for no run.
	case (msg.Kind == run.KindSubmit || msg.Kind == run.KindSet || kind == identity.Client && msg.Kind == run.KindSend) && msg.Run != "":
		return nil, nil
	case kind == identity.Client && msg.Kind == run.KindSend:
		a.class = route
	case kind == identity.Client && (msg.Kind == run.KindSubmit || msg.Kind == run.KindSet):
		a.class = forNone
	// A submit the controller's own key sends to remove a tree is the
	// owner's removal of it.
	case kind == identity.Controller && msg.Kind == run.KindSubmit && msg.Submit.Remove:
		a.class = forNone
	// A submit the controller's key sends with the run of a job is that
	// job's act: a submit or an export, as the client of the run's tree.
	case kind == identity.Controller && msg.Kind == run.KindSubmit && msg.Submit.Job != "" && store.CheckRun(msg.From) == nil:
		// It is taken as a message from that client.
		a.class = forNone
		a.sender = store.RunClient(msg.From)
		a.kind = identity.Client
		a.job = msg.From
	// No other party sends a submit or a set.
	case msg.Kind == run.KindSubmit || msg.Kind == run.KindSet:
		return nil, nil
	// Every other message is for a run.
	case store.CheckRun(msg.Run) != nil:
		return nil, nil
	case kind == identity.Controller && msg.Kind == run.KindSend && msg.To.Run != "":
		a.class = sendToRun
	case kind == identity.Controller && msg.Kind == run.KindSend && msg.To.Key == nil && msg.Start != nil:
		a.class = sendToNew
	case kind == identity.Controller && msg.Kind == run.KindSend:
		a.class = sendToKey
	}
	return a, nil
}

// whole says whether a message carries the part its kind says it does.
// One that does not is not a message at all.
func whole(msg *run.Message) bool {
	switch msg.Kind {
	case run.KindSubmit:
		return msg.Submit != nil
	case run.KindSet:
		return msg.Set != nil
	case run.KindStart:
		return msg.Start != nil
	case run.KindEvent:
		return msg.Event != nil && msg.Event.Name != ""
	case run.KindSend:
		return msg.Event != nil && msg.Event.Name != "" && msg.To != nil
	case run.KindAnswer:
		return msg.Answer != nil
	case run.KindResult:
		return msg.Result != nil
	case run.KindEmit:
		return msg.Emit != nil
	case run.KindCancel, run.KindNote:
		return true
	}
	return false
}

// trusted reads what the controller holds about a party, from where trust
// is kept, once in this pass.
func (p *pass) trusted(party string) (*identity.Trust, error) {
	p.mu.Lock()
	t, ok := p.trust[party]
	p.mu.Unlock()
	if ok {
		return t, nil
	}
	t, err := identity.ReadTrust(p.ctx, p.store, p.c.ID.Card, party)
	if err != nil {
		if errors.Is(err, identity.ErrAltered) {
			return nil, nil // a trust value that does not check is no trust
		}
		return nil, err
	}
	p.mu.Lock()
	p.trust[party] = t
	p.mu.Unlock()
	return t, nil
}

// parties reads everything the controller holds about other parties, once
// in this pass.
func (p *pass) parties() ([]identity.Trust, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.allSet {
		all, err := identity.ListTrust(p.ctx, p.store, p.c.ID.Card)
		if err != nil {
			return nil, err
		}
		p.all, p.allSet = all, true
	}
	return p.all, nil
}

// readRunners reads every runner the controller trusts. If one cannot be read
// the pass ends: a job must not fail for want of a runner because of a
// moment's trouble.
func (p *pass) readRunners() ([]identity.Trust, error) {
	all, err := p.parties()
	if err != nil {
		return nil, err
	}
	var runners []identity.Trust
	for _, t := range all {
		if t.Trusted() && t.Card.Kind == identity.Runner {
			runners = append(runners, t)
		}
	}
	slices.SortFunc(runners, func(a, b identity.Trust) int { return strings.Compare(a.Card.Name, b.Card.Name) })
	return runners, nil
}

// readDefinitionAt reads a stored definition, once in this pass.
func (p *pass) readDefinitionAt(ref blob.Ref) (*machine.Definition, error) {
	p.mu.Lock()
	def, ok := p.defs[ref.At]
	p.mu.Unlock()
	if ok {
		return def, nil
	}
	def, err := machine.Load(p.ctx, p.store, ref)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	p.defs[ref.At] = def
	p.mu.Unlock()
	return def, nil
}

// answered says whether a client's message has its receipt already.
func (p *pass) answered(a *arrival) (bool, error) {
	name := store.Receipt(p.ctl, a.sender, a.message)
	_, mark, err := p.store.Read(p.ctx, name)
	return mark != store.None, err
}

// write signs a value, seals it to the cards given, and writes it
// only-if-new under its name.
func (p *pass) write(name string, until time.Time, body any, to ...identity.Card) (bool, error) {
	data, err := p.c.ID.Write(name, p.now, until, body, to...)
	if err != nil {
		return false, err
	}
	return p.store.Write(p.ctx, name, bytes.NewReader(data), store.OnlyIfNew)
}

func failf(format string, args ...any) *machine.Error {
	return &machine.Error{Status: machine.StatusError, Error: fmt.Sprintf(format, args...)}
}
