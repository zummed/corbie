package delivery

import (
	"context"
	"errors"
	"time"

	"github.com/zummed/corbie/identity"
	"github.com/zummed/corbie/run"
	"github.com/zummed/corbie/store"
)

// SingletonRun names the run of a location's singleton that a submit
// starts, from the client's message: its sent time and its name.
func SingletonRun(client string, sent time.Time, message, location string) string {
	return store.RootRun(client, sent, message+"\x00"+location)
}

// A Singleton is the run of a location's singleton that a submit starts.
type Singleton struct {
	Run, Location string
	// Restart says the run replaces the run that has the key. Any other
	// start leaves that run the key, and loses as it begins.
	Restart bool
	// Cancelled are the runs at the location the submit cancelled, which
	// the run waits for. With none, it waits for the run that has the key,
	// and for those that run waits for.
	Cancelled []string
}

// Start starts a singleton for a submit, the origin: it writes the key's
// file, which names the run and the runs it waits for, then the message
// that starts it, a root of its location under the origin's name. Every
// write is only-if-new or only-if-unchanged, so Start done again changes
// nothing: one stopped between the two writes finds the runs it waits for
// in the file.
func Start(ctx context.Context, env Env, o Origin, s Singleton) error {
	w := newWriter(ctx, env)
	name := store.Message(w.ctl, w.ctl, o.Name)
	file, _, err := w.key(store.Key(w.ctl, s.Location, ""), "")
	if err != nil {
		return err
	}
	waits := s.Cancelled
	switch {
	case file != nil && file.Run == s.Run:
		waits = file.Replaces
	case len(waits) == 0 && file != nil:
		if waits, err = w.waits(file); err != nil {
			return err
		}
	}
	if err := w.reserve(s.Run, slot{at: s.Location}, name, waits, s.Restart); err != nil {
		return err
	}
	cause := o.Cause
	msg := &run.Message{Kind: run.KindStart, Run: s.Run, Cause: &cause,
		Start: &run.Start{Location: s.Location, Replaces: waits, Seed: seed(o, "start", o.Name)}}
	_, err = w.write(name, msg)
	return err
}

// waits gives the runs a singleton's start waits for where the submit
// cancelled none: the run a key's file names, where it has the key, and,
// while that run's own start is waiting, the runs it waits for. A start that
// does not check, or that the controller cannot open, is read as none.
func (w *writer) waits(file *keyFile) ([]string, error) {
	step, err := w.current(file.Run)
	if err != nil || step != nil {
		if step != nil && step.State.Status == run.Running {
			return []string{file.Run}, err
		}
		return nil, err
	}
	data, mark, err := w.env.Store.Read(w.ctx, file.Start)
	if err != nil || mark == store.None {
		return nil, err
	}
	msg, _, err := run.OpenMessage(data, file.Start, w.env.ID.Card, w.env.ID)
	if err != nil {
		if altered(err) || errors.Is(err, identity.ErrNotForUs) {
			return nil, nil
		}
		return nil, err
	}
	return append([]string{file.Run}, msg.Start.Replaces...), nil
}
