package controller

import (
	"fmt"
	"strings"
	"time"

	"github.com/zummed/corbie/controller/internal/delivery"
	"github.com/zummed/corbie/identity"
	"github.com/zummed/corbie/machine"
	"github.com/zummed/corbie/permission"
	"github.com/zummed/corbie/run"
	"github.com/zummed/corbie/store"
)

// An event sent to a run by its address is a message the controller writes
// in its own inbox. These are the rules every part of this file keeps:
//
//  1. A message that starts a run at a key writes the key's file for that
//     run before it is written, so every later send finds the run. The run
//     takes the file, only-if-new or as its own, once its first step is
//     worked out and before the step is written, so a run that loses writes
//     no step. A singleton's key is the empty key. Only delivery reads or
//     writes a key's file.
//  2. The step that ends a run is written first and the file is deleted
//     after, so a run that has the key is running or has just ended.
//  3. An event sent to a singleton's { at } or to { at, key } leaves the
//     inbox only when a step of a running run used it. Until then it stays
//     under the name its sender's step gave it, and where its run has ended,
//     or lost its key, the message is rewritten in place to name the run
//     that has the key.
//  4. An event sent to { at, run } goes to that run alone, and is noted as
//     undelivered when that run cannot take it.
//  5. An event sent to a transient location's { at } starts a new run, as a
//     key no other send names would. The run takes a key file under its own
//     ID only where its file has limits: { runs }, so that it is counted.
//
// So a send reads the file once and fixes the run it goes to in its step. A
// carry-out done again goes to the same run, which has heard it.

// isSend says an arrival is an event the controller carried for a run or a
// client that sent it to an address. No other party writes one.
func (a *arrival) isSend() bool {
	return !a.wake && a.msg.Kind == run.KindSend && a.kind == identity.Controller && a.msg.To != nil
}

// movable says an arrival is an event sent to a singleton's { at } or to
// { at, key }, which goes on to the run that has the key now.
func (a *arrival) movable() bool { return a.isSend() && a.msg.To.Run == "" && !a.fresh() }

// fresh says an arrival is an event sent to a transient location's { at },
// which starts a run of its own and goes nowhere else.
func (a *arrival) fresh() bool {
	return a.isSend() && a.msg.To.Run == "" && a.msg.To.Key == nil && a.msg.Start != nil
}

// starts says an arrival starts a run: a start, or an event sent to a
// key that names the run it starts.
func (a *arrival) starts(id string) bool {
	if a.wake || a.msg.Start == nil {
		return false
	}
	return a.msg.Kind == run.KindStart || a.isSend() && a.msg.Start.Run == id
}

// senderOf names the sender of a message the controller wrote for a run:
// the run, or client:<name> for a client.
func senderOf(msg *run.Message) string {
	if msg.Sender != nil && msg.Sender.Client != "" {
		return "client:" + msg.Sender.Client
	}
	return msg.From
}

// clientPrefix begins the name of the message the controller writes for a
// client's send, followed by the client and the name of its own message.
const clientPrefix = "client."

// client gives the client a message answers to and the name of its message:
// a client's own, or the one the controller wrote for a client's send or
// call.
func (a *arrival) client() (sender, message string, ok bool) {
	switch {
	case a.wake:
		return "", "", false
	case a.kind == identity.Client:
		return a.sender, a.name, true
	case a.isSend() && a.msg.Sender != nil && a.msg.Sender.Client != "":
		base := a.name[strings.LastIndexByte(a.name, '/')+1:]
		return a.msg.Sender.Client, strings.TrimPrefix(base, clientPrefix+a.msg.Sender.Client+"."), true
	case a.kind == identity.Controller && a.msg.Kind == run.KindStart && isCall(a.msg.Start) && a.msg.Start.Above.CallReceipt != nil:
		// The start of a run a client called answers the client's call.
		call := a.msg.Start.Above.CallReceipt
		return call.Client, call.Message, true
	}
	return "", "", false
}

// keyOf gives the key an address names: none for { at } and { at, run }.
func keyOf(a *machine.Address) string {
	if a.Key == nil {
		return ""
	}
	return *a.Key
}

// sendingTo is one sender's events to one key at one location.
type sendingTo struct{ from, at, key string }

// sendingAt is one sender's events to one location.
type sendingAt struct{ from, at string }

// ahead is what the inbox holds of each sender's events to keys, in the
// order it is read.
type ahead struct {
	to   map[sendingTo]string          // the run the earliest goes to
	held map[sendingTo]bool            // one waits, and so does every later one
	at   map[sendingAt]map[string]bool // every run they go to
}

// behind says whether an event sent to an address must wait for the next
// pass. One sent to { at } or { at, key } waits while an earlier one from
// the same sender to the same key is on its way to another run, and is taken
// first. One sent to { at, run } waits while an earlier one from the same
// sender to the same location goes to another run: it may be moving on to
// that run, and it is taken first. It is why an event is never heard out of
// order. The inbox is read in order.
func (p *pass) behind(a *arrival, seen *ahead) bool {
	if !a.isSend() || a.fresh() {
		return false
	}
	msg := a.msg
	at := sendingAt{senderOf(msg), msg.To.At}
	if msg.To.Run != "" {
		for id := range seen.at[at] {
			if id != msg.To.Run {
				p.later()
				return true
			}
		}
		return false
	}
	if seen.at[at] == nil {
		seen.at[at] = map[string]bool{}
	}
	seen.at[at][msg.Run] = true
	to := sendingTo{at.from, at.at, keyOf(msg.To)}
	id, ok := seen.to[to]
	switch {
	case !ok:
		seen.to[to] = msg.Run
		return false
	case id == msg.Run && !seen.held[to]:
		return false
	}
	// Once one waits, every later one to the key waits behind it.
	seen.held[to] = true
	p.later()
	return true
}

// nothingAt is why a send, a call or a start goes to no run at a location
// with no file.
func nothingAt(at string) string { return fmt.Sprintf("nothing is recorded at %s", at) }

// notKeyed is why a call or a send that names a key goes to no run at a
// location that is not keyed.
func notKeyed(at string) string { return machine.Addressable(at, machine.LifetimeTransient, true) }

// sendsTo says a request sends to a run by its address.
func sendsTo(r machine.Request) bool { return r.Send != nil && r.Send.At != nil }

// refusedSend says why a send to a location is refused, if it is: a layer
// of the run refuses it, or its tree client is not known to the controller.
// The layers are the sender's own lists, those of the definition for a send
// action and those of the job for a call, and the lists the run was started
// under, read from the tree's prefix, and then its tree client's ceiling,
// which is written in full. The runner's ceiling takes no part: no runner
// carries a send.
func (b *build) refusedSend(at string, layers []permission.Layer) (*machine.Error, error) {
	return b.refused(permission.Send, at, layers)
}

// refused says why a job may not use a permission: a layer of the job, or
// its tree client's ceiling, does not hold it.
func (b *build) refused(kind, value string, layers []permission.Layer) (*machine.Error, error) {
	if r := (&permission.Set{Layers: layers, Prefix: b.st.Tree}).Check(kind, value); r != nil {
		return denied(r), nil
	}
	name := store.RunClient(b.id)
	client, err := b.p.trusted(name)
	if err != nil {
		return nil, err
	}
	if client == nil {
		return b.p.failf("the client %q is not known to the controller", name), nil
	}
	if r := overCeiling(client, kind, value); r != nil {
		return denied(r), nil
	}
	return nil, nil
}

// denied is a permission's refusal as the error of what was refused.
func denied(r *permission.Refusal) *machine.Error {
	return &machine.Error{Status: machine.StatusDenied, Error: r.Error(), Refused: r.What, Layer: r.Layer, Fix: r.Fix}
}

// overCeiling says why a client's ceiling does not hold a permission, if it
// does not. It is the one check of a ceiling: for a run's send, call and
// act, a client's send and call, and a client's submit.
func overCeiling(client *identity.Trust, kind, value string) *permission.Refusal {
	return (&permission.Set{Layers: []permission.Layer{ceilingOf(client)}}).Check(kind, value)
}

// ceilingOf is a client's ceiling as a layer, by name.
func ceilingOf(client *identity.Trust) permission.Layer {
	ceiling := client.Ceiling
	ceiling.Name = fmt.Sprintf("the ceiling of the client %q", client.Card.Name)
	ceiling.Fix = fmt.Sprintf("the controller's owner runs: corbie controller enrol %s --allow %%s", client.Card.Name)
	return ceiling
}

// sendTo takes a machine's request to send an event to a run by its
// address. A send the run's own layers refuse ends the run as denied, and it
// says so; one that cannot be delivered is noted in the record and fails
// nothing. A send to the address of a call the run took answers the call.
func (b *build) sendTo(s *machine.Send) (denied bool) {
	event := &machine.Event{Name: s.Event, Data: s.Data}
	if s.At.Job != "" {
		b.answerCall(&run.Ask{Kind: run.AskEvent, Event: event}, s)
		return false
	}
	to, ok := b.locationOf(s.At)
	if ok {
		if b.read.Unfilled != "" {
			b.end(run.Failed, nil, b.p.failf("%s", b.read.Unfilled))
			return true
		}
		own := fmt.Sprintf("the definition of %q", b.def.Name)
		layer := permission.Layer{Name: own, Allow: b.read.Allow, Deny: b.def.Deny, Fix: "add the line %s to the allow list of " + own}
		refused, err := b.refusedSend(to.At, append([]permission.Layer{layer}, b.st.Above.Layers...))
		if err != nil {
			b.err = err
			return true
		}
		if refused != nil {
			b.end(run.Failed, nil, refused)
			return true
		}
		b.used(permission.Send + ":" + to.At)
	}
	ask, ok := b.deliver(delivery.Ask{Origin: b.origin("send"), To: to, Event: event})
	if !ok {
		return true
	}
	b.ask(ask)
	return false
}

// sendJob asks delivery for a send job's event. The job ends done, with no
// output, once the event is written, and fails when it is not delivered. A
// send to the address of a call the run took answers the call.
func (b *build) sendJob(job *run.Going) {
	s := job.Send
	event := &machine.Event{Name: s.Event, Data: s.Data}
	if s.At.Job != "" {
		b.answerCall(&run.Ask{Kind: run.AskEvent, Name: job.Full(), Job: &job.Job, Message: b.message("send"), Event: event}, s)
		return
	}
	to, ok := b.locationOf(s.At)
	if ok {
		b.used(permission.Send + ":" + to.At)
	}
	if ask, ok := b.deliver(delivery.Ask{Origin: b.origin("send"), To: to, Event: event, Job: &job.Job, Name: job.Full()}); ok {
		b.ask(ask)
	}
}

// deliver asks delivery where a send or a call of the step goes, once what
// its address has is read. It says whether it could: the store may fail.
func (b *build) deliver(a delivery.Ask) (run.Ask, bool) {
	env := b.p.env()
	if err := b.facts.Read(b.p.ctx, env, []machine.Address{a.To}); err != nil {
		b.err = err
		return run.Ask{}, false
	}
	ask, err := delivery.Decide(env, &b.facts, a)
	if err != nil {
		b.err = err
		return run.Ask{}, false
	}
	return ask, true
}

// origin is the step as it asks for a delivery, under the name of a new
// message.
func (b *build) origin(what string) delivery.Origin {
	return originOf(b.id, b.st, b.step.Number, b.time, b.message(what))
}

// locationOf gives an address with its location read from the run's tree,
// and says whether a send there needs send: for it: the address names a
// location a store holds, and no client and no call to answer.
func (b *build) locationOf(addr *machine.Address) (machine.Address, bool) {
	to := b.resolved(addr)
	return to, to.Job == "" && to.Client == "" && store.CheckLocation(to.At) == nil
}

// resolved gives an address with its location read from the run's tree. One
// the run cannot read, in no tree, is left as it is written.
func (b *build) resolved(addr *machine.Address) machine.Address {
	to := *addr
	if to.Client == "" && (strings.HasPrefix(to.At, "/") || b.st.Tree != "") {
		to.At = machine.Resolve(b.st.Tree, to.At)
	}
	return to
}

// originOf is a step of a run that asks for a delivery under a message's
// name.
func originOf(id string, st *run.State, step int, at time.Time, name string) delivery.Origin {
	return delivery.Origin{From: *runOf(id, st).Address(), Cause: run.Cause{Run: id, Step: step}, Time: at, Name: name,
		Seed: st.Seed, Depth: st.Above.Depth}
}

// addressAt gives the location an address names, read from the run's tree,
// or why a send to it is not delivered.
func (b *build) addressAt(addr *machine.Address) (at, why string) {
	switch {
	case addr.Client != "":
		return "", "a client has no inbox"
	case !strings.HasPrefix(addr.At, "/") && b.st.Tree == "":
		return "", fmt.Sprintf("%s is read from the tree's prefix, and the run is in no tree", addr.At)
	}
	at = machine.Resolve(b.st.Tree, addr.At)
	return at, noLocation(at)
}

// noLocation says why a send to a location written in full is not
// delivered: it is no name a store holds.
func noLocation(at string) string {
	if err := store.CheckLocation(at); err != nil {
		return err.Error()
	}
	return ""
}

// noEvent says why an event is not delivered whatever run it would go to,
// for a run's send and a client's alike: its name is one Corbie gives a
// machine itself, or its key is no key.
func noEvent(to *machine.Address, event string) string {
	if machine.Reserved(event) {
		return fmt.Sprintf("no event can be sent under the name %q, which Corbie gives a machine itself", event)
	}
	if to.Key != nil && to.Job == "" && to.Run == "" {
		if err := machine.CheckKey(*to.Key); err != nil {
			return err.Error()
		}
	}
	return ""
}

// ownStart says a message is the one that started the run, here again
// from a carry-out done again. Another that would have started it, had it
// sorted first, is an event like any other.
func ownStart(st *run.State, id string, a *arrival) bool {
	return a.starts(id) && a.msg.Cause != nil && *a.msg.Cause == st.Above.Cause
}

// sent takes an event sent to the run by its address.
func (b *build) sent(a *arrival) {
	if ownStart(b.st, b.id, a) || !b.hear(a) {
		b.drop(a)
		return
	}
	if err := b.load(false); err != nil {
		if b.err == nil {
			// The step fails the run for its definition, as any step does.
			b.give(machine.Event{Name: a.msg.Event.Name, Data: a.msg.Event.Data, Sender: a.msg.Sender}, a)
		}
		return
	}
	b.took(a.msg.Sender)
	b.give(machine.Event{Name: a.msg.Event.Name, Data: a.msg.Event.Data, Sender: a.msg.Sender}, a)
}

// undeliver leaves out an event sent to the run by its address, which it
// does not take: the sender is told why.
func (b *build) undeliver(a *arrival, why string) {
	b.out.dropped = append(b.out.dropped, dropped{a: a, note: why})
}

// move leaves an event sent to { at } or { at, key } out of a run that
// cannot take it: it goes on to the run that has the key.
func (b *build) move(a *arrival) { b.out.dropped = append(b.out.dropped, dropped{a: a, move: true}) }

// told asks for what tells the sender of an event, which a step left out,
// why it was not delivered.
func (b *build) told(a *arrival, why string) {
	if delivery.IsCall(a.msg) {
		// A call that is not delivered fails its job.
		b.ask(run.Ask{Kind: run.AskAnswer, To: a.msg.From, Answer: a.msg.Sender.Job, Message: b.message("answer"),
			Error: &machine.Error{Status: machine.StatusError, Error: delivery.NotDelivered(a.msg, why)}, Final: true})
		return
	}
	if client, message, ok := a.client(); ok {
		b.ask(run.Ask{Kind: run.AskReceipt, Sender: client, Message: message, Receipt: &run.Receipt{Refused: why}})
		return
	}
	b.ask(run.Ask{Kind: run.AskTell, To: a.msg.From, Message: noteName(a.name), Text: delivery.NotDelivered(a.msg, why)})
}

// noteName is the name of the note that a message was not delivered.
func noteName(message string) string {
	return message[strings.LastIndexByte(message, '/')+1:] + ".note"
}

// held gives the key's file a run holds, and says whether it holds one: its
// key's, for a keyed run or a singleton, or its own ID's, for a transient
// run its location counts.
func held(id string, st *run.State) (delivery.Place, bool) {
	switch {
	case st.Lifetime == machine.LifetimeKeyed || st.Lifetime == machine.LifetimeSingleton:
		return delivery.Place{At: st.Location, Key: st.Key}, true
	case st.Counted:
		return delivery.Place{At: st.Location, Key: id}, true
	}
	return delivery.Place{}, false
}

// claim takes the key's file a run's first step claims, before the step is
// written. A run that loses writes no step: a send that started it moves on
// to the run that has the key, and any other start is left. A start its
// location's limit refuses starts no run.
func (p *pass) claim(id string, t *taken) (*taken, error) {
	holder, why, err := delivery.Take(p.ctx, p.env(), *t.claim)
	if err != nil || holder == "" && why == "" {
		return t, err
	}
	b := &build{p: p, id: id}
	b.out.rest = t.rest
	switch {
	case why != "":
		b.notStarted(t.start, why)
	case t.start.isSend():
		b.move(t.start)
	default:
		b.drop(t.start)
	}
	return &b.out, nil
}

// startsAtKey gives the start of a message to a key that names the run it
// starts, and says whether it is one.
func startsAtKey(msg *run.Message) (*run.Start, bool) {
	s := msg.Start
	return s, msg.Kind == run.KindSend && msg.To != nil && s != nil && s.Key != "" && s.Run != "" && s.Run == msg.Run
}

// tell writes a note into a run's record, as a step of the controller's own,
// whether or not the run has ended. Its cause is the step the note is about.
func (p *pass) tell(to, from, message, text string, cause *run.Cause) error {
	msg := &run.Message{Kind: run.KindNote, Run: to, From: from, Note: text, Cause: cause}
	_, err := p.send(store.Message(p.ctl, p.ctl, message), noEnd, msg, p.c.ID.Card)
	return err
}

// undeliver deletes an event sent to an address that no step took, and then
// tells its sender why. Another copy may have moved it on since: then it
// stays, and it has not been lost.
//
// A client is answered first, and then the message is deleted: stopped
// between the two the other way round, the controller would leave it with no
// answer and nothing waiting that would give one. Before either, the key's
// file written for the run the message starts is deleted: that run never
// begins.
func (p *pass) undeliver(a *arrival, why string) error {
	if s, ok := startsAtKey(a.msg); ok {
		if err := delivery.Free(p.ctx, p.env(), s.Run, delivery.Place{At: s.Location, Key: s.Key}); err != nil {
			return err
		}
	}
	if client, message, ok := a.client(); ok {
		if err := p.writeReceipt(client, message, &run.Receipt{Refused: why}); err != nil {
			return err
		}
		_, err := p.store.Delete(p.ctx, a.name, store.OnlyIfUnchanged(a.mark))
		return err
	}
	gone, err := p.store.Delete(p.ctx, a.name, store.OnlyIfUnchanged(a.mark))
	if err != nil || !gone {
		return err
	}
	if delivery.IsCall(a.msg) {
		// A call that is not delivered fails its job.
		failure := &machine.Error{Status: machine.StatusError, Error: delivery.NotDelivered(a.msg, why)}
		msg := jobFailed(a.msg.From, a.msg.Run, a.msg.Sender.Job, a.msg.Cause, failure, true)
		_, err := p.send(store.Message(p.ctl, p.ctl, noteName(a.name)), noEnd, msg, p.c.ID.Card)
		return err
	}
	return p.tell(a.msg.From, a.msg.Run, noteName(a.name), delivery.NotDelivered(a.msg, why), a.msg.Cause)
}

// redirect moves on an event sent to { at } or { at, key } whose run cannot
// take it: delivery rewrites it in place for the run that has the key now,
// or the run it starts. One that is not delivered is deleted, and its
// sender is told why.
func (p *pass) redirect(a *arrival) error {
	why, err := delivery.Move(p.ctx, p.env(), delivery.Moved{Name: a.name, Mark: a.mark, Sent: a.sent, Message: a.msg})
	if err != nil {
		return err
	}
	if why != "" {
		return p.undeliver(a, why)
	}
	p.later()
	return nil
}

// route takes a client's send to an address. Delivery names the run it
// goes to and writes it to the controller itself, as a message named from
// the client's, which the receiving run answers; or it refuses it in the
// client's receipt. The client's message is deleted after. A route done
// again writes nothing more.
func (p *pass) route(a *arrival) error {
	o := p.clientOrigin(a)
	done, err := p.already(a, o.Name)
	if err == nil && !done {
		err = p.sendFor(a, o)
	}
	if err != nil {
		return err
	}
	_, err = p.store.Delete(p.ctx, a.name, store.Overwrite)
	return err
}

// sendFor delivers a client's send, or refuses it in the client's receipt:
// one past its life, one to no address, and one its ceiling refuses, which
// is denied. A send to a location in a tree of the client's own, or to a
// run of its own, needs no send: entry.
func (p *pass) sendFor(a *arrival, o delivery.Origin) error {
	to, env := *a.msg.To, p.env()
	own := to.At == "" && store.CheckRun(to.Run) == nil && store.RunClient(to.Run) == a.sender
	switch err := to.Check(); {
	case !a.good(p.now):
		return p.writeReceipt(a.sender, a.name, &run.Receipt{Refused: tooLate(a)})
	case err != nil && !own:
		return p.writeReceipt(a.sender, a.name, &run.Receipt{Refused: err.Error()})
	}
	var facts delivery.Facts
	if err := facts.Read(p.ctx, env, []machine.Address{to}); err != nil {
		return err
	}
	owner := own || to.Run != "" && store.RunClient(to.Run) == a.sender
	if t := facts.Places[delivery.Place{At: to.At, Key: keyOf(&to)}]; to.Run == "" && t != nil && t.File != nil {
		owner = t.File.Client == a.sender
	}
	if !owner && to.Client == "" && strings.HasPrefix(to.At, "/") && store.CheckLocation(to.At) == nil {
		r, err := p.overClientCeiling(a.sender, to.At)
		if err != nil {
			return err
		}
		if r != nil {
			return p.writeReceipt(a.sender, a.name, r)
		}
	}
	ask, err := delivery.Decide(env, &facts, delivery.Ask{Origin: o, To: to, Event: a.msg.Event})
	if err != nil {
		return err
	}
	if err := delivery.Reserve(p.ctx, env, []run.Ask{ask}); err != nil {
		return err
	}
	p.later()
	return delivery.Carry(p.ctx, env, o, &ask)
}

// clientOrigin is a client's send or call as it asks for a delivery. A run
// it starts is named from the message's sent time and name, and seeded with
// the controller's secret of the two, so the message delivered again starts
// the same run with the same seed, and no client can work the seed out.
func (p *pass) clientOrigin(a *arrival) delivery.Origin {
	base := a.name[strings.LastIndexByte(a.name, '/')+1:]
	return delivery.Origin{From: machine.Address{Client: a.sender}, Cause: run.Cause{Client: a.sender, Message: base, Principal: a.msg.Principal},
		Time: a.sent, Name: clientPrefix + a.sender + "." + base, Seed: p.c.ID.Secret([]byte(a.name + "\x00" + a.sent.Format(time.RFC3339Nano)))}
}

// already says whether a client's send or call was carried out already: it
// has its receipt, or the message the controller writes for it, under the
// name given, is there. The run takes what was written, whatever has
// changed since.
func (p *pass) already(a *arrival, name string) (bool, error) {
	answered, err := p.answered(a)
	if err != nil || answered {
		return answered, err
	}
	_, mark, err := p.store.Read(p.ctx, store.Message(p.ctl, p.ctl, name))
	return mark != store.None, err
}

// overClientCeiling gives a client's send or call to a location its ceiling
// refuses as the receipt that refuses it, denied, with what was refused,
// the layer and the fix; or nil.
func (p *pass) overClientCeiling(sender, at string) (*run.Receipt, error) {
	client, err := p.trusted(sender)
	if err != nil || client == nil {
		return nil, err
	}
	if r := overCeiling(client, permission.Send, at); r != nil {
		return &run.Receipt{Refused: r.Error(), Denied: denied(r)}, nil
	}
	return nil, nil
}

// later says there is more for the next pass to do at once.
func (p *pass) later() {
	p.mu.Lock()
	p.more = true
	p.mu.Unlock()
}
