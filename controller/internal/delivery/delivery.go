// Package delivery works out which run a message sent to an address goes
// to, and writes it there. A caller reads the facts once, decides each ask
// from them while writing nothing, and carries out each answer later:
//
//  1. Read reads what the store says of each address, side by side.
//  2. Decide answers an ask from those facts: the run it goes to, a run it
//     starts, or why it is not delivered.
//  3. Reserve writes the key's file of each run a step's answers start,
//     side by side.
//  4. Carry writes the blobs an event names, then its message, one answer
//     at a time in the order asked; or it notes why it was not delivered.
package delivery

import (
	"crypto/hmac"
	"crypto/sha256"
	"fmt"
	"strings"
	"time"

	"github.com/zummed/corbie/identity"
	"github.com/zummed/corbie/machine"
	"github.com/zummed/corbie/run"
	"github.com/zummed/corbie/store"
)

// MaxMessage is the largest a message may be.
const MaxMessage = 256 << 10

// An Env is the controller's store and identity, and its clock for signing.
type Env struct {
	Store store.Store
	ID    *identity.Identity
	// Now signs what is written. It names no run and seeds none.
	Now time.Time
	// SideBySide is how many reads are made at once.
	SideBySide int
}

// An Origin is what asks for a delivery, from which a run it starts is
// named and seeded.
type Origin struct {
	// From is the sender: a run's address, or a client.
	From machine.Address
	// Cause is the step that asks, or the client's message.
	Cause run.Cause
	// Time and Name name a run the ask starts: the step's time and the name
	// of the message the ask writes.
	Time time.Time
	Name string
	// Seed seeds a run the ask starts, and Depth is the sender's depth.
	Seed  []byte
	Depth int
}

// An Ask is an event an origin sends to an address.
type Ask struct {
	Origin Origin
	To     machine.Address
	Event  *machine.Event
}

// A Place is one key at one location: the empty key for { at }.
type Place struct{ At, Key string }

// A Target is what the store says of a place.
type Target struct {
	// Holder is the run the key's file names, or none.
	Holder string
	// Running is the holder as an event is checked against it, where it is
	// running.
	Running *Receiver
	// File is the location's file, or nil with none, and Definition the
	// definition it names, or nil where that cannot be read.
	File       *Location
	Definition *machine.Definition
	// Runs is how many key files the location has, where File has
	// limits: { runs } and no run holds the key.
	Runs int
}

// Facts are what the store says of each address a step sends to, read once.
type Facts struct {
	// Places gives each { at } and { at, key } read.
	Places map[Place]*Target
	// Runs gives each run named by its ID that was read: nil where it is
	// not running, or has no step.
	Runs map[string]*Receiver
}

// Started notes a run a step starts at a place, so a later ask of the step
// finds it: it holds a key, and counts against limits: { runs }.
func (f *Facts) Started(at, key, id string) {
	if f == nil {
		return
	}
	for place, t := range f.Places {
		switch {
		case place.At != at:
		case key != "" && place.Key == key:
			t.Holder, t.Running = id, nil
		default:
			t.Runs++
		}
	}
}

// Decide answers an ask from the facts, as the step records it: the run it
// goes to (To), a run it starts (Run), or why it is not delivered
// (Undelivered and Text). A run it starts is noted in the facts. It writes
// nothing.
func Decide(env Env, f *Facts, a Ask) (run.Ask, error) {
	ask := run.Ask{Kind: run.AskEvent, Event: a.Event, Message: a.Origin.Name, Location: a.To.At, Client: a.To.Client}
	if a.To.Key != nil {
		// A run's address names its key as well, as event.from does.
		ask.Key = *a.To.Key
	}
	why, err := decide(env, f, a, &ask)
	switch {
	case why != "":
		ask.Undelivered, ask.Text, ask.Run = true, why, ""
		if !ask.Direct {
			ask.To = ""
		}
	case ask.Run != "":
		f.Started(ask.Location, ask.Key, ask.Run)
	}
	return ask, err
}

// decide fills in the run an ask goes to, or gives why it is not delivered.
func decide(env Env, f *Facts, a Ask, ask *run.Ask) (string, error) {
	to := a.To
	if why := addressed(to, a.Event.Name); why != "" {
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
		place := Place{to.At, ask.Key}
		t := f.Places[place]
		if t == nil {
			panic("delivery: Decide of a place not read: " + to.At + "#" + ask.Key)
		}
		id, starts, why := t.aim(to.At, to.Key != nil)
		if why != "" {
			return why, nil
		}
		if starts {
			// Named under the tree's client, from the sender's message, so
			// a carry-out done again names the same run.
			id = store.RootRun(t.File.Client, a.Origin.Time, a.Origin.Name)
			ask.Run = id
		}
		ask.To, receiver = id, t.Running
		if receiver == nil && t.File != nil {
			receiver = &Receiver{ID: id, Location: to.At, Tree: t.File.Tree, Definition: t.Definition}
		}
	}
	msg := message(a.Origin, ask, a.Event.Data)
	if receiver != nil {
		if why := receiver.Refuses(msg); why != "" {
			return why, nil
		}
	}
	data, err := env.ID.Write(store.Message(env.ID.Name, env.ID.Name, ask.Message), env.Now, time.Time{}, msg, env.ID.Card)
	return TooLarge(len(data)), err
}

// addressed says why an event is not delivered whatever run it would go to:
// the address is a client's or no location, or the event or the key is not
// one a send may name.
func addressed(to machine.Address, event string) string {
	switch {
	case to.Client != "":
		return "a client has no inbox"
	case !strings.HasPrefix(to.At, "/"):
		return fmt.Sprintf("%s is read from the tree's prefix, and the run is in no tree", to.At)
	}
	if err := store.CheckLocation(to.At); err != nil {
		return err.Error()
	}
	if machine.Reserved(event) {
		return fmt.Sprintf("no event can be sent under the name %q, which Corbie gives a machine itself", event)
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
// transient location's { at } always starts one.
func (t *Target) aim(at string, keyed bool) (to string, starts bool, why string) {
	switch {
	case t.Holder != "":
		return t.Holder, false, ""
	case t.File == nil:
		return "", false, fmt.Sprintf("nothing is recorded at %s", at)
	}
	if why := machine.Addressable(at, t.File.Lifetime, keyed); why != "" {
		return "", false, why
	}
	if !keyed && t.File.Lifetime != machine.LifetimeTransient {
		return "", false, fmt.Sprintf("no run of the singleton at %s is running", at)
	}
	if why := AtLimit(at, t.File.Runs, t.Runs); why != "" {
		return "", false, why
	}
	return "", true, ""
}

// AtLimit says why a location starts no further run, where as many runs
// count against its limits: { runs } as it allows.
func AtLimit(at string, limit, running int) string {
	if limit > 0 && running >= limit {
		return fmt.Sprintf("%s is at its limit of %d runs", at, limit)
	}
	return ""
}

// message is the message an ask writes, its event carrying data. An event
// sent to a key carries the start of a run, so one that arrives after the
// run with the key has ended starts a fresh one, and so does one that starts
// a run of a transient location.
func message(o Origin, ask *run.Ask, data any) *run.Message {
	sender, cause := o.From, o.Cause
	msg := &run.Message{Kind: run.KindSend, Run: ask.To, From: o.From.Run, To: addressOf(ask), Sender: &sender, Cause: &cause,
		Event: &machine.Event{Name: ask.Event.Name, Data: data}}
	if !ask.Direct && (ask.Key != "" || ask.Run != "") {
		mac := hmac.New(sha256.New, o.Seed)
		mac.Write([]byte("send\x00" + ask.Message))
		msg.Start = &run.Start{Location: ask.Location, Key: ask.Key, Run: ask.Run, Seed: mac.Sum(nil), Above: &run.Above{Depth: o.Depth + 1}}
	}
	return msg
}

// TooLarge says why a message of a size cannot be written, or "".
func TooLarge(size int) string {
	if size <= MaxMessage {
		return ""
	}
	return fmt.Sprintf("it is too large: it is %d bytes and a message may be %d; give large values as blobs", size, MaxMessage)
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
	if msg.To.At != r.Location && !(msg.To.At == "" && own) {
		return fmt.Sprintf("the run %s is not at %s", r.ID, msg.To.At)
	}
	def := r.Definition
	if def == nil {
		return ""
	}
	name, call := msg.Event.Name, IsCall(msg)
	switch {
	case !machine.Receives(def) && (call || !(msg.Start != nil && msg.Start.Run == r.ID)):
		// A send that starts a run of a flow or an agent is its start.
		return fmt.Sprintf("the run %s is a %s, which takes no sent event", r.ID, def.Type)
	case machine.Reserved(name) && !call || machine.Owns(def, name):
		return fmt.Sprintf("%q is the name of an event the run gives itself", name)
	case !own && !machine.ReceivesFrom(def, r.Tree, msg.Sender, name):
		return fmt.Sprintf("%s does not receive %s from %s", r.Location, name, AddressText(msg.Sender))
	}
	return ""
}

// IsCall says a message is the event call that a call job sent: its sender
// names the job. Only the controller writes the sender.
func IsCall(msg *run.Message) bool {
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
	if IsCall(msg) {
		return fmt.Sprintf("the call to %s was not delivered: %s", AddressText(msg.To), why)
	}
	return fmt.Sprintf("the event %s sent to %s was not delivered: %s", msg.Event.Name, AddressText(msg.To), why)
}
