package controller

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/zummed/corbie/blob"
	"github.com/zummed/corbie/identity"
	"github.com/zummed/corbie/instance"
	"github.com/zummed/corbie/machine"
	"github.com/zummed/corbie/permission"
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
// or does a client's act: what a machine made while running may not ask for.
func addresses(r machine.Request) bool {
	return sendsTo(r) || r.Job != nil && (r.Job.IsCall() || r.Job.IsSend() || r.Job.IsClient())
}

// isCall says a start is of a run a call starts: a call job's, or a
// client's call into a tree it does not own.
func isCall(s *instance.Start) bool {
	return s != nil && s.Above != nil && (s.Above.CallJob != "" || s.Above.CallReceipt != nil)
}

// callJob says an arrival starts a run for a call job.
func (a *arrival) callJob() bool {
	return !a.wake && a.kind == identity.Controller && a.msg.Kind == instance.KindStart && isCall(a.msg.Start) && a.msg.Start.Above.CallJob != ""
}

// callTo works out the location a call job calls, and checks it as a send
// is checked: against the job's own lists, the lists the run was started
// under and its tree client's ceiling. It gives the failure of a call that
// cannot be made.
func (b *build) callTo(job *instance.Going) (string, *machine.Error, error) {
	at := job.Call.At
	if !strings.HasPrefix(at, "/") && b.st.Tree == "" {
		return "", b.p.failf("%s is read from the tree's prefix, and the run is in no tree", at), nil
	}
	at = machine.Resolve(b.st.Tree, at)
	if err := store.CheckLocation(at); err != nil {
		return "", b.p.failf("%v", err), nil
	}
	own := permission.Layer{Name: fmt.Sprintf("the job %q in the definition of %q", job.Name, b.def.Name), Allow: job.Allow, Deny: job.Deny}
	own.Fix = "add the line %s to the allow list of " + own.Name
	refused, err := b.refusedSend(at, own, b.st.Above.Layers)
	return at, refused, err
}

// sendJobTo works out the location a send job sends to, which its job then
// names in full, and checks it as callTo does. A send that is not delivered
// is no failure: it is noted as the job is carried out. An answer to a call
// needs no send: entry.
func (b *build) sendJobTo(job *instance.Going) (*machine.Error, error) {
	at, why := b.addressAt(job.Send.At)
	if why != "" {
		return nil, nil
	}
	var refused *machine.Error
	var err error
	if job.Send.At.Job == "" {
		own := permission.Layer{Name: fmt.Sprintf("the job %q in the definition of %q", job.Name, b.def.Name), Allow: job.Allow, Deny: job.Deny}
		own.Fix = "add the line %s to the allow list of " + own.Name
		refused, err = b.refusedSend(at, own, b.st.Above.Layers)
	}
	if refused == nil && err == nil {
		to := *job.Send.At
		to.At = at
		job.Send = &machine.Send{At: &to, Event: job.Send.Event, Data: job.Send.Data}
	}
	return refused, err
}

// call starts the run a call job calls: a root of the location's tree
// client, named from the message that starts it. A location with nothing
// recorded, one that is not transient, or one at its limit of runs, fails
// the job before anything is sent. The run is counted in the step as a
// send's is.
func (b *build) call(job *instance.Going) {
	at := job.Call.At
	file, err := b.p.readLocated(at)
	if err != nil && !isAltered(err) {
		b.err = err
		return
	}
	switch {
	case file == nil:
		b.fail(job, "nothing is recorded at %s", at)
		return
	case file.Lifetime != machine.LifetimeTransient:
		b.callRun(job, at, file)
		return
	case job.Call.Key != nil:
		b.fail(job, "%s is not keyed", at)
		return
	}
	if file.Runs > 0 {
		t, err := b.targetAt(at, "")
		if err != nil {
			b.err = err
			return
		}
		if _, _, why := t.aim(at, false); why != "" {
			b.fail(job, "%s", why)
			return
		}
		b.counted(at)
	}
	message := b.message("call")
	job.Called = store.RootInstance(file.Client, b.time, message)
	b.ask(instance.Ask{Kind: instance.AskCall, Name: job.Full(), Job: &job.Job, Location: at, Run: job.Called, Message: message})
}

// callRun gives a call of a keyed location or a singleton to the run that
// has the key, or to the run the call starts at a key: the event call, with
// the input as its data, as a send there goes. The job waits for the answer
// until its timeout. A call that goes to no run fails the job at once.
func (b *build) callRun(job *instance.Going, at string, file *located) {
	keyed := job.Call.Key != nil
	switch {
	case !keyed && file.Lifetime == machine.LifetimeKeyed:
		b.fail(job, "%s is keyed: a call to it names a key, with key: beside call:", at)
		return
	case keyed && file.Lifetime != machine.LifetimeKeyed:
		b.fail(job, "%s is not keyed", at)
		return
	}
	key := keyOf(job.Call)
	if keyed {
		if err := machine.CheckKey(key); err != nil {
			b.fail(job, "%v", err)
			return
		}
	}
	t, err := b.targetAt(at, key)
	if err != nil {
		b.err = err
		return
	}
	to, starts, why := t.aim(at, keyed)
	if why != "" {
		b.fail(job, "%s", why)
		return
	}
	message := b.message("call")
	if starts {
		to = store.RootInstance(t.file.Client, b.time, message)
		t.holder = to
		b.counted(at)
	}
	job.Answer = true
	job.Due = b.sendTime().Add(time.Duration(timeout(job)))
	job.Wake = b.wakeFor(wakeAnswer, job.Full())
	ask := instance.Ask{Kind: instance.AskCall, Name: job.Full(), Job: &job.Job, Location: at, Key: key, To: to,
		Event: &machine.Event{Name: machine.Call, Data: job.Input}, Message: message}
	if starts {
		ask.Run = to
	}
	b.ask(ask)
	b.ask(instance.Ask{Kind: instance.AskWake, At: job.Due, What: job.Wake})
}

// took notes, in the run that takes a call, the caller it is to answer. The
// oldest call past MaxCallers is failed.
func (b *build) took(sender *machine.Address) {
	if sender == nil || sender.Job == "" {
		return
	}
	b.st.Callers = append(b.st.Callers, *sender)
	if len(b.st.Callers) > instance.MaxCallers {
		b.unanswered(b.st.Callers[0], fmt.Sprintf("the run %s has %d calls it has not answered, and fails the oldest", b.inst, instance.MaxCallers))
	}
}

// unanswered fails the job of a call the run took and will not answer.
func (b *build) unanswered(caller machine.Address, why string) {
	i := slices.IndexFunc(b.st.Callers, func(c machine.Address) bool { return c.Run == caller.Run && c.Job == caller.Job })
	if i < 0 {
		return
	}
	b.st.Callers = slices.Delete(b.st.Callers, i, i+1)
	b.ask(instance.Ask{Kind: instance.AskAnswer, To: caller.Run, Answer: caller.Job, Message: b.message("answer"),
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
			b.unanswered(*event.Sender, fmt.Sprintf("the run %s has no rule for call in the state it is in", b.inst))
		}
	}
}

// answerCall takes a send to the address of a call the run took: it is that
// call's answer, and the event's data the calling job's output. One to a
// call the run has answered, or never took, is not delivered.
func (b *build) answerCall(ask *instance.Ask, s *machine.Send) {
	caller := *s.At
	i := slices.IndexFunc(b.st.Callers, func(c machine.Address) bool { return c.Run == caller.Run && c.Job == caller.Job })
	if i < 0 {
		ask.Location, ask.Undelivered = caller.At, true
		ask.Text = fmt.Sprintf("the job %s of the run %s waits for no answer from this run", caller.Job, caller.Run)
		b.ask(*ask)
		return
	}
	b.st.Callers = slices.Delete(b.st.Callers, i, i+1)
	if ask.Message == "" {
		ask.Message = b.message("answer")
	}
	ask.Kind, ask.To, ask.Answer, ask.Output = instance.AskAnswer, caller.Run, caller.Job, s.Data
	b.ask(*ask)
}

// giveAnswer carries out an answer to a call, or the failure of its job: the
// result of the calling job, with the blobs the output names copied into the
// caller's record first. A send job that answered then ends done.
func (p *pass) giveAnswer(inst string, step *instance.Step, ask *instance.Ask) error {
	result := &instance.Result{Job: ask.Answer, Status: instance.Done}
	if ask.Error != nil {
		result.Status, result.Error = ask.Error.Status, ask.Error
	} else {
		output, err := p.handUp(ask.Output, ask.To)
		if err != nil {
			return err
		}
		result.Output = output
	}
	msg := &instance.Message{Kind: instance.KindResult, Instance: ask.To, From: inst, Cause: asked(inst, step), Result: result}
	failure, err := p.send(store.Message(p.ctl, p.ctl, ask.Message), noEnd, msg, p.c.ID.Card)
	if err != nil {
		return err
	}
	if failure != nil {
		failure.Error = "the answer could not be given to the call: " + failure.Error
		msg.Result = &instance.Result{Job: ask.Answer, Status: machine.StatusError, Error: failure}
		if _, err := p.send(store.Message(p.ctl, p.ctl, ask.Message+".failed"), noEnd, msg, p.c.ID.Card); err != nil {
			return err
		}
	}
	if ask.Job == nil {
		return nil
	}
	done := &instance.Message{Kind: instance.KindResult, Instance: inst, From: inst,
		Result: &instance.Result{Job: ask.Name, Status: instance.Done, Final: true}}
	_, err = p.send(store.Message(p.ctl, p.ctl, ask.Message+".done"), noEnd, done, p.c.ID.Card)
	return err
}

// called carries out a call job: the start of the run it calls, with the
// blobs its input names copied into that run's record first. The run counts
// one level below the caller, and takes nothing else from it.
func (p *pass) called(inst string, step *instance.Step, ask *instance.Ask) error {
	st := &step.State
	input, err := p.handUp(ask.Job.Input, ask.Run)
	if err != nil {
		return err
	}
	sender := runOf(inst, st).Address()
	mac := hmac.New(sha256.New, st.Seed)
	mac.Write([]byte("call\x00" + ask.Message))
	msg := &instance.Message{Kind: instance.KindStart, Instance: ask.Run, From: inst, Sender: sender, Cause: asked(inst, step), Start: &instance.Start{
		Location: ask.Location, Input: input, Timeout: ask.Job.Timeout, Seed: mac.Sum(nil),
		Above: &instance.Above{Depth: st.Above.Depth + 1, CallJob: ask.Name}}}
	failure, err := p.send(store.Message(p.ctl, p.ctl, ask.Message), noEnd, msg, p.c.ID.Card)
	if err != nil || failure == nil {
		return err
	}
	failure.Error = "the call could not be made: " + failure.Error
	return p.failJob(inst, ask.Name, ask.Message+".failed", failure)
}

// callIn takes a client's start of a location in a tree another client
// owns: it is a call. The controller checks the client's ceiling first,
// then the location's lifetime, and writes to itself the start of a run named under the tree's client, with
// the client's input copied into that run's record. That run answers the
// client: its first step writes the receipt, and its end the result beside
// it. A call done again writes the same start.
func (b *build) callIn(start *arrival, file *located, s *instance.Start) error {
	p := b.p
	answered, err := p.answered(start)
	if err != nil {
		return err
	}
	base := start.name[strings.LastIndexByte(start.name, '/')+1:]
	name := clientPrefix + start.sender + "." + base
	if !answered {
		_, mark, err := p.store.Read(p.ctx, store.Message(p.ctl, p.ctl, name))
		if err != nil {
			return err
		}
		answered = mark != store.None
	}
	if answered {
		b.drop(start)
		return nil
	}
	client, err := p.trusted(start.sender)
	if err != nil || client == nil {
		return err
	}
	if r := (&permission.Set{Layers: []permission.Layer{ceilingOf(client)}}).Check(permission.Send, s.Location); r != nil {
		b.out.dropped = append(b.out.dropped, dropped{a: start, receipt: &instance.Receipt{Refused: r.Error(),
			Denied: &machine.Error{Status: machine.StatusDenied, Error: r.Error(), Refused: r.What, Layer: r.Layer, Fix: r.Fix}}})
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
	run := store.RootInstance(file.Client, start.sent, name)
	if input, err = p.handUp(input, run); err != nil {
		return err
	}
	seed := make([]byte, 32)
	rand.Read(seed)
	msg := &instance.Message{Kind: instance.KindStart, Instance: run, Sender: &machine.Address{Client: start.sender},
		Cause: &instance.Cause{Client: start.sender, Message: base, Principal: start.msg.Principal}, Start: &instance.Start{
			Location: s.Location, Input: input, Timeout: s.Timeout, Seed: seed,
			Above: &instance.Above{CallReceipt: &instance.CallReceipt{Client: start.sender, Message: base}}}}
	failure, err := p.send(store.Message(p.ctl, p.ctl, name), noEnd, msg, p.c.ID.Card)
	if err != nil {
		return err
	}
	if failure != nil {
		b.refuse(start, "the call could not be made: %s", failure.Error)
		return nil
	}
	p.later()
	b.drop(start)
	return nil
}

// noCall leaves out the start of a run a call started that does not start:
// a call job fails, and a client is told in its receipt.
func (b *build) noCall(start *arrival, why string) {
	if start.callJob() {
		b.out.dropped = append(b.out.dropped, dropped{a: start, failed: why})
		return
	}
	b.refuse(start, "%s", why)
}

// callFailed fails the job of a call whose run did not start: the caller
// is given the failure in the run's place. Written under a name that
// follows from the start's, before the start is deleted, so it is written
// once.
func (p *pass) callFailed(a *arrival, why string) error {
	s := a.msg.Start
	msg := &instance.Message{Kind: instance.KindResult, Instance: a.msg.From, From: a.msg.Instance, Cause: a.msg.Cause,
		Result: &instance.Result{Job: s.Above.CallJob, Status: machine.StatusError, Final: true,
			Error: &machine.Error{Status: machine.StatusError, Error: why}}}
	if _, err := p.send(a.name+".failed", noEnd, msg, p.c.ID.Card); err != nil {
		return err
	}
	_, err := p.store.Delete(p.ctx, a.name, store.Overwrite)
	return err
}

// result writes what became of a run a client called beside the call's
// receipt: the blobs its output names first, and then the result, sealed
// to the client. A client the controller no longer has a card for is
// written nothing, and the receipt kept for the result goes.
func (p *pass) result(ask *instance.Ask) error {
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
// location the definition calls in full: its description, input, type and
// lifetime, given only where a call from the run would pass, and otherwise
// why a call would not. A machine made while running calls nothing, and
// reads nothing.
func (b *build) recorded(def *machine.Definition) error {
	if b.st.Above.Made {
		return nil
	}
	for _, at := range machine.Calls(def) {
		r, err := b.recordedAt(def, at)
		if err != nil {
			return err
		}
		if b.st.Recorded == nil {
			b.st.Recorded = map[string]machine.Recorded{}
		}
		b.st.Recorded[at] = r
	}
	return nil
}

// recordedAt reads the machine recorded at one location, checked as a call
// to it is: against every layer of the run and the receiver's receive:.
func (b *build) recordedAt(def *machine.Definition, at string) (machine.Recorded, error) {
	own := fmt.Sprintf("the definition of %q", def.Name)
	refused, err := b.refusedSend(at, permission.Layer{Name: own, Allow: []string{"send:" + at}, Deny: def.Deny, Fix: "add the line %s to the allow list of " + own}, b.st.Above.Layers)
	if err != nil {
		return machine.Recorded{}, err
	}
	if refused != nil {
		return machine.Recorded{Refused: refused.Error}, nil
	}
	file, err := b.p.readLocated(at)
	if err != nil && !isAltered(err) {
		return machine.Recorded{}, err
	}
	if file == nil {
		return machine.Recorded{Refused: fmt.Sprintf("nothing is recorded at %s", at)}, nil
	}
	target, err := b.p.definitionAt(file.Definition)
	if errors.Is(err, machine.ErrDefinition) {
		return machine.Recorded{Refused: fmt.Sprintf("the file at %s: %v", at, err)}, nil
	}
	if err != nil {
		return machine.Recorded{}, err
	}
	if sender := b.run().Address(); !machine.ReceivesFrom(target, file.Tree, sender, machine.Call) {
		return machine.Recorded{Refused: fmt.Sprintf("%s does not receive a call from %s", at, addressText(sender))}, nil
	}
	return machine.Recorded{Description: target.Description, Input: target.Input, Type: target.Type, Lifetime: file.Lifetime}, nil
}
