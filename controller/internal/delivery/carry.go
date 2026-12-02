package delivery

import (
	"cmp"
	"context"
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
	c := &carrier{ctx: ctx, env: env, ctl: env.ID.Name}
	var starts []*run.Ask
	for i := range asks {
		ask := &asks[i]
		if (ask.Kind == run.AskEvent || ask.Kind == run.AskCall) && ask.Key != "" && ask.Run != "" && !ask.Undelivered {
			starts = append(starts, ask)
		}
	}
	return store.Each(ctx, env.SideBySide, len(starts), func(i int) error {
		ask := starts[i]
		return c.reserve(ask.Run, ask.Location, ask.Key, store.Message(c.ctl, c.ctl, ask.Message), false)
	})
}

// Carry carries out what Decide answered for an origin, once Reserve has
// written the key's file of a run it starts: it copies the blobs the event
// names into the receiving run's record, then writes the message, and a
// send job's result after it. A send action not delivered, or whose message
// cannot be written, is noted in the sender's record; a send job or a call
// job fails, and a client's receipt refuses it. Every write is only-if-new or only-if-unchanged, under a name
// the answer gives, so Carry done again changes nothing.
func Carry(ctx context.Context, env Env, o Origin, ask *run.Ask) error {
	c := &carrier{ctx: ctx, env: env, ctl: env.ID.Name}
	if ask.Undelivered {
		return c.refused(o, ask, ask.Text)
	}
	name := store.Message(c.ctl, c.ctl, ask.Message)
	data, err := blob.CopyAll(ctx, env.Store, ask.Event.Data, c.ctl, store.Blobs(c.ctl, cmp.Or(ask.To, ask.Run)))
	if err != nil {
		return err
	}
	why, err := c.write(name, message(o, ask, data))
	if err != nil {
		return err
	}
	if why == "" {
		return c.done(o, ask)
	}
	if ask.Key != "" && ask.Run != "" {
		// A run whose start was not written holds no key.
		if err := c.unreserve(ask.Run, ask.Location, ask.Key, name); err != nil {
			return err
		}
	}
	return c.refused(o, ask, why)
}

// A carrier carries out one answer.
type carrier struct {
	ctx context.Context
	env Env
	ctl string
}

// refused tells the sender why its send or its call was not delivered: a
// send action by a note under the name of its message with .note, a job by
// its failure, under that name with .failed, which is not tried again, and
// a client by its receipt.
func (c *carrier) refused(o Origin, ask *run.Ask, why string) error {
	if o.From.Client != "" {
		return c.receipt(o, why)
	}
	cause := o.Cause
	text := notDelivered(ask.Event.Name, ask.Kind == run.AskCall, addressOf(ask), why)
	if ask.Job == nil {
		msg := &run.Message{Kind: run.KindNote, Run: o.From.Run, From: o.From.Run, Cause: &cause, Note: text}
		_, err := c.write(store.Message(c.ctl, c.ctl, ask.Message+".note"), msg)
		return err
	}
	msg := &run.Message{Kind: run.KindResult, Run: o.From.Run, From: o.From.Run, Cause: &cause, Result: &run.Result{
		Job: ask.Name, Status: machine.StatusError, Error: &machine.Error{Status: machine.StatusError, Error: text}, Final: true}}
	_, err := c.write(store.Message(c.ctl, c.ctl, ask.Message+".failed"), msg)
	return err
}

// receipt refuses a client's message in its receipt, sealed to the client
// and good for a day. A client the controller holds no card for is written
// nothing.
func (c *carrier) receipt(o Origin, why string) error {
	id, s := c.env.ID, c.env.Store
	client, err := identity.ReadTrust(c.ctx, s, id.Card, o.From.Client)
	if err != nil || client == nil {
		if altered(err) {
			err = nil
		}
		return err
	}
	name := store.Receipt(c.ctl, o.From.Client, o.Cause.Message)
	data, err := id.Write(name, c.env.Now, c.env.Now.Add(run.ReceiptLife), &run.Receipt{Refused: why}, client.Card)
	if err != nil {
		return err
	}
	_, err = s.Write(c.ctx, name, data, store.OnlyIfNew)
	return err
}

// done ends a send job done, with no output, once its event is written,
// under the name of its message with .done. A call job waits for the run
// it called.
func (c *carrier) done(o Origin, ask *run.Ask) error {
	if ask.Job == nil || ask.Kind == run.AskCall {
		return nil
	}
	msg := &run.Message{Kind: run.KindResult, Run: o.From.Run, From: o.From.Run,
		Result: &run.Result{Job: ask.Name, Status: run.Done, Final: true}}
	_, err := c.write(store.Message(c.ctl, c.ctl, ask.Message+".done"), msg)
	return err
}

// write writes a message into the controller's own inbox only-if-new,
// sealed to the controller. It says why it cannot, where the name holds
// another message: a carry-out done again finds this same message there,
// or finds it gone.
func (c *carrier) write(name string, msg *run.Message) (string, error) {
	id, s := c.env.ID, c.env.Store
	data, err := id.Write(name, c.env.Now, time.Time{}, msg, id.Card)
	if err != nil {
		return "", err
	}
	written, err := s.Write(c.ctx, name, data, store.OnlyIfNew)
	if err != nil || written {
		return "", err
	}
	data, mark, err := s.Read(c.ctx, name)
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

// reserve writes a key's file for the run a message to the key starts,
// before the message is written, so a later send to the key finds that run.
// A run that has begun has taken its key already, or has ended and freed
// it, and is left as it is. A file naming another run that has the key is
// kept, but where it is replaced: the run loses as it starts, and its start
// moves on. A file whose run has ended, or never began, is replaced.
func (c *carrier) reserve(id, location, key, start string, replace bool) error {
	step, err := c.current(id)
	if err != nil || step != nil {
		return err
	}
	at := store.Key(c.ctl, location, key)
	for {
		file, mark, err := c.key(at, key)
		if err != nil {
			return err
		}
		how := store.OnlyIfNew
		if mark != store.None {
			how = store.OnlyIfUnchanged(mark)
		}
		if file != nil && file.Run == id {
			return nil
		}
		if file != nil && !replace {
			if live, err := c.live(file); err != nil || live {
				return err
			}
		}
		data, err := c.env.ID.Write(at, c.env.Now, time.Time{}, run.KeyFile{Key: key, Run: id, Start: start}, c.env.ID.Card)
		if err != nil {
			return err
		}
		if written, err := c.env.Store.Write(c.ctx, at, data, how); err != nil || written {
			return err
		}
		// The file changed under the write: read it again.
	}
}

// unreserve deletes the key's file written for the run a message starts,
// where the message was not written: a file left would count against
// limits: { runs }.
func (c *carrier) unreserve(id, location, key, start string) error {
	at := store.Key(c.ctl, location, key)
	file, mark, err := c.key(at, key)
	if err != nil || file == nil || file.Run != id || file.Start != start {
		return err
	}
	_, err = c.env.Store.Delete(c.ctx, at, store.OnlyIfUnchanged(mark))
	return err
}

// key reads a key's file: nil where there is none or it does not check.
func (c *carrier) key(at, key string) (*run.KeyFile, store.Mark, error) {
	file, mark, err := run.ReadKey(c.ctx, c.env.Store, c.env.ID.Card, c.env.ID, at, key)
	if altered(err) {
		err = nil
	}
	return file, mark, err
}

// live says whether the run a key's file names has the key: it is running,
// or the message that starts it is still waiting.
func (c *carrier) live(file *run.KeyFile) (bool, error) {
	step, err := c.current(file.Run)
	if err != nil || step != nil {
		return step != nil && step.State.Status == run.Running, err
	}
	waiting, err := c.env.Store.ReadPart(c.ctx, file.Start, 0, 1)
	return waiting != nil, err
}

// current reads a run's latest step: nil where it has none.
func (c *carrier) current(id string) (*run.Step, error) {
	step, err := run.Current(c.ctx, c.env.Store, c.env.ID.Card, c.env.ID, id)
	if altered(err) {
		return nil, nil
	}
	return step, err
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
