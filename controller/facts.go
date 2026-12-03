package controller

import (
	"errors"
	"slices"
	"sync"

	"github.com/zummed/corbie/blob"
	"github.com/zummed/corbie/controller/internal/delivery"
	"github.com/zummed/corbie/identity"
	"github.com/zummed/corbie/machine"
	"github.com/zummed/corbie/run"
	"github.com/zummed/corbie/secret"
	"github.com/zummed/corbie/store"
)

// What a step reads
//
//  1. take reads a running run's definition, or the file recorded at the
//     location a first step starts from, and works the step out from what it
//     has read.
//  2. A lookup that finds a fact not read lists it as a need, and the step
//     worked out is thrown away.
//  3. take reads every need side by side, and works the step out again from
//     the same latest step and arrivals, until nothing is missing.
//  4. For a machine made while running, the answer to the step's input is a
//     need of its own: take notes the step is tried, then runs its process.
//
// A fact is read once in a pass, so each attempt adds at least one, and a
// step that still lacks one after maxAttempts is a fault in the controller.

// maxAttempts is how many times a step is worked out at most: well past the
// six the deepest step in the tests takes, a hook level and a made machine
// each adding one.
const maxAttempts = 32

// facts are what a step of one run has read of the store in this pass.
type facts struct {
	defs     map[string]loaded          // definitions, by the name of the blob
	trust    map[string]*identity.Trust // what the controller holds of a party, by name; nil for nothing
	runners  []identity.Trust           // the runners the controller trusts, once runnersRead
	delivery delivery.Facts             // what each address the step sends to or calls has
	heads    map[string]*run.Head       // the heads of runs, by ID; nil for none
	prefixes map[string]string          // why the run's client may not name a tree at a prefix; "" where it may

	locations map[string]*delivery.Location // the file recorded at a location; nil for none
	trees     map[string]*treeEntry         // the entry of a tree, by its prefix; nil for none
	values    map[string]setValues          // the values set at a location or above
	inputs    map[string]startInput         // a client's input, by the name of the blob
	written   map[string]bool               // whether a file is in the store, by name
	running   []*run.Head                   // the heads of the runs of the run's client listed as running, once runningRead

	runnersRead bool
	runningRead bool
	// made are the answers of the process of a machine made while running,
	// by the step's input: the process runs once for the step.
	made map[string]*madeAnswer
	// fileGone says the copy of the location's file a first step names
	// found the file gone from the store.
	fileGone bool
}

// A loaded definition is one read, or what is wrong with it.
type loaded struct {
	def *machine.Definition
	err error
}

// setValues are the values set at a location or above, or why they cannot
// be read.
type setValues struct {
	values map[string]string
	err    error
}

// A startInput is a client's input, or why it cannot be read.
type startInput struct {
	value any
	why   string
}

// needs are the facts an attempt at a step looked up and did not find.
type needs struct {
	defs     []blob.Ref
	trust    []string
	runners  bool
	to       []machine.Address
	heads    []string
	prefixes []string
	// made is the input of a step of a machine made while running, whose
	// answer is the step's alone to read.
	made *stepIn

	locations []string
	trees     []string
	values    []string
	inputs    []blob.Ref
	written   []string
	running   bool
}

// newFacts gives a step's facts before anything is read.
func newFacts() *facts {
	return &facts{defs: map[string]loaded{}, trust: map[string]*identity.Trust{}, heads: map[string]*run.Head{}, prefixes: map[string]string{},
		made:      map[string]*madeAnswer{},
		locations: map[string]*delivery.Location{}, trees: map[string]*treeEntry{}, values: map[string]setValues{},
		inputs: map[string]startInput{}, written: map[string]bool{}}
}

// none says nothing was missing.
func (n *needs) none() bool {
	return len(n.defs)+len(n.trust)+len(n.to)+len(n.heads)+len(n.prefixes)+
		len(n.locations)+len(n.trees)+len(n.values)+len(n.inputs)+len(n.written) == 0 && !n.runners && !n.running && n.made == nil
}

// fill reads what a step lacked into its facts, side by side: the prefixes
// a command names as the client of the run's tree names them, and the
// running runs of that client. What the facts hold already is not read
// again.
func (p *pass) fill(f *facts, n *needs, client string) error {
	var mu sync.Mutex
	set := func(do func()) {
		mu.Lock()
		do()
		mu.Unlock()
	}
	var reads []func() error
	for _, ref := range n.defs {
		if _, read := f.defs[ref.At]; !read {
			reads = append(reads, func() error {
				def, err := p.readDefinitionAt(ref)
				if err != nil && !errors.Is(err, machine.ErrDefinition) {
					return err
				}
				set(func() { f.defs[ref.At] = loaded{def, err} })
				return nil
			})
		}
	}
	for _, party := range n.trust {
		if _, read := f.trust[party]; !read {
			reads = append(reads, func() error {
				t, err := p.trusted(party)
				if err != nil {
					return err
				}
				set(func() { f.trust[party] = t })
				return nil
			})
		}
	}
	if n.runners && !f.runnersRead {
		reads = append(reads, func() error {
			runners, err := p.readRunners()
			if err != nil {
				return err
			}
			set(func() { f.runners, f.runnersRead = runners, true })
			return nil
		})
	}
	for _, id := range n.heads {
		if _, read := f.heads[id]; !read {
			reads = append(reads, func() error {
				head, _, err := run.ReadHead(p.ctx, p.store, p.c.ID.Card, id)
				if err != nil && !isAltered(err) {
					return err
				}
				set(func() { f.heads[id] = head })
				return nil
			})
		}
	}
	for _, at := range n.prefixes {
		if _, read := f.prefixes[at]; !read {
			reads = append(reads, func() error {
				why, err := p.refusePrefix(client, at)
				if err != nil {
					return err
				}
				set(func() { f.prefixes[at] = why })
				return nil
			})
		}
	}
	for _, at := range n.locations {
		if _, read := f.locations[at]; !read {
			reads = append(reads, func() error {
				file, err := p.readLocated(at)
				if err != nil && !isAltered(err) {
					return err
				}
				set(func() { f.locations[at] = file })
				return nil
			})
		}
	}
	for _, prefix := range n.trees {
		if _, read := f.trees[prefix]; !read {
			reads = append(reads, func() error {
				entry, _, err := p.readTree(prefix)
				if err != nil && !isAltered(err) {
					return err
				}
				set(func() { f.trees[prefix] = entry })
				return nil
			})
		}
	}
	for _, at := range n.values {
		if _, read := f.values[at]; !read {
			reads = append(reads, func() error {
				values, err := secret.Values(p.ctx, p.store, p.c.ID, at)
				if err != nil && !isAltered(err) {
					return err
				}
				set(func() { f.values[at] = setValues{values, err} })
				return nil
			})
		}
	}
	for _, in := range n.inputs {
		if _, read := f.inputs[in.At]; !read {
			reads = append(reads, func() error {
				input, err := p.readClientInput(in)
				if err != nil {
					return err
				}
				set(func() { f.inputs[in.At] = input })
				return nil
			})
		}
	}
	for _, name := range n.written {
		if _, read := f.written[name]; !read {
			reads = append(reads, func() error {
				_, mark, err := p.store.Read(p.ctx, name)
				if err != nil {
					return err
				}
				set(func() { f.written[name] = mark != store.None })
				return nil
			})
		}
	}
	if n.running && !f.runningRead {
		reads = append(reads, func() error {
			heads, err := p.readRunningHeads(client)
			if err != nil {
				return err
			}
			set(func() { f.running, f.runningRead = heads, true })
			return nil
		})
	}
	if len(n.to) > 0 {
		// Only this read writes what the addresses have.
		reads = append(reads, func() error { return f.delivery.Read(p.ctx, p.env(), n.to) })
	}
	return p.each(len(reads), func(i int) error { return reads[i]() })
}

// need adds a name to a list of needs once.
func need[T comparable](list []T, what T) []T {
	if slices.Contains(list, what) {
		return list
	}
	return append(list, what)
}

// definitionAt gives the definition stored at ref, and what is wrong with
// one that cannot be used. known is false where it has not been read.
func (b *build) definitionAt(ref blob.Ref) (def *machine.Definition, known bool, err error) {
	d, read := b.facts.defs[ref.At]
	if !read {
		b.needs.defs = need(b.needs.defs, ref)
		return nil, false, nil
	}
	return d.def, true, d.err
}

// trustOf gives what the controller holds of a party: nil for nothing, or
// a value that does not check.
func (b *build) trustOf(party string) (*identity.Trust, bool) {
	t, read := b.facts.trust[party]
	if !read {
		b.needs.trust = need(b.needs.trust, party)
	}
	return t, read
}

// runners gives every runner the controller trusts.
func (b *build) runners() ([]identity.Trust, bool) {
	if !b.facts.runnersRead {
		b.needs.runners = true
	}
	return b.facts.runners, b.facts.runnersRead
}

// head gives the head of a run: nil where there is none, or it does not
// check.
func (b *build) head(id string) (*run.Head, bool) {
	head, read := b.facts.heads[id]
	if !read {
		b.needs.heads = need(b.needs.heads, id)
	}
	return head, read
}

// prefixRefused says why the run's client may not name a tree at a prefix,
// as a submit at it would be refused; "" where it may.
func (b *build) prefixRefused(at string) (string, bool) {
	why, read := b.facts.prefixes[at]
	if !read {
		b.needs.prefixes = need(b.needs.prefixes, at)
	}
	return why, read
}

// made gives the answer of a machine made while running to a step's input.
// Only an attempt that lacked nothing before it lists the input: in any
// other, the input may not be the step's.
func (b *build) made(in *stepIn) (*madeAnswer, bool, error) {
	if !b.needs.none() {
		return nil, false, nil
	}
	key, err := madeKey(in)
	if err != nil {
		return nil, false, err
	}
	answer, read := b.facts.made[key]
	if !read {
		b.needs.made = in
	}
	return answer, read, nil
}

// location gives the file recorded at a location: nil where there is none,
// or it does not check.
func (b *build) location(at string) (*delivery.Location, bool) {
	file, read := b.facts.locations[at]
	if !read {
		b.needs.locations = need(b.needs.locations, at)
	}
	return file, read
}

// tree gives the entry of the tree at a prefix: nil where there is none, or
// it does not check.
func (b *build) tree(prefix string) (*treeEntry, bool) {
	entry, read := b.facts.trees[prefix]
	if !read {
		b.needs.trees = need(b.needs.trees, prefix)
	}
	return entry, read
}

// valuesAt gives the values set at a location or above, and what is wrong
// with one that does not check.
func (b *build) valuesAt(at string) (setValues, bool) {
	values, read := b.facts.values[at]
	if !read {
		b.needs.values = need(b.needs.values, at)
	}
	return values, read
}

// input gives a client's input, read from the blob its start names.
func (b *build) input(in blob.Ref) (startInput, bool) {
	input, read := b.facts.inputs[in.At]
	if !read {
		b.needs.inputs = need(b.needs.inputs, in)
	}
	return input, read
}

// isWritten says whether a file is in the store.
func (b *build) isWritten(name string) (written, known bool) {
	written, known = b.facts.written[name]
	if !known {
		b.needs.written = need(b.needs.written, name)
	}
	return written, known
}

// runningHeads gives the heads of the run's client's runs that are listed
// as running, a child's included. One that cannot be read is nil.
func (b *build) runningHeads() ([]*run.Head, bool) {
	if !b.facts.runningRead {
		b.needs.running = true
	}
	return b.facts.running, b.facts.runningRead
}

// addressed says whether what each address has is read, and lists those
// not read together.
func (b *build) addressed(to []machine.Address) bool {
	if len(b.delivery.Missing(to)) == 0 {
		return true
	}
	b.needs.to = b.delivery.Missing(append(b.needs.to, to...))
	return false
}
