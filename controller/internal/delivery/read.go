package delivery

import (
	"context"
	"errors"

	"github.com/zummed/corbie/blob"
	"github.com/zummed/corbie/identity"
	"github.com/zummed/corbie/machine"
	"github.com/zummed/corbie/run"
	"github.com/zummed/corbie/store"
)

// Read reads what the store says of each address the facts do not hold
// yet, side by side and once for each. A client's address, one that names
// no location or no key, and the address of a call, are not read: Decide
// refuses the first two before it looks, and the caller finds the call. A
// run named by its ID is read whatever location the address names.
func (f *Facts) Read(ctx context.Context, env Env, to []machine.Address) error {
	if f.Places == nil {
		f.Places, f.Runs = map[Place]*Target{}, map[string]*Receiver{}
	}
	var places []Place
	var runs []string
	for _, a := range f.Missing(to) {
		place, id, _ := toRead(a)
		if id != "" {
			runs = append(runs, id)
		} else {
			places = append(places, place)
		}
	}
	r := &reader{ctx: ctx, env: env}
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
		return err
	}
	for i, place := range places {
		f.Places[place] = targets[i]
	}
	for i, id := range runs {
		f.Runs[id] = receivers[i]
	}
	return nil
}

// Missing gives the addresses Read would read that the facts do not hold,
// each once, in the order given. It reads nothing.
func (f *Facts) Missing(to []machine.Address) []machine.Address {
	var missing []machine.Address
	places, runs := map[Place]bool{}, map[string]bool{}
	for _, a := range to {
		place, id, ok := toRead(a)
		switch {
		case !ok:
		case id != "":
			if _, read := f.Runs[id]; !read && !runs[id] {
				runs[id] = true
				missing = append(missing, a)
			}
		default:
			if _, read := f.Places[place]; !read && !places[place] {
				places[place] = true
				missing = append(missing, a)
			}
		}
	}
	return missing
}

// toRead gives what Read reads for an address: a run named by its ID, or a
// place. It is not ok for an address Read does not read.
func toRead(a machine.Address) (place Place, id string, ok bool) {
	switch {
	case a.Client != "" || a.Job != "":
		return Place{}, "", false
	case a.Run != "":
		return Place{}, a.Run, true
	case store.CheckLocation(a.At) != nil:
		return Place{}, "", false
	case a.Key != nil && machine.CheckKey(*a.Key) != nil:
		return Place{}, "", false
	}
	place = Place{At: a.At}
	if a.Key != nil {
		place.Key = *a.Key
	}
	return place, "", true
}

// A reader reads facts for one step.
type reader struct {
	ctx context.Context
	env Env
}

// place reads what a send to { at } or { at, key } needs: the key's file
// and the run it names, the location's file and its definition, and, where
// no run has the key at a location with limits: { runs }, its key files,
// less the key's own where it cannot be opened. A send takes the file's
// word: an event moves on from a run that has ended.
func (r *reader) place(p Place) (*Target, error) {
	s, ctl := r.env.Store, r.env.ID
	t := &Target{}
	file, _, err := readKey(r.ctx, r.env, store.Key(ctl.Name, p.At, p.Key), p.Key)
	if err != nil && !Unreadable(err) {
		return nil, err
	}
	passed := err != nil
	if file != nil {
		t.Holder = file.Run
		if t.Running, t.Waiting, err = r.holder(file); err != nil {
			return nil, err
		}
	}
	if t.File, err = ReadLocation(r.ctx, s, ctl, p.At); err != nil && !Unreadable(err) {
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
		// The key's own file, passed over, is the file the run would replace.
		if passed && t.Runs > 0 {
			t.Runs--
		}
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

// step reads a run's latest step: nil where it has none or it cannot be
// opened, or the ID is no run's.
func (r *reader) step(id string) (*run.Step, error) {
	if store.CheckRun(id) != nil {
		return nil, nil
	}
	ctl := r.env.ID
	step, err := run.Current(r.ctx, r.env.Store, ctl.Card, ctl, id)
	if Unreadable(err) {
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

// definition reads a stored definition: nil where it cannot be read, and
// the run that has it fails as it reads it.
func (r *reader) definition(ref blob.Ref) (*machine.Definition, error) {
	def, err := r.env.Definition(ref)
	if errors.Is(err, machine.ErrDefinition) {
		return nil, nil
	}
	return def, err
}

// altered says a file did not check: it is read as no file.
func altered(err error) bool { return errors.Is(err, identity.ErrAltered) }

// Unreadable says a file did not check, or the controller cannot open it:
// either is read as no file.
func Unreadable(err error) bool { return altered(err) || errors.Is(err, identity.ErrNotForUs) }
