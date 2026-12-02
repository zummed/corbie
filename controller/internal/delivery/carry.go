package delivery

import (
	"context"
	"path"
	"time"

	"github.com/zummed/corbie/blob"
	"github.com/zummed/corbie/identity"
	"github.com/zummed/corbie/machine"
	"github.com/zummed/corbie/run"
	"github.com/zummed/corbie/store"
)

// Reserve writes the key's file of each run the answers of a step start at
// a key, side by side, before Carry writes any of their messages: a later
// send to the key finds that run. It reserves for a step's calls of a keyed
// location and its send jobs as well.
func Reserve(ctx context.Context, env Env, asks []run.Ask) error {
	w := newWriter(ctx, env)
	var starts []*run.Ask
	for i := range asks {
		ask := &asks[i]
		if (ask.Kind == run.AskEvent || ask.Kind == run.AskCall) && ask.Key != "" && ask.Run != "" && !ask.Undelivered {
			starts = append(starts, ask)
		}
	}
	return store.Each(ctx, env.SideBySide, len(starts), func(i int) error {
		ask := starts[i]
		return w.reserve(ask.Run, slot{ask.Location, ask.Key}, store.Message(w.ctl, w.ctl, ask.Message), nil, false)
	})
}

// Carry carries out what Decide answered for an origin, once Reserve has
// written the key's file of a run it starts: it copies the blobs the event
// names into the receiving run's record, then writes the message, and a
// send job's result after it. A send or a call not delivered, or whose
// message cannot be written, is refused to its sender. Every write is
// only-if-new or only-if-unchanged, under a name the answer gives, so Carry
// done again changes nothing.
func Carry(ctx context.Context, env Env, o Origin, ask *run.Ask) error {
	w := newWriter(ctx, env)
	if ask.Undelivered {
		return w.refuse(refusalOf(o, ask), ask.Text)
	}
	name := store.Message(w.ctl, w.ctl, ask.Message)
	data, err := blob.CopyAll(ctx, env.Store, ask.Event.Data, w.ctl, blobsOf(w.ctl, ask))
	if err != nil {
		return err
	}
	why, err := w.write(name, message(o, ask, data))
	if err != nil {
		return err
	}
	if why == "" {
		return w.done(o, ask)
	}
	if ask.Key != "" && ask.Run != "" {
		// A run whose start was not written holds no key.
		if err := w.free(ask.Run, slot{ask.Location, ask.Key}); err != nil {
			return err
		}
	}
	return w.refuse(refusalOf(o, ask), why)
}

// A Sent is a message written for a send or a call, as it waits in the
// controller's own inbox.
type Sent struct {
	// Name is the message's full name, and Mark the mark it was read with.
	Name string
	Mark store.Mark
	// Time is when the message was written.
	Time    time.Time
	Message *run.Message
}

// Refuse tells the sender of a message written for a send or a call, which
// no run takes, why it was not delivered, and deletes the message
// only-if-unchanged. A send job ended done once its event was written, and
// is told by a note. The key's file written for a run the message would
// start is deleted first: that run never begins.
//
// The sender is told first and the message deleted after, so a stop
// between the two leaves no sender without its answer. A run's event to
// { at } or { at, key } is the one exception: another copy may have moved
// it on, so it is deleted first, and its sender told only where it was.
func Refuse(ctx context.Context, env Env, m Sent, why string) error {
	w := newWriter(ctx, env)
	msg := m.Message
	if s := msg.Start; msg.Kind == run.KindSend && s != nil && s.Key != "" && s.Run == msg.Run {
		if err := w.free(s.Run, slot{s.Location, s.Key}); err != nil {
			return err
		}
	}
	r := refusalOfSent(m)
	if r.o.From.Client != "" || msg.Kind != run.KindSend || msg.To.Run != "" {
		if err := w.refuse(r, why); err != nil {
			return err
		}
		_, err := env.Store.Delete(ctx, m.Name, store.OnlyIfUnchanged(m.Mark))
		return err
	}
	gone, err := env.Store.Delete(ctx, m.Name, store.OnlyIfUnchanged(m.Mark))
	if err != nil || !gone {
		return err
	}
	return w.refuse(r, why)
}

// A writer writes what delivery writes for one caller.
type writer struct {
	ctx context.Context
	env Env
	ctl string
}

func newWriter(ctx context.Context, env Env) *writer {
	return &writer{ctx: ctx, env: env, ctl: env.ID.Name}
}

// A refusal is a send or a call that was not delivered, as its sender is
// told.
type refusal struct {
	// o is the sender, and message the name of the message written, or to
	// be written, for the send or the call.
	o       Origin
	message string
	// job is the job that fails: a send job not yet sent, or a call job. A
	// send action, and a send job that ended done, have none.
	job   string
	event string
	call  bool
	to    *machine.Address
}

// refusalOf is the refusal of what Decide answered.
func refusalOf(o Origin, ask *run.Ask) refusal {
	r := refusal{o: o, message: ask.Message, event: ask.Event.Name, call: ask.Kind == run.AskCall, to: addressOf(ask)}
	if ask.Job != nil {
		r.job = ask.Name
	}
	return r
}

// refusalOfSent is the refusal of a message written for a send or a call:
// an event, or the start of a run a call starts.
func refusalOfSent(m Sent) refusal {
	msg := m.Message
	r := refusal{message: path.Base(m.Name)}
	if msg.Sender != nil {
		r.o.From = *msg.Sender
	}
	if msg.Cause != nil {
		r.o.Cause = *msg.Cause
	}
	if msg.Kind == run.KindStart {
		r.call, r.to = true, &machine.Address{At: msg.Start.Location}
		if msg.Start.Above != nil {
			r.job = msg.Start.Above.CallJob
		}
		return r
	}
	r.event, r.to, r.call = msg.Event.Name, msg.To, isCall(msg)
	if r.call {
		r.job = msg.Sender.Job
	}
	return r
}

// refuse tells a sender why its send or its call was not delivered: a
// client by its receipt, a job by its failure under the name of the
// message with .failed, which is not tried again, and any other sender by a
// note under that name with .note.
func (w *writer) refuse(r refusal, why string) error {
	switch {
	case r.o.From.Client != "":
		return w.receipt(r.o, why)
	case r.o.From.Run == "":
		return nil // no sender is named
	}
	cause := r.o.Cause
	text := notDelivered(r.event, r.call, r.to, why)
	if r.job == "" {
		msg := &run.Message{Kind: run.KindNote, Run: r.o.From.Run, From: r.o.From.Run, Cause: &cause, Note: text}
		_, err := w.write(store.Message(w.ctl, w.ctl, r.message+".note"), msg)
		return err
	}
	msg := &run.Message{Kind: run.KindResult, Run: r.o.From.Run, From: r.o.From.Run, Cause: &cause, Result: &run.Result{
		Job: r.job, Status: machine.StatusError, Error: &machine.Error{Status: machine.StatusError, Error: text}, Final: true}}
	_, err := w.write(store.Message(w.ctl, w.ctl, r.message+".failed"), msg)
	return err
}

// receipt refuses a client's message in its receipt, sealed to the client
// and good for a day. A client the controller holds no card for is written
// nothing.
func (w *writer) receipt(o Origin, why string) error {
	id, s := w.env.ID, w.env.Store
	client, err := identity.ReadTrust(w.ctx, s, id.Card, o.From.Client)
	if err != nil || client == nil {
		if altered(err) {
			err = nil
		}
		return err
	}
	name := store.Receipt(w.ctl, o.From.Client, o.Cause.Message)
	data, err := id.Write(name, w.env.Now, w.env.Now.Add(run.ReceiptLife), &run.Receipt{Refused: why}, client.Card)
	if err != nil {
		return err
	}
	_, err = s.Write(w.ctx, name, data, store.OnlyIfNew)
	return err
}

// done ends a send job done, with no output, once its event is written,
// under the name of its message with .done. A call job waits for the run
// it called.
func (w *writer) done(o Origin, ask *run.Ask) error {
	if ask.Job == nil || ask.Kind == run.AskCall {
		return nil
	}
	msg := &run.Message{Kind: run.KindResult, Run: o.From.Run, From: o.From.Run,
		Result: &run.Result{Job: ask.Name, Status: run.Done, Final: true}}
	_, err := w.write(store.Message(w.ctl, w.ctl, ask.Message+".done"), msg)
	return err
}

// write writes a message into the controller's own inbox only-if-new,
// sealed to the controller. It says why it cannot, where the name holds
// another message: a carry-out done again finds this same message there,
// or finds it gone.
func (w *writer) write(name string, msg *run.Message) (string, error) {
	id, s := w.env.ID, w.env.Store
	data, err := id.Write(name, w.env.Now, time.Time{}, msg, id.Card)
	if err != nil {
		return "", err
	}
	written, err := s.Write(w.ctx, name, data, store.OnlyIfNew)
	if err != nil || written {
		return "", err
	}
	data, mark, err := s.Read(w.ctx, name)
	if err != nil || mark == store.None {
		return "", err
	}
	var there run.Message
	_, err = identity.Read(data, name, id.Card, id, &there)
	// An event sent to a key may have been moved on to another run.
	if err == nil && there.Kind == msg.Kind && there.From == msg.From && (there.Run == msg.Run || msg.Kind == run.KindSend) {
		return "", nil
	}
	return "its name is taken by another message: " + name, nil
}

// addressOf is the address an answer sends to.
func addressOf(ask *run.Ask) *machine.Address {
	to := &machine.Address{At: ask.Location, Client: ask.Client}
	switch {
	case ask.Direct:
		to.Run = ask.To
	case ask.Key != "":
		key := ask.Key
		to.Key = &key
	}
	return to
}
