package delivery_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"fmt"
	"path"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zummed/corbie/blob"
	"github.com/zummed/corbie/controller/internal/delivery"
	"github.com/zummed/corbie/identity"
	"github.com/zummed/corbie/machine"
	"github.com/zummed/corbie/run"
	"github.com/zummed/corbie/store"

	_ "github.com/zummed/corbie/machine/flow"
	_ "github.com/zummed/corbie/machine/statechart"
)

var ctx = context.Background()

// sender is the run that sends in every test: a run of /t/router.
const sender = "c1/20261010T115900.000Z-0000000001"

// at is the time of the sender's step.
var at = time.Date(2026, 10, 10, 12, 0, 0, 0, time.UTC)

// newEnv gives a controller's identity on a store in memory.
func newEnv(t *testing.T) delivery.Env {
	env, _ := noting(t)
	return env
}

// noting is newEnv, which also gives each name the store writes, in the
// order written.
func noting(t *testing.T) (delivery.Env, *[]string) {
	t.Helper()
	id, err := identity.New("ctl", identity.Controller)
	if err != nil {
		t.Fatal(err)
	}
	mem := store.NewMemory()
	var mu sync.Mutex
	var written []string
	mem.Note = func(op store.Noted) {
		mu.Lock()
		defer mu.Unlock()
		if op.Done && (op.Access == store.AccessAdd || op.Access == store.AccessRewrite) {
			written = append(written, op.Name)
		}
	}
	s := mem.As(store.Party{Kind: store.Controller, Name: "ctl"})
	if err := store.SetUp(ctx, s); err != nil {
		t.Fatal(err)
	}
	load := func(ref blob.Ref) (*machine.Definition, error) { return machine.Load(ctx, s, ref) }
	return delivery.Env{Store: s, ID: id, Now: at, SideBySide: 4, Definition: load}, &written
}

// send is the sender's sending of an event to an address, as step 3 of its
// run asks it under the message name.
func send(name string, to machine.Address, event string, data any) delivery.Sending {
	return delivery.Sending{
		Origin: delivery.Origin{From: machine.Address{At: "/t/router", Run: sender}, Cause: runCause(3),
			Time: at, Name: name, Seed: []byte("seed"), Depth: 0},
		To: to, Event: &machine.Event{Name: event, Data: data},
	}
}

// runCause is the sender's step of the number.
func runCause(step int) run.Cause { return run.Cause{Run: sender, Step: step} }

func key(at, k string) machine.Address { return machine.Address{At: at, Key: &k} }

// sendJob is send, asked by the send job of the name.
func sendJob(job, name string, to machine.Address, event string) delivery.Sending {
	a := send(name, to, event, nil)
	a.Name, a.Job = job, &machine.Job{Send: &machine.Send{At: &to, Event: event}}
	return a
}

// callJob is the sender's call job of a name, which calls an address with
// an input, as step 3 of its run asks it under the message name.
func callJob(job, name string, to machine.Address, input any) delivery.Sending {
	a := send(name, to, "", nil)
	a.Event, a.Name, a.Job = nil, job, &machine.Job{Call: &to, Input: input, Timeout: machine.Duration(time.Minute)}
	return a
}

// read reads the facts of addresses, and fails the test on an error.
func read(t *testing.T, env delivery.Env, to ...machine.Address) *delivery.Facts {
	t.Helper()
	facts := &delivery.Facts{}
	if err := facts.Read(ctx, env, to); err != nil {
		t.Fatal(err)
	}
	return facts
}

// decide is Decide, which fails the test on an error.
func decide(t *testing.T, env delivery.Env, facts *delivery.Facts, a delivery.Sending) run.Ask {
	t.Helper()
	got, err := delivery.Decide(env.ID, env.Now, facts, a)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// A send to a key goes to the run the key's file names.
func TestSendToAKeyGoesToTheRunThatHasIt(t *testing.T) {
	env := newEnv(t)
	holder := "c1/20261010T110000.000Z-00000000aa"
	facts := &delivery.Facts{Places: map[delivery.Place]*delivery.Target{
		{At: "/t/room", Key: "k1"}: {Holder: holder},
	}}
	got := decide(t, env, facts, send("m.send", key("/t/room", "k1"), "said", "hi"))
	if got.To != holder || got.Run != "" || got.Undelivered || got.Location != "/t/room" || got.Key != "k1" || got.Message != "m.send" {
		t.Fatalf("the answer is %+v", got)
	}
}

// A send to a key no run has starts a run, a root of the location's tree
// client named from the step's time and the message: a second send of the
// step to the key goes to it, and a send to a transient location starts
// another. Each counts against limits: { runs }.
func TestSendToAFreeKeyStartsARunTheStepNames(t *testing.T) {
	env := newEnv(t)
	room := &delivery.Location{Tree: "/t", Client: "c2", Lifetime: machine.LifetimeKeyed, Runs: 2}
	pad := &delivery.Location{Tree: "/t", Client: "c2", Lifetime: machine.LifetimeTransient, Runs: 2}
	facts := &delivery.Facts{Places: map[delivery.Place]*delivery.Target{
		{At: "/t/room", Key: "k1"}: {File: room},
		{At: "/t/room", Key: "k2"}: {File: room, Runs: 1},
		{At: "/t/pad"}:             {File: pad},
	}}
	first := decide(t, env, facts, send("m.send", key("/t/room", "k1"), "said", "one"))
	again := decide(t, env, facts, send("m2.send", key("/t/room", "k1"), "said", "two"))
	full := decide(t, env, facts, send("m3.send", key("/t/room", "k2"), "said", "three"))
	pad1 := decide(t, env, facts, send("m.send", machine.Address{At: "/t/pad"}, "said", nil))
	pad2 := decide(t, env, facts, send("m2.send", machine.Address{At: "/t/pad"}, "said", nil))
	if want := "c2/20261010T120000.000Z-e1c75b663f"; first.Run != want || first.To != want {
		t.Fatalf("the first send gives %+v", first)
	}
	if again.Run != "" || again.To != first.Run {
		t.Fatalf("the second send gives %+v", again)
	}
	if !full.Undelivered || full.Text != "/t/room is at its limit of 2 runs" || full.To != "" {
		t.Fatalf("the send to a full location gives %+v", full)
	}
	if pad1.Run != "c2/20261010T120000.000Z-e1c75b663f" || pad2.Run != "c2/20261010T120000.000Z-1475af6967" {
		t.Fatalf("the sends to a transient location give %+v and %+v", pad1, pad2)
	}
}

// parse reads a definition written in YAML.
func parse(t *testing.T, src string) *machine.Definition {
	t.Helper()
	draft, err := machine.Parse([]byte(src), func(string) ([]byte, error) { return []byte("return input"), nil })
	if err != nil {
		t.Fatal(err)
	}
	return draft.Definition
}

// A send that goes to no run is not delivered, and the answer says why, in
// one wording for each reason. receive: is read from the definition the
// receiving run started with, or from its location's file for a run the
// send would start.
func TestSendNotDeliveredSaysWhy(t *testing.T) {
	env := newEnv(t)
	picky := parse(t, "statechart: picky\nreceive: [/t/other]\ninitial: a\nstates:\n  a: { timers: { ring: 1s }, on: { rang: a, ring: a } }\n")
	open := parse(t, "statechart: open\ninitial: a\nstates:\n  a: { on: { rang: a, ring: a } }\n")
	flow := parse(t, "flow: f\nstages:\n  a: { job: ./a.js }\n")
	keyed := &delivery.Location{Tree: "/t", Client: "c2", Lifetime: machine.LifetimeKeyed}
	single := &delivery.Location{Tree: "/t", Client: "c2", Lifetime: machine.LifetimeSingleton}
	transient := &delivery.Location{Tree: "/t", Client: "c2", Lifetime: machine.LifetimeTransient}
	holder := "c2/20261010T110000.000Z-00000000aa"
	running := "c2/20261010T110000.000Z-00000000bb"
	facts := &delivery.Facts{
		Places: map[delivery.Place]*delivery.Target{
			{At: "/t/none"}:               {},
			{At: "/t/keyed"}:              {File: keyed},
			{At: "/t/single", Key: "k"}:   {File: single},
			{At: "/t/single"}:             {File: single},
			{At: "/t/picky"}:              {File: transient, Definition: picky},
			{At: "/t/open", Key: "k"}:     {File: keyed, Definition: open, Holder: holder, Running: &delivery.Receiver{ID: holder, Location: "/t/open", Tree: "/t", Definition: picky}},
			{At: "/t/flow", Key: "k"}:     {File: keyed, Definition: flow, Holder: holder},
			{At: "/t/open", Key: "large"}: {File: keyed, Definition: open},
		},
		Runs: map[string]*delivery.Receiver{
			running: {ID: running, Location: "/t/open", Tree: "/t", Definition: open},
		},
	}
	direct := machine.Address{At: "/t/elsewhere", Run: running}
	big := make([]byte, 256<<10) // a message is at most 256 KiB
	for i := range big {
		big[i] = 'a'
	}
	for _, c := range []struct {
		to    machine.Address
		event string
		data  any
		why   string
	}{
		{machine.Address{Client: "panel"}, "said", nil, "a client has no inbox"},
		{machine.Address{At: "room"}, "said", nil, "room is read from the tree's prefix, and the run is in no tree"},
		{machine.Address{At: "/t/none"}, "done", nil, `no event can be sent under the name "done", which Corbie gives a machine itself`},
		{key("/t/none", ""), "said", nil, "a key is not empty"},
		{machine.Address{At: "/t/none"}, "said", nil, "nothing is recorded at /t/none"},
		{machine.Address{At: "/t/keyed"}, "said", nil, "/t/keyed is keyed: a send to it names a key, as /t/keyed#<key>"},
		{key("/t/single", "k"), "said", nil, "/t/single is not keyed"},
		{machine.Address{At: "/t/single"}, "said", nil, "no run of the singleton at /t/single is running"},
		{machine.Address{At: "/t/picky"}, "rang", nil, "/t/picky does not receive rang from the run " + sender + " at /t/router"},
		{key("/t/open", "k"), "rang", nil, "/t/open does not receive rang from the run " + sender + " at /t/router"},
		{key("/t/open", "k"), "ring", nil, `"ring" is the name of an event the run gives itself`},
		{key("/t/flow", "k"), "rang", nil, "the run " + holder + " is a flow, which takes no sent event"},
		{direct, "rang", nil, "the run " + running + " is not at /t/elsewhere"},
		{key("/t/open", "large"), "rang", string(big), "it is too large: it is "},
	} {
		got := decide(t, env, facts, send("m.send", c.to, c.event, c.data))
		if !got.Undelivered || !strings.HasPrefix(got.Text, c.why) || got.Run != "" {
			t.Errorf("a send of %s to %+v gives %+v, not %q", c.event, c.to, got, c.why)
		}
	}
}

// A send is measured as Carry writes it, with the blobs its event names
// copied into the receiving run's record: one that fits only before they
// are copied is too large.
func TestSendIsMeasuredAsItIsWritten(t *testing.T) {
	env := newEnv(t)
	holder := "c2/20261010T110000.000Z-00000000aa"
	facts := &delivery.Facts{Places: map[delivery.Place]*delivery.Target{{At: "/t/room", Key: "k1"}: {Holder: holder}}}
	refs := func(n int, dir func(name string) string) []any {
		var data []any
		for i := range n {
			name := fmt.Sprintf("%026d", i)
			data = append(data, blob.Ref{At: dir(name), Type: "text/plain", Size: 1}.Value())
		}
		return data
	}
	copied := func(name string) string { return store.Blob("ctl", holder, name) }
	located := func(name string) string { return store.LocationBlob("ctl", "/t/room", name) }
	// The fewest blobs that make the send too large where they are in the
	// holder's record already.
	n := 0
	for ; ; n += 20 {
		if got := decide(t, env, facts, send("m.send", key("/t/room", "k1"), "said", refs(n, copied))); got.Undelivered {
			break
		}
	}
	got := decide(t, env, facts, send("m.send", key("/t/room", "k1"), "said", refs(n, located)))
	if !got.Undelivered || !strings.HasPrefix(got.Text, "it is too large") {
		t.Fatalf("a send of %d blobs to copy gives %+v", n, got)
	}
}

// put signs a value and writes it, sealed to the controller, as the
// controller writes its files.
func put(t *testing.T, env delivery.Env, at string, value any) {
	t.Helper()
	sealedTo(t, env, at, value, env.ID.Card)
}

// keyFile is a key's file as the controller writes it.
type keyFile struct {
	Key      string   `json:"key"`
	Run      string   `json:"run"`
	Start    string   `json:"start"`
	Replaces []string `json:"replaces,omitempty"`
}

// readKey reads a key's file: nil where there is none.
func readKey(env delivery.Env, at string) (*keyFile, error) {
	data, mark, err := env.Store.Read(ctx, at)
	if err != nil || mark == store.None {
		return nil, err
	}
	var file keyFile
	_, err = identity.Read(data, at, env.ID.Card, env.ID, &file)
	return &file, err
}

// at0 is when the files a test writes were written.
var at0 = time.Date(2026, 10, 10, 11, 0, 0, 0, time.UTC)

// stored writes a definition into a run's record and gives its reference.
func stored(t *testing.T, env delivery.Env, id, src string) blob.Ref {
	t.Helper()
	draft, err := machine.Parse([]byte(src), nil)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := draft.Store(ctx, env.Store, "ctl", id)
	if err != nil {
		t.Fatal(err)
	}
	return ref
}

// running writes the first step of a run.
func running(t *testing.T, env delivery.Env, id string, st run.State) {
	t.Helper()
	put(t, env, store.Step("ctl", id, 1), run.Step{Number: 1, Time: at0, State: st})
}

// Read reads what each address needs, once: the key's file, the run that
// has the key, the location's file and its definition, and how many key
// files count against limits: { runs }.
func TestReadGivesWhatEachAddressNeeds(t *testing.T) {
	env := newEnv(t)
	holder, ended := "c2/20261010T100000.000Z-00000000aa", "c2/20261010T100000.000Z-00000000bb"
	room := stored(t, env, holder, "statechart: room\ninitial: a\nstates:\n  a: { on: { said: a } }\n")
	own := stored(t, env, holder, "statechart: own\ninitial: a\nstates:\n  a: { on: { said: a } }\n")
	put(t, env, store.LocationFile("ctl", "/t/room"), delivery.Location{Tree: "/t", Client: "c2", Definition: room, Lifetime: machine.LifetimeKeyed, Runs: 3})
	put(t, env, store.Key("ctl", "/t/room", "k1"), keyFile{Key: "k1", Run: holder, Start: "ctl/inbox/ctl/m"})
	put(t, env, store.Key("ctl", "/t/room", "k3"), keyFile{Key: "k3", Run: ended, Start: "ctl/inbox/ctl/n"})
	running(t, env, holder, run.State{Machine: "own", Status: run.Running, Location: "/t/room", Tree: "/t", Key: "k1", Definition: own})
	running(t, env, ended, run.State{Machine: "own", Status: run.Done, Location: "/t/room", Tree: "/t", Definition: own})

	facts := &delivery.Facts{}
	err := facts.Read(ctx, env, []machine.Address{
		key("/t/room", "k1"), key("/t/room", "k2"), key("/t/room", "k1"),
		{At: "/t/room", Run: holder}, {At: "/t/room", Run: ended}, {Client: "panel"}, {At: "/t/none"},
	})
	if err != nil {
		t.Fatal(err)
	}
	k1, k2, none := facts.Places[delivery.Place{At: "/t/room", Key: "k1"}], facts.Places[delivery.Place{At: "/t/room", Key: "k2"}], facts.Places[delivery.Place{At: "/t/none"}]
	switch {
	case len(facts.Places) != 3 || len(facts.Runs) != 2:
		t.Fatalf("the facts are %+v", facts)
	case k1.Holder != holder || k1.Running == nil || k1.Running.Definition.Name != "own" || k1.Running.Tree != "/t":
		t.Fatalf("k1 is %+v", k1)
	case k2.Holder != "" || k2.File == nil || k2.File.Client != "c2" || k2.Definition.Name != "room" || k2.Runs != 2:
		t.Fatalf("k2 is %+v", k2)
	case none.File != nil || none.Holder != "":
		t.Fatalf("/t/none is %+v", none)
	case facts.Runs[holder] == nil || facts.Runs[holder].Location != "/t/room" || facts.Runs[ended] != nil:
		t.Fatalf("the runs are %+v", facts.Runs)
	}
}

// opened reads a message the controller wrote to itself.
func opened(t *testing.T, env delivery.Env, name string) *run.Message {
	t.Helper()
	data, mark, err := env.Store.Read(ctx, name)
	if err != nil || mark == store.None {
		t.Fatalf("no message %s: %v", name, err)
	}
	var msg run.Message
	if _, err := identity.Read(data, name, env.ID.Card, env.ID, &msg); err != nil {
		t.Fatal(err)
	}
	return &msg
}

// Reserve writes the key's file of the run a send starts, and then Carry
// writes the blob its event names into that run's record, then the message,
// which starts that run one below the sender. Done again, they write
// nothing more.
func TestCarryWritesTheKeyFileThenBlobsThenTheMessage(t *testing.T) {
	env, written := noting(t)
	put(t, env, store.LocationFile("ctl", "/t/room"), delivery.Location{Tree: "/t", Client: "c2", Lifetime: machine.LifetimeKeyed})
	file, err := blob.Write(ctx, env.Store, store.Blob("ctl", sender, blob.NewName()), "text/plain", blob.NewKey(), strings.NewReader("hello"))
	if err != nil {
		t.Fatal(err)
	}
	facts := read(t, env, key("/t/room", "k1"))
	a := send("m.send", key("/t/room", "k1"), "said", map[string]any{"file": file.Value()})
	ask := decide(t, env, facts, a)
	*written = nil
	for range 2 {
		if err := delivery.Reserve(ctx, env, []run.Ask{ask}); err != nil {
			t.Fatal(err)
		}
		if err := delivery.Carry(ctx, env, a.Origin, &ask); err != nil {
			t.Fatal(err)
		}
	}
	name := store.Message("ctl", "ctl", "m.send")
	copied := store.Blob("ctl", ask.Run, path.Base(file.At))
	if want := []string{store.Key("ctl", "/t/room", "k1"), copied, name}; !slices.Equal(*written, want) {
		t.Fatalf("the writes were %v, not %v", *written, want)
	}
	msg := opened(t, env, name)
	got, _ := msg.Event.Data.(map[string]any)["file"].(map[string]any)
	switch {
	case msg.Run != ask.Run || msg.Start == nil || msg.Start.Run != ask.Run || msg.Start.Key != "k1" || msg.Start.Above.Depth != 1:
		t.Fatalf("the message is %+v", msg)
	case msg.Sender.Run != sender || msg.Cause.Run != sender || msg.Cause.Step != 3:
		t.Fatalf("the message is from %+v, for %+v", msg.Sender, msg.Cause)
	case got["$blob"] != copied:
		t.Fatalf("the event names the blob %v", got)
	}
}

// A send that is not delivered writes no message: the note that says why is
// written to the sender's record.
func TestCarryNotesASendNotDelivered(t *testing.T) {
	env, written := noting(t)
	facts := read(t, env, key("/t/none", "k1"))
	a := send("m.send", key("/t/none", "k1"), "said", nil)
	ask := decide(t, env, facts, a)
	*written = nil
	if err := delivery.Carry(ctx, env, a.Origin, &ask); err != nil {
		t.Fatal(err)
	}
	name := store.Message("ctl", "ctl", "m.send.note")
	if !slices.Equal(*written, []string{name}) {
		t.Fatalf("the writes were %v", *written)
	}
	msg := opened(t, env, name)
	if msg.Kind != run.KindNote || msg.Run != sender || msg.Cause.Step != 3 ||
		msg.Note != "the event said sent to /t/none#k1 was not delivered: nothing is recorded at /t/none" {
		t.Fatalf("the note is %+v", msg)
	}
}

// A send that would start a run and is refused starts none: a later send of
// the step to the key starts the run, and the refused one does not count
// against limits: { runs }.
func TestRefusedStartIsNotCounted(t *testing.T) {
	env := newEnv(t)
	room := &delivery.Location{Tree: "/t", Client: "c2", Lifetime: machine.LifetimeKeyed, Runs: 1}
	picky := parse(t, "statechart: picky\nreceive: { said: [/t/other], rang: [\"**\"] }\ninitial: a\nstates:\n  a: { on: { said: a, rang: a } }\n")
	facts := &delivery.Facts{Places: map[delivery.Place]*delivery.Target{
		{At: "/t/room", Key: "k1"}: {File: room, Definition: picky},
		{At: "/t/room", Key: "k2"}: {File: room, Definition: picky},
	}}
	refused := decide(t, env, facts, send("m.send", key("/t/room", "k1"), "said", nil))
	started := decide(t, env, facts, send("m2.send", key("/t/room", "k2"), "rang", nil))
	if !refused.Undelivered || started.Undelivered || started.Run == "" {
		t.Fatalf("the sends give %+v and %+v", refused, started)
	}
}

// A run the step starts is in the facts of every address read later in the
// step: it has its key, and counts against limits: { runs }.
func TestReadLaterFindsTheRunsTheStepStarted(t *testing.T) {
	env := newEnv(t)
	put(t, env, store.LocationFile("ctl", "/t/room"), delivery.Location{Tree: "/t", Client: "c2", Lifetime: machine.LifetimeKeyed, Runs: 1})
	facts := read(t, env, key("/t/room", "k1"))
	first := decide(t, env, facts, send("m.send", key("/t/room", "k1"), "said", nil))
	if err := facts.Read(ctx, env, []machine.Address{key("/t/room", "k1"), key("/t/room", "k2")}); err != nil {
		t.Fatal(err)
	}
	again := decide(t, env, facts, send("m2.send", key("/t/room", "k1"), "said", nil))
	full := decide(t, env, facts, send("m3.send", key("/t/room", "k2"), "said", nil))
	if first.Run == "" || again.To != first.Run || again.Run != "" {
		t.Fatalf("the sends to k1 give %+v and %+v", first, again)
	}
	if !full.Undelivered || full.Text != "/t/room is at its limit of 1 runs" {
		t.Fatalf("the send to k2 gives %+v", full)
	}
}

// Each attempt at a step decides from one read of the facts, with a view
// of its own: the second gives the answers the first gave, and counts none
// of the runs the first started.
func TestDecideAnswersTheSameFromTheSameFacts(t *testing.T) {
	env := newEnv(t)
	put(t, env, store.LocationFile("ctl", "/t/room"), delivery.Location{Tree: "/t", Client: "c2", Lifetime: machine.LifetimeKeyed, Runs: 1})
	put(t, env, store.LocationFile("ctl", "/t/pad"), delivery.Location{Tree: "/t", Client: "c2", Lifetime: machine.LifetimeTransient, Runs: 1})
	facts := read(t, env, key("/t/room", "k1"), key("/t/room", "k2"), machine.Address{At: "/t/pad"})
	attempt := func() []run.Ask {
		view := facts.Step()
		return []run.Ask{
			decide(t, env, &view, send("m.send", key("/t/room", "k1"), "said", nil)),
			decide(t, env, &view, send("m2.send", key("/t/room", "k1"), "said", nil)),
			decide(t, env, &view, send("m3.send", key("/t/room", "k2"), "said", nil)),
			decide(t, env, &view, send("m4.send", machine.Address{At: "/t/pad"}, "said", nil)),
		}
	}
	first, second := attempt(), attempt()
	switch {
	case first[0].Run == "" || first[1].To != first[0].Run || first[1].Run != "":
		t.Fatalf("the sends to k1 give %+v and %+v", first[0], first[1])
	case first[2].Text != "/t/room is at its limit of 1 runs" || first[3].Run == "":
		t.Fatalf("the sends to k2 and /t/pad give %+v and %+v", first[2], first[3])
	case !reflect.DeepEqual(first, second):
		t.Fatalf("the first attempt gives %+v, the second %+v", first, second)
	}
}

// The facts give the addresses not read yet, each once, and leave out
// those Read does not read: a client's, and one that names no location.
func TestFactsGiveTheAddressesNotRead(t *testing.T) {
	env := newEnv(t)
	facts := read(t, env, key("/t/room", "k1"), machine.Address{At: "/t/room", Run: sender})
	to := []machine.Address{
		key("/t/room", "k1"), key("/t/room", "k2"), {At: "/t/pad"}, key("/t/room", "k2"),
		{At: "/t/room", Run: sender}, {At: "/t/room", Run: "c1/20261010T100000.000Z-00000000aa"}, {Client: "panel"}, {At: "room"},
	}
	want := []machine.Address{key("/t/room", "k2"), {At: "/t/pad"}, {At: "/t/room", Run: "c1/20261010T100000.000Z-00000000aa"}}
	if got := facts.Missing(to); !reflect.DeepEqual(got, want) {
		t.Fatalf("the addresses not read are %+v", got)
	}
	if err := facts.Read(ctx, env, to); err != nil {
		t.Fatal(err)
	}
	if got := facts.Missing(to); len(got) != 0 {
		t.Fatalf("after Read, the addresses not read are %+v", got)
	}
}

// A call of a transient location starts a run there, named as a send's
// is, and Carry writes its start: the input, with its blobs copied into
// that run's record, the job's timeout, a seed made from the sender's, and
// the calling job, one below the sender. Done again, it writes nothing more.
func TestCallOfATransientLocationStartsARun(t *testing.T) {
	env, written := noting(t)
	def := stored(t, env, sender, "statechart: lookup\ninitial: a\nstates:\n  a: { end: done }\n")
	put(t, env, store.LocationFile("ctl", "/t/lookup"), delivery.Location{Tree: "/t", Client: "c2", Definition: def, Lifetime: machine.LifetimeTransient})
	file, err := blob.Write(ctx, env.Store, store.Blob("ctl", sender, blob.NewName()), "text/plain", blob.NewKey(), strings.NewReader("hello"))
	if err != nil {
		t.Fatal(err)
	}
	facts := read(t, env, machine.Address{At: "/t/lookup"})
	a := callJob("look", "m.call", machine.Address{At: "/t/lookup"}, map[string]any{"file": file.Value()})
	ask := decide(t, env, facts, a)
	if ask.Kind != run.AskCall || ask.Run != "c2/20261010T120000.000Z-a537ae14a8" || ask.To != "" || ask.Name != "look" || ask.Undelivered || ask.Event.Name != machine.Call {
		t.Fatalf("the answer is %+v", ask)
	}
	*written = nil
	for range 2 {
		if err := delivery.Carry(ctx, env, a.Origin, &ask); err != nil {
			t.Fatal(err)
		}
	}
	name := store.Message("ctl", "ctl", "m.call")
	if copied := store.Blob("ctl", ask.Run, path.Base(file.At)); !slices.Equal(*written, []string{copied, name}) {
		t.Fatalf("the writes were %v", *written)
	}
	msg := opened(t, env, name)
	mac := hmac.New(sha256.New, []byte("seed"))
	mac.Write([]byte("call\x00m.call"))
	switch s := msg.Start; {
	case msg.Kind != run.KindStart || msg.Run != ask.Run || s == nil || s.Location != "/t/lookup" || s.Timeout != machine.Duration(time.Minute):
		t.Fatalf("the message is %+v", msg)
	case s.Above.Depth != 1 || s.Above.CallJob != "look" || !hmac.Equal(s.Seed, mac.Sum(nil)):
		t.Fatalf("the start is %+v", s)
	case msg.Sender.Run != sender || msg.Sender.Job != "" || msg.Cause.Step != 3:
		t.Fatalf("the message is from %+v, for %+v", msg.Sender, msg.Cause)
	}
}

// A call of a key is the event call, its data the input, sent there: the
// sender's address names the calling job.
func TestCallOfAKeyIsTheEventCall(t *testing.T) {
	env := newEnv(t)
	holder := "c2/20261010T110000.000Z-00000000aa"
	facts := &delivery.Facts{Places: map[delivery.Place]*delivery.Target{{At: "/t/room", Key: "k1"}: {Holder: holder}}}
	a := callJob("look", "m.call", key("/t/room", "k1"), "hi")
	ask := decide(t, env, facts, a)
	if ask.Kind != run.AskCall || ask.To != holder || ask.Key != "k1" || ask.Event.Name != machine.Call || ask.Event.Data != "hi" {
		t.Fatalf("the answer is %+v", ask)
	}
	if err := delivery.Carry(ctx, env, a.Origin, &ask); err != nil {
		t.Fatal(err)
	}
	msg := opened(t, env, store.Message("ctl", "ctl", "m.call"))
	if msg.Kind != run.KindSend || msg.Run != holder || msg.Event.Name != machine.Call || msg.Sender.Job != "look" || msg.Start == nil || msg.Start.Key != "k1" {
		t.Fatalf("the message is %+v", msg)
	}
}

// A call is checked against receive: as the event call, and a call that
// starts a run of a flow is its start.
func TestCallNotDeliveredSaysWhy(t *testing.T) {
	env := newEnv(t)
	picky := parse(t, "statechart: picky\nreceive: [/t/other]\ninitial: a\nstates:\n  a: { on: { rang: a } }\n")
	flow := parse(t, "flow: f\nstages:\n  a: { job: ./a.js }\n")
	transient := &delivery.Location{Tree: "/t", Client: "c2", Lifetime: machine.LifetimeTransient}
	facts := &delivery.Facts{Places: map[delivery.Place]*delivery.Target{
		{At: "/t/picky"}: {File: transient, Definition: picky},
		{At: "/t/flow"}:  {File: transient, Definition: flow},
		{At: "/t/none"}:  {},
	}}
	for to, why := range map[string]string{
		"/t/picky": "/t/picky does not receive a call from the run " + sender + " at /t/router",
		"/t/none":  "nothing is recorded at /t/none",
		"/t/flow":  "",
	} {
		got := decide(t, env, facts, callJob("look", "m.call", machine.Address{At: to}, nil))
		if got.Undelivered != (why != "") || got.Text != why {
			t.Errorf("a call of %s gives %+v, not %q", to, got, why)
		}
	}
}

// A send job or a call job that is not delivered fails, with the reason,
// under the name of its message with .failed, and is not tried again. A
// send job whose event is written ends done, after its event.
func TestCarryFailsAJobNotDelivered(t *testing.T) {
	env, written := noting(t)
	facts := &delivery.Facts{Places: map[delivery.Place]*delivery.Target{
		{At: "/t/none", Key: "k1"}: {},
		{At: "/t/none"}:            {},
		{At: "/t/room", Key: "k1"}: {Holder: "c2/20261010T110000.000Z-00000000aa"},
	}}
	for _, c := range []struct {
		a    delivery.Sending
		want string
	}{
		{sendJob("tell", "m.send", key("/t/none", "k1"), "said"), "the event said sent to /t/none#k1 was not delivered: nothing is recorded at /t/none"},
		{callJob("look", "m.call", machine.Address{At: "/t/none"}, nil), "the call to /t/none was not delivered: nothing is recorded at /t/none"},
	} {
		ask := decide(t, env, facts, c.a)
		*written = nil
		if err := delivery.Carry(ctx, env, c.a.Origin, &ask); err != nil {
			t.Fatal(err)
		}
		name := store.Message("ctl", "ctl", c.a.Origin.Name+".failed")
		if !slices.Equal(*written, []string{name}) {
			t.Fatalf("the writes were %v", *written)
		}
		msg := opened(t, env, name)
		if r := msg.Result; msg.Kind != run.KindResult || msg.Run != sender || r.Job != c.a.Name || r.Status != machine.StatusError ||
			!r.Final || r.Error.Error != c.want || msg.Cause.Step != 3 {
			t.Fatalf("the failure is %+v, %+v", msg, msg.Result)
		}
	}
	a := sendJob("tell", "m2.send", key("/t/room", "k1"), "said")
	ask := decide(t, env, facts, a)
	*written = nil
	if err := delivery.Carry(ctx, env, a.Origin, &ask); err != nil {
		t.Fatal(err)
	}
	if want := []string{store.Message("ctl", "ctl", "m2.send"), store.Message("ctl", "ctl", "m2.send.done")}; !slices.Equal(*written, want) {
		t.Fatalf("the writes were %v", *written)
	}
	if done := opened(t, env, store.Message("ctl", "ctl", "m2.send.done")); done.Result.Job != "tell" || done.Result.Status != run.Done || !done.Result.Final {
		t.Fatalf("the result is %+v", done.Result)
	}
}

// submitted is the origin of a singleton's start: a submit's message, which
// asks for it under the name of its start.
func submitted(seed string) delivery.Origin {
	return delivery.Origin{Cause: run.Cause{Principal: "client:c2"}, Name: "s1.one.start", Seed: []byte(seed)}
}

// Start writes the key's file of a singleton's run, then the message that
// starts it, a root of its location. Done again, it writes nothing more. Its
// seed comes from the submit, and is the same each time it is written.
func TestSingletonStartWritesTheKeyFileThenTheStart(t *testing.T) {
	var seeds [][]byte
	for _, seed := range []string{"submit", "submit", "other"} {
		env, written := noting(t)
		*written = nil
		for range 2 {
			if err := delivery.Start(ctx, env, submitted(seed), delivery.Singleton{Run: "c2/s1", Location: "/t/one"}); err != nil {
				t.Fatal(err)
			}
		}
		at, name := store.Key("ctl", "/t/one", ""), store.Message("ctl", "ctl", "s1.one.start")
		if !slices.Equal(*written, []string{at, name}) {
			t.Fatalf("the writes were %v", *written)
		}
		file, err := readKey(env, at)
		if err != nil || file == nil || file.Run != "c2/s1" || file.Start != name {
			t.Fatalf("the key's file is %+v: %v", file, err)
		}
		msg := opened(t, env, name)
		if s := msg.Start; msg.Kind != run.KindStart || msg.Run != "c2/s1" || s.Location != "/t/one" || s.Above != nil || len(s.Seed) != 32 ||
			len(s.Replaces) != 0 || msg.Cause.Principal != "client:c2" {
			t.Fatalf("the start is %+v, %+v", msg, msg.Start)
		}
		seeds = append(seeds, msg.Start.Seed)
	}
	if !slices.Equal(seeds[0], seeds[1]) || slices.Equal(seeds[0], seeds[2]) {
		t.Fatalf("the seeds are %x", seeds)
	}
}

// A restart replaces the run that has the key, and waits for it: for a run
// still waiting to begin, for the runs that run waits for as well. Any other
// start leaves the key to that run.
func TestSingletonRestartReplacesTheRunThatHasTheKey(t *testing.T) {
	holder, waiting := "c2/20261010T100000.000Z-00000000aa", "c2/20261010T100000.000Z-00000000bb"
	at := store.Key("ctl", "/t/one", "")
	for _, c := range []struct {
		holder  string
		restart bool
		file    string
		waits   []string
	}{
		{holder, true, "c2/s1", []string{holder}},
		{waiting, true, "c2/s1", []string{waiting, holder}},
		{holder, false, holder, []string{holder}},
		{waiting, false, waiting, []string{waiting, holder}},
	} {
		env := newEnv(t)
		running(t, env, holder, run.State{Status: run.Running, Location: "/t/one"})
		start := store.Message("ctl", "ctl", "s0.one.start")
		put(t, env, start, run.Message{Kind: run.KindStart, Run: waiting, Start: &run.Start{Location: "/t/one", Replaces: []string{holder}}})
		put(t, env, at, keyFile{Run: c.holder, Start: start})
		err := delivery.Start(ctx, env, submitted("submit"), delivery.Singleton{Run: "c2/s1", Location: "/t/one", Restart: c.restart})
		if err != nil {
			t.Fatal(err)
		}
		file, err := readKey(env, at)
		if err != nil || file == nil || file.Run != c.file {
			t.Errorf("restart %v of the key %s leaves it to %+v: %v", c.restart, c.holder, file, err)
		}
		if got := opened(t, env, store.Message("ctl", "ctl", "s1.one.start")).Start.Replaces; !slices.Equal(got, c.waits) {
			t.Errorf("restart %v of the key %s waits for %v", c.restart, c.holder, got)
		}
	}
}

// A start that a key's file names and the controller cannot open is read as
// none, like one that does not check: the singleton's start waits for no run.
func TestSingletonStartReadsAStartItCannotOpenAsNone(t *testing.T) {
	other, err := identity.New("other", identity.Controller)
	if err != nil {
		t.Fatal(err)
	}
	waiting := "c2/20261010T100000.000Z-00000000bb"
	at, start := store.Key("ctl", "/t/one", ""), store.Message("ctl", "ctl", "s0.one.start")
	msg := run.Message{Kind: run.KindStart, Run: waiting, Start: &run.Start{Location: "/t/one"}}
	for _, c := range []struct {
		sealed string
		to     []identity.Card
	}{{"not sealed", nil}, {"sealed to another", []identity.Card{other.Card}}} {
		env := newEnv(t)
		data, err := env.ID.Write(start, at0, time.Time{}, msg, c.to...)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := env.Store.Write(ctx, start, bytes.NewReader(data), store.Overwrite); err != nil {
			t.Fatal(err)
		}
		put(t, env, at, keyFile{Run: waiting, Start: start})
		if err := delivery.Start(ctx, env, submitted("submit"), delivery.Singleton{Run: "c2/s1", Location: "/t/one"}); err != nil {
			t.Fatalf("a start %s: %v", c.sealed, err)
		}
		if got := opened(t, env, store.Message("ctl", "ctl", "s1.one.start")).Start.Replaces; len(got) != 0 {
			t.Errorf("a start %s: the new start waits for %v", c.sealed, got)
		}
	}
}

// A message that a key's file names as its run's start, and that opens as
// another kind, is read as none: the singleton's start waits for no run.
func TestSingletonStartReadsAMessageThatIsNoStartAsNone(t *testing.T) {
	env := newEnv(t)
	waiting := "c2/20261010T100000.000Z-00000000bb"
	at, start := store.Key("ctl", "/t/one", ""), store.Message("ctl", "ctl", "s0.one.start")
	put(t, env, start, run.Message{Kind: run.KindResult, Run: waiting})
	put(t, env, at, keyFile{Run: waiting, Start: start})
	if err := delivery.Start(ctx, env, submitted("submit"), delivery.Singleton{Run: "c2/s1", Location: "/t/one"}); err != nil {
		t.Fatal(err)
	}
	if got := opened(t, env, store.Message("ctl", "ctl", "s1.one.start")).Start.Replaces; len(got) != 0 {
		t.Errorf("the new start waits for %v", got)
	}
}

// fromClient is the sending of the client c3's message of a name, sent at a
// time, to send an event to an address, as the controller asks it under
// the name it writes the message.
func fromClient(message string, sent time.Time, to machine.Address, event string, data any) delivery.Sending {
	return delivery.Sending{
		Origin: delivery.Origin{From: machine.Address{Client: "c3"}, Cause: run.Cause{Client: "c3", Message: message},
			Time: sent, Name: "client.c3." + message, Seed: []byte("client seed")},
		To: to, Event: &machine.Event{Name: event, Data: data},
	}
}

// A client's send to a free key starts a run at the top, named from the
// message's sent time and name and seeded from its origin. Delivered again
// from what the store holds then, it gives the same run and seed.
func TestClientSendStartsTheSameRunEachTime(t *testing.T) {
	env := newEnv(t)
	put(t, env, store.LocationFile("ctl", "/t/room"), delivery.Location{Tree: "/t", Client: "c2", Lifetime: machine.LifetimeKeyed})
	sent := time.Date(2026, 10, 10, 11, 30, 0, 0, time.UTC)
	a := fromClient("m", sent, key("/t/room", "k1"), "said", "hi")
	name := store.Message("ctl", "ctl", "client.c3.m")
	var msgs []*run.Message
	for range 2 {
		ask := decide(t, env, read(t, env, key("/t/room", "k1")), a)
		if err := delivery.Carry(ctx, env, a.Origin, &ask); err != nil {
			t.Fatal(err)
		}
		msgs = append(msgs, opened(t, env, name))
		if _, err := env.Store.Delete(ctx, name, store.Overwrite); err != nil {
			t.Fatal(err)
		}
	}
	first, again := msgs[0], msgs[1]
	switch {
	case first.Run != store.RootRun("c2", sent, "client.c3.m") || first.Start == nil || first.Start.Run != first.Run || first.Start.Above.Depth != 0:
		t.Fatalf("the message is %+v", first)
	case first.Sender.Client != "c3" || first.Cause.Client != "c3" || first.Cause.Message != "m":
		t.Fatalf("the message is from %+v, for %+v", first.Sender, first.Cause)
	case again.Run != first.Run || !slices.Equal(again.Start.Seed, first.Start.Seed):
		t.Fatalf("delivered again, the message is %+v, %+v", again, again.Start)
	}
}

// A client's send that is not delivered writes no message: the client's
// receipt refuses it with the reason, sealed to the client, and is good for
// a day.
func TestCarryRefusesAClientSendInItsReceipt(t *testing.T) {
	env, written := noting(t)
	c3, err := identity.New("c3", identity.Client)
	if err != nil {
		t.Fatal(err)
	}
	if err := identity.WriteTrust(ctx, env.Store, env.ID, identity.Trust{Card: c3.Card}); err != nil {
		t.Fatal(err)
	}
	a := fromClient("m", at, key("/t/none", "k1"), "said", nil)
	ask := decide(t, env, read(t, env, key("/t/none", "k1")), a)
	*written = nil
	if err := delivery.Carry(ctx, env, a.Origin, &ask); err != nil {
		t.Fatal(err)
	}
	name := store.Receipt("ctl", "c3", "m")
	if !slices.Equal(*written, []string{name}) {
		t.Fatalf("the writes were %v", *written)
	}
	data, _, err := env.Store.Read(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	var r run.Receipt
	v, err := identity.Read(data, name, env.ID.Card, c3, &r)
	if err != nil || r.Taken || r.Refused != "nothing is recorded at /t/none" || !v.Until.Equal(at.Add(run.ReceiptLife)) {
		t.Fatalf("the receipt is %+v, until %v: %v", r, v.Until, err)
	}
}

// A client names a run of its own by its ID alone, and any other address
// by its location in full, from /.
func TestClientNamesItsOwnRunByItsID(t *testing.T) {
	env := newEnv(t)
	own, other := "c3/20261010T100000.000Z-00000000aa", "c2/20261010T100000.000Z-00000000bb"
	def := stored(t, env, own, "statechart: room\ninitial: a\nstates:\n  a: { on: { said: a } }\n")
	for _, id := range []string{own, other} {
		running(t, env, id, run.State{Machine: "room", Status: run.Running, Location: "/t/room", Tree: "/t", Definition: def})
	}
	for to, why := range map[machine.Address]string{
		{Run: own}:                       "",
		{Run: other}:                     ": a client names a location in full, from /",
		{At: "t/room", Key: new(string)}: "t/room: a client names a location in full, from /",
	} {
		a := fromClient("m", at, to, "said", nil)
		got := decide(t, env, read(t, env, to), a)
		if got.Undelivered != (why != "") || got.Text != why || why == "" && (got.To != own || !got.Direct) {
			t.Errorf("a send to %+v gives %+v, not %q", to, got, why)
		}
	}
}

// A client's call of a transient location starts a run at the top, which
// answers the call's receipt, with the client's input and timeout. One
// whose receive: does not list the client is not delivered.
func TestClientCallStartsARunThatAnswersItsReceipt(t *testing.T) {
	env := newEnv(t)
	def := stored(t, env, sender, "statechart: lookup\nreceive: [client:c3]\ninitial: a\nstates:\n  a: { end: done }\n")
	picky := stored(t, env, sender, "statechart: picky\nreceive: [client:c4]\ninitial: a\nstates:\n  a: { end: done }\n")
	put(t, env, store.LocationFile("ctl", "/t/lookup"), delivery.Location{Tree: "/t", Client: "c2", Definition: def, Lifetime: machine.LifetimeTransient})
	put(t, env, store.LocationFile("ctl", "/t/picky"), delivery.Location{Tree: "/t", Client: "c2", Definition: picky, Lifetime: machine.LifetimeTransient})
	call := func(at string) (delivery.Sending, run.Ask) {
		to := machine.Address{At: at}
		a := fromClient("m", at0, to, "", nil)
		a.Event, a.Job = nil, &machine.Job{Call: &to, Input: "hi", Timeout: machine.Duration(time.Minute)}
		return a, decide(t, env, read(t, env, to), a)
	}
	if _, refused := call("/t/picky"); !refused.Undelivered || refused.Text != "/t/picky does not receive a call from client:c3" {
		t.Fatalf("the call of /t/picky gives %+v", refused)
	}
	a, ask := call("/t/lookup")
	if err := delivery.Carry(ctx, env, a.Origin, &ask); err != nil {
		t.Fatal(err)
	}
	msg := opened(t, env, store.Message("ctl", "ctl", "client.c3.m"))
	switch s := msg.Start; {
	case msg.Kind != run.KindStart || msg.Run != store.RootRun("c2", at0, "client.c3.m") || s.Input != "hi" || s.Timeout != machine.Duration(time.Minute):
		t.Fatalf("the message is %+v", msg)
	case s.Above.Depth != 0 || s.Above.CallJob != "" || s.Above.CallReceipt == nil || *s.Above.CallReceipt != (run.CallReceipt{Client: "c3", Message: "m"}):
		t.Fatalf("the start is above %+v", s.Above)
	}
}

// An event moved on from a run that has ended, where no run has the key,
// starts a run whose key's file is written before the message is rewritten
// in place to name it, and then the sender is told the run it went to. The
// run is not the ended one, though both are named at the same moment from
// the same message.
func Test_controller_move_writes_the_key_file_then_the_message(t *testing.T) {
	env, written := noting(t)
	room := stored(t, env, sender, "statechart: room\ninitial: a\nstates:\n  a: { on: { said: a } }\n")
	put(t, env, store.LocationFile("ctl", "/t/room"), delivery.Location{Tree: "/t", Client: "c2", Definition: room, Lifetime: machine.LifetimeKeyed})
	ended := store.RootRun("c2", at, "m.send")
	running(t, env, ended, run.State{Machine: "room", Status: run.Done, Location: "/t/room", Tree: "/t", Definition: room})
	k := "k1"
	name := store.Message("ctl", "ctl", "m.send")
	msg := &run.Message{Kind: run.KindSend, Run: ended, From: sender, To: &machine.Address{At: "/t/room", Key: &k},
		Sender: &machine.Address{At: "/t/router", Run: sender}, Cause: &run.Cause{Run: sender, Step: 3},
		Event: &machine.Event{Name: "said", Data: "late"},
		Start: &run.Start{Location: "/t/room", Key: k, Run: ended, Seed: []byte("seed"), Above: &run.Above{Depth: 1}}}
	data, err := env.ID.Write(name, at, time.Time{}, msg, env.ID.Card)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.Store.Write(ctx, name, bytes.NewReader(data), store.Overwrite); err != nil {
		t.Fatal(err)
	}
	_, mark, err := env.Store.Read(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	*written = nil
	if err := delivery.Move(ctx, env, delivery.Sent{Name: name, Mark: mark, Time: at, Message: msg}); err != nil {
		t.Fatalf("not moved: %v", err)
	}
	moved := opened(t, env, name)
	note := store.Message("ctl", "ctl", "m.send.moved."+path.Base(moved.Run))
	switch {
	case moved.Run == ended || moved.Start.Run != moved.Run || string(moved.Start.Seed) != "seed":
		t.Fatalf("the message is %+v, with the start %+v", moved, moved.Start)
	case !slices.Equal(*written, []string{store.Key("ctl", "/t/room", k), name, note}):
		t.Fatalf("the writes were %v", *written)
	}
	if told := opened(t, env, note); told.Run != sender || told.Note != "the event said sent to /t/room#k1 went to the run "+moved.Run+", not "+ended {
		t.Fatalf("the note is %+v", told)
	}
}

// A run takes its key's file at its first step: a free key, or one whose
// file names it already, is its own; one a running run has is that run's,
// and is left; one whose run has ended is replaced. Free deletes the file
// only where it names the run.
func Test_controller_take_claims_a_key_and_free_lets_it_go(t *testing.T) {
	env := newEnv(t)
	first, second := "c2/20261010T110000.000Z-00000000aa", "c2/20261010T110000.000Z-00000000bb"
	room := &run.State{Lifetime: machine.LifetimeKeyed, Location: "/t/room", Key: "k1"}
	at := store.Key("ctl", "/t/room", "k1")
	take := func(id string) string {
		t.Helper()
		claim, _ := delivery.Hold(id, room, "ctl/inbox/ctl/"+id[len(id)-2:], 0)
		holder, why, err := delivery.Take(ctx, env, claim)
		if err != nil || why != "" {
			t.Fatalf("%s takes the key: %q, %v", id, why, err)
		}
		return holder
	}
	holds := func() string {
		t.Helper()
		file, err := readKey(env, at)
		if err != nil || file == nil {
			t.Fatalf("the key's file is %+v: %v", file, err)
		}
		return file.Run
	}
	if holder := take(first); holder != "" || holds() != first {
		t.Fatalf("a free key goes to %s, and its file names %s", holder, holds())
	}
	if holder := take(first); holder != "" {
		t.Fatalf("a key taken again goes to %s", holder)
	}
	running(t, env, first, run.State{Status: run.Running, Location: "/t/room", Key: "k1"})
	if holder := take(second); holder != first || holds() != first {
		t.Fatalf("a key its running run has goes to %s", holder)
	}
	if err := delivery.Free(ctx, env, second, room); err != nil || holds() != first {
		t.Fatalf("freed by another run, the key's file names %s: %v", holds(), err)
	}
	put(t, env, store.Step("ctl", first, 2), run.Step{Number: 2, Time: at0, State: run.State{Status: run.Done, Location: "/t/room", Key: "k1"}})
	if holder := take(second); holder != "" || holds() != second {
		t.Fatalf("a key whose run has ended goes to %s", holder)
	}
	if err := delivery.Free(ctx, env, second, room); err != nil {
		t.Fatal(err)
	}
	if file, err := readKey(env, at); file != nil || err != nil {
		t.Fatalf("freed, the key's file is %+v: %v", file, err)
	}
}

// sealedTo signs a value and writes it, as put does, but sealed to the
// cards given, or not sealed where none is given.
func sealedTo(t *testing.T, env delivery.Env, at string, value any, to ...identity.Card) {
	t.Helper()
	data, err := env.ID.Write(at, at0, time.Time{}, value, to...)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.Store.Write(ctx, at, bytes.NewReader(data), store.Overwrite); err != nil {
		t.Fatal(err)
	}
}

// otherCard is the card of a controller that is not the env's.
func otherCard(t *testing.T) identity.Card {
	t.Helper()
	other, err := identity.New("other", identity.Controller)
	if err != nil {
		t.Fatal(err)
	}
	return other.Card
}

// A key's file sealed to another receiver is passed over, as one that does
// not check is: the run takes the key and replaces the file. One that is
// not sealed opens, and the running run it names keeps the key.
func TestTakePassesOverAKeyFileItCannotOpen(t *testing.T) {
	env := newEnv(t)
	first, second := "c2/20261010T110000.000Z-00000000aa", "c2/20261010T110000.000Z-00000000bb"
	room := &run.State{Lifetime: machine.LifetimeKeyed, Location: "/t/room", Key: "k1"}
	at := store.Key("ctl", "/t/room", "k1")
	running(t, env, first, run.State{Status: run.Running, Location: "/t/room", Key: "k1"})
	file := keyFile{Key: "k1", Run: first, Start: "ctl/inbox/ctl/aa"}
	claim, _ := delivery.Hold(second, room, "ctl/inbox/ctl/bb", 0)

	sealedTo(t, env, at, file)
	if holder, why, err := delivery.Take(ctx, env, claim); holder != first || why != "" || err != nil {
		t.Fatalf("a key's file not sealed: the key goes to %q, %q: %v", holder, why, err)
	}
	sealedTo(t, env, at, file, otherCard(t))
	if holder, why, err := delivery.Take(ctx, env, claim); holder != "" || why != "" || err != nil {
		t.Fatalf("a key's file sealed to another: the key goes to %q, %q: %v", holder, why, err)
	}
	if got, err := readKey(env, at); err != nil || got == nil || got.Run != second {
		t.Fatalf("the key's file is %+v: %v", got, err)
	}
}

// Free deletes a key's file sealed to another receiver, as it does one that
// does not check: neither names a run that has the key.
func TestFreeDeletesAKeyFileItCannotOpen(t *testing.T) {
	env := newEnv(t)
	id := "c2/20261010T110000.000Z-00000000aa"
	at := store.Key("ctl", "/t/room", "k1")
	sealedTo(t, env, at, keyFile{Key: "k1", Run: id, Start: "ctl/inbox/ctl/aa"}, otherCard(t))
	if err := delivery.Free(ctx, env, id, &run.State{Lifetime: machine.LifetimeKeyed, Location: "/t/room", Key: "k1"}); err != nil {
		t.Fatal(err)
	}
	if file, err := readKey(env, at); file != nil || err != nil {
		t.Fatalf("freed, the key's file is %+v: %v", file, err)
	}
}

// Read passes over a key's file and a location's file sealed to another
// receiver, as it does ones that do not check: the key has no holder, and
// nothing is recorded at the location.
func TestReadPassesOverFilesItCannotOpen(t *testing.T) {
	env := newEnv(t)
	holder := "c2/20261010T100000.000Z-00000000aa"
	room := stored(t, env, holder, "statechart: room\ninitial: a\nstates:\n  a: { on: { said: a } }\n")
	file := delivery.Location{Tree: "/t", Client: "c2", Definition: room, Lifetime: machine.LifetimeKeyed}
	put(t, env, store.LocationFile("ctl", "/t/room"), file)
	sealedTo(t, env, store.Key("ctl", "/t/room", "k1"), keyFile{Key: "k1", Run: holder, Start: "ctl/inbox/ctl/m"}, otherCard(t))
	running(t, env, holder, run.State{Machine: "room", Status: run.Running, Location: "/t/room", Tree: "/t", Key: "k1", Definition: room})
	sealedTo(t, env, store.LocationFile("ctl", "/t/hall"), file, otherCard(t))

	k1 := read(t, env, key("/t/room", "k1")).Places[delivery.Place{At: "/t/room", Key: "k1"}]
	if k1 == nil || k1.Holder != "" || k1.Running != nil || k1.File == nil {
		t.Fatalf("k1 is %+v", k1)
	}
	hall := read(t, env, key("/t/hall", "k1")).Places[delivery.Place{At: "/t/hall", Key: "k1"}]
	if hall == nil || hall.File != nil {
		t.Fatalf("/t/hall is %+v", hall)
	}
}

// A step sealed to another receiver is read as no step, as one that does
// not check is: a send finds no running run with the key, and another run
// takes the key.
func TestAStepItCannotOpenIsReadAsNoStep(t *testing.T) {
	env := newEnv(t)
	first, second := "c2/20261010T110000.000Z-00000000aa", "c2/20261010T110000.000Z-00000000bb"
	room := stored(t, env, first, "statechart: room\ninitial: a\nstates:\n  a: { on: { said: a } }\n")
	st := run.State{Machine: "room", Status: run.Running, Location: "/t/room", Tree: "/t", Key: "k1", Definition: room}
	at := store.Key("ctl", "/t/room", "k1")
	put(t, env, store.LocationFile("ctl", "/t/room"), delivery.Location{Tree: "/t", Client: "c2", Definition: room, Lifetime: machine.LifetimeKeyed})
	put(t, env, at, keyFile{Key: "k1", Run: first, Start: "ctl/inbox/ctl/aa"})
	sealedTo(t, env, store.Step("ctl", first, 1), run.Step{Number: 1, Time: at0, State: st}, otherCard(t))

	k1 := read(t, env, key("/t/room", "k1")).Places[delivery.Place{At: "/t/room", Key: "k1"}]
	if k1 == nil || k1.Holder != first || k1.Running != nil || k1.Waiting {
		t.Fatalf("k1 is %+v", k1)
	}
	claim, _ := delivery.Hold(second, &run.State{Lifetime: machine.LifetimeKeyed, Location: "/t/room", Key: "k1"}, "ctl/inbox/ctl/bb", 0)
	if holder, why, err := delivery.Take(ctx, env, claim); holder != "" || why != "" || err != nil {
		t.Fatalf("the key goes to %q, %q: %v", holder, why, err)
	}
	if got, err := readKey(env, at); err != nil || got == nil || got.Run != second {
		t.Fatalf("the key's file is %+v: %v", got, err)
	}
}

// A key's file that cannot be opened counts against limits: { runs } for a
// send to another key, and not for a send to its own, which would start the
// run that replaces it.
func TestAKeyFileItCannotOpenIsNotCountedAgainstItsOwnKey(t *testing.T) {
	env := newEnv(t)
	room := stored(t, env, "c2/20261010T100000.000Z-00000000aa", "statechart: room\ninitial: a\nstates:\n  a: { on: { said: a } }\n")
	put(t, env, store.LocationFile("ctl", "/t/room"), delivery.Location{Tree: "/t", Client: "c2", Definition: room, Lifetime: machine.LifetimeKeyed, Runs: 1})
	sealedTo(t, env, store.Key("ctl", "/t/room", "k1"), keyFile{Key: "k1", Run: "c2/20261010T100000.000Z-00000000aa", Start: "ctl/inbox/ctl/m"}, otherCard(t))

	if k1 := read(t, env, key("/t/room", "k1")).Places[delivery.Place{At: "/t/room", Key: "k1"}]; k1 == nil || k1.Holder != "" || k1.Runs != 0 {
		t.Fatalf("k1 is %+v", k1)
	}
	if k2 := read(t, env, key("/t/room", "k2")).Places[delivery.Place{At: "/t/room", Key: "k2"}]; k2 == nil || k2.Runs != 1 {
		t.Fatalf("k2 is %+v", k2)
	}
}

// A transient run its location counts takes a file under its own ID, and
// one that would pass the location's limits: { runs } is refused. Its own
// file, from a take done again, is not counted.
func TestTakeCountsATransientRunAgainstItsLimit(t *testing.T) {
	env := newEnv(t)
	first, second := "c2/20261010T110000.000Z-00000000aa", "c2/20261010T110000.000Z-00000000bb"
	claim := func(id string) *delivery.Claim {
		c, counted := delivery.Hold(id, &run.State{Lifetime: machine.LifetimeTransient, Location: "/t/pad"}, "ctl/inbox/ctl/"+id[len(id)-2:], 1)
		if !counted {
			t.Fatal("a transient run with a limit is not counted")
		}
		return c
	}
	for range 2 {
		if holder, why, err := delivery.Take(ctx, env, claim(first)); holder != "" || why != "" || err != nil {
			t.Fatalf("the first run takes %q, %q: %v", holder, why, err)
		}
	}
	holder, why, err := delivery.Take(ctx, env, claim(second))
	if holder != "" || why != "/t/pad is at its limit of 1 runs" || err != nil {
		t.Fatalf("the second run takes %q, %q: %v", holder, why, err)
	}
	if file, err := readKey(env, store.Key("ctl", "/t/pad", second)); file != nil || err != nil {
		t.Fatalf("the refused run has the file %+v: %v", file, err)
	}
}

// Refuse tells the sender of a message no run took why, one way for each
// kind of sender, and deletes the message: a send action, and a send job
// that ended done once its event was written, by a note named for the
// message with .note; a call job, whether its event or the start of the
// run it calls was refused, by its failure named with .failed; a client by
// its receipt. The key's file of the run the message would start goes.
func TestRefuseTellsEachKindOfSenderOneWay(t *testing.T) {
	env := newEnv(t)
	c3, err := identity.New("c3", identity.Client)
	if err != nil {
		t.Fatal(err)
	}
	if err := identity.WriteTrust(ctx, env.Store, env.ID, identity.Trust{Card: c3.Card}); err != nil {
		t.Fatal(err)
	}
	k := "k1"
	ended := "c2/20261010T100000.000Z-00000000aa"
	from := &machine.Address{At: "/t/router", Run: sender}
	job := &machine.Address{At: "/t/router", Run: sender, Job: "look"}
	cause := &run.Cause{Run: sender, Step: 3}
	for name, c := range map[string]struct {
		msg   *run.Message
		wrote string
		want  string
	}{
		"send": {msg: &run.Message{Kind: run.KindSend, Run: ended, From: sender, Sender: from, Cause: cause,
			To: &machine.Address{At: "/t/room", Run: ended}, Event: &machine.Event{Name: "said"}},
			wrote: ".note", want: "the event said sent to the run " + ended + " at /t/room was not delivered: why"},
		"key": {msg: &run.Message{Kind: run.KindSend, Run: ended, From: sender, Sender: from, Cause: cause,
			To: &machine.Address{At: "/t/room", Key: &k}, Event: &machine.Event{Name: "said"},
			Start: &run.Start{Location: "/t/room", Key: k, Run: ended}},
			wrote: ".note", want: "the event said sent to /t/room#k1 was not delivered: why"},
		"call": {msg: &run.Message{Kind: run.KindSend, Run: ended, From: sender, Sender: job, Cause: cause,
			To: &machine.Address{At: "/t/room", Key: &k}, Event: &machine.Event{Name: machine.Call}},
			wrote: ".failed", want: "the call to /t/room#k1 was not delivered: why"},
		"start": {msg: &run.Message{Kind: run.KindStart, Run: ended, From: sender, Sender: from, Cause: cause,
			Start: &run.Start{Location: "/t/pad", Above: &run.Above{CallJob: "look"}}},
			wrote: ".failed", want: "the call to /t/pad was not delivered: why"},
		"client": {msg: &run.Message{Kind: run.KindSend, Run: ended, Sender: &machine.Address{Client: "c3"},
			Cause: &run.Cause{Client: "c3", Message: "m"}, To: &machine.Address{At: "/t/room", Key: &k}, Event: &machine.Event{Name: "said"}},
			want: "why"},
	} {
		t.Run(name, func(t *testing.T) {
			at := store.Message("ctl", "ctl", "m."+name)
			put(t, env, at, c.msg)
			put(t, env, store.Key("ctl", "/t/room", k), keyFile{Key: k, Run: ended, Start: at})
			_, mark, err := env.Store.Read(ctx, at)
			if err != nil {
				t.Fatal(err)
			}
			if err := delivery.Refuse(ctx, env, delivery.Sent{Name: at, Mark: mark, Time: at0, Message: c.msg}, "why"); err != nil {
				t.Fatal(err)
			}
			if _, mark, _ := env.Store.Read(ctx, at); mark != store.None {
				t.Fatal("the message is still there")
			}
			if file, _ := readKey(env, store.Key("ctl", "/t/room", k)); (file == nil) != (c.msg.Start != nil && c.msg.Start.Key == k) {
				t.Fatalf("the key's file is %+v", file)
			}
			if c.wrote == "" {
				data, _, err := env.Store.Read(ctx, store.Receipt("ctl", "c3", "m"))
				var r run.Receipt
				if _, err2 := identity.Read(data, store.Receipt("ctl", "c3", "m"), env.ID.Card, c3, &r); err != nil || err2 != nil || r.Refused != c.want {
					t.Fatalf("the receipt is %+v: %v, %v", r, err, err2)
				}
				return
			}
			told := opened(t, env, at+c.wrote)
			text := told.Note
			if told.Result != nil {
				text = told.Result.Error.Error
				if told.Result.Job != "look" || !told.Result.Final {
					t.Fatalf("the failure is %+v", told.Result)
				}
			}
			if told.Run != sender || text != c.want {
				t.Fatalf("the sender is told %+v: %q", told, text)
			}
		})
	}
}
