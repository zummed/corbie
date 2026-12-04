package delivery

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/zummed/corbie/identity"
	"github.com/zummed/corbie/machine"
	"github.com/zummed/corbie/run"
	"github.com/zummed/corbie/store"
)

// A keyFile names the run that has a key and the message that starts it,
// and, for a singleton's start, the runs that start waits for. A counted
// transient run's file has the run's ID for its key.
type keyFile struct {
	Key      string   `json:"key"`
	Run      string   `json:"run"`
	Start    string   `json:"start"`
	Replaces []string `json:"replaces,omitempty"`
}

// A slot is where a key's file is: at a location, under a name that is a
// key, or a counted transient run's ID.
type slot struct{ at, name string }

// held gives the slot of the key's file a run holds, and says whether it
// holds one: its key's, for a keyed run or a singleton, or its own ID's,
// for a transient run its location counts.
func held(id string, st *run.State) (slot, bool) {
	switch {
	case st.Lifetime == machine.LifetimeKeyed || st.Lifetime == machine.LifetimeSingleton:
		return slot{st.Location, st.Key}, true
	case st.Counted:
		return slot{st.Location, id}, true
	}
	return slot{}, false
}

// A Claim is the key's file a run takes at its first step.
type Claim struct {
	// run is the run, and start the name of the message that starts it.
	run, start string
	at         slot
	// limit is the location's limits: { runs }, which a counted transient
	// run is checked against as it starts: none for a key.
	limit int
}

// Hold gives the claim a run's first step makes, from the run's state and
// its definition's limits: { runs }, or nil where it makes none, and says
// whether the run is counted: a transient run whose definition limits its
// runs is, and takes a file under its own ID so its location counts it.
func Hold(id string, st *run.State, start string, limit int) (*Claim, bool) {
	switch {
	case st.Lifetime == machine.LifetimeKeyed || st.Lifetime == machine.LifetimeSingleton:
		return &Claim{run: id, start: start, at: slot{st.Location, st.Key}}, false
	case st.Lifetime == machine.LifetimeTransient && limit > 0:
		return &Claim{run: id, start: start, at: slot{st.Location, id}, limit: limit}, true
	}
	return nil, false
}

// Take takes a key's file for a run at its first step, once the step is
// worked out and before it is written, so a run that loses has done
// nothing. A file that names the run already is its own. It gives the run
// that has the key where that is another, or why the run does not start:
// its location is at its limit, its own file uncounted.
func Take(ctx context.Context, env Env, c *Claim) (holder, why string, err error) {
	w := newWriter(ctx, env)
	if c.limit > 0 {
		names, err := keys(ctx, env, c.at.at)
		if err != nil {
			return "", "", err
		}
		own := store.Key(w.ctl, c.at.at, c.at.name)
		if why := atLimit(c.at.at, c.limit, len(names)); why != "" && !slices.Contains(names, own) {
			return "", why, nil
		}
	}
	holder, err = w.claim(c.run, c.at, c.start, nil, false)
	return holder, "", err
}

// Free deletes the key's file a run holds, where it still names the run, as
// the run ends: a file left would count against limits: { runs }.
func Free(ctx context.Context, env Env, id string, st *run.State) error {
	at, ok := held(id, st)
	if !ok {
		return nil
	}
	return newWriter(ctx, env).free(id, at)
}

// free deletes a key's file where it still names the run: as the run ends,
// or where the message that would start a run that never began is not
// delivered.
func (w *writer) free(id string, at slot) error {
	name := store.Key(w.ctl, at.at, at.name)
	file, mark, err := w.key(name, at.name)
	if err != nil || mark == store.None || file != nil && file.Run != id {
		return err
	}
	_, err = w.env.Store.Delete(w.ctx, name, store.OnlyIfUnchanged(mark))
	return err
}

// keys gives the names of a location's key files, each of which counts
// against its limits: { runs }.
func keys(ctx context.Context, env Env, at string) ([]string, error) {
	return store.Names(env.Store.List(ctx, store.Keys(env.ID.Name, at), 0))
}

// claim writes a key's file for a run, with the runs its start waits for.
// It gives the run that has the key where that is another and replace is
// false: it is running, or its start is waiting. A file that names the
// run is its own, and one whose run has ended, or never began, is replaced.
func (w *writer) claim(id string, at slot, start string, replaces []string, replace bool) (string, error) {
	name := store.Key(w.ctl, at.at, at.name)
	data, err := w.env.ID.Write(name, w.env.Now, time.Time{}, keyFile{Key: at.name, Run: id, Start: start, Replaces: replaces}, w.env.ID.Card)
	if err != nil {
		return "", err
	}
	holder := ""
	_, err = store.WriteForward(w.ctx, w.env.Store, name, data, func(there []byte) (bool, error) {
		file, err := openKey(w.env, there, name, at.name)
		switch {
		case Unreadable(err):
			return false, nil
		case err != nil:
			return false, err
		case file.Run == id:
			return true, nil
		case replace:
			return false, nil
		}
		live, err := w.live(file)
		// A live holder is kept, which ends WriteForward's loop.
		if live {
			holder = file.Run
		}
		return live, err
	})
	return holder, err
}

// reserve writes a key's file for the run a message to the key starts,
// before the message is written, so a later send to the key finds that run.
// A run that has begun has taken its key already, or has ended and freed
// it, and is left as it is. A file naming another run that has the key is
// kept, but where it is replaced: the run loses as it starts, and its start
// moves on.
func (w *writer) reserve(id string, at slot, start string, replaces []string, replace bool) error {
	step, err := w.current(id)
	if err != nil || step != nil {
		return err
	}
	_, err = w.claim(id, at, start, replaces, replace)
	return err
}

// key reads a key's file: nil where there is none or it cannot be opened.
func (w *writer) key(name, key string) (*keyFile, store.Mark, error) {
	file, mark, err := readKey(w.ctx, w.env, name, key)
	if Unreadable(err) {
		err = nil
	}
	return file, mark, err
}

// readKey reads the file of a key, under its name. It gives nil where there
// is none. A file that cannot be opened gives an error, and its mark.
func readKey(ctx context.Context, env Env, name, key string) (*keyFile, store.Mark, error) {
	data, mark, err := env.Store.Read(ctx, name)
	if err != nil || mark == store.None {
		return nil, mark, err
	}
	file, err := openKey(env, data, name, key)
	return file, mark, err
}

// openKey checks and opens the file of a key, under its name.
func openKey(env Env, data []byte, name, key string) (*keyFile, error) {
	var file keyFile
	if _, err := identity.Read(data, name, env.ID.Card, env.ID, &file); err != nil {
		return nil, fmt.Errorf("the file of a key: %w", err)
	}
	if file.Key != key {
		return nil, fmt.Errorf("the file of a key: %w", identity.ErrAltered)
	}
	return &file, nil
}

// live says whether the run a key's file names has the key: it is running,
// or the message that starts it is still waiting.
func (w *writer) live(file *keyFile) (bool, error) {
	step, err := w.current(file.Run)
	if err != nil || step != nil {
		return step != nil && step.State.Status == run.Running, err
	}
	waiting, err := w.env.Store.ReadPart(w.ctx, file.Start, 0, 1)
	return waiting != nil, err
}

// current reads a run's latest step: nil where it has none or it cannot be
// opened.
func (w *writer) current(id string) (*run.Step, error) {
	step, err := run.Current(w.ctx, w.env.Store, w.env.ID.Card, w.env.ID, id)
	if Unreadable(err) {
		return nil, nil
	}
	return step, err
}
