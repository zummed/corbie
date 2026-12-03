package controller

import (
	"context"
	"encoding/json/v2"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/zummed/corbie/blob"
	"github.com/zummed/corbie/controller/internal/delivery"
	"github.com/zummed/corbie/identity"
	"github.com/zummed/corbie/machine"
	"github.com/zummed/corbie/permission"
	"github.com/zummed/corbie/run"
	"github.com/zummed/corbie/store"

	_ "github.com/zummed/corbie/machine/statechart"
)

// A bench works out a step of a statechart at /t/bell from facts written by
// hand. The pass has no store: a step that reads one panics. The run is in
// its initial state, and its parent sends it ring.
type bench struct {
	t      *testing.T
	p      *pass
	id     string
	latest *run.Step
	ring   *arrival
	c1     *identity.Identity
}

var benchTime = time.Date(2026, 10, 10, 12, 0, 0, 0, time.UTC)

func newBench(t *testing.T, src string, files map[string]string) *bench {
	t.Helper()
	ctl := benchParty(t, "ctl", identity.Controller)
	b := &bench{t: t, c1: benchParty(t, "c1", identity.Client),
		p:  &pass{c: &Controller{ID: ctl}, ctx: context.Background(), now: benchTime, ctl: ctl.Name},
		id: store.RootRun("c1", benchTime, "bell")}
	def := benchDefinition(t, src, files)
	parent := store.RootRun("c1", benchTime, "parent")
	st := run.State{Status: run.Running, Definition: benchRef("bell"), Machine: def.Name, Type: def.Type,
		Tree: "/t", Location: "/t/bell", Seed: []byte("seed"), Above: run.Above{Parent: parent, MaxDepth: 5}}
	t0, _ := machine.TypeOf(def.Type)
	out, err := t0.Step(&machine.StepIn{Definition: def, Events: []machine.Event{{Name: machine.Start}},
		Run: runOf(b.id, &st), Time: benchTime, Seed: []byte("start")})
	if err != nil {
		t.Fatal(err)
	}
	if st.Inner, err = json.Marshal(out.State, json.Deterministic(true)); err != nil {
		t.Fatal(err)
	}
	b.latest = &run.Step{Number: 1, Time: benchTime, State: st}
	b.ring = &arrival{name: store.Message(ctl.Name, ctl.Name, "0001-ring"), kind: identity.Controller, sender: ctl.Name, sent: benchTime,
		msg: &run.Message{Kind: run.KindEvent, Run: b.id, From: parent, Event: &machine.Event{Name: "ring"}}}
	return b
}

func benchParty(t *testing.T, name string, kind identity.Kind) *identity.Identity {
	t.Helper()
	id, err := identity.New(name, kind)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// benchDefinition fills out a definition written in the test.
func benchDefinition(t *testing.T, src string, files map[string]string) *machine.Definition {
	t.Helper()
	draft, err := machine.Parse([]byte(strings.ReplaceAll(src, "\t", "")), machine.Given(files))
	if err != nil {
		t.Fatalf("the definition does not pass:\n%v", err)
	}
	return draft.Definition
}

// benchRef is where a definition is stored, by a name.
func benchRef(name string) blob.Ref {
	return blob.Ref{At: "ctl/blobs/" + name, Type: blob.Definition}
}

// facts gives the facts that hold the run's definition and those given.
func (b *bench) facts(src string, files map[string]string) *facts {
	f := newFacts()
	f.defs[benchRef("bell").At] = loaded{def: benchDefinition(b.t, src, files)}
	return f
}

// trust gives the facts what the controller holds of the run's client.
func (b *bench) trust(f *facts) {
	f.trust["c1"] = &identity.Trust{Card: b.c1.Card, Ceiling: permission.Layer{Allow: []string{"all"}}}
}

// attempt works the step out once.
func (b *bench) attempt(f *facts) (*run.Step, *needs) {
	b.t.Helper()
	t, lacks, err := b.p.attempt(b.id, b.latest, []*arrival{b.ring}, f)
	if err != nil {
		b.t.Fatal(err)
	}
	return t.step, lacks
}

// asksOf gives what a step asked for, by kind.
func asksOf(step *run.Step, kind string) []run.Ask {
	var asks []run.Ask
	for _, a := range step.Asks {
		if a.Kind == kind {
			asks = append(asks, a)
		}
	}
	return asks
}

const bell = `
	statechart: bell
	allow: ["send:/t/**"]
	initial: a
	states:
	  a:
	    on:
	      ring: { send: { to: { at: /t/b }, event: rang } }
`

// A send action lists the address it sends to and the client its send is
// checked against together. Given both, the step starts a run there.
func Test_controller_step_lists_what_a_send_needs(t *testing.T) {
	b := newBench(t, bell, nil)
	f := b.facts(bell, nil)
	_, lacks := b.attempt(f)
	want := &needs{to: []machine.Address{{At: "/t/b"}}, trust: []string{"c1"}}
	if !reflect.DeepEqual(lacks, want) {
		t.Fatalf("the step lacks %+v, not %+v", lacks, want)
	}
	b.trust(f)
	f.delivery.Places = map[delivery.Place]*delivery.Target{{At: "/t/b"}: {
		File:       &delivery.Location{Tree: "/t", Client: "c1", Definition: benchRef("b"), Lifetime: machine.LifetimeTransient},
		Definition: benchDefinition(t, "statechart: b\ninitial: a\nstates: { a: {} }\n", nil)}}
	f.delivery.Runs = map[string]*delivery.Receiver{}
	step, lacks := b.attempt(f)
	if !lacks.none() {
		t.Fatalf("the step still lacks %+v", lacks)
	}
	sent := asksOf(step, run.AskEvent)
	if len(sent) != 1 || sent[0].Location != "/t/b" || sent[0].Run == "" || sent[0].Undelivered {
		t.Fatalf("the step asked for %+v", sent)
	}
}

// A step whose facts are all read before it is worked out needs no second
// attempt, and is the step the attempts that read them arrive at.
func Test_controller_step_from_facts_read_up_front_is_one_attempt(t *testing.T) {
	b := newBench(t, bell, nil)
	whole := func() *facts {
		f := b.facts(bell, nil)
		b.trust(f)
		f.delivery.Places = map[delivery.Place]*delivery.Target{{At: "/t/b"}: {}}
		f.delivery.Runs = map[string]*delivery.Receiver{}
		return f
	}
	first, lacks := b.attempt(whole())
	if !lacks.none() {
		t.Fatalf("the step lacks %+v", lacks)
	}
	f := b.facts(bell, nil)
	b.attempt(f)
	b.trust(f)
	f.delivery.Places = map[delivery.Place]*delivery.Target{{At: "/t/b"}: {}}
	second, _ := b.attempt(f)
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("the step from facts read up front is\n%+v\nand the one from two attempts\n%+v", first, second)
	}
	if sent := asksOf(first, run.AskEvent); len(sent) != 1 || sent[0].Text != delivery.NothingAt("/t/b") {
		t.Fatalf("the step asked for %+v", sent)
	}
}

const worker = `
	statechart: worker
	initial: a
	states:
	  a:
	    on: { ring: working }
	  working:
	    job: ./work.js
`

const above = `
	statechart: above
	hooks: { check: { before: ./check.js } }
	initial: a
	states: { a: {} }
`

// A job held for a hook from above needs the definition that declares the
// hook, and then the runners its hook's script may go to.
func Test_controller_step_lists_what_a_hook_needs(t *testing.T) {
	b := newBench(t, worker, map[string]string{"work.js": "return 1"})
	declares := benchDefinition(t, above, map[string]string{"check.js": "return { ok: true }"})
	b.latest.State.Above.Hooks = []run.HooksAbove{{Hooks: declares.Hooks, Definition: benchRef("above"), Run: b.latest.State.Above.Parent}}
	f := b.facts(worker, map[string]string{"work.js": "return 1"})
	b.trust(f)
	if _, lacks := b.attempt(f); !reflect.DeepEqual(lacks, &needs{defs: []blob.Ref{benchRef("above")}}) {
		t.Fatalf("the step lacks %+v", lacks)
	}
	f.defs[benchRef("above").At] = loaded{def: declares}
	if _, lacks := b.attempt(f); !reflect.DeepEqual(lacks, &needs{runners: true}) {
		t.Fatalf("the step lacks %+v", lacks)
	}
	r1 := benchParty(t, "r1", identity.Runner)
	f.runners, f.runnersRead = []identity.Trust{{Card: r1.Card, Prefixes: []string{"/t"}}}, true
	step, lacks := b.attempt(f)
	if !lacks.none() {
		t.Fatalf("the step still lacks %+v", lacks)
	}
	held, scripts := asksOf(step, run.AskHold), asksOf(step, run.AskScript)
	if len(held) != 1 || len(scripts) != 1 || scripts[0].Name != held[0].Name+".check" || scripts[0].Runner != "r1" {
		t.Fatalf("the step held %+v and sent %+v", held, scripts)
	}
}

const shows = `
	statechart: shows
	initial: a
	states:
	  a:
	    on: { ring: showing }
	  showing:
	    job: { command: show, input: { run: RUN }, allow: ["runs:/t/**"] }
`

// A job that shows a run needs the run's head, and then the client it is
// checked against.
func Test_controller_step_lists_what_a_command_needs(t *testing.T) {
	other := store.RootRun("c1", benchTime, "other")
	src := strings.Replace(shows, "RUN", other, 1)
	b := newBench(t, src, nil)
	f := b.facts(src, nil)
	if _, lacks := b.attempt(f); !reflect.DeepEqual(lacks, &needs{heads: []string{other}}) {
		t.Fatalf("the step lacks %+v", lacks)
	}
	f.heads[other] = &run.Head{Name: other, Location: "/t/x"}
	if _, lacks := b.attempt(f); !reflect.DeepEqual(lacks, &needs{trust: []string{"c1"}}) {
		t.Fatalf("the step lacks %+v", lacks)
	}
	b.trust(f)
	step, lacks := b.attempt(f)
	if !lacks.none() {
		t.Fatalf("the step still lacks %+v", lacks)
	}
	if commands := asksOf(step, run.AskCommand); len(commands) != 1 || commands[0].Job.Command != machine.CommandShow {
		t.Fatalf("the step asked for %+v", step.Asks)
	}
}

const exports = `
	statechart: exports
	initial: a
	states:
	  a:
	    on: { ring: exporting }
	  exporting:
	    job: { command: export, input: { at: /t }, allow: ["at:/t"] }
`

// A job that names a tree needs why its client may not name it, and is
// denied for it.
func Test_controller_step_lists_the_tree_a_command_names(t *testing.T) {
	b := newBench(t, exports, nil)
	f := b.facts(exports, nil)
	b.trust(f)
	if _, lacks := b.attempt(f); !reflect.DeepEqual(lacks, &needs{prefixes: []string{"/t"}}) {
		t.Fatalf("the step lacks %+v", lacks)
	}
	f.prefixes["/t"] = "the tree /t belongs to the client c2"
	step, lacks := b.attempt(f)
	if !lacks.none() {
		t.Fatalf("the step still lacks %+v", lacks)
	}
	failed := asksOf(step, run.AskFail)
	if len(failed) != 1 || failed[0].Error.Error != "command export: the job names the tree /t: the tree /t belongs to the client c2" {
		t.Fatalf("the step asked for %+v", step.Asks)
	}
}

const moves = `
	statechart: moves
	initial: a
	states:
	  a:
	    on: { ring: b }
	  b: {}
`

// A step of a machine made while running lists its input as a need, and
// writes nothing and runs no process. Given the answer to that input, it
// is the step taken here.
func Test_controller_made_step_lists_its_input(t *testing.T) {
	b := newBench(t, moves, nil)
	b.latest.State.Above.Made = true
	f := b.facts(moves, nil)
	_, lacks := b.attempt(f)
	in := lacks.made
	if in == nil || in.Run != b.id || in.Number != 2 || len(in.Events) != 1 || in.Events[0].Name != "ring" {
		t.Fatalf("the step lacks %+v", lacks)
	}
	key, err := madeKey(in)
	if err != nil {
		t.Fatal(err)
	}
	f.made[key] = &madeAnswer{out: in.take()}
	step, lacks := b.attempt(f)
	if !lacks.none() {
		t.Fatalf("the step still lacks %+v", lacks)
	}
	b.latest.State.Above.Made = false
	here, _ := b.attempt(b.facts(moves, nil))
	if step.Events[0].Own || string(step.State.Inner) != string(here.State.Inner) {
		t.Fatalf("the step is %+v, and taken here %+v", step, here)
	}
}

// firstStep works the first step of the run out once, from a start.
func (b *bench) firstStep(start *arrival, f *facts) (*taken, *needs) {
	b.t.Helper()
	t, lacks, err := b.p.attempt(b.id, nil, []*arrival{start}, f)
	if err != nil {
		b.t.Fatal(err)
	}
	return t, lacks
}

// clientStart is c1's start of the run at /t/bell, with the facts it needs.
func (b *bench) clientStart() (*arrival, *facts) {
	in := blob.Ref{At: store.Blob(b.p.ctl, b.id, "input"), Type: "application/json"}
	start := &arrival{name: store.Message(b.p.ctl, "c1", "0001-start"), kind: identity.Client, sender: "c1", sent: benchTime,
		msg: &run.Message{Kind: run.KindStart, Run: b.id, Start: &run.Start{Location: "/t/bell", InputBlob: in}}}
	f := newFacts()
	f.locations["/t/bell"] = &delivery.Location{Tree: "/t", Client: "c1", Definition: benchRef("bell"), Lifetime: machine.LifetimeTransient}
	f.inputs[in.At] = startInput{value: map[string]any{"n": 1.0}}
	f.trees["/t"] = &treeEntry{Client: "c1", Directory: "/home/c1/t"}
	f.values["/t/bell"] = setValues{values: map[string]string{"colour": "red"}}
	f.defs[benchRef("bell").At] = loaded{def: benchDefinition(b.t, bell, nil)}
	return start, f
}

// A first step from a location names the copy of the location's file in
// the run's record, and makes none: the pass has no store. Given that the
// file is gone, the client's start is refused.
func Test_controller_first_step_names_the_copy_of_its_location_file(t *testing.T) {
	b := newBench(t, bell, nil)
	start, f := b.clientStart()
	taken, lacks := b.firstStep(start, f)
	if !lacks.none() {
		t.Fatalf("the step lacks %+v", lacks)
	}
	copied := blob.Ref{At: store.Blob(b.p.ctl, b.id, "bell"), Type: blob.Definition}
	if taken.copy == nil || *taken.copy != benchRef("bell") || taken.step.State.Definition != copied {
		t.Fatalf("the step copies %+v, and runs %+v", taken.copy, taken.step.State.Definition)
	}
	f.fileGone = true
	taken, _ = b.firstStep(start, f)
	r := taken.dropped
	if taken.step != nil || taken.copy != nil || len(r) != 1 || r[0].receipt == nil ||
		r[0].receipt.Refused != "the file at /t/bell is no longer in the store" {
		t.Fatalf("the start with its file gone gives %+v", taken)
	}
}

// A client's start at a location needs, beside the file recorded there, its
// input, its tree and the values set there, and then the definition the file
// names. Given those, its first step starts the run from them.
func Test_controller_first_step_lists_what_a_client_start_needs(t *testing.T) {
	b := newBench(t, bell, nil)
	in := blob.Ref{At: store.Blob(b.p.ctl, b.id, "input"), Type: "application/json"}
	start := &arrival{name: store.Message(b.p.ctl, "c1", "0001-start"), kind: identity.Client, sender: "c1", sent: benchTime,
		msg: &run.Message{Kind: run.KindStart, Run: b.id, Start: &run.Start{Location: "/t/bell", InputBlob: in}}}
	f := newFacts()
	f.locations["/t/bell"] = &delivery.Location{Tree: "/t", Client: "c1", Definition: benchRef("bell"), Lifetime: machine.LifetimeTransient}
	want := &needs{inputs: []blob.Ref{in}, trees: []string{"/t"}, values: []string{"/t/bell"}}
	if _, lacks := b.firstStep(start, f); !reflect.DeepEqual(lacks, want) {
		t.Fatalf("the step lacks %+v, not %+v", lacks, want)
	}
	f.inputs[in.At] = startInput{value: map[string]any{"n": 1.0}}
	f.trees["/t"] = &treeEntry{Client: "c1", Directory: "/home/c1/t"}
	f.values["/t/bell"] = setValues{values: map[string]string{"colour": "red"}}
	if _, lacks := b.firstStep(start, f); !reflect.DeepEqual(lacks, &needs{defs: []blob.Ref{benchRef("bell")}}) {
		t.Fatalf("the step lacks %+v", lacks)
	}
	f.defs[benchRef("bell").At] = loaded{def: benchDefinition(t, bell, nil)}
	taken, lacks := b.firstStep(start, f)
	if !lacks.none() {
		t.Fatalf("the step still lacks %+v", lacks)
	}
	step, st := taken.step, taken.step.State
	if st.Status != run.Running || st.Definition != (blob.Ref{At: store.Blob(b.p.ctl, b.id, "bell"), Type: blob.Definition}) || st.Location != "/t/bell" || st.Above.Context != "/home/c1/t" ||
		!reflect.DeepEqual(st.Input, map[string]any{"n": 1.0}) || !reflect.DeepEqual(st.Above.Values, map[string]string{"colour": "red"}) {
		t.Fatalf("the run starts as %+v", st)
	}
	if r := asksOf(step, run.AskReceipt); len(r) != 1 || r[0].Sender != "c1" || r[0].Message != start.name || !r[0].Receipt.Taken {
		t.Fatalf("the step answered %+v", r)
	}
}
