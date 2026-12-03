package client_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zummed/corbie/client"
	"github.com/zummed/corbie/identity"
	"github.com/zummed/corbie/run"
	"github.com/zummed/corbie/store"
)

// A listing reads the running heads before the finished ones, so a run
// that ends between the two listings is still in one of them.
func Test_client_listing_never_misses_a_run_that_ends(t *testing.T) {
	a := arrange(t)
	ends, other := a.named("ends"), a.named("other")
	a.head(ends, run.Running, 1)
	a.head(other, run.Running, 1)
	// The run ends after the first of the two listings, as the controller
	// ends one: its head is written among the finished, and then removed
	// from the running.
	listings := 0
	a.hooked.listed = func(under string, listed []store.Listed) []store.Listed {
		if listings++; listings == 1 {
			a.head(ends, run.Done, 2)
			if _, err := a.owner.Delete(ctx, store.RunningHead("controller", ends), store.Overwrite); err != nil {
				t.Error(err)
			}
		}
		return listed
	}
	runs, err := a.List(ctx, client.Filter{Finished: true})
	if err != nil || len(runs) != 2 {
		t.Fatalf("a run that ended during the listing is missing from it: %+v, %v", runs, err)
	}
	for _, r := range runs {
		if want := map[string]string{ends: run.Done, other: run.Running}[r.ID]; r.Status != want {
			t.Fatalf("%s is listed as %s, want %s", r.ID, r.Status, want)
		}
	}
}

// A follow reads the record once more after it sees the run has ended: an
// emit written just before the last step can be listed just after it.
func Test_client_follow_reads_once_more_after_end(t *testing.T) {
	a := arrange(t)
	root := a.named("root")
	a.step(root, 1, run.Running, a.job("work"))
	a.emit(root, "work", 1, "the last thing the job said")
	a.step(root, 2, run.Done)
	// The store's first listing of the emits does not show the entry yet.
	listings := 0
	a.hooked.listed = func(under string, listed []store.Listed) []store.Listed {
		if under == store.Emits("controller", root) {
			if listings++; listings == 1 {
				return nil
			}
		}
		return listed
	}
	r, told := a.follow(root)
	if r.Status != run.Done || !slices.Contains(told, `root emit "the last thing the job said"`) {
		t.Fatalf("the follow ended %s having been told %v", r.Status, told)
	}
}

// A receipt is believed only if the controller signed it for the message
// it is filed under.
func Test_client_receipt_for_another_message_not_believed(t *testing.T) {
	a := arrange(t)
	// The controller refused one start. Whoever keeps the store files that
	// receipt under another run's start, and under a cancel.
	refused, good := a.named("0000000001"), a.named("0000000002")
	message := func(id string) string { return id[strings.IndexByte(id, '/')+1:] }
	at := store.Receipt("controller", "client", message(refused))
	value, err := a.ctl.Write(at, time.Now(), time.Time{}, &run.Receipt{Refused: "the definition does not pass its check"}, a.ID.Card)
	a.put(at, value, err)
	if r, err := a.Show(ctx, refused); err != nil || r.Status != run.Failed {
		t.Fatalf("the refused start is shown as %+v, %v", r, err)
	}
	a.put(store.Receipt("controller", "client", message(good)), value, nil)
	if r, err := a.Show(ctx, good); !errors.Is(err, identity.ErrAltered) {
		t.Fatalf("a receipt moved from another message was believed: the run is shown as %+v, %v", r, err)
	}
	cancel := func() client.Sent {
		t.Helper()
		sent, err := a.Cancel(ctx, a.named("0000000003"), 0)
		if err != nil {
			t.Fatal(err)
		}
		return sent
	}
	sent := cancel()
	a.put(store.Receipt("controller", "client", a.lastSent()), value, nil)
	if receipt, err := sent.Receipt(ctx); !errors.Is(err, identity.ErrAltered) {
		t.Fatalf("a receipt moved from another message was believed: %+v, %v", receipt, err)
	}
	// One signed by somebody else is no better.
	sent = cancel()
	at = store.Receipt("controller", "client", a.lastSent())
	value, err = a.run.Write(at, time.Now(), time.Time{}, &run.Receipt{Taken: true}, a.ID.Card)
	a.put(at, value, err)
	if receipt, err := sent.Receipt(ctx); !errors.Is(err, identity.ErrAltered) {
		t.Fatalf("a receipt the controller did not sign was believed: %+v, %v", receipt, err)
	}
}

// A step is believed only for the run and the number the controller
// signed it for.
func Test_client_step_moved_between_records_not_believed(t *testing.T) {
	a := arrange(t)
	ended, going := a.named("ended"), a.named("going")
	a.step(ended, 1, run.Running)
	a.step(ended, 2, run.Done)
	a.step(going, 1, run.Running)
	a.head(going, run.Running, 1)
	if r, err := a.Show(ctx, going); err != nil || r.Status != run.Running {
		t.Fatalf("the run is shown as %+v, %v", r, err)
	}
	// Whoever keeps the store moves the other run's last step into this
	// run's record, where its next step would be.
	moved, _, err := a.owner.Read(ctx, store.Step("controller", ended, 2))
	a.put(store.Step("controller", going, 2), moved, err)
	if r, err := a.Show(ctx, going); !errors.Is(err, identity.ErrAltered) {
		t.Fatalf("a step moved in from another record was believed: the run is shown as %+v, %v", r, err)
	}
	within, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if r, err := a.Follow(within, going, time.Millisecond, func(client.Entry) {}); !errors.Is(err, identity.ErrAltered) {
		t.Fatalf("a follow believed a step moved in from another record: %+v, %v", r, err)
	}
	// A step of its own under another number is no better.
	if _, err := a.owner.Delete(ctx, store.Step("controller", going, 2), store.Overwrite); err != nil {
		t.Fatal(err)
	}
	own, _, err := a.owner.Read(ctx, store.Step("controller", going, 1))
	a.put(store.Step("controller", going, 2), own, err)
	if r, err := a.Show(ctx, going); !errors.Is(err, identity.ErrAltered) {
		t.Fatalf("a step moved to another number was believed: the run is shown as %+v, %v", r, err)
	}
}

// The status waiting means only that a run has been sent and not yet taken
// up. A run that has started and waits on a job, a timer or a key is
// running, with what it waits for beside its status.
func Test_client_waiting_status_only_before_taken_up(t *testing.T) {
	// With no controller, a run that has been sent is waiting to start.
	a := arrange(t)
	sent, err := a.Start(ctx, client.Start{At: "/standing"})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := a.Show(ctx, sent.Run); err != nil || got.Status != run.Waiting || got.Step != 0 || got.Jobs+got.Timers+len(got.Tickets) != 0 {
		t.Fatalf("a run sent and not taken up is shown as %+v, %v", got, err)
	}

	l := local(t)
	shown := func(id string, waits func(*client.Run) bool) *client.Run {
		t.Helper()
		for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			got, err := l.Show(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			if got.Status != run.Waiting && (got.HasEnded() || waits(got)) {
				return got
			}
			if time.Now().After(deadline) {
				t.Fatalf("the run never came to wait: %+v", got)
			}
		}
	}
	// Waiting on a key and a timer.
	held, err := l.Run(ctx, draft(t, `
		statechart: held
		initial: asking
		states:
		  asking:
		    ticket: verdict
		    timers: { an_hour: 1h }
		    on:
		      an_hour: over
		      verdict: over
		  over: { end: done }
	`, nil), client.Start{})
	if err != nil {
		t.Fatal(err)
	}
	got := shown(held, func(r *client.Run) bool { return len(r.Tickets) > 0 })
	if got.Status != run.Running || !slices.Equal(got.Tickets, []string{"verdict"}) || got.Timers != 1 {
		t.Fatalf("a run waiting on a ticket and a timer is shown as %+v", got)
	}
	// Waiting on a job.
	busy, err := l.Run(ctx, draft(t, `
		flow: busy
		stages:
		  spin: { job: { script: ./spin.js, timeout: 30s } }
	`, map[string]string{"spin.js": "for (;;) {}"}), client.Start{})
	if err != nil {
		t.Fatal(err)
	}
	got = shown(busy, func(r *client.Run) bool { return r.Jobs > 0 })
	if got.Status != run.Running || got.Jobs != 1 {
		t.Fatalf("a run waiting on a job is shown as %+v", got)
	}
	// A listing gives the same word, and none is listed as waiting. A run
	// is shown from its record, and its head is written a moment after the
	// step it tells of: the listing is looked at until both heads are in it.
	var rows []*client.Run
	for deadline := time.Now().Add(20 * time.Second); len(rows) != 2; time.Sleep(5 * time.Millisecond) {
		var err error
		if rows, err = l.List(ctx, client.Filter{}); err != nil || time.Now().After(deadline) {
			t.Fatalf("the listing gave %+v, %v", rows, err)
		}
	}
	for _, row := range rows {
		if row.Status != run.Running {
			t.Fatalf("a run that has started is listed as %s", row.Status)
		}
	}
	if rows, _ := l.List(ctx, client.Filter{Status: run.Waiting}); len(rows) != 0 {
		t.Fatalf("a run that has started is found by the status waiting: %+v", rows[0])
	}
	for _, id := range []string{held, busy} {
		if _, err := l.Cancel(ctx, id, 0); err != nil {
			t.Fatal(err)
		}
		if got := wait(t, l, id); got.Status != run.Cancelled {
			t.Fatalf("the cancelled run ended %s", got.Status)
		}
	}
}

// A name for which nothing was ever sent is no run at once, whatever time
// it carries; a start that was sent is waiting while it is good, and
// after that a wait on it ends, saying it was never taken up.
func TestUnstartedRunIsWaitingOnlyWhileItsStartIsGood(t *testing.T) {
	a := arrange(t)
	for _, never := range []string{
		"client/" + store.Stamp(time.Now()) + "-0000000000",
		"client/" + store.Stamp(time.Now().Add(-24*time.Hour)) + "-0000000000",
		"client/" + store.Stamp(time.Now().Add(24*time.Hour)) + "-0000000000",
	} {
		within, cancel := context.WithTimeout(ctx, 5*time.Second)
		_, err := a.Wait(within, never, time.Millisecond)
		if !errors.Is(err, client.ErrNoRun) || errors.Is(err, client.ErrNeverTaken) || within.Err() != nil {
			t.Fatalf("a wait on %s, which was never sent, gave %v", never, err)
		}
		if _, err := a.Follow(within, never, time.Millisecond, func(client.Entry) {}); !errors.Is(err, client.ErrNoRun) || within.Err() != nil {
			t.Fatalf("a follow of %s, which was never sent, gave %v", never, err)
		}
		cancel()
	}
	sent, err := a.Start(ctx, client.Start{At: "/standing"})
	if err != nil {
		t.Fatal(err)
	}
	if r, err := a.Show(ctx, sent.Run); err != nil || r.Status != run.Waiting {
		t.Fatalf("a start just sent is shown as %+v, %v", r, err)
	}
	// A wait for a start to be taken lasts as long as a controller may take
	// it: its life and twice the clock allowance, since the controller's
	// clock may be behind.
	short, err := a.Start(ctx, client.Start{At: "/standing", Life: 50 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	within, cancelShort := context.WithTimeout(ctx, 300*time.Millisecond)
	if err := a.Taken(within, short.Run, 50*time.Millisecond, time.Millisecond); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a wait for a start good for 50ms to be taken, 300ms on, gave %v", err)
	}
	cancelShort()
	var looks atomic.Int64
	a.Now = func() time.Time {
		if looks.Add(1) == 1 {
			return time.Now()
		}
		return time.Now().Add(50*time.Millisecond + 2*identity.ClockAllowance + time.Second)
	}
	within, cancelShort = context.WithTimeout(ctx, 5*time.Second)
	if err := a.Taken(within, short.Run, 50*time.Millisecond, time.Millisecond); !errors.Is(err, client.ErrNeverTaken) || within.Err() != nil {
		t.Fatalf("a wait for a start good for 50ms to be taken gave %v", err)
	}
	cancelShort()
	a.Now = time.Now
	// One named a day ahead of the clock was not named by this client.
	ahead, err := a.Start(ctx, client.Start{At: "/standing", Run: "client/" + store.Stamp(time.Now().Add(24*time.Hour)) + "-0000000001"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Show(ctx, ahead.Run); !errors.Is(err, client.ErrNeverTaken) {
		t.Fatalf("a start named a day ahead is shown as %v", err)
	}
	// The start's time passes with no controller.
	a.Now = func() time.Time {
		return time.Now().Add(run.MessageLife + 2*identity.ClockAllowance + time.Second)
	}
	within, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for what, wait := range map[string]func() (*client.Run, error){
		"a wait": func() (*client.Run, error) { return a.Wait(within, sent.Run, time.Millisecond) },
		"a follow": func() (*client.Run, error) {
			return a.Follow(within, sent.Run, time.Millisecond, func(client.Entry) {})
		},
	} {
		if r, err := wait(); !errors.Is(err, client.ErrNeverTaken) || !strings.Contains(err.Error(), "never taken up") || within.Err() != nil {
			t.Fatalf("%s on a start past its time gave %+v, %v", what, r, err)
		}
	}
}

// uploads counts the blob writes a store has open at once, and notes, when
// a message is written, how many were open and how many had been made.
type uploads struct {
	store.Store
	open, most, made  atomic.Int64
	openAt, madeAt    atomic.Int64
	fail              error // what each blob write after the fifth gives
	messages, refused atomic.Int64
}

func (u *uploads) Write(ctx context.Context, name string, value io.Reader, how store.How) (bool, error) {
	if strings.HasPrefix(name, store.Inbox("controller")+"/") {
		u.messages.Add(1)
		u.openAt.Store(u.open.Load())
		u.madeAt.Store(u.made.Load())
	}
	if !strings.Contains(name, "/blobs/") && !strings.Contains(name, "/uploads/") {
		return u.Store.Write(ctx, name, value, how)
	}
	n := u.open.Add(1)
	defer u.open.Add(-1)
	for {
		most := u.most.Load()
		if n <= most || u.most.CompareAndSwap(most, n) {
			break
		}
	}
	time.Sleep(50 * time.Microsecond) // long enough for writes made side by side to meet
	if u.fail != nil && u.made.Load() >= 5 {
		u.refused.Add(1)
		return false, u.fail
	}
	done, err := u.Store.Write(ctx, name, value, how)
	if err == nil {
		u.made.Add(1)
	}
	return done, err
}

// A submit's uploads, the definition and its files, are made side by side, a
// bounded number at a time, and the submit is sent once every one is in the
// store. So are a start's, the input's files.
func Test_client_start_uploads_side_by_side(t *testing.T) {
	const scripts, inner = 40, 3
	var src strings.Builder
	files := map[string]string{}
	src.WriteString("flow: wide\nstages:\n")
	for i := range scripts {
		fmt.Fprintf(&src, "  s%d: { job: { script: ./s%d.js } }\n", i, i)
		files[fmt.Sprintf("s%d.js", i)] = "return 1"
	}
	src.WriteString("  kid:\n    job:\n      machine:\n        flow: kid\n        stages:\n")
	for i := range inner {
		fmt.Fprintf(&src, "          k%d: { job: { script: ./k%d.js } }\n", i, i)
		files[fmt.Sprintf("k%d.js", i)] = "return 2"
	}
	tree := &client.Tree{Prefix: "/wide", Machines: []*client.Machine{{Path: "wide.yaml", Location: "/wide", Draft: draft(t, src.String(), files)}}}
	input := func() map[string]any {
		file := func(name string) client.InputFile {
			return client.InputFile{Name: name, Contents: strings.NewReader(name)}
		}
		return map[string]any{"one": file("one.txt"), "more": []any{file("two.txt"), map[string]any{"three": file("three.txt")}}}
	}
	const definitions = scripts + inner + 2 // the two definitions and their scripts
	const inputs = 3 + 1                    // the input's files, and the input itself

	a := arrange(t)
	u := &uploads{Store: a.hooked}
	c := client.New(a.ID, a.ctl.Card, u)
	if _, err := c.Submit(ctx, tree, 0); err != nil {
		t.Fatal(err)
	}
	if most := u.most.Load(); most < 2 || most > store.SideBySide {
		t.Fatalf("a submit wrote %d blobs at once; the bound is %d", most, store.SideBySide)
	}
	if u.messages.Load() != 1 || u.openAt.Load() != 0 || u.madeAt.Load() != definitions {
		t.Fatalf("the submit was sent with %d blob writes open and %d of %d made", u.openAt.Load(), u.madeAt.Load(), definitions)
	}
	if names, err := a.owner.List(ctx, store.Uploaded("controller", "client", a.lastSent()), 0); err != nil || len(names) != definitions {
		t.Fatalf("the submit's uploads are %d blobs, %v", len(names), err)
	}
	u = &uploads{Store: a.hooked}
	c = client.New(a.ID, a.ctl.Card, u)
	id, err := c.Start(ctx, client.Start{At: "/wide", Input: input()})
	if err != nil {
		t.Fatal(err)
	}
	if most := u.most.Load(); most < 2 || most > store.SideBySide {
		t.Fatalf("a start wrote %d blobs at once; the bound is %d", most, store.SideBySide)
	}
	if u.messages.Load() != 1 || u.openAt.Load() != 0 || u.madeAt.Load() != inputs {
		t.Fatalf("the start was sent with %d blob writes open and %d of %d made", u.openAt.Load(), u.madeAt.Load(), inputs)
	}
	if names, err := a.owner.List(ctx, store.Blobs("controller", id.Run), 0); err != nil || len(names) != inputs {
		t.Fatalf("the run's record holds %d blobs, %v", len(names), err)
	}

	// A write that fails is the submit's error, and nothing is sent.
	refused := errors.New("refused")
	u = &uploads{Store: a.hooked, fail: refused}
	c = client.New(a.ID, a.ctl.Card, u)
	if _, err := c.Submit(ctx, tree, 0); !errors.Is(err, refused) || u.messages.Load() != 0 {
		t.Fatalf("a submit whose upload failed gave %v and sent %d messages", err, u.messages.Load())
	}
}

// A file's read: lists clients that read its runs' records as the tree's
// client does: the run and its child are listed and shown to them, their
// records and emits open, and they hold the run's tickets. They do not own
// the tree: a cancel is refused, and a client the list does not name is
// shown the status alone.
func Test_client_read_lists_clients_that_read_the_records(t *testing.T) {
	l := local(t, "all")
	enrol := func(name string) *client.Client {
		t.Helper()
		id, err := identity.New(name, identity.Client)
		if err != nil {
			t.Fatal(err)
		}
		if err := identity.WriteTrust(ctx, l.Controller.Store, l.Controller.ID, identity.Trust{Card: id.Card}); err != nil {
			t.Fatal(err)
		}
		return client.New(id, l.Controller.ID.Card, l.Memory.As(store.Party{Kind: store.Client, Name: name, Controller: l.Controller.ID.Name}))
	}
	wall, other := enrol("wall"), enrol("other")
	id, err := l.Run(ctx, draft(t, `
		statechart: door
		read: [client:wall]
		initial: kid
		states:
		  kid:
		    job: { machine: ./kid.yaml }
		    on: { done: hold }
		  hold:
		    ticket: open
		    on: { open: over }
		  over:
		    end: done
		    output: { kid: "${states.kid.output}", said: "${event.data}" }
	`, map[string]string{
		"kid.yaml": "flow: kid\nstages:\n  say: { job: { script: ./say.js } }\noutput: ${stages.say.output}\n",
		"say.js":   `log("MARKER-LOG"); return "MARKER-OUT"`,
	}), client.Start{})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, l, func(runs []*client.Run) string {
		for _, r := range runs {
			if r.ID == id && len(r.Tickets) == 1 {
				return r.ID
			}
		}
		return ""
	})

	runs, err := wall.List(ctx, client.Filter{Finished: true})
	if err != nil || len(runs) != 2 {
		t.Fatalf("the reader lists %d runs (%v), want the run and its child", len(runs), err)
	}
	var told []string
	if _, err := wall.Record(ctx, id, func(e client.Entry) { told = append(told, fmt.Sprint(e.Data)) }); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(told, "MARKER-LOG") {
		t.Errorf("the reader was not shown the child's emit: %v", told)
	}
	tickets, err := wall.Tickets(ctx, id)
	if err != nil || tickets["open"] == "" {
		t.Fatalf("the reader holds the tickets %v (%v)", tickets, err)
	}
	cancel, err := wall.Cancel(ctx, id, 0)
	if err != nil {
		t.Fatal(err)
	}
	wall.Interval = 20 * time.Millisecond
	_, err = cancel.Wait(ctx)
	var refusal *client.Refused
	if !errors.As(err, &refusal) || refusal.Receipt.Taken ||
		!strings.Contains(refusal.Receipt.Refused, "only that client cancels it") || !strings.Contains(refusal.Receipt.Refused, l.ID.Name) {
		t.Fatalf("the reader's cancel gave %v", err)
	}
	if _, err := wall.Reply(ctx, id, tickets["open"], "from the wall", 0); err != nil {
		t.Fatal(err)
	}
	r, err := wall.Wait(ctx, id, 20*time.Millisecond)
	if err != nil || r.Status != run.Done || fmt.Sprint(r.Output) != "map[kid:MARKER-OUT said:from the wall]" {
		t.Fatalf("the reader is shown %+v (%v)", r, err)
	}

	// A client the list does not name lists nothing, and is shown the
	// status alone.
	if runs, err := other.List(ctx, client.Filter{Finished: true}); err != nil || len(runs) != 0 {
		t.Errorf("another client lists %v (%v)", runs, err)
	}
	if r, err := other.Wait(ctx, id, 20*time.Millisecond); err != nil || r.Status != run.Done || r.Output != nil {
		t.Errorf("another client is shown %+v (%v)", r, err)
	}
	if _, err := other.Record(ctx, id, func(client.Entry) {}); !errors.Is(err, client.ErrOthers) {
		t.Errorf("another client reading the record: %v", err)
	}
}

// A listing narrowed to a status of a run that has ended gives the runs
// that have ended with it, with nothing more asked.
func TestListingByAnEndedStatusTakesInEndedRuns(t *testing.T) {
	a := arrange(t)
	ended, going := a.named("ended"), a.named("going")
	a.step(ended, 1, run.Done)
	a.head(ended, run.Done, 1)
	a.step(going, 1, run.Running)
	a.head(going, run.Running, 1)
	runs, err := a.List(ctx, client.Filter{Status: run.Done})
	if err != nil || len(runs) != 1 || runs[0].ID != ended {
		t.Fatalf("a listing of done runs gave %+v, %v", runs, err)
	}
	if runs, err := a.List(ctx, client.Filter{}); err != nil || len(runs) != 1 || runs[0].ID != going {
		t.Fatalf("a listing with no status gave %+v, %v", runs, err)
	}
}
