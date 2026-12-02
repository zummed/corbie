package delivery

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/zummed/corbie/identity"
	"github.com/zummed/corbie/run"
	"github.com/zummed/corbie/store"
)

// A keyFile names the run that has a key and the message that starts it,
// and, for a singleton's start, the runs that start waits for.
type keyFile struct {
	Key      string   `json:"key"`
	Run      string   `json:"run"`
	Start    string   `json:"start"`
	Replaces []string `json:"replaces,omitempty"`
}

// A Claim is the key's file a run takes at its first step.
type Claim struct {
	// Run is the run, and Start the name of the message that starts it.
	Run, Start string
	// At is the key the run takes: its own key at its location, or, for a
	// transient run its location counts, its own ID.
	At Place
	// Limit is the location's limits: { runs }, which a transient run its
	// location counts is checked against as it starts: none for a key.
	Limit int
}

// Take takes a key's file for a run at its first step, once the step is
// worked out and before it is written, so a run that loses has done
// nothing. A file that names the run already is its own. It gives the run
// that has the key where that is another, or why the run does not start:
// its location is at its limit, its own file uncounted.
func Take(ctx context.Context, env Env, c Claim) (holder, why string, err error) {
	k := &carrier{ctx: ctx, env: env, ctl: env.ID.Name}
	if c.Limit > 0 {
		names, err := store.Names(env.Store.List(ctx, store.Keys(k.ctl, c.At.At)))
		if err != nil {
			return "", "", err
		}
		own := store.Key(k.ctl, c.At.At, c.At.Key)
		if why := atLimit(c.At.At, c.Limit, len(names)); why != "" && !slices.Contains(names, own) {
			return "", why, nil
		}
	}
	holder, err = k.claim(c.Run, c.At, c.Start, nil, false)
	return holder, "", err
}

// Free deletes a key's file where it still names the run: as the run ends,
// or where the message that would start a run that never began is not
// delivered. A file left would count against limits: { runs }.
func Free(ctx context.Context, env Env, id string, at Place) error {
	c := &carrier{ctx: ctx, env: env, ctl: env.ID.Name}
	name := store.Key(c.ctl, at.At, at.Key)
	file, mark, err := c.key(name, at.Key)
	if err != nil || mark == store.None || file != nil && file.Run != id {
		return err
	}
	_, err = env.Store.Delete(ctx, name, store.OnlyIfUnchanged(mark))
	return err
}

// claim writes a key's file for a run, with the runs its start waits for.
// It gives the run that has the key where that is another and replace is
// false: it is running, or its start is waiting. A file that names the
// run is its own, and one whose run has ended, or never began, is replaced.
func (c *carrier) claim(id string, at Place, start string, replaces []string, replace bool) (string, error) {
	name := store.Key(c.ctl, at.At, at.Key)
	for {
		file, mark, err := c.key(name, at.Key)
		if err != nil {
			return "", err
		}
		if file != nil && file.Run == id {
			return "", nil
		}
		if file != nil && !replace {
			if live, err := c.live(file); err != nil || live {
				return file.Run, err
			}
		}
		how := store.OnlyIfNew
		if mark != store.None {
			how = store.OnlyIfUnchanged(mark)
		}
		data, err := c.env.ID.Write(name, c.env.Now, time.Time{}, keyFile{Key: at.Key, Run: id, Start: start, Replaces: replaces}, c.env.ID.Card)
		if err != nil {
			return "", err
		}
		if written, err := c.env.Store.Write(c.ctx, name, data, how); err != nil || written {
			return "", err
		}
		// The file changed under the write: read it again.
	}
}

// reserve writes a key's file for the run a message to the key starts,
// before the message is written, so a later send to the key finds that run.
// A run that has begun has taken its key already, or has ended and freed
// it, and is left as it is. A file naming another run that has the key is
// kept, but where it is replaced: the run loses as it starts, and its start
// moves on.
func (c *carrier) reserve(id string, at Place, start string, replaces []string, replace bool) error {
	step, err := c.current(id)
	if err != nil || step != nil {
		return err
	}
	_, err = c.claim(id, at, start, replaces, replace)
	return err
}

// key reads a key's file: nil where there is none or it does not check.
func (c *carrier) key(name, key string) (*keyFile, store.Mark, error) {
	file, mark, err := readKey(c.ctx, c.env, name, key)
	if altered(err) {
		err = nil
	}
	return file, mark, err
}

// readKey reads the file of a key, under its name. It gives nil where there
// is none. A file that does not check gives an error, and its mark.
func readKey(ctx context.Context, env Env, name, key string) (*keyFile, store.Mark, error) {
	data, mark, err := env.Store.Read(ctx, name)
	if err != nil || mark == store.None {
		return nil, mark, err
	}
	var file keyFile
	if _, err := identity.Read(data, name, env.ID.Card, env.ID, &file); err != nil {
		return nil, mark, fmt.Errorf("the file of a key: %w", err)
	}
	if file.Key != key {
		return nil, mark, fmt.Errorf("the file of a key: %w", identity.ErrAltered)
	}
	return &file, mark, nil
}

// live says whether the run a key's file names has the key: it is running,
// or the message that starts it is still waiting.
func (c *carrier) live(file *keyFile) (bool, error) {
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
