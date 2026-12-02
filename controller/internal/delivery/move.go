package delivery

import (
	"context"
	"fmt"
	"path"
	"time"

	"github.com/zummed/corbie/blob"
	"github.com/zummed/corbie/machine"
	"github.com/zummed/corbie/run"
	"github.com/zummed/corbie/store"
)

// A Moved is an event sent to a singleton's { at } or to { at, key } that
// the run its message names cannot take: the run has ended, never began, or
// lost the key to another. The message is in the controller's own inbox.
type Moved struct {
	// Name is the message's full name, and Mark the mark it was read with.
	Name string
	Mark store.Mark
	// Sent is when the message was written.
	Sent    time.Time
	Message *run.Message
}

// Move moves an event on, and gives why it is not delivered, or "":
//
//  1. It reads the key's file, the location's file, and whether the run the
//     message names and the run its start names have begun.
//  2. It names the run that has the key now or, with none at a keyed
//     location, the run the event starts: the run it was sent to, where
//     that never began, or a fresh one named from the message and the run
//     it moves from. It checks limits: { runs }, receive: and the size of
//     the message, as Decide does.
//  3. It writes the key's file of a run the event starts, then the blobs
//     the event names, then the message in place, only-if-unchanged: it
//     keeps its name, and sorts as it did.
//  4. It notes in a run sender's record the run the event went to.
//
// Where the run the message names has the key after all, or is about to
// start with it, Move writes nothing: that run takes it in the next pass.
func Move(ctx context.Context, env Env, m Moved) (why string, err error) {
	c := &carrier{ctx: ctx, env: env, ctl: env.ID.Name}
	f, err := c.readMoved(m.Message)
	if err != nil {
		return "", err
	}
	msg, starts, why := m.aim(f)
	if why != "" || msg == nil {
		return why, nil
	}
	if why, err := movable(env, m, f, msg); why != "" || err != nil {
		return why, err
	}
	return "", c.move(m, msg, starts)
}

// movedFacts are what the store says of where a moved event goes.
type movedFacts struct {
	// Target is what a send reads of the event's place, with no holder
	// where the run the key's file names does not have the key.
	*Target
	// waiting says the holder has not begun, and its start is waiting.
	waiting bool
	// begun says, of the run the message names and the run its start
	// names, whether each has a step.
	begun map[string]bool
}

// readMoved reads what a moved event needs.
func (c *carrier) readMoved(msg *run.Message) (*movedFacts, error) {
	r := &reader{ctx: c.ctx, env: c.env, defs: map[string]*machine.Definition{}}
	key := ""
	if msg.To.Key != nil {
		key = *msg.To.Key
	}
	t, err := r.place(Place{At: msg.To.At, Key: key})
	if err != nil {
		return nil, err
	}
	f := &movedFacts{Target: t, begun: map[string]bool{}}
	if t.Holder != "" && t.Running == nil {
		file, _, err := c.key(store.Key(c.ctl, msg.To.At, key), key)
		if err != nil {
			return nil, err
		}
		has := false
		if file != nil && file.Run == t.Holder {
			if has, err = c.live(file); err != nil {
				return nil, err
			}
		}
		if f.waiting = has; !has {
			t.Holder = ""
			if err := c.count(t, msg.To.At); err != nil {
				return nil, err
			}
		}
	}
	for _, id := range []string{msg.Run, startOf(msg)} {
		if _, read := f.begun[id]; id == "" || read {
			continue
		}
		step, err := c.current(id)
		if err != nil {
			return nil, err
		}
		f.begun[id] = step != nil
	}
	return f, nil
}

// count counts the key files of a location with limits: { runs }.
func (c *carrier) count(t *Target, at string) error {
	if t.File == nil || t.File.Runs == 0 {
		return nil
	}
	names, err := store.Names(c.env.Store.List(c.ctx, store.Keys(c.ctl, at)))
	t.Runs = len(names)
	return err
}

// startOf gives the run a message's start names, or "".
func startOf(msg *run.Message) string {
	if msg.Start == nil {
		return ""
	}
	return msg.Start.Run
}

// aim gives the message rewritten for the run the event goes to, and says
// whether the event starts that run; or why it is not delivered. It gives
// no message where the run the message names takes it.
func (m Moved) aim(f *movedFacts) (to *run.Message, starts bool, why string) {
	msg := *m.Message
	keyed := msg.To.Key != nil
	id := f.Holder
	switch {
	case id != "" && id == msg.Run:
		return nil, false, "" // it has the key after all
	case id != "":
		if keyed && f.waiting && msg.Start != nil {
			// The holder's start may have been sent after this event: the
			// run begins with whichever of the two sorts first, so the
			// sender's events reach it in order.
			msg.Start = startFor(msg.Start, id)
		}
	default:
		if keyed && msg.Start != nil {
			id = f.startedBy(&msg)
		}
		if id != "" && id == msg.Run && msg.Start.Run == id {
			return nil, false, "" // its own start: the run begins with it
		}
		if _, _, why := f.aim(msg.To.At, keyed); why != "" {
			return nil, false, why
		}
		if msg.Start == nil {
			return nil, false, "no running run has the key"
		}
		if id == "" {
			id = store.RootRun(f.File.Client, m.Sent, path.Base(m.Name)+"\x00"+msg.Run)
		}
		msg.Start, starts = startFor(msg.Start, id), true
	}
	msg.Run = id
	return &msg, starts, ""
}

// startedBy gives the run a moved event to a key starts where no run has
// the key: the run its start names, or else the run it was sent to, where
// that has not begun. With both begun it gives "": a fresh run.
func (f *movedFacts) startedBy(msg *run.Message) string {
	for _, id := range []string{msg.Start.Run, msg.Run} {
		if id != "" && !f.begun[id] {
			return id
		}
	}
	return ""
}

// startFor is a start that starts the run of the ID.
func startFor(s *run.Start, id string) *run.Start {
	start := *s
	start.Run = id
	return &start
}

// movable says why the run a moved event goes to does not take it, or why
// its message is too large to write.
func movable(env Env, m Moved, f *movedFacts, msg *run.Message) (string, error) {
	// A running run is the holder, and the event goes to it.
	receiver := f.Running
	if receiver == nil && f.File != nil {
		receiver = &Receiver{ID: msg.Run, Location: msg.To.At, Tree: f.File.Tree, Definition: f.Definition}
	}
	if receiver != nil {
		if why := receiver.Refuses(msg); why != "" {
			return why, nil
		}
	}
	data, err := env.ID.Write(m.Name, env.Now, time.Time{}, msg, env.ID.Card)
	return TooLarge(len(data)), err
}

// move writes the key's file of a run the event starts, the blobs it names
// and the message in place, and tells a run that sent it where it went.
// Where another copy rewrote the message first, it writes nothing more.
func (c *carrier) move(m Moved, msg *run.Message, starts bool) error {
	if starts {
		if err := c.reserve(msg.Run, msg.Start.Location, msg.Start.Key, m.Name, false); err != nil {
			return err
		}
	}
	data, err := blob.CopyAll(c.ctx, c.env.Store, msg.Event.Data, c.ctl, store.Blobs(c.ctl, msg.Run))
	if err != nil {
		return err
	}
	msg.Event = &machine.Event{Name: msg.Event.Name, Data: data}
	signed, err := c.env.ID.Write(m.Name, c.env.Now, time.Time{}, msg, c.env.ID.Card)
	if err != nil {
		return err
	}
	written, err := c.env.Store.Write(c.ctx, m.Name, signed, store.OnlyIfUnchanged(m.Mark))
	if err != nil || !written {
		return err
	}
	// The sender's record names the run the event was aimed at: it is told
	// the run the event went to, in a note named for that run, so an event
	// moved twice is noted twice. A client's receipt names that run itself.
	before := m.Message.Run
	if msg.Sender != nil && msg.Sender.Client != "" || msg.Run == before {
		return nil
	}
	note := &run.Message{Kind: run.KindNote, Run: msg.From, From: msg.Run, Cause: msg.Cause,
		Note: fmt.Sprintf("the event %s sent to %s went to the run %s, not %s", msg.Event.Name, AddressText(msg.To), msg.Run, before)}
	_, err = c.write(store.Message(c.ctl, c.ctl, path.Base(m.Name)+".moved."+path.Base(msg.Run)), note)
	return err
}
