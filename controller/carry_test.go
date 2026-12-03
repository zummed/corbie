package controller_test

import (
	"context"
	"fmt"
	"path"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zummed/corbie/blob"
	"github.com/zummed/corbie/client"
	"github.com/zummed/corbie/controller"
	"github.com/zummed/corbie/identity"
	"github.com/zummed/corbie/machine"
	"github.com/zummed/corbie/permission"
	"github.com/zummed/corbie/run"
	"github.com/zummed/corbie/store"
)

// sent opens what the controller left in a runner's inbox under a name.
func (w *world) sent(r *identity.Identity, at string) (*run.Message, identity.Value) {
	w.t.Helper()
	data, mark, err := w.owner.Read(ctx, at)
	if err != nil || mark == store.None {
		w.t.Fatalf("nothing is at %s (%v)", at, err)
	}
	var msg run.Message
	value, err := identity.Read(data, at, w.ctl.Card, r, &msg)
	if err != nil {
		w.t.Fatalf("%s: %v", at, err)
	}
	return &msg, value
}

// again leaves a run's start in the inbox once more, so that the step that
// used it is carried out again by the next pass.
func (w *world) again(id string) {
	w.t.Helper()
	w.leave(w.c1, id[strings.IndexByte(id, '/')+1:], &run.Message{Kind: run.KindStart, Run: id,
		Start: &run.Start{Location: w.latest(id).State.Location}})
}

// result leaves a job's result in the controller's inbox, as its runner.
func (w *world) result(r *identity.Identity, id, job string, result run.Result) {
	w.t.Helper()
	result.Job = job
	w.leave(r, store.Stamp(w.clock())+"-"+job, &run.Message{Kind: run.KindResult, Run: id, Result: &result})
}

func Test_controller_names_of_what_a_step_asks_for_fixed_by_entry(t *testing.T) {
	w := newWorld(t)
	r1 := w.party("r1", identity.Runner)
	w.enrol(r1, permission.Layer{}, nil)
	// One step asks for a script, a child, an event to the child, a timer, a
	// timeout and a receipt.
	id := w.submit(`
		statechart: asks
		limits: { timeout: 2h }
		initial: s
		states:
		  s:
		    jobs:
		      job: { script: ./work.js, restart: { limit: 1 } }
		      kid:
		        machine:
		          statechart: kid
		          initial: k
		          states:
		            k: { on: { hello: k } }
		    entry: { send: { to: kid, event: hello } }
		    timers: { an_hour: 1h }
		    on: { an_hour: late }
		  late: { end: done }
	`, map[string]string{"work.js": "return 1"}, nil)
	w.noted()
	w.pass() // the first step, carried out; the child has not taken its start
	entry := w.latest(id)
	kinds := map[string]int{}
	var asked []string // the name of each thing the entry asked for
	flat := strings.Replace(id, "/", ".", 1)
	for _, ask := range entry.Asks {
		kinds[ask.Kind]++
		switch ask.Kind {
		case run.AskScript:
			// The name a job is sent under: its run and the job's name,
			// which carries the attempt from the second on.
			if ask.Message != flat+".job" || ask.Name != "job" {
				t.Fatalf("the message is named %q for the job %q", ask.Message, ask.Name)
			}
			asked = append(asked, store.Message("r1", "ctl", ask.Message), store.Wake("ctl", ask.At, id, ask.What))
		case run.AskChild, run.AskEvent:
			// A message's name: the run it is sent for, the step, and
			// its place among what the step sends.
			if !strings.HasPrefix(ask.Message, flat+".00000001.") {
				t.Fatalf("a message of the step is named %q", ask.Message)
			}
			asked = append(asked, store.Message("ctl", "ctl", ask.Message))
		case run.AskWake:
			asked = append(asked, store.Wake("ctl", ask.At, id, ask.What))
		case run.AskReceipt:
			asked = append(asked, store.Receipt("ctl", ask.Sender, ask.Message[strings.LastIndexByte(ask.Message, '/')+1:]))
		}
	}
	if kinds[run.AskScript] != 1 || kinds[run.AskChild] != 1 || kinds[run.AskEvent] != 1 || kinds[run.AskWake] != 3 || kinds[run.AskReceipt] != 1 {
		t.Fatalf("the step asked for %v", kinds)
	}
	wrote := map[string]bool{}
	for _, op := range w.noted() {
		if op.Act == store.ActAdd && op.Done {
			wrote[op.Name] = true
		}
	}
	for _, name := range asked {
		if !wrote[name] {
			t.Fatalf("%s, which the entry names, was not written", name)
		}
	}
	// The entry is carried out again, half an hour later, by a controller
	// started afresh: every write lands on the name the first one had, and
	// is answered "already there".
	w.tick(30 * time.Minute)
	w.afresh(w.ctrl.Store)
	w.ctrl.SideBySide = 1 // the entry is carried out before the child takes anything
	w.again(id)
	w.pass()
	found := map[string]bool{}
	for _, op := range w.noted() {
		if op.Act == store.ActAdd && !op.Done {
			found[op.Name] = true
		}
	}
	for _, name := range asked {
		if !found[name] {
			t.Fatalf("carried out again, the entry did not find %s already there", name)
		}
	}
	// The second attempt at the job has a name of its own, and the same
	// request.
	first, _ := w.sent(r1, store.Message("r1", "ctl", flat+".job"))
	w.result(r1, id, "job", run.Result{Attempt: 1, Status: machine.StatusError, Error: &machine.Error{Status: machine.StatusError, Error: "no"}})
	w.settle()
	w.tick(2 * time.Second)
	w.settle()
	second, _ := w.sent(r1, store.Message("r1", "ctl", flat+".job@2"))
	if second.Job.Attempt != 2 || second.Job.Request != first.Job.Request || first.Job.Request != id+"/job" {
		t.Fatalf("the second attempt is %d of the request %q; the first was of %q", second.Job.Attempt, second.Job.Request, first.Job.Request)
	}
}

func Test_controller_job_sent_again_keeps_name_and_due_time(t *testing.T) {
	w := newWorld(t)
	r1 := w.party("r1", identity.Runner)
	w.enrol(r1, permission.Layer{}, nil)
	id := w.submit(oneJob, map[string]string{"work.js": "return 1"}, nil)
	w.settle()
	jobs := w.list(store.Inbox("r1"))
	if len(jobs) != 1 {
		t.Fatalf("the jobs sent are %v", jobs)
	}
	first, firstValue := w.sent(r1, jobs[0])
	// The runner takes the job out of its inbox; twenty seconds later the
	// step that asked for it is carried out again.
	if _, err := w.owner.Delete(ctx, jobs[0], store.Overwrite); err != nil {
		t.Fatal(err)
	}
	w.tick(20 * time.Second)
	w.afresh(w.ctrl.Store)
	w.again(id)
	w.settle()
	if again := w.list(store.Inbox("r1")); !slices.Equal(again, jobs) {
		t.Fatalf("sent again, the job is at %v and was at %v", again, jobs)
	}
	second, secondValue := w.sent(r1, jobs[0])
	if !second.Job.Due.Equal(first.Job.Due) || !secondValue.Until.Equal(firstValue.Until) {
		t.Fatalf("sent again, the job is due at %s and good until %s; it was due at %s and good until %s",
			second.Job.Due, secondValue.Until, first.Job.Due, firstValue.Until)
	}
	if second.Job.Name != first.Job.Name || second.Job.Attempt != first.Job.Attempt || second.Job.Request != first.Job.Request {
		t.Fatalf("sent again, the job is %+v and was %+v", second.Job, first.Job)
	}
	if wakes := w.wakes(); len(wakes) != 1 {
		t.Fatalf("the wakes for its due time are %v", wakes)
	}
}

// A job a timer starts has its whole time from when it is sent, when the
// controller takes the timer long after it came due.
func TestJobOfALateTimerHasItsWholeTime(t *testing.T) {
	const late = `
		statechart: late
		initial: waiting
		states:
		  waiting:
		    timers: { an_hour: 1h }
		    on: { an_hour: working }
		  working:
		    job: { script: ./work.js, timeout: 1m }
		    on: { done: finished, failed: broken }
		  finished: { end: done }
		  broken: { end: failed }
	`
	w := newWorld(t)
	r1 := w.party("r1", identity.Runner)
	w.enrol(r1, permission.Layer{}, nil)
	id := w.submit(late, map[string]string{"work.js": "return 1"}, nil)
	w.settle()
	// No controller runs for the hour and ten minutes after the run starts.
	w.tick(70 * time.Minute)
	w.settle()
	jobs := w.list(store.Inbox("r1"))
	if len(jobs) != 1 {
		t.Fatalf("the jobs sent are %v", jobs)
	}
	job, _ := w.sent(r1, jobs[0])
	if due := w.clock().Add(time.Minute + 30*time.Second); !job.Job.Due.Equal(due) {
		t.Fatalf("the job is due at %s, and was sent at %s", job.Job.Due, w.clock())
	}
	// Its result, left a minute after it was sent, is taken.
	w.tick(time.Minute)
	w.result(r1, id, "working", run.Result{Attempt: 1, Status: run.Done, Output: 1})
	w.settle()
	if head := w.head(id); head.Status != run.Done {
		t.Fatalf("a minute after the job was sent, with its result, the run is %s", head.Status)
	}
}

func Test_controller_cancel_good_until_jobs_due_time(t *testing.T) {
	w := newWorld(t)
	r1 := w.party("r1", identity.Runner)
	w.enrol(r1, permission.Layer{}, nil)
	id := w.submit(strings.Replace(oneJob, "timeout: 1m", "timeout: 2h", 1), map[string]string{"work.js": "return 1"}, nil)
	w.settle()
	jobs := w.list(store.Inbox("r1"))
	if len(jobs) != 1 {
		t.Fatalf("the jobs sent are %v", jobs)
	}
	job, _ := w.sent(r1, jobs[0])
	if _, err := w.client.Cancel(ctx, id, 0); err != nil {
		t.Fatal(err)
	}
	w.settle()
	cancel, value := w.sent(r1, jobs[0]+".cancel")
	if cancel.Kind != run.KindCancel || !strings.HasSuffix(jobs[0], "/"+cancel.Cancel) {
		t.Fatalf("the cancel is %+v", cancel)
	}
	// The job waits in the inbox for a free place: an hour and a half on,
	// the cancel is still good, as it is until the job's result is due.
	if !value.Until.Equal(job.Job.Due) || !value.Good(w.clock().Add(90*time.Minute)) {
		t.Fatalf("the cancel is good until %s, and the job's result is due at %s", value.Until, job.Job.Due)
	}
}

func Test_controller_blob_copied_up_before_parent_is_told(t *testing.T) {
	const handsUp = `
		statechart: above
		initial: working
		states:
		  working:
		    job:
		      machine:
		        statechart: below
		        initial: working
		        states:
		          working:
		            job: { script: ./work.js }
		            on: { done: over }
		          over: { end: done, output: { file: "${states.working.output}" } }
		    on: { done: over }
		  over: { end: done, output: "${states.working.output}" }
	`
	// begin takes a run to where the child's job has returned a file that
	// lies in the child's record.
	begin := func() (w *world, parent, child string, file blob.Ref) {
		w = newWorld(t)
		r1 := w.party("r1", identity.Runner)
		w.enrol(r1, permission.Layer{}, nil)
		parent = w.submit(handsUp, map[string]string{"work.js": "return 1"}, nil)
		w.settle()
		child = w.below(parent)
		file = w.blob(child, w.clock(), "made below")
		w.result(r1, child, "working", run.Result{Attempt: 1, Status: run.Done, Output: file.Value()})
		return w, parent, child, file
	}
	told := func(w *world) bool {
		for _, name := range w.list(store.Inbox("ctl")) {
			if strings.HasSuffix(name, ".result") {
				return true
			}
		}
		return false
	}
	w, parent, _, file := begin()
	copied := store.Blob("ctl", parent, file.At[strings.LastIndexByte(file.At, '/')+1:])
	w.noted()
	w.pass()
	copyAt, toldAt := -1, -1
	for i, op := range w.noted() {
		if op.Act != store.ActAdd || !op.Done {
			continue
		}
		if op.Name == copied {
			copyAt = i
		}
		if strings.HasSuffix(op.Name, ".result") && strings.HasPrefix(op.Name, store.Inbox("ctl")+"/ctl/") {
			toldAt = i
		}
	}
	if copyAt < 0 || toldAt < copyAt {
		t.Fatalf("the file was in the parent's record at %d and the parent told at %d", copyAt, toldAt)
	}
	w.settle()
	out, _ := w.latest(parent).State.Output.(map[string]any)
	ref, ok := blob.AsRef(out["file"])
	if w.head(parent).Status != run.Done || !ok || ref.At != copied {
		t.Fatalf("the parent ended %s with %v", w.head(parent).Status, out)
	}
	if contents, err := blob.ReadAll(ctx, w.owner, ref, 1<<20); err != nil || string(contents) != "made below" {
		t.Fatalf("the file the parent was handed reads %q (%v)", contents, err)
	}
	// Stopped at any point, the parent is never told of a file that is not
	// in its record.
	for k := int64(0); ; k++ {
		w, parent, _, file := begin()
		copied := store.Blob("ctl", parent, file.At[strings.LastIndexByte(file.At, '/')+1:])
		inner := w.ctrl.Store
		s := &stopping{Store: inner}
		s.left.Store(k)
		w.afresh(s)
		_, _ = w.ctrl.Pass(ctx)
		if !s.stopped.Load() {
			if k < 4 {
				t.Fatalf("handing the file up took only %d writes", k)
			}
			break
		}
		if _, mark, _ := w.owner.Read(ctx, copied); told(w) && mark == store.None {
			t.Fatalf("stopped after %d writes, the parent has been told and the file is not in its record", k)
		}
	}
}

// sweep stops a controller after each number of writes in turn, from a
// point a test brings a world to, lets a controller started afresh carry
// on, and gives each world to the test. It ends when a number of writes is
// reached at which the controller was never stopped.
func sweep(t *testing.T, begin func() *world, each func(k int64, w *world, atStop []string)) {
	t.Helper()
	for k := int64(0); ; k++ {
		w := begin()
		inner := w.ctrl.Store
		s := &stopping{Store: inner}
		s.left.Store(k)
		w.afresh(s)
		for range 6 {
			if _, err := w.ctrl.Pass(ctx); err != nil {
				break
			}
		}
		if !s.stopped.Load() {
			if k < 4 {
				t.Fatalf("the work took only %d writes", k)
			}
			return
		}
		atStop := w.list("")
		w.afresh(inner)
		w.settle()
		each(k, w, atStop)
	}
}

func Test_controller_stopped_between_last_events_and_ending_parent_sees_events_first(t *testing.T) {
	var parent string
	begin := func() *world {
		w := newWorld(t)
		parent = w.submit(`
			statechart: above
			initial: working
			states:
			  working:
			    job:
			      machine:
			        statechart: below
			        initial: waiting
			        states:
			          waiting:
			            on: { finish: { go: over, send: { to: parent, event: bye, data: last words } } }
			          over: { end: done, output: ended }
			    on:
			      done: over
			      finish: { send: { to: working, event: finish } }
			      bye: { send: { to: parent, event: heard } }
			  over: { end: done }
		`, nil, nil)
		w.settle()
		if _, err := w.client.Send(ctx, w.to(parent), "finish", nil, 0); err != nil {
			t.Fatal(err)
		}
		return w
	}
	// What the parent was given, step by step.
	given := func(w *world) string {
		var all []string
		for _, step := range w.steps(parent) {
			all = append(all, events(step))
		}
		return strings.Join(all, " | ")
	}
	w := begin()
	w.settle()
	if got := given(w); got != "start | finish | bye done" || w.head(parent).Status != run.Done {
		t.Fatalf("never stopped, the parent was given %q", got)
	}
	between := 0
	sweep(t, begin, func(k int64, w *world, atStop []string) {
		// Was it stopped with the child's last event written and its ending
		// not?
		event, ending := "", ""
		for _, name := range atStop {
			if strings.HasPrefix(name, store.Inbox("ctl")+"/ctl/") && strings.HasSuffix(name, ".emit") {
				event = name
			}
			if strings.HasPrefix(name, store.Inbox("ctl")+"/ctl/") && strings.HasSuffix(name, ".result") {
				ending = name
			}
		}
		if event != "" && ending == "" {
			between++
		}
		if event != "" && ending != "" && event > ending {
			t.Fatalf("the event's name %s sorts after the ending's %s", event, ending)
		}
		// The parent was given the event before the ending: in one step, or
		// in a step of its own when it was found waiting alone.
		if got := given(w); got != "start | finish | bye done" && got != "start | finish | bye | done" {
			t.Fatalf("stopped after %d writes, the parent was given %q", k, got)
		}
		if w.head(parent).Status != run.Done {
			t.Fatalf("stopped after %d writes, the parent is %s", k, w.head(parent).Status)
		}
	})
	if between == 0 {
		t.Fatal("the controller was never stopped between the last event and the ending")
	}
}

func Test_controller_stopped_after_attempt_failed_next_attempt_still_made(t *testing.T) {
	var id string
	var r1 *identity.Identity
	begin := func() *world {
		w := newWorld(t)
		r1 = w.party("r1", identity.Runner)
		w.enrol(r1, permission.Layer{}, nil)
		id = w.submit(strings.Replace(oneJob, "timeout: 1m", "timeout: 1m, restart: { limit: 1 }", 1), map[string]string{"work.js": "return 1"}, nil)
		w.settle()
		w.result(r1, id, "working", run.Result{Attempt: 1, Status: machine.StatusError, Error: &machine.Error{Status: machine.StatusError, Error: "not this time"}})
		return w
	}
	second := func(w *world) string {
		return store.Message("r1", "ctl", store.JobMessage(id, "working@2"))
	}
	stops := 0
	sweep(t, begin, func(k int64, w *world, _ []string) {
		stops++
		// The wait before the second attempt passes.
		w.tick(5 * time.Second)
		w.settle()
		if _, mark, _ := w.owner.Read(ctx, second(w)); mark == store.None {
			t.Fatalf("stopped after %d writes of the step that took the failure, the second attempt was never made: the run is %+v, with %v waiting",
				k, w.head(id), append(w.list(store.Inbox("ctl")), w.wakes()...))
		}
		if head := w.head(id); head.Status != run.Running || head.Jobs != 1 {
			t.Fatalf("stopped after %d writes, the run is %+v", k, head)
		}
	})
	if stops < 4 {
		t.Fatalf("the controller was stopped at %d points", stops)
	}
}

func Test_controller_job_that_cannot_be_sent_fails_though_controller_stops(t *testing.T) {
	for job, want := range map[string]string{
		// Decided when the step is taken: no runner has the tag.
		`{ script: ./work.js, tags: [gpu] }`: "has the tags the job names: gpu",
		// Found when the entry is carried out: the secret is not set.
		`{ script: ./work.js, allow: ["secret:NONE@net:api.example"] }`: `NONE is not set at /unsent-1/unsent or above`,
	} {
		var id string
		begin := func() *world {
			w := newWorld(t)
			w.enrol(w.party("r1", identity.Runner), permission.Layer{Allow: []string{"all"}}, nil)
			id = w.submit(fmt.Sprintf(`
				statechart: unsent
				initial: s
				states:
				  s:
				    job: %s
				    on: { failed: told }
				  told: { end: done, output: "${event.data.error}" }
			`, job), map[string]string{"work.js": "return 1"}, nil)
			return w
		}
		stops := 0
		sweep(t, begin, func(k int64, w *world, _ []string) {
			stops++
			head, last := w.head(id), w.latest(id)
			if head == nil || head.Status != run.Done || !strings.Contains(fmt.Sprint(last.State.Output), want) {
				t.Fatalf("%s: stopped after %d writes, the machine was never told its job failed: the run is %+v with %v",
					job, k, head, last.State.Output)
			}
			if left := append(append(w.list(store.Inbox("ctl")), w.wakes()...), w.list(store.Inbox("r1"))...); len(left) != 0 {
				t.Fatalf("%s: stopped after %d writes, left waiting: %v", job, k, left)
			}
		})
		if stops < 4 {
			t.Fatalf("%s: the controller was stopped at %d points", job, stops)
		}
	}
}

// unsent is a store through which no job can be sent: a runner's inbox is
// out of reach.
type unsent struct{ store.Store }

func (u unsent) Write(ctx context.Context, name string, value []byte, how store.How) (bool, error) {
	if !strings.HasPrefix(name, "ctl/") && strings.Contains(name, "/inbox/") {
		return false, fmt.Errorf("%w: %s", store.ErrUnreachable, name)
	}
	return u.Store.Write(ctx, name, value, how)
}

// jobsAt gives, for each runner that was sent anything, how many jobs.
func (w *world) jobsAt() map[string]int {
	at := map[string]int{}
	for _, name := range w.list("") {
		if runner, _, ok := strings.Cut(name, "/inbox/ctl/"); ok && runner != "ctl" {
			at[runner]++
		}
	}
	return at
}

func Test_controller_attempt_goes_to_one_runner_when_runners_change(t *testing.T) {
	w := newWorld(t)
	w.enrol(w.party("r1", identity.Runner), permission.Layer{}, nil)
	const runs = 8
	at, _ := w.place(w.client, oneJob, map[string]string{"work.js": "return 1"})
	var ids []string
	for range runs {
		ids = append(ids, w.startAt(w.client, at, client.Start{}))
	}
	// Every run's first step is written, with the one runner there is, and
	// no job can be sent.
	inner := w.ctrl.Store
	for range runs + 1 {
		w.afresh(unsent{inner})
		_, _ = w.ctrl.Pass(ctx)
	}
	for _, id := range ids {
		if step := w.latest(id); step == nil || step.State.Jobs["working"].Runner != "r1" {
			t.Fatalf("the first step of %s is %+v", id, step)
		}
	}
	if at := w.jobsAt(); len(at) != 0 {
		t.Fatalf("jobs were sent: %v", at)
	}
	// Seven more runners qualify by the time the entries are carried out.
	for i := 2; i <= 8; i++ {
		w.enrol(w.party(fmt.Sprintf("r%d", i), identity.Runner), permission.Layer{}, nil)
	}
	w.afresh(inner)
	w.settle()
	if at := w.jobsAt(); len(at) != 1 || at["r1"] != runs {
		t.Fatalf("with more runners by the time the entries were carried out, the jobs went to %v", at)
	}
	// Carried out again, with the runners there are now, nothing is sent
	// anywhere else.
	for _, id := range ids {
		w.again(id)
	}
	w.afresh(inner)
	w.settle()
	if at := w.jobsAt(); len(at) != 1 || at["r1"] != runs {
		t.Fatalf("carried out again, the jobs are at %v", at)
	}
}

func Test_role_two_copies_send_one_job_to_one_runner(t *testing.T) {
	// Two copies take the same step at the same moment. The first read the
	// runners when there was one; before its step is written, seven more
	// are enrolled and the second copy takes the step and carries it out.
	elsewhere := 0
	for round := range 8 {
		w := newWorld(t)
		w.enrol(w.party("r1", identity.Runner), permission.Layer{}, nil)
		id := w.submit(oneJob, map[string]string{"work.js": "return 1"}, nil)
		other := controller.New(w.ctl, w.ctrl.Store, controller.Reads{})
		other.Now = w.clock
		w.afresh(&meanwhile{Store: w.ctrl.Store,
			at: func(name string, how store.How) bool { return name == store.Step("ctl", id, 1) },
			then: func() {
				for i := 2; i <= 8; i++ {
					w.enrol(w.party(fmt.Sprintf("r%d", i), identity.Runner), permission.Layer{}, nil)
				}
				if _, err := other.Pass(ctx); err != nil {
					t.Error(err)
				}
			}})
		w.noted()
		w.pass()
		lost := false
		for _, op := range w.noted() {
			lost = lost || op.Name == store.Step("ctl", id, 1) && op.Act == store.ActAdd && !op.Done
		}
		if !lost {
			t.Fatalf("round %d: the first copy's step was not answered \"already there\"", round)
		}
		at := w.jobsAt()
		chosen := w.latest(id).State.Jobs["working"].Runner
		if len(at) != 1 || at[chosen] != 1 {
			t.Fatalf("round %d: the entry says the job goes to %s, and jobs are at %v", round, chosen, at)
		}
		if chosen != "r1" {
			elsewhere++
		}
		if head := w.head(id); head.Step != 1 || head.Jobs != 1 {
			t.Fatalf("round %d: the head is %+v", round, head)
		}
	}
	if elsewhere == 0 {
		t.Fatal("in eight rounds the second copy never chose another runner than the first would have")
	}
}

// An event too large to be a message, sent up to a parent or down to a
// child, fails the job it belongs to with a reason: the parent is told as
// it is of any failure, the child is stopped, and nothing is left waiting.
func TestEventTooLargeToSendFailsItsJob(t *testing.T) {
	const big = `{ send: { to: WHERE, event: big, data: "${'x'.repeat(300000)}" } }`
	for direction, chart := range map[string]string{
		"up": `
			statechart: parent
			initial: s
			states:
			  s:
			    job:
			      machine:
			        statechart: kid
			        initial: k
			        states:
			          k:
			            on: { poke: ` + strings.Replace(big, "WHERE", "parent", 1) + ` }
			    on: { poke: { send: { to: s, event: poke } } }
		`,
		"down": `
			statechart: parent
			initial: s
			states:
			  s:
			    job:
			      machine:
			        statechart: kid
			        initial: k
			        states:
			          k:
			            on: { big: k }
			    on: { poke: ` + strings.Replace(big, "WHERE", "s", 1) + ` }
		`,
	} {
		w := newWorld(t)
		id := w.submit(chart, nil, nil)
		w.settle()
		kid := w.below(id)
		if w.head(id).Status != run.Running || w.head(kid).Status != run.Running {
			t.Fatalf("%s: before the event the two are %s and %s", direction, w.head(id).Status, w.head(kid).Status)
		}
		if _, err := w.client.Send(ctx, w.to(id), "poke", nil, 0); err != nil {
			t.Fatal(err)
		}
		w.settle()
		last := w.latest(id)
		if head := w.head(id); head.Status != run.Failed || last.State.Error == nil ||
			!strings.Contains(last.State.Error.Error, "the event big could not be sent: it is too large") ||
			!strings.Contains(last.State.Error.Error, "give large values as blobs") {
			t.Fatalf("%s: the parent is %s with %+v; its last step took %q", direction, head.Status, last.State.Error, events(last))
		}
		if head := w.head(kid); head.Status != run.Cancelled {
			t.Fatalf("%s: the child is %s", direction, head.Status)
		}
		if left := append(w.list(store.Inbox("ctl")), w.wakes()...); len(left) != 0 {
			t.Fatalf("%s: this is left waiting: %v", direction, left)
		}
	}
}

// A child's result too large to be a message fails the parent's job that
// the child is, with a reason, under the name of the result's message with
// .failed.
func Test_controller_result_too_large_to_send_fails_its_job(t *testing.T) {
	w := newWorld(t)
	id := w.submit(`
		statechart: parent
		initial: s
		states:
		  s:
		    job:
		      machine:
		        statechart: kid
		        initial: k
		        states:
		          k: { end: done, output: "${'x'.repeat(300000)}" }
	`, nil, nil)
	w.settle()
	var end *run.Ask
	for _, ask := range w.latest(w.below(id)).Asks {
		if ask.Kind == run.AskEnd {
			end = &ask
		}
	}
	if end == nil {
		t.Fatal("the child asked for no end")
	}
	text, source := w.failedBy(id, "s")
	if !strings.HasPrefix(text, "the result could not be given to its parent: it is too large") ||
		source != store.Message("ctl", "ctl", end.Message+".failed") {
		t.Fatalf("the job failed with %q, from %s", text, source)
	}
	if head := w.head(id); head.Status != run.Failed {
		t.Fatalf("the parent is %s", head.Status)
	}
}

// onprem is a statechart whose one job names the tag onprem, or with TAGS
// replaced none, and which ends with the job's error where it failed.
const onprem = `
	statechart: onprem
	initial: working
	states:
	  working:
	    job: { script: ./work.js, TAGS }
	    on: { done: finished, failed: broken }
	  finished: { end: done }
	  broken: { end: done, output: "${event.data.error}" }
`

// A runner with a prefix is sent the jobs of runs under it that name its
// tag, and never the jobs of runs elsewhere; the job carries its run's
// location.
func Test_controller_a_runner_is_sent_only_the_jobs_under_its_prefixes(t *testing.T) {
	w := newWorld(t)
	files := map[string]string{"work.js": "return 1"}
	tagged := strings.Replace(onprem, "TAGS", "tags: [onprem]", 1)
	team, _ := w.place(w.client, tagged, files)
	other, _ := w.place(w.client, strings.Replace(onprem, ", TAGS", "", 1), files)
	elsewhere, _ := w.place(w.client, tagged, files)
	c, d := w.party("c", identity.Runner), w.party("d", identity.Runner)
	if err := identity.WriteTrust(ctx, w.ctrl.Store, w.ctl, identity.Trust{Card: c.Card, Tags: []string{"onprem"}, Prefixes: []string{path.Dir(team)}}); err != nil {
		t.Fatal(err)
	}
	w.enrol(d, permission.Layer{}, nil)

	w.startAt(w.client, team, client.Start{})
	w.settle()
	jobs := w.inboxOf(c)
	if at := w.jobsAt(); len(at) != 1 || at["c"] != 1 || len(jobs) != 1 {
		t.Fatalf("the job of a run under the prefix that names the tag went to %v", at)
	}
	for _, msg := range jobs {
		if msg.Job.Location != team {
			t.Fatalf("the job carries the location %q, and its run is at %s", msg.Job.Location, team)
		}
	}
	for range 16 {
		w.startAt(w.client, other, client.Start{})
	}
	w.settle()
	if at := w.jobsAt(); at["c"] != 1 || at["d"] != 16 {
		t.Fatalf("the jobs of runs elsewhere that name no tag went to %v", at)
	}

	// Elsewhere, the one runner with the tag is not sent the job, and the
	// error says that none of the runners there has the tag.
	id := w.startAt(w.client, elsewhere, client.Start{})
	w.settle()
	want := "no runner that is sent the jobs of runs at " + elsewhere + " has the tags the job names: onprem"
	if out := fmt.Sprint(w.latest(id).State.Output); !strings.Contains(out, want) {
		t.Fatalf("the job of a run elsewhere that names the tag failed with %q", out)
	}
	if at := w.jobsAt(); at["c"] != 1 || at["d"] != 16 {
		t.Fatalf("a job that failed was sent: %v", at)
	}

	// With no runner there at all, the error says so and names no tag.
	if err := identity.WriteTrust(ctx, w.ctrl.Store, w.ctl, identity.Trust{Card: d.Card, Removed: true}); err != nil {
		t.Fatal(err)
	}
	id = w.startAt(w.client, elsewhere, client.Start{})
	w.settle()
	if out := fmt.Sprint(w.latest(id).State.Output); !strings.Contains(out, "no runner is sent the jobs of runs at "+elsewhere) || strings.Contains(out, "tags") {
		t.Fatalf("the job of a run where no runner is failed with %q", out)
	}
	if at := w.jobsAt(); at["c"] != 1 || at["d"] != 16 {
		t.Fatalf("a job that failed was sent: %v", at)
	}
}
