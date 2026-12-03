package controller

import (
	"crypto/hmac"
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/zummed/corbie/blob"
	"github.com/zummed/corbie/controller/internal/delivery"
	"github.com/zummed/corbie/identity"
	"github.com/zummed/corbie/machine"
	"github.com/zummed/corbie/permission"
	"github.com/zummed/corbie/run"
	"github.com/zummed/corbie/secret"
	"github.com/zummed/corbie/store"
)

// finish finishes a step that has been written: it carries out what the
// entry asks for, brings the head up to date, and last deletes the
// messages and wakes the entry names. Every write is only-if-new under a
// name the entry gives, so doing any of it again is harmless.
func (p *pass) finish(id string, step *run.Step) error {
	// The step that ends a run frees its key's file before anything else.
	if step.State.Status != run.Running {
		if err := delivery.Free(p.ctx, p.env(), id, &step.State); err != nil {
			return err
		}
	}
	if err := delivery.Reserve(p.ctx, p.env(), step.Asks); err != nil {
		return err
	}
	// What does not depend on anything else is written side by side. A step's
	// events, and its calls of a keyed run or a singleton, which are events
	// sent there, go after it, one after another in the order sent, since a
	// run takes what sorts before an event it has heard as a copy. The ending
	// is written last, after the step's events.
	var last, rest, events []run.Ask
	for _, ask := range step.Asks {
		switch {
		case ask.Kind == run.AskEnd:
			last = append(last, ask)
		case ask.Kind == run.AskEvent || ask.Kind == run.AskCall && ask.To != "":
			events = append(events, ask)
		default:
			rest = append(rest, ask)
		}
	}
	apart := len(rest)
	rest = append(rest, events...)
	// A step that asks for more than a pass can carry out is taken further
	// by each pass: how far it has got is noted in the record a batch at a
	// time, and a later pass begins there.
	done := 0
	if len(rest) > carryBatch {
		var err error
		if done, err = p.carried(id, step.Number); err != nil {
			return err
		}
	}
	for done < len(rest) {
		from, to := done, min(done+carryBatch, len(rest))
		if from < apart {
			to = min(to, apart)
			if err := p.each(to-from, func(i int) error { return p.carry(id, step, &rest[from+i]) }); err != nil {
				return err
			}
		}
		for i := max(from, apart); i < to; i++ {
			if err := p.carry(id, step, &rest[i]); err != nil {
				return err
			}
		}
		if done = to; done < len(rest) && len(rest) > carryBatch {
			if err := p.noteCarried(id, step.Number, done); err != nil {
				return err
			}
		}
	}
	for i := range last {
		if err := p.carry(id, step, &last[i]); err != nil {
			return err
		}
	}
	if err := p.head(id, step); err != nil {
		return err
	}
	// Of what the entry used, the wakes that have not come due go first:
	// they are wakes it no longer wants, and would lead no pass back here.
	// What did lead here goes only when they are gone, so a controller
	// stopped between the two is led here again.
	var unwanted, led []string
	for _, name := range step.Used {
		if at, _, _, ok := store.ParseWake(p.ctl, name); ok && at.After(p.now) {
			unwanted = append(unwanted, name)
		} else {
			led = append(led, name)
		}
	}
	for _, names := range [][]string{unwanted, led} {
		err := p.each(len(names), func(i int) error {
			_, err := p.store.Delete(p.ctx, names[i], store.Overwrite)
			return err
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// carryBatch is how many of a step's asks are carried out between two
// notes of how far carry-out has got.
const carryBatch = 64

// A carriedNote says how many of a step's asks have been carried out.
type carriedNote struct {
	Step int `json:"step"`
	Asks int `json:"asks"`
}

// carried gives how many of a step's asks an earlier pass carried out.
func (p *pass) carried(id string, step int) (int, error) {
	at := store.Carried(p.ctl, id)
	data, mark, err := p.store.Read(p.ctx, at)
	if err != nil || mark == store.None {
		return 0, err
	}
	var note carriedNote
	if _, err := identity.Read(data, at, p.c.ID.Card, nil, &note); err != nil || note.Step != step {
		return 0, nil // not this step's, or not the controller's: begin at the start
	}
	return max(note.Asks, 0), nil
}

// noteCarried notes how far a step's carry-out has got: only-if-unchanged
// and only forward, so a copy that is behind never puts the note back.
func (p *pass) noteCarried(id string, step, asks int) error {
	at := store.Carried(p.ctl, id)
	data, err := p.c.ID.Write(at, p.now, time.Time{}, carriedNote{Step: step, Asks: asks})
	if err != nil {
		return err
	}
	for {
		old, mark, err := p.store.Read(p.ctx, at)
		if err != nil {
			return err
		}
		how := store.OnlyIfNew
		if mark != store.None {
			var note carriedNote
			_, err := identity.Read(old, at, p.c.ID.Card, nil, &note)
			if err == nil && (note.Step > step || note.Step == step && note.Asks >= asks) {
				return nil
			}
			how = store.OnlyIfUnchanged(mark)
		}
		if done, err := p.store.Write(p.ctx, at, data, how); err != nil || done {
			return err
		}
		// The note changed under the write: read it again.
	}
}

// asked is the cause of a message a step of a run asked for.
func asked(id string, step *run.Step) *run.Cause {
	return &run.Cause{Run: id, Step: step.Number}
}

// carry carries out one thing a step asked for.
func (p *pass) carry(id string, step *run.Step, ask *run.Ask) error {
	switch ask.Kind {
	case run.AskWake:
		return p.carryWake(id, ask)
	case run.AskScript:
		return p.carryScript(id, step, ask)
	case run.AskFail:
		return p.failJob(own(id, ask.Name, ask.Message), ask.Error)
	case run.AskChild:
		return p.carryChild(id, step, ask)
	case run.AskCancel:
		return p.carryCancel(id, step, ask)
	case run.AskCall:
		return p.carryAddressed(id, step, ask)
	case run.AskAnswer:
		return p.giveAnswer(id, step, ask)
	case run.AskResult:
		return p.result(ask)
	case run.AskTell:
		return p.carryTell(id, step, ask)
	case run.AskCommand:
		return p.carryCommand(id, step, ask)
	case run.AskEvent:
		return p.carryEvent(id, step, ask)
	case run.AskEnd:
		return p.carryEnd(id, step, ask)
	case run.AskReceipt:
		return p.carryReceipt(ask)
	}
	return nil
}

// carryWake writes a wake.
func (p *pass) carryWake(id string, ask *run.Ask) error {
	_, err := p.store.Write(p.ctx, store.Wake(p.ctl, ask.At, id, ask.What), []byte("\n"), store.OnlyIfNew)
	p.due(ask.At)
	return err
}

// carryScript sends a job to its runner, then writes the wake for its due time.
func (p *pass) carryScript(id string, step *run.Step, ask *run.Ask) error {
	msg, to, failure, err := p.job(id, step, ask)
	if err != nil {
		return err
	}
	f := own(id, ask.Name, ask.Message+".failed")
	if failure != nil {
		return p.failJob(f, failure)
	}
	sent, err := p.sendOrFail(ask.Message, ask.At, msg, to, f, "the job could not be sent: ")
	if err != nil || !sent {
		return err
	}
	return p.carryWake(id, ask)
}

// carryChild starts a child machine.
func (p *pass) carryChild(id string, step *run.Step, ask *run.Ask) error {
	msg := &run.Message{Kind: run.KindStart, Run: ask.Child, From: id, Cause: asked(id, step), Start: p.child(id, step, ask)}
	f := own(id, ask.Name, ask.Message+".failed")
	_, err := p.sendOrFail(ask.Message, noEnd, msg, p.c.ID.Card, f, "the machine could not be started: ")
	return err
}

// carryCancel cancels a job on its runner, or the run a child or a call started.
func (p *pass) carryCancel(id string, step *run.Step, ask *run.Ask) error {
	if ask.Runner != "" {
		to, err := p.trusted(ask.Runner)
		if err != nil || !to.Trusted() {
			return err
		}
		msg := &run.Message{Kind: run.KindCancel, Run: id, Cancel: strings.TrimSuffix(ask.Message, cancelSuffix)}
		_, err = p.send(store.Message(ask.Runner, p.ctl, ask.Message), ask.At, msg, to.Card)
		return err
	}
	to := ask.Child
	if ask.Run != "" {
		to = ask.Run // a run a call started
	}
	msg := &run.Message{Kind: run.KindCancel, Run: to, From: id, Cause: asked(id, step)}
	_, err := p.send(store.Message(p.ctl, p.ctl, ask.Message), noEnd, msg, p.c.ID.Card)
	return err
}

// carryAddressed carries out a send or a call to an address.
func (p *pass) carryAddressed(id string, step *run.Step, ask *run.Ask) error {
	return delivery.Carry(p.ctx, p.env(), originOf(id, &step.State, step.Number, step.Time, ask.Message), ask)
}

// carryTell writes a note into another run's record.
func (p *pass) carryTell(id string, step *run.Step, ask *run.Ask) error {
	msg := &run.Message{Kind: run.KindNote, Run: ask.To, From: id, Note: ask.Text, Cause: asked(id, step)}
	_, err := p.send(store.Message(p.ctl, p.ctl, ask.Message), noEnd, msg, p.c.ID.Card)
	return err
}

// carryEvent sends an event to an address, down to a child or up to the parent.
func (p *pass) carryEvent(id string, step *run.Step, ask *run.Ask) error {
	switch to := ask.Address(); {
	case ask.Job != nil || to.At != "" || to.Client != "":
		return p.carryAddressed(id, step, ask)
	case ask.To == "" || ask.Undelivered:
		return nil // written in the record, and nowhere else
	case ask.Name == "":
		return p.eventUp(id, step, ask)
	}
	return p.eventDown(id, step, ask)
}

// eventDown sends an event down to a child, for the job the child is.
func (p *pass) eventDown(id string, step *run.Step, ask *run.Ask) error {
	job := ""
	if going := step.State.Jobs[ask.Name]; going != nil {
		job = going.Full()
	}
	msg := &run.Message{Kind: run.KindEvent, Run: ask.To, From: id, Cause: asked(id, step), Event: ask.Event}
	return p.sendEvent(ask, msg, failing{to: id, from: ask.To, job: job, cause: asked(id, step), message: ask.Message + ".failed"})
}

// eventUp sends an event up to the parent, for the job the run is.
func (p *pass) eventUp(id string, step *run.Step, ask *run.Ask) error {
	// What it carries is in the parent's record before the parent is told.
	data, err := p.handUp(ask.Event.Data, ask.To)
	if err != nil {
		return err
	}
	job := step.State.Above.Job
	msg := &run.Message{Kind: run.KindEmit, Run: ask.To, From: id, Cause: asked(id, step),
		Emit: &run.EmitNote{Job: job, Name: ask.Event.Name, Index: ask.Attempt, Data: data}}
	return p.sendEvent(ask, msg, failing{to: ask.To, from: id, job: job, cause: asked(id, step), message: ask.Message + ".failed"})
}

// sendEvent sends an event between a parent and its child, or fails its job.
func (p *pass) sendEvent(ask *run.Ask, msg *run.Message, f failing) error {
	sent, err := p.sendOrFail(ask.Message, noEnd, msg, p.c.ID.Card, f, "the event "+ask.Event.Name+" could not be sent: ")
	if err != nil || sent {
		return err
	}
	// The parent is given the failure in the event's place, and the child is
	// cancelled as its parent would cancel it.
	msg = &run.Message{Kind: run.KindCancel, Run: f.from, From: f.to, Cause: f.cause}
	_, err = p.send(store.Message(p.ctl, p.ctl, ask.Message+cancelSuffix), noEnd, msg, p.c.ID.Card)
	return err
}

// carryEnd gives a run's result to its parent, or to the run that called it.
func (p *pass) carryEnd(id string, step *run.Step, ask *run.Ask) error {
	st := &step.State
	result := &run.Result{Job: ask.Name, Status: run.Done}
	if st.Above.Parent != "" {
		// What a child used is its parent's; a called run's is its own
		// tree's.
		result.Used = st.Used
	}
	output, err := p.handUp(ask.Output, ask.To)
	if err != nil {
		return err
	}
	result.Output = output
	if ask.Error != nil {
		e := *ask.Error
		e.Output = nil
		result.Status, result.Error = e.Status, &e
	}
	msg := &run.Message{Kind: run.KindResult, Run: ask.To, From: id, Cause: asked(id, step), Result: result}
	// A result that cannot be delivered fails the job it belongs to.
	f := failing{to: ask.To, from: id, job: ask.Name, cause: asked(id, step), message: ask.Message + ".failed"}
	_, err = p.sendOrFail(ask.Message, noEnd, msg, p.c.ID.Card, f, "the result could not be given to its parent: ")
	return err
}

// carryReceipt writes a client's receipt.
func (p *pass) carryReceipt(ask *run.Ask) error {
	if ask.Run != "" {
		// A taken call's receipt is kept until its result has been
		// written a day, and so has no end of its own.
		return p.answer(ask.Sender, ask.Message, noEnd, ask.Receipt)
	}
	return p.writeReceipt(ask.Sender, ask.Message, ask.Receipt)
}

// handUp gives a value as its parent is to have it: every blob it refers
// to copied into the parent's record. A reference that names no blob is
// handed up as it is, and opens nothing there as it opened nothing here.
func (p *pass) handUp(v any, to string) (any, error) {
	return blob.CopyAll(p.ctx, p.store, v, p.ctl, store.Blobs(p.ctl, to))
}

// blobError tells a blob that cannot be used from a store that cannot be
// reached. Only the second ends the pass.
func (p *pass) blobError(err error) error {
	if blob.Unusable(err) {
		return nil
	}
	return err
}

// env is what delivery reads and writes with.
func (p *pass) env() delivery.Env {
	return delivery.Env{Store: p.store, ID: p.c.ID, Now: p.now, SideBySide: p.c.SideBySide}
}

// due notes a wake's time, for the pass to say when the next thing is due.
func (p *pass) due(at time.Time) {
	p.mu.Lock()
	if at.After(p.now) && (p.next.IsZero() || at.Before(p.next)) {
		p.next = at
	}
	p.mu.Unlock()
}

// send writes a message into an inbox only-if-new, sealed to its receiver.
// One too large to be a message is not written, and the reason is given. So
// is a name in the controller's own inbox that holds some other message: a
// carry-out done again finds this same message there, or finds it gone. A
// runner's inbox cannot be read, and only one job has a job's name.
func (p *pass) send(name string, until time.Time, msg *run.Message, to identity.Card) (*machine.Error, error) {
	data, err := p.c.ID.Write(name, p.now, until, msg, to)
	if err != nil {
		return nil, err
	}
	if why := delivery.TooLarge(len(data)); why != "" {
		return &machine.Error{Status: machine.StatusError, Error: why}, nil
	}
	written, err := p.store.Write(p.ctx, name, data, store.OnlyIfNew)
	if err != nil || written || to.Name != p.ctl {
		return nil, err
	}
	same, err := p.same(name, msg)
	if err != nil || same {
		return nil, err
	}
	return &machine.Error{Status: machine.StatusError, Error: "its name is taken by another message: " + name}, nil
}

// same says whether what is under a name in the controller's own inbox is a
// message as given.
func (p *pass) same(name string, msg *run.Message) (bool, error) {
	data, mark, err := p.store.Read(p.ctx, name)
	if err != nil || mark == store.None {
		return err == nil, err
	}
	var there run.Message
	if _, err := identity.Read(data, name, p.c.ID.Card, p.c.ID, &there); err != nil {
		return false, nil
	}
	// An event sent to a key may have been moved on to another run.
	return there.Kind == msg.Kind && there.From == msg.From && (there.Run == msg.Run || msg.Kind == run.KindSend), nil
}

// failing is a job to fail: the job of the run to, failed in from's name
// with the cause of the step that asked, by a message in the controller's
// own inbox under the name message.
type failing struct {
	to, from, job string
	cause         *run.Cause
	message       string
}

// own is a run's own job to fail. Its failure has no cause.
func own(id, job, message string) failing {
	return failing{to: id, from: id, job: job, message: message}
}

// failJob fails a job. The failure reaches the machine as a result does.
func (p *pass) failJob(f failing, failure *machine.Error) error {
	msg := jobFailed(f.to, f.from, f.job, f.cause, failure, true)
	_, err := p.send(store.Message(p.ctl, p.ctl, f.message), noEnd, msg, p.c.ID.Card)
	return err
}

// sendOrFail writes a message into the inbox of to, as send does. A message
// that cannot be written fails the job f instead, with the wording why
// before the reason. It says whether the message was written.
func (p *pass) sendOrFail(message string, until time.Time, msg *run.Message, to identity.Card, f failing, why string) (bool, error) {
	failure, err := p.send(store.Message(to.Name, p.ctl, message), until, msg, to)
	if err != nil {
		return false, err
	}
	if failure == nil {
		return true, nil
	}
	failure.Error = why + failure.Error
	return false, p.failJob(f, failure)
}

// jobFailed is the result that fails a job of the run to, written by the
// controller in from's name. final says the failure is not to be tried
// again: the job was refused, or what it sent could not be delivered. A
// run that ran and failed, or ended with a call not answered, is not final.
func jobFailed(to, from, job string, cause *run.Cause, failure *machine.Error, final bool) *run.Message {
	return &run.Message{Kind: run.KindResult, Run: to, From: from, Cause: cause,
		Result: &run.Result{Job: job, Status: failure.Status, Error: failure, Final: final}}
}

// ownLayer is the layer a job's own permissions make, by name: a hook's by
// the hook's.
func ownLayer(job *machine.Job, in string) permission.Layer {
	name := fmt.Sprintf("the job %q in the definition of %q", job.Name, in)
	if job.Hook != "" {
		name = fmt.Sprintf("the hook %q in the definition of %q", job.Hook, in)
	}
	return permission.Layer{Name: name, Allow: job.Allow, Deny: job.Deny,
		Fix: "add the line %s to the allow list of " + name}
}

// layersOf gives every layer of a job but its tree client's ceiling, each
// by name: the job's own lists in the definition named in, then those above
// it. They are the layers a runner is sent, and those a send, a call and a
// command are checked against.
func layersOf(st *run.State, job *machine.Job, in string) []permission.Layer {
	return append([]permission.Layer{ownLayer(job, in)}, layersAbove(st, job)...)
}

// job builds the job a runner is sent: everything it needs to run the
// script. A job that cannot be built fails, with a reason.
func (p *pass) job(id string, step *run.Step, ask *run.Ask) (*run.Message, identity.Card, *machine.Error, error) {
	st, asked := &step.State, ask.Job
	none := identity.Card{}
	runner, err := p.trusted(ask.Runner)
	if err != nil {
		return nil, none, nil, err
	}
	if !runner.Trusted() {
		return nil, none, failf("the runner %q is no longer trusted", ask.Runner), nil
	}
	client, err := p.trusted(store.RunClient(id))
	if err != nil {
		return nil, none, nil, err
	}
	if client == nil {
		return nil, none, failf("the client %q is not known to the controller", store.RunClient(id)), nil
	}
	readers, err := p.readers(id, st)
	if err != nil {
		return nil, none, nil, err
	}
	request, _, _ := strings.Cut(ask.Name, "@")
	job := &run.Job{Run: id, Machine: st.Machine, Name: ask.Name, Attempt: ask.Attempt, Number: ask.Number, Request: id + "/" + request, Location: st.Location,
		Script: asked.Found.Blob, Path: asked.Script, Files: asked.Found.Files,
		Input: asked.Input, Timeout: timeoutOf(asked), Memory: asked.Memory, Due: ask.At, Wants: asked.Wants, Readers: readers}

	// Every layer the controller knows of, each by name: the job in its
	// definition, the start, each parent's job, and the client's ceiling.
	job.Layers = append(layersOf(st, asked, asked.Found.In), ceilingOf(client))
	location := st.Location

	// The values of the secrets the job names, and no others: those set
	// nearest the run's location. One that a layer does not let travel at
	// all is not sent, and the job is refused as its script would be on
	// using it.
	var unset []string
	for _, name := range secret.Named(asked.Allow) {
		if r := refusedSecret(job.Layers, asked.Allow, name); r != nil {
			return nil, none, denied(r), nil
		}
		value, found, err := secret.Get(p.ctx, p.store, p.c.ID, location, name)
		if err != nil && !isAltered(err) {
			return nil, none, nil, err
		}
		if !found {
			unset = append(unset, fmt.Sprintf("%s is not set at %s or above (the controller's owner sets it with: corbie controller secret set %s%s)", name, location, name, atFlag(location)))
			continue
		}
		if job.Secrets == nil {
			job.Secrets = map[string]string{}
		}
		job.Secrets[name] = value
	}
	if len(unset) > 0 {
		return nil, none, failf("%s", strings.Join(unset, "; ")), nil
	}
	return &run.Message{Kind: run.KindJob, Run: id, Job: job}, runner.Card, nil, nil
}

// atFlag is the flag that names a location on the command line: none for
// "/", which is the default.
func atFlag(location string) string {
	if location == "/" {
		return ""
	}
	return " --at " + location
}

// refusedSecret says which layers do not let a secret the job names travel
// at all: those with no allow entry for it, and those with a deny entry
// that stops it everywhere. They are asked about the job's own entry for
// it, which they refuse, so the refusal reads as any other does.
func refusedSecret(layers []permission.Layer, allow []string, name string) *permission.Refusal {
	var against []permission.Layer
	for _, layer := range layers {
		one := &permission.Set{Layers: []permission.Layer{layer}}
		if !permission.AllowsSecret(one.Layers, name) || one.Denied(permission.Secret, name+"@*") != nil {
			against = append(against, layer)
		}
	}
	if len(against) == 0 {
		return nil
	}
	for _, entry := range allow {
		if tried, ok := strings.CutPrefix(entry, permission.Secret+":"); ok && strings.HasPrefix(tried, name+"@") {
			return (&permission.Set{Layers: against}).Check(permission.Secret, tried)
		}
	}
	return nil
}

// layersAbove gives the layers above a job: the run's own or, for a
// hook taken from above, those of the machine that declares it, so that a
// machine below cannot widen what the hook may do.
func layersAbove(st *run.State, job *machine.Job) []permission.Layer {
	if job.Above {
		return st.Above.Hooks[job.Level].Layers
	}
	return st.Above.Layers
}

func timeoutOf(job *machine.Job) machine.Duration {
	if job.Timeout > 0 {
		return job.Timeout
	}
	return machine.DefaultTimeout
}

// child builds the start of a child machine. What is handed down is read
// where it is. A job that carries a list narrows the child with it, and one
// that carries none adds no layer: a child the definition names is the
// definition's own words. A machine made while running is not, so it is
// always narrowed, and with no list it is allowed nothing; and everything
// below it was made while running too.
func (p *pass) child(id string, step *run.Step, ask *run.Ask) *run.Start {
	st, job := &step.State, ask.Job
	layers := slices.Clone(layersAbove(st, job))
	_, made := blob.AsRef(job.Stored)
	if made || len(job.Allow)+len(job.Deny) > 0 {
		layers = append(layers, ownLayer(job, job.Found.In))
	}
	above := &run.Above{Parent: id, Job: ask.Name, Depth: st.Above.Depth + 1, MaxDepth: st.Above.MaxDepth,
		Layers:  layers,
		Approve: st.Above.Approve, Context: st.Above.Context, Values: st.Above.Values,
		IsHook: job.Hook != "",
		Made:   made || st.Above.Made && !job.Above, Keep: st.Keep, Readers: st.Above.Readers}
	// The hooks above the child are its machine's own and then those above
	// that. A machine made while running keeps none of its own, so it hands
	// down those above it.
	above.Hooks = st.Above.Hooks
	if len(st.Hooks) > 0 {
		r := runOf(id, st)
		above.Hooks = append([]run.HooksAbove{{Hooks: st.Hooks, Definition: st.Definition, Input: st.Input, Layers: st.Above.Layers,
			Run: r.ID, Key: r.Key, Principal: r.Principal}}, st.Above.Hooks...)
	}
	if above.IsHook {
		// A machine run as a hook takes no hook from above it, and the
		// approve: lists above it mark none of its jobs.
		above.Approve, above.Hooks = nil, nil
	}
	mac := hmac.New(sha256.New, st.Seed)
	mac.Write([]byte("child\x00" + ask.Name))
	// A child runs at its parent's location.
	start := &run.Start{Definition: job.Found.Blob, Input: job.Input, Labels: st.Labels, Timeout: job.Timeout,
		Seed: mac.Sum(nil), Above: above, Location: st.Location, Tree: st.Tree}
	return start
}

// receipt answers a client's message that led to no step.
func (p *pass) receipt(a *arrival, r *run.Receipt) error {
	client, message, _ := a.client()
	return p.writeReceipt(client, message, r)
}

// writeReceipt writes the answer to a client's message under the message's
// own name, sealed to the client that sent it. A message sent twice gets
// the same answer twice: the first receipt stands.
func (p *pass) writeReceipt(sender, message string, r *run.Receipt) error {
	return p.answer(sender, message, p.now.Add(run.ReceiptLife), r)
}

// answer writes a receipt good until a time: none for a taken call's.
func (p *pass) answer(sender, message string, until time.Time, r *run.Receipt) error {
	to, err := p.trusted(sender)
	if err != nil || to == nil {
		return err
	}
	name := store.Receipt(p.ctl, sender, message[strings.LastIndexByte(message, '/')+1:])
	_, err = p.write(name, until, r, to.Card)
	return err
}

// head brings a run's head up to date with a step: only-if-unchanged
// and only forward. When the run has ended, its head is written among
// the finished before it is removed from the running.
func (p *pass) head(id string, step *run.Step) error {
	st := &step.State
	head := &run.Head{Name: id, Machine: st.Machine, Type: st.Type, Status: st.Status, Step: step.Number,
		Started: st.Started, Ended: st.Ended, Parent: st.Above.Parent, Location: st.Location, Key: st.Key, Cause: st.Above.Cause.Public(),
		Timers: len(st.Timers), Labels: st.Labels, Readers: st.Above.Readers, Keep: st.Keep}
	if st.Error != nil && st.Status == run.Failed {
		head.Failure = st.Error.Status
	}
	for _, job := range st.Jobs {
		if job.Runner != "" {
			head.Jobs++
		}
	}
	for _, ticket := range st.Tickets {
		if !slices.Contains(head.Tickets, ticket.Name) {
			head.Tickets = append(head.Tickets, ticket.Name)
		}
	}
	slices.Sort(head.Tickets)

	running, finished := store.RunningHead(p.ctl, id), store.FinishedHead(p.ctl, id)
	if st.Status != run.Running {
		// A note written in the record after the end moves the finished
		// head on with it.
		if _, err := p.forward(finished, head); err != nil {
			return err
		}
		_, err := p.store.Delete(p.ctx, running, store.Overwrite)
		return err
	}
	made, err := p.forward(running, head)
	if err != nil || !made {
		return err
	}
	// There was no running head: the run is new, or it has ended and a
	// later step moved its head. Which of the two is asked only once the head
	// is written: a run that has ended, however lately, is then sure to
	// be found among the finished, and the head just written is taken away
	// again.
	if _, ended, err := p.store.Read(p.ctx, finished); err != nil || ended == store.None {
		return err
	}
	_, err = p.store.Delete(p.ctx, running, store.Overwrite)
	return err
}

// forward writes a head only-if-unchanged and only forward: a head already
// at the step or past it stays. It says whether there was no head before.
func (p *pass) forward(at string, head *run.Head) (made bool, err error) {
	signed, err := p.c.ID.Write(at, p.now, noEnd, head)
	if err != nil {
		return false, err
	}
	for {
		data, mark, err := p.store.Read(p.ctx, at)
		if err != nil {
			return false, err
		}
		how := store.OnlyIfNew
		if mark != store.None {
			var current run.Head
			if _, err := identity.Read(data, at, p.c.ID.Card, nil, &current); err == nil && current.Step >= head.Step {
				return false, nil
			}
			how = store.OnlyIfUnchanged(mark)
		}
		if done, err := p.store.Write(p.ctx, at, signed, how); err != nil || done {
			return done && mark == store.None, err
		}
		// The head changed under the write: read it again.
	}
}
