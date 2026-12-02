package delivery

import (
	"context"
	"errors"
	"sync"

	"github.com/zummed/corbie/blob"
	"github.com/zummed/corbie/identity"
	"github.com/zummed/corbie/machine"
	"github.com/zummed/corbie/run"
	"github.com/zummed/corbie/store"
)

// Read reads what the store says of each address the facts do not hold
// yet, side by side and once for each. A run the step started is in what
// is read. A client's address, one that names no location or no key, and
// the address of a call, are not read: Decide refuses the first two before
// it looks, and the caller finds the call. A run named by its ID is read
// whatever location the address names.
func (f *Facts) Read(ctx context.Context, env Env, to []machine.Address) error {
	if f.Places == nil {
		f.Places, f.Runs = map[Place]*Target{}, map[string]*Receiver{}
	}
	var places []Place
	var runs []string
	for _, a := range to {
		switch {
		case a.Client != "" || a.Job != "":
		case a.Run != "":
			if _, seen := f.Runs[a.Run]; !seen {
				f.Runs[a.Run] = nil
				runs = append(runs, a.Run)
			}
		case store.CheckLocation(a.At) != nil:
		case a.Key != nil && machine.CheckKey(*a.Key) != nil:
		default:
			place := Place{At: a.At}
			if a.Key != nil {
				place.Key = *a.Key
			}
			if _, seen := f.Places[place]; !seen {
				f.Places[place] = nil
				places = append(places, place)
			}
		}
	}
	r := &reader{ctx: ctx, env: env, defs: map[string]*machine.Definition{}}
	targets, receivers := make([]*Target, len(places)), make([]*Receiver, len(runs))
	err := store.Each(ctx, env.SideBySide, len(places)+len(runs), func(i int) error {
		var err error
		if i < len(places) {
			targets[i], err = r.place(places[i])
		} else {
			receivers[i-len(places)], err = r.running(runs[i-len(places)])
		}
		return err
	})
	if err != nil {
		// Nothing of this read is kept: a later read reads it again.
		for _, place := range places {
			delete(f.Places, place)
		}
		for _, id := range runs {
			delete(f.Runs, id)
		}
		return err
	}
	for i, place := range places {
		for _, s := range f.starts {
			targets[i].started(place, s)
		}
		f.Places[place] = targets[i]
	}
	for i, id := range runs {
		f.Runs[id] = receivers[i]
	}
	return nil
}

// A reader reads facts for one step, each definition once.
type reader struct {
	ctx  context.Context
	env  Env
	mu   sync.Mutex
	defs map[string]*machine.Definition
}

// place reads what a send to { at } or { at, key } needs: the key's file
// and the run it names, the location's file and its definition, and, where
// no run has the key at a location with limits: { runs }, its key files. A
// send takes the file's word: an event moves on from a run that has ended.
func (r *reader) place(p Place) (*Target, error) {
	s, ctl := r.env.Store, r.env.ID
	t := &Target{}
	file, _, err := readKey(r.ctx, r.env, store.Key(ctl.Name, p.At, p.Key), p.Key)
	if err != nil && !altered(err) {
		return nil, err
	}
	if file != nil {
		t.Holder = file.Run
		if t.Running, t.Waiting, err = r.holder(file); err != nil {
			return nil, err
		}
	}
	if t.File, err = ReadLocation(r.ctx, s, ctl, p.At); err != nil && !altered(err) {
		return nil, err
	}
	if t.File == nil {
		return t, nil
	}
	if t.Definition, err = r.definition(t.File.Definition); err != nil {
		return nil, err
	}
	if t.Holder == "" {
		err = t.count(r.ctx, r.env, p.At)
	}
	return t, err
}

// count counts the key files of a location with limits: { runs }, against
// which a run the send starts is checked.
func (t *Target) count(ctx context.Context, env Env, at string) error {
	if t.File == nil || t.File.Runs == 0 {
		return nil
	}
	names, err := keys(ctx, env, at)
	t.Runs = len(names)
	return err
}

// holder reads the run a key's file names, as running reads it, and, where
// it has no step, whether its start is still waiting.
func (r *reader) holder(file *keyFile) (*Receiver, bool, error) {
	step, err := r.step(file.Run)
	switch {
	case err != nil:
		return nil, false, err
	case step == nil:
		waiting, err := r.env.Store.ReadPart(r.ctx, file.Start, 0, 1)
		return nil, waiting != nil, err
	}
	running, err := r.receiver(file.Run, step)
	return running, false, err
}

// running reads a run as an event is checked against it: nil where it has
// no step or is not running.
func (r *reader) running(id string) (*Receiver, error) {
	step, err := r.step(id)
	if err != nil {
		return nil, err
	}
	return r.receiver(id, step)
}

// step reads a run's latest step: nil where it has none, or the ID is no
// run's.
func (r *reader) step(id string) (*run.Step, error) {
	if store.CheckRun(id) != nil {
		return nil, nil
	}
	ctl := r.env.ID
	step, err := run.Current(r.ctx, r.env.Store, ctl.Card, ctl, id)
	if altered(err) {
		return nil, nil
	}
	return step, err
}

// receiver is a run's latest step as an event is checked against it: nil
// where it is not running.
func (r *reader) receiver(id string, step *run.Step) (*Receiver, error) {
	if step == nil || step.State.Status != run.Running {
		return nil, nil
	}
	st := &step.State
	def, err := r.definition(st.Definition)
	if err != nil {
		return nil, err
	}
	return &Receiver{ID: id, Location: st.Location, Tree: st.Tree, Definition: def}, nil
}

// definition reads a stored definition once: nil where it cannot be read,
// and the run that has it fails as it reads it.
func (r *reader) definition(ref blob.Ref) (*machine.Definition, error) {
	r.mu.Lock()
	def, ok := r.defs[ref.At]
	r.mu.Unlock()
	if ok {
		return def, nil
	}
	def, err := machine.Load(r.ctx, r.env.Store, ref)
	if errors.Is(err, machine.ErrDefinition) {
		def, err = nil, nil
	}
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	r.defs[ref.At] = def
	r.mu.Unlock()
	return def, nil
}

// altered says a file did not check: it is read as no file.
func altered(err error) bool { return errors.Is(err, identity.ErrAltered) }
