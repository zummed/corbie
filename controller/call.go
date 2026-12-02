package controller

import (
	"fmt"
	"slices"
	"time"

	"github.com/zummed/corbie/blob"
	"github.com/zummed/corbie/controller/internal/delivery"
	"github.com/zummed/corbie/identity"
	"github.com/zummed/corbie/machine"
	"github.com/zummed/corbie/permission"
	"github.com/zummed/corbie/run"
	"github.com/zummed/corbie/store"
)

// A call starts a run of a transient location and waits for it, or gives a
// keyed run or a singleton the event call and waits for its answer. These
// are the rules every part of this file keeps:
//
//  1. The called run is a root of its location's tree client, named from
//     the message that starts it, so a carry-out done again names the same
//     run. It is no child: a step names it by Run, never by Child, and
//     nothing that removes what is below a run follows it.
//  2. A call job's run ends by sending the job its result, as a child does.
//     A run a client called writes its result beside the call's receipt.
//  3. A call that no run takes fails its job, or is refused in the client's
//     receipt; nothing of a run is written for it.
//  4. A call of a keyed location or a singleton is an event sent to an
//     address, which goes where a send there goes. The event's sender names
//     the calling job. The run that takes it keeps the caller until it
//     answers, by a send to that address, and fails the job when it ends,
//     has no rule for the call, or keeps too many. Its answer is the job's
//     result, and needs no send: entry. The calling job is never cancelled
//     with that run, nor that run with the job.

// addresses says a request sends to a run by its address, calls a location
// or runs a command: what a machine made while running may not ask for.
func addresses(r machine.Request) bool {
	return sendsTo(r) || r.Job != nil && (r.Job.IsCall() || r.Job.IsSend() || r.Job.IsCommand())
}

// isCall says a start is of a run a call starts: a call job's, or a
// client's call into a tree it does not own.
func isCall(s *run.Start) bool {
	return s != nil && s.Above != nil && (s.Above.CallJob != "" || s.Above.CallReceipt != nil)
}

// callJob says an arrival starts a run for a call job.
func (a *arrival) callJob() bool {
	return !a.wake && a.kind == identity.Controller && a.msg.Kind == run.KindStart && isCall(a.msg.Start) && a.msg.Start.Above.CallJob != ""
}

// jobTo checks the location a send job or a call job names as a send
// action's is checked: against the job's own lists, the lists the run was
// started under and its tree client's ceiling. The job then names the
// location in full. An address that names no location is not checked: it
// is not delivered, and the job fails. An answer to a call needs no send:
// entry. known is false where the client has not been read.
func (b *build) jobTo(job *run.Going, in string) (failure *machine.Error, known bool) {
	addr := job.Call
	if job.IsSend() {
		addr = job.Send.At
	}
	to, ok := b.locationOf(addr)
	if !ok {
		return nil, true
	}
	refused, known := b.refusedSend(to.At, layersOf(b.st, &job.Job, in))
	if refused != nil || !known {
		return refused, known
	}
	if job.IsSend() {
		job.Send = &machine.Send{At: &to, Event: job.Send.Event, Data: job.Send.Data}
	} else {
		job.Call = &to
	}
	return nil, true
}

// call asks delivery for a call job: it starts a run of a transient
// location, or gives the event call to the run that has a keyed location's
// key or a singleton's, which answers the job before its timeout. A call
// not delivered fails the job.
func (b *build) call(job *run.Going) error {
	to, ok := b.locationOf(job.Call)
	if ok {
		b.used(permission.Send + ":" + to.At)
	}
	ask, ok, err := b.deliver(delivery.Sending{Origin: b.origin("call"), To: to, Job: &job.Job, Name: job.Full()})
	if !ok {
		return err
	}
	b.ask(ask)
	switch {
	case ask.Undelivered:
	case ask.To == "":
		job.Called = ask.Run
	default:
		job.Answer = true
		job.Due = b.sendTime().Add(time.Duration(timeout(job)))
		job.Wake = b.wakeFor(wakeAnswer, job.Full())
		b.ask(run.Ask{Kind: run.AskWake, At: job.Due, What: job.Wake})
	}
	return nil
}

// took notes, in the run that takes a call, the caller it is to answer. The
// oldest call past MaxCallers is failed.
func (b *build) took(sender *machine.Address) {
	if sender == nil || sender.Job == "" {
		return
	}
	b.st.Callers = append(b.st.Callers, *sender)
	if len(b.st.Callers) > run.MaxCallers {
		b.unanswered(b.st.Callers[0], fmt.Sprintf("the run %s has %d calls it has not answered, and fails the oldest", b.id, run.MaxCallers))
	}
}

// unanswered fails the job of a call the run took and will not answer.
func (b *build) unanswered(caller machine.Address, why string) {
	i := slices.IndexFunc(b.st.Callers, func(c machine.Address) bool { return c.Run == caller.Run && c.Job == caller.Job })
	if i < 0 {
		return
	}
	b.st.Callers = slices.Delete(b.st.Callers, i, i+1)
	b.ask(run.Ask{Kind: run.AskAnswer, To: caller.Run, Answer: caller.Job, Message: b.message("answer"),
		Error: &machine.Error{Status: machine.StatusError, Error: why}})
}

// ignoredCalls fails the job of each call the machine had no rule for: one
// given in this step, by its place among the step's events, and one kept
// in an earlier step and offered again in this one.
func (b *build) ignoredCalls(ignored []int) {
	events := b.read.Dropped
	for _, i := range ignored {
		if i < len(b.events) {
			events = append(events, b.events[i])
		}
	}
	for _, event := range events {
		if event.Name == machine.Call && event.Sender != nil {
			b.unanswered(*event.Sender, fmt.Sprintf("the run %s has no rule for call in the state it is in", b.id))
		}
	}
}

// answerCall gives what delivery answered for a send: where the send was
// to the address of a call the run took, the call's answer, and the event's
// data the calling job's output. One to a call the run has answered, or
// never took, is not delivered.
func (b *build) answerCall(ask run.Ask, to machine.Address) run.Ask {
	if to.Job == "" || ask.Undelivered {
		return ask
	}
	i := slices.IndexFunc(b.st.Callers, func(c machine.Address) bool { return c.Run == to.Run && c.Job == to.Job })
	if i < 0 {
		ask.Undelivered, ask.Text = true, fmt.Sprintf("the job %s of the run %s waits for no answer from this run", to.Job, to.Run)
		return ask
	}
	b.st.Callers = slices.Delete(b.st.Callers, i, i+1)
	ask.Kind, ask.To, ask.Answer, ask.Output = run.AskAnswer, to.Run, to.Job, ask.Event.Data
	return ask
}

// giveAnswer carries out an answer to a call, or the failure of its job: the
// result of the calling job, with the blobs the output names copied into the
// caller's record first. A send job that answered then ends done.
func (p *pass) giveAnswer(id string, step *run.Step, ask *run.Ask) error {
	var msg *run.Message
	if ask.Error != nil {
		msg = jobFailed(ask.To, id, ask.Answer, asked(id, step), ask.Error, ask.Final)
	} else {
		output, err := p.handUp(ask.Output, ask.To)
		if err != nil {
			return err
		}
		msg = &run.Message{Kind: run.KindResult, Run: ask.To, From: id, Cause: asked(id, step),
			Result: &run.Result{Job: ask.Answer, Status: run.Done, Output: output}}
	}
	failure, err := p.send(store.Message(p.ctl, p.ctl, ask.Message), noEnd, msg, p.c.ID.Card)
	if err != nil {
		return err
	}
	if failure != nil {
		failure.Error, failure.Status = "the answer could not be given to the call: "+failure.Error, machine.StatusError
		msg = jobFailed(ask.To, id, ask.Answer, asked(id, step), failure, true)
		if _, err := p.send(store.Message(p.ctl, p.ctl, ask.Message+".failed"), noEnd, msg, p.c.ID.Card); err != nil {
			return err
		}
	}
	if ask.Job == nil {
		return nil
	}
	done := &run.Message{Kind: run.KindResult, Run: id, From: id,
		Result: &run.Result{Job: ask.Name, Status: run.Done, Final: true}}
	_, err = p.send(store.Message(p.ctl, p.ctl, ask.Message+".done"), noEnd, done, p.c.ID.Card)
	return err
}

// callIn takes a client's start of a location in a tree another client
// owns: it is a call. The controller checks the client's ceiling, the
// location's lifetime and the start, and asks delivery for the call, which
// is carried out once the start is left out: a run named under the tree's
// client starts with the client's input, its blobs copied into that run's
// record, or the receipt refuses the call. That run answers the client: its
// first step writes the receipt, and its end the result beside it. It
// writes nothing, and a call done again writes the same start.
func (b *build) callIn(start *arrival, file *delivery.Location, s *run.Start) error {
	p := b.p
	o := p.clientOrigin(start)
	done, err := p.already(start, o.Name)
	if err != nil {
		return err
	}
	if done {
		b.drop(start)
		return nil
	}
	r, err := p.overClientCeiling(start.sender, s.Location)
	if err != nil {
		return err
	}
	if r != nil {
		b.out.dropped = append(b.out.dropped, dropped{a: start, receipt: r})
		return nil
	}
	switch {
	case file.Lifetime != machine.LifetimeTransient:
		b.refuse(start, "%s is in a tree of the client %s, and is %s: another client starts a run there only by calling a transient location", s.Location, file.Client, file.Lifetime)
		return nil
	case len(s.Labels) > 0 || s.Allow != nil:
		b.refuse(start, "%s is in a tree of the client %s: a call gives an input and a timeout, and labels and an allow list are for runs of the client's own trees", s.Location, file.Client)
		return nil
	}
	input, why, err := b.clientInput(s)
	if err != nil || why != "" {
		if why != "" {
			b.refuse(start, "%s", why)
		}
		return err
	}
	to := machine.Address{At: s.Location}
	ask, ok, err := b.deliver(delivery.Sending{Origin: o, To: to, Job: &machine.Job{Call: &to, Input: input, Timeout: s.Timeout}})
	if ok {
		b.out.dropped = append(b.out.dropped, dropped{a: start, call: &clientCall{o, ask}})
	}
	return err
}

// A clientCall is a client's call as delivery answered it.
type clientCall struct {
	origin delivery.Origin
	ask    run.Ask
}

// carryIn carries out a client's call that a step left out, and then
// deletes the client's start.
func (p *pass) carryIn(a *arrival, c *clientCall) error {
	if err := delivery.Carry(p.ctx, p.env(), c.origin, &c.ask); err != nil {
		return err
	}
	p.later()
	_, err := p.store.Delete(p.ctx, a.name, store.Overwrite)
	return err
}

// result writes what became of a run a client called beside the call's
// receipt: the blobs its output names first, and then the result, sealed
// to the client. A client the controller no longer has a card for is
// written nothing, and the receipt kept for the result goes.
func (p *pass) result(ask *run.Ask) error {
	to, err := p.trusted(ask.Sender)
	if err != nil {
		return err
	}
	if to == nil {
		_, err := p.store.Delete(p.ctx, store.Receipt(p.ctl, ask.Sender, ask.Message), store.Overwrite)
		return err
	}
	beside := store.ReceiptBlobs(p.ctl, ask.Sender, ask.Message)
	result := *ask.Result
	result.Output, err = blob.Walk(result.Output, func(_ string, ref blob.Ref) (any, error) {
		made, err := blob.CopyWhole(p.ctx, p.store, ref, p.ctl, beside)
		if err != nil {
			return ref.Value(), p.blobError(err)
		}
		return made.Value(), nil
	})
	if err != nil {
		return err
	}
	_, err = p.write(store.Result(p.ctl, ask.Sender, ask.Message), noEnd, &result, to.Card)
	return err
}

// recorded reads, at a run's first step, the machine recorded at each
// location the definition calls in full, side by side: its description,
// input, type and lifetime, given only where a call from the run would
// pass, and otherwise why a call would not. A machine made while running
// calls nothing, and reads nothing.
func (b *build) recorded(def *machine.Definition) error {
	calls := machine.Calls(def)
	if b.st.Above.Made || len(calls) == 0 {
		return nil
	}
	to := make([]machine.Address, len(calls))
	for i, at := range calls {
		to[i] = machine.Address{At: at}
	}
	if err := b.delivery.Read(b.p.ctx, b.p.env(), to); err != nil {
		return err
	}
	b.st.Recorded = map[string]machine.Recorded{}
	for _, at := range calls {
		r, known := b.recordedAt(def, at)
		if !known {
			return nil
		}
		b.st.Recorded[at] = r
	}
	return nil
}

// recordedAt gives the machine recorded at one location, checked as a call
// to it is: against every layer of the run, and by delivery. known is
// false where the client has not been read.
func (b *build) recordedAt(def *machine.Definition, at string) (machine.Recorded, bool) {
	own := fmt.Sprintf("the definition of %q", def.Name)
	layer := permission.Layer{Name: own, Allow: []string{"send:" + at}, Deny: def.Deny, Fix: "add the line %s to the allow list of " + own}
	refused, known := b.refusedSend(at, append([]permission.Layer{layer}, b.st.Above.Layers...))
	switch {
	case !known:
		return machine.Recorded{}, false
	case refused != nil:
		return machine.Recorded{Refused: refused.Error}, true
	}
	file, target, why := b.delivery.Callable(at, *b.run().Address())
	if why != "" {
		return machine.Recorded{Refused: why}, true
	}
	return machine.Recorded{Description: target.Description, Input: target.Input, Type: target.Type, Lifetime: file.Lifetime}, true
}
