// Package delivery works out which run a message sent to an address goes
// to, and writes it there. A caller reads the facts once, decides each
// sending from them while writing nothing, and carries out each answer
// later:
//
//  1. Facts.Read reads what the store says of each address, side by side.
//     Facts.Missing gives the addresses not read yet.
//  2. Decide answers a sending from an attempt's view of those facts,
//     Facts.Step: the run it goes to, a run it starts, or why it is not
//     delivered. It reads nothing, and answers the same on the same facts.
//  3. Reserve writes the key's file of each run a step's answers start,
//     side by side.
//  4. Carry writes the blobs an event names, then its message, one answer
//     at a time in the order asked; or it tells the sender why it was not
//     delivered.
//
// Start writes a singleton's start for a submit: the key's file, then the
// message. Move moves on an event that the run its message names cannot
// take, and Refuse tells the sender of a message no run took why. Take
// takes a run's key's file at its first step, and Free deletes it as the
// run ends.
//
// A sender is told why its send or its call was not delivered one way for
// each kind of sender:
//
//	a send action                  a note in its record, <message>.note
//	a send job, before it is sent  the job fails, <message>.failed
//	a send job, after it is done   a note in its record, <message>.note
//	a call job                     the job fails, <message>.failed
//	a client                       its receipt
package delivery

import (
	"cmp"
	"crypto/hmac"
	"crypto/sha256"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/zummed/corbie/blob"
	"github.com/zummed/corbie/identity"
	"github.com/zummed/corbie/machine"
	"github.com/zummed/corbie/run"
	"github.com/zummed/corbie/store"
)

// maxMessage is the largest a message may be: 256 KiB.
const maxMessage = 256 << 10

// An Env is the controller's store and identity, and its clock for signing.
type Env struct {
	Store store.Store
	ID    *identity.Identity
	// Now signs what is written. It names no run and seeds none.
	Now time.Time
	// SideBySide is how many reads are made at once.
	SideBySide int
	// Definition reads a stored definition, once in the controller's pass.
	Definition func(blob.Ref) (*machine.Definition, error)
}

// An Origin is what asks for a delivery, from which a run it starts is
// named and seeded: a run's step, or a client's message.
type Origin struct {
	// From is the sender: a run's address, or a client.
	From machine.Address
	// Cause is the step that asks, or the client's message.
	Cause run.Cause
	// Time and Name name a run the sending starts: the step's time, or the
	// client's message's sent time, and the name of the message the
	// sending writes.
	Time time.Time
	Name string
	// Seed seeds a run the sending starts, and Depth is the sender's depth: a
	// client has none, and a run it starts is at the top.
	Seed  []byte
	Depth int
}

// A Sending is an event an origin sends to an address, or a call it makes
// there. A send to the address of a call, with its job, answers that call:
// Decide checks only its address, and the caller finds the call.
type Sending struct {
	Origin Origin
	To     machine.Address
	// Event is what a send gives. A call gives the event call, its data the
	// call job's input.
	Event *machine.Event
	// Job is the send job or the call job that asks, and Name its full
	// name: a refusal fails it. A send action has none, and a refusal of
	// it is noted in the sender's record. A client's call is a call job
	// with no name, which its receipt answers.
	Job  *machine.Job
	Name string
}

// A Place is one key at one location: the empty key for { at }.
type Place struct{ At, Key string }

// A Target is what the store says of a place.
type Target struct {
	// Holder is the run the key's file names, or none.
	Holder string
	// Running is the holder as an event is checked against it, where it is
	// running, and Waiting says it has no step and its start is waiting.
	Running *Receiver
	Waiting bool
	// File is the location's file, or nil with none, and Definition the
	// definition it names, or nil where that cannot be read.
	File       *Location
	Definition *machine.Definition
	// Runs is how many key files the location has, where File has
	// limits: { runs } and no run holds the key.
	Runs int
}

// Facts are what the store says of each address a step sends to or calls,
// read once, and the runs one attempt at the step starts.
type Facts struct {
	// Places gives each { at } and { at, key } read.
	Places map[Place]*Target
	// Runs gives each run named by its ID that was read: nil where it is
	// not running, or has no step.
	Runs map[string]*Receiver
	// starts are the runs the attempt starts, in the order started.
	starts []start
}

// A start is a run a step starts at a place.
type start struct {
	place Place
	id    string
}

// Step gives an attempt at a step its view of the facts: it shares what
// was read, and what it reads, and counts only the runs its own sendings
// start.
func (f *Facts) Step() Facts {
	if f.Places == nil {
		f.Places, f.Runs = map[Place]*Target{}, map[string]*Receiver{}
	}
	return Facts{Places: f.Places, Runs: f.Runs}
}

// target is what is said of a place with the runs the attempt started
// there: it holds a key, and counts against limits: { runs }. It is nil
// where the place was not read.
func (f *Facts) target(place Place) *Target {
	read := f.Places[place]
	if read == nil {
		return nil
	}
	t := *read
	for _, s := range f.starts {
		t.started(place, s)
	}
	return &t
}

// started notes a run a step starts in what is said of a place: the run
// holds the key, or counts against limits: { runs } of the location.
func (t *Target) started(at Place, s start) {
	switch {
	case at.At != s.place.At:
	case s.place.Key != "" && at.Key == s.place.Key:
		t.Holder, t.Running = s.id, nil
	default:
		t.Runs++
	}
}

// Client gives the client whose tree an address is in, as the facts read
// it: a run's own client for a run named by its ID, the client of the tree
// recorded at any other location, and "" where nothing is recorded.
func (f *Facts) Client(to machine.Address) string {
	if to.Run != "" {
		if store.CheckRun(to.Run) != nil {
			return ""
		}
		return store.RunClient(to.Run)
	}
	key := ""
	if to.Key != nil {
		key = *to.Key
	}
	if t := f.Places[Place{to.At, key}]; t != nil && t.File != nil {
		return t.File.Client
	}
	return ""
}

// Callable gives what is recorded at { at } and its definition, as the
// facts read them, where a call from the sender would be taken whatever its
// input; or why it would not be: nothing is recorded there, its definition
// cannot be read, or its receive: does not list the sender.
func (f *Facts) Callable(at string, sender machine.Address) (*Location, *machine.Definition, string) {
	t := f.Places[Place{At: at}]
	if t == nil {
		panic("delivery: Callable of a place not read: " + at)
	}
	switch {
	case t.File == nil:
		return nil, nil, NothingAt(at)
	case t.Definition == nil:
		return nil, nil, fmt.Sprintf("the file at %s cannot be read", at)
	}
	start := &run.Message{Kind: run.KindStart, Sender: &sender}
	if why := (&Receiver{Location: at, Tree: t.File.Tree, Definition: t.Definition}).Refuses(start); why != "" {
		return nil, nil, why
	}
	return t.File, t.Definition, ""
}

// Decide answers a sending from the facts, as the step records it: the run
// it goes to (To), a run it starts (Run), or why it is not delivered
// (Undelivered and Text). A call that starts a run of a transient location
// goes to no run already there, and has no To. A run it starts is noted in
// the facts, for the attempt's later sendings. It reads and writes nothing:
// the controller's identity and the time sign the message it measures.
func Decide(ctl *identity.Identity, now time.Time, f *Facts, a Sending) (run.Ask, error) {
	ask := run.Ask{Kind: run.AskEvent, Name: a.Name, Job: a.Job, Event: a.Event, Message: a.Origin.Name, Location: a.To.At, Client: a.To.Client}
	if a.Job != nil && a.Job.IsCall() {
		ask.Kind, ask.Event = run.AskCall, &machine.Event{Name: machine.Call, Data: a.Job.Input}
	}
	if a.To.Key != nil {
		// A run's address names its key as well, as event.from does.
		ask.Key = *a.To.Key
	}
	why, err := decide(ctl, now, f, a, &ask)
	switch {
	case why != "":
		ask.Undelivered, ask.Text, ask.Run = true, why, ""
		if !ask.Direct {
			ask.To = ""
		}
	case ask.Run != "":
		f.starts = append(f.starts, start{Place{ask.Location, ask.Key}, ask.Run})
	}
	return ask, err
}

// decide fills in the run a sending goes to, or gives why it is not
// delivered.
func decide(ctl *identity.Identity, now time.Time, f *Facts, a Sending, ask *run.Ask) (string, error) {
	to := a.To
	if why := addressed(a.Origin, to, ask); why != "" || to.Job != "" {
		return why, nil
	}
	var receiver *Receiver
	if to.Run != "" {
		r, read := f.Runs[to.Run]
		if !read {
			panic("delivery: Decide of a run not read: " + to.Run)
		}
		ask.Direct, ask.To, receiver = true, to.Run, r
	} else {
		t := f.target(Place{to.At, ask.Key})
		if t == nil {
			panic("delivery: Decide of a place not read: " + to.At + "#" + ask.Key)
		}
		// Named under the tree's client, from the sender's message, so a
		// carry-out done again names the same run.
		own := ""
		if t.File != nil {
			own = store.RootRun(t.File.Client, a.Origin.Time, a.Origin.Name)
		}
		id, starts, why := t.aim(to.At, to.Key != nil, own)
		if why != "" {
			return why, nil
		}
		if starts {
			ask.Run = id
		}
		ask.To, receiver = id, t.receiver(id, to.At)
		if starts && to.Key == nil && ask.Kind == run.AskCall {
			ask.To = "" // the call is the run's start
		}
	}
	return admits(ctl, now, receiver, store.Message(ctl.Name, ctl.Name, ask.Message), ask.Event.Data, blobsOf(ctl.Name, ask),
		func(data any) *run.Message { return message(a.Origin, ask, data) })
}

// admits says why a receiver does not take a message, or why the message
// is too large to write as Carry and Move write it: with the blobs its data
// names copied into a directory. It gives "" where it may be written.
func admits(ctl *identity.Identity, now time.Time, r *Receiver, name string, data any, dir string, msg func(data any) *run.Message) (string, error) {
	if r != nil {
		if why := r.Refuses(msg(data)); why != "" {
			return why, nil
		}
	}
	written, err := blob.Walk(data, func(_ string, ref blob.Ref) (any, error) {
		ref.At = dir + "/" + path.Base(ref.At)
		return ref.Value(), nil
	})
	if err != nil {
		return "", err
	}
	signed, err := msg(written).Seal(ctl, name, now, time.Time{}, ctl.Card)
	return TooLarge(len(signed)), err
}

// blobsOf is where the blobs an answer's event names are copied: the
// receiving run's record.
func blobsOf(ctl string, ask *run.Ask) string { return store.Blobs(ctl, cmp.Or(ask.To, ask.Run)) }

// addressed says why a sending is not delivered whatever run it would go to:
// the address is a client's or no location, or the event or the key is not
// one a send may name. A client names a run of its own by its ID alone.
func addressed(o Origin, to machine.Address, ask *run.Ask) string {
	client := o.From.Client
	switch {
	case to.Client != "":
		return "a client has no inbox"
	case to.Job != "" && (client != "" || ask.Kind == run.AskCall):
		return "the address of a call is answered only by a send from the run that took the call"
	case client != "" && to.At == "" && store.CheckRun(to.Run) == nil && store.RunClient(to.Run) == client:
	case client != "" && !strings.HasPrefix(to.At, "/"):
		return fmt.Sprintf("%s: a client names a location in full, from /", to.At)
	case !strings.HasPrefix(to.At, "/"):
		return fmt.Sprintf("%s is read from the tree's prefix, and the run is in no tree", to.At)
	default:
		if err := store.CheckLocation(to.At); err != nil {
			return err.Error()
		}
	}
	if why := machine.Unsendable(ask.Event.Name); why != "" && ask.Kind != run.AskCall {
		return why
	}
	if to.Key != nil && to.Run == "" {
		if err := machine.CheckKey(*to.Key); err != nil {
			return err.Error()
		}
	}
	return ""
}

// aim says where a send to { at } or { at, key } goes: to the run that has
// the key, or to a run it starts; or why it goes to none. A send to a
// transient location's { at } always starts one. A key's file that names
// the run the send itself starts, which has not begun, is from the same
// send carried out before a stop: the send starts that run.
func (t *Target) aim(at string, keyed bool, own string) (to string, starts bool, why string) {
	switch {
	case t.Holder != "" && (t.Holder != own || t.Running != nil):
		return t.Holder, false, ""
	case t.File == nil:
		return "", false, NothingAt(at)
	}
	if why := machine.Addressable(at, t.File.Lifetime, keyed); why != "" {
		return "", false, why
	}
	if !keyed && t.File.Lifetime != machine.LifetimeTransient {
		return "", false, fmt.Sprintf("no run of the singleton at %s is running", at)
	}
	if why := atLimit(at, t.File.Runs, t.Runs); why != "" {
		return "", false, why
	}
	return own, true, ""
}

// receiver is the run at a place an event goes to, as the event is checked
// against it: the running run that has the key, or the run of the ID about
// to start with the location's file. It is nil with no file.
func (t *Target) receiver(id, at string) *Receiver {
	switch {
	case t.Running != nil:
		return t.Running
	case t.File != nil:
		return &Receiver{ID: id, Location: at, Tree: t.File.Tree, Definition: t.Definition}
	}
	return nil
}

// NothingAt is why a send, a call or a start goes to no run at a location
// with no file.
func NothingAt(at string) string { return fmt.Sprintf("nothing is recorded at %s", at) }

// atLimit says why a location starts no further run, where as many runs
// count against its limits: { runs } as it allows.
func atLimit(at string, limit, running int) string {
	if limit > 0 && running >= limit {
		return fmt.Sprintf("%s is at its limit of %d runs", at, limit)
	}
	return ""
}

// message is the message an answer writes, its event carrying data. An event
// sent to a key carries the start of a run, so one that arrives after the
// run with the key has ended starts a fresh one, and so does one that starts
// a run of a transient location. A call of a transient location is the
// start of the run it calls, with the data as its input. A call's event
// names the calling job in its sender.
func message(o Origin, ask *run.Ask, data any) *run.Message {
	sender, cause := o.From, o.Cause
	if ask.Kind == run.AskCall && ask.To == "" {
		// A run a client calls answers the call's receipt.
		above := &run.Above{Depth: o.below(), CallJob: ask.Name}
		if o.From.Client != "" {
			above.CallReceipt = &run.CallReceipt{Client: o.From.Client, Message: o.Cause.Message}
		}
		return &run.Message{Kind: run.KindStart, Run: ask.Run, From: o.From.Run, Sender: &sender, Cause: &cause, Start: &run.Start{
			Location: ask.Location, Input: data, Timeout: ask.Job.Timeout, Seed: seed(o, "call", ask.Message), Above: above}}
	}
	if ask.Kind == run.AskCall {
		sender.Job = ask.Name
	}
	msg := &run.Message{Kind: run.KindSend, Run: ask.To, From: o.From.Run, To: ask.Address(), Sender: &sender, Cause: &cause,
		Event: &machine.Event{Name: ask.Event.Name, Data: data}}
	if !ask.Direct && (ask.Key != "" || ask.Run != "") {
		msg.Start = &run.Start{Location: ask.Location, Key: ask.Key, Run: ask.Run, Seed: seed(o, "send", ask.Message), Above: &run.Above{Depth: o.below()}}
	}
	return msg
}

// below is the depth of a run an origin starts: one below a run, and at
// the top for a client.
func (o Origin) below() int {
	if o.From.Client != "" {
		return 0
	}
	return o.Depth + 1
}

// seed is the seed of a run an origin starts: an HMAC of the sender's seed.
func seed(o Origin, what, message string) []byte {
	mac := hmac.New(sha256.New, o.Seed)
	mac.Write([]byte(what + "\x00" + message))
	return mac.Sum(nil)
}

// TooLarge says why a message of a size cannot be written, or "".
func TooLarge(size int) string {
	if size <= maxMessage {
		return ""
	}
	return fmt.Sprintf("it is too large: it is %d bytes and a message may be %d; give large values as blobs", size, maxMessage)
}

// A Receiver is a run an event goes to, as the event is checked against it:
// a running run with the definition it started with, or a run about to
// start with its location's file.
type Receiver struct {
	ID, Location, Tree string
	// Definition is nil where it cannot be read: the run fails as it reads
	// it, and nothing is checked here.
	Definition *machine.Definition
}

// Refuses says why the receiver does not take an event sent to it by its
// address, or "": it is at another location, its type takes no sent event,
// the event has a name of Corbie's or of its own, or its receive: does not
// list the sender. The tree's own client names a run of its own by its ID
// alone, and is always listed.
func (r *Receiver) Refuses(msg *run.Message) string {
	own := msg.Sender != nil && msg.Sender.Client != "" && msg.Sender.Client == store.RunClient(r.ID)
	if msg.Kind == run.KindStart {
		// A call that starts a run of a transient location.
		if r.Definition == nil || own || machine.ReceivesFrom(r.Definition, r.Tree, msg.Sender, machine.Call) {
			return ""
		}
		return fmt.Sprintf("%s does not receive a call from %s", r.Location, AddressText(msg.Sender))
	}
	if msg.To.At != r.Location && !(msg.To.At == "" && own) {
		return fmt.Sprintf("the run %s is not at %s", r.ID, msg.To.At)
	}
	def := r.Definition
	if def == nil {
		return ""
	}
	name, call := msg.Event.Name, isCall(msg)
	switch {
	case !machine.Receives(def) && (call || !(msg.Start != nil && msg.Start.Run == r.ID)):
		// A send that starts a run of a flow or an agent is its start.
		return fmt.Sprintf("the run %s is a %s, which takes no sent event", r.ID, def.Type)
	case machine.Reserved(name) && !call || machine.Owns(def, name):
		return fmt.Sprintf("%q is the name of an event the run gives itself", name)
	case !own && !machine.ReceivesFrom(def, r.Tree, msg.Sender, name) && call:
		return fmt.Sprintf("%s does not receive a call from %s", r.Location, AddressText(msg.Sender))
	case !own && !machine.ReceivesFrom(def, r.Tree, msg.Sender, name):
		return fmt.Sprintf("%s does not receive %s from %s", r.Location, name, AddressText(msg.Sender))
	}
	return ""
}

// isCall says a message is the event call that a call job sent: its sender
// names the job. Only the controller writes the sender.
func isCall(msg *run.Message) bool {
	return msg.Event != nil && msg.Event.Name == machine.Call && msg.Sender != nil && msg.Sender.Job != ""
}

// AddressText writes an address as a note shows it: /loc, /loc#key, the
// run, or client:<name>.
func AddressText(a *machine.Address) string {
	switch {
	case a == nil:
		return ""
	case a.Client != "":
		return "client:" + a.Client
	case a.Run != "":
		return fmt.Sprintf("the run %s at %s", a.Run, a.At)
	case a.Key != nil:
		return a.At + "#" + *a.Key
	}
	return a.At
}

// NotDelivered is the note that tells the sender of a message why it was
// not delivered.
func NotDelivered(msg *run.Message, why string) string {
	return notDelivered(msg.Event.Name, isCall(msg), msg.To, why)
}

// notDelivered says why an event or a call to an address was not delivered.
func notDelivered(event string, call bool, to *machine.Address, why string) string {
	if call {
		return "the call to " + AddressText(to) + run.NotDelivered + why
	}
	return "the event " + event + " sent to " + AddressText(to) + run.NotDelivered + why
}
