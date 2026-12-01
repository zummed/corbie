package controller

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/zummed/corbie/instance"
	"github.com/zummed/corbie/machine"
)

// A hook is a job a definition names that runs before a job starts or after
// it has ended done, for the jobs of its machine and of the machines below
// it. Each runs once for one job.

// hookSets gives the hooks that run for the instance's jobs, the machine's
// own first and then those of each machine above, the nearest first, with
// the input each is filled from and where it is: -1 for the machine's own,
// and otherwise its place among those from above.
func (b *build) hookSets() (sets []map[string]*machine.HookSpec, inputs []any, levels []int) {
	if len(b.st.Hooks) > 0 {
		sets, inputs, levels = append(sets, b.st.Hooks), append(inputs, b.st.Input), append(levels, -1)
	}
	for i, above := range b.st.Above.Hooks {
		sets, inputs, levels = append(sets, above.Hooks), append(inputs, above.Input), append(levels, i)
	}
	return sets, inputs, levels
}

// hasBefore says whether any hook, the machine's own or one from above,
// runs before a job.
func (b *build) hasBefore() bool {
	sets, _, _ := b.hookSets()
	return slices.ContainsFunc(sets, machine.HasBefore)
}

// seen is what a hook reads of the job it runs for, as job.
func (b *build) seen(job *instance.Going) map[string]any {
	name, _, _ := strings.Cut(job.Name, ".")
	what := map[string]any{
		"name":    name,
		"run":     map[string]any{"id": b.inst, "machine": b.st.Machine},
		"approve": b.marked(job),
	}
	if job.Input != nil {
		what["input"] = job.Input
	}
	if len(job.Allow) > 0 {
		what["allow"] = toList(job.Allow)
	}
	if job.Meta != nil {
		what["meta"] = job.Meta
	}
	if job.Tool != nil {
		what["tool"] = job.Tool
	}
	switch {
	case job.IsCommand():
		what["command"] = job.Command
	case job.IsMachine():
		what["machine"] = job.Machine
	case job.IsCall():
		what["call"] = job.Call.At
		if job.Call.Key != nil {
			what["key"] = *job.Call.Key
		}
	case job.IsSend():
		to := map[string]any{"at": job.Send.At.At}
		if job.Send.At.Key != nil {
			to["key"] = *job.Send.At.Key
		}
		if job.Send.At.Run != "" {
			to["run"] = job.Send.At.Run
		}
		if job.Send.At.Client != "" {
			to["client"] = job.Send.At.Client
		}
		what["send"] = map[string]any{"to": to, "event": job.Send.Event, "data": job.Send.Data}
	default:
		what["script"] = job.Script
	}
	return what
}

// hookRun is what a hook's expressions read as run: the run of the machine
// that declares the hook.
func (b *build) hookRun(level int) machine.Run {
	run := b.run()
	if level >= 0 {
		above := b.st.Above.Hooks[level]
		run.ID, run.Key, run.Principal = above.Run, above.Key, above.Principal
	}
	return run
}

// hookScope is what the expressions of a hook read: the input of the
// machine that declares it, the job, and after a job its output.
func (b *build) hookScope(job *instance.Going, input any, after bool) machine.Scope {
	scope := machine.Scope{"input": input, "job": b.seen(job)}
	if after {
		scope["output"] = job.Outcome.Data
	}
	return scope
}

// hooksFor gives the hooks that run for a job, before it or after it, in
// the order they run: the machine's own in the order of their names, then
// those of each machine above. A hook's own job takes no hook. A when: that
// cannot be evaluated is an error that names its hook.
func (b *build) hooksFor(job *instance.Going, after bool) ([]instance.HookRef, error) {
	if job.Hook != "" {
		return nil, nil
	}
	var refs []instance.HookRef
	sets, inputs, levels := b.hookSets()
	for i, set := range sets {
		for _, name := range sortedKeys(set) {
			h := set[name]
			if (after && h.After == nil) || (!after && h.Before == nil) {
				continue
			}
			if h.When != "" {
				eval := machine.NewEvaluator(b.time, b.seed("hook-when", fmt.Sprint(b.step.Number), job.Full(), name), b.hookRun(levels[i]))
				holds, err := eval.Cond(h.When, b.hookScope(job, inputs[i], after), "hooks."+name+".when")
				if err != nil {
					return nil, fmt.Errorf("the hook %s could not be started: %v", name, err)
				}
				if !holds {
					continue
				}
			}
			refs = append(refs, instance.HookRef{Level: levels[i], Name: name, After: after})
		}
	}
	return refs, nil
}

// startHook starts the next hook of a job. One that cannot be started
// refuses the job as one that said no does. a is the arrival the step is
// acting on, or nil while a step's requests are taken.
func (b *build) startHook(job *instance.Going, a *arrival) {
	ref := job.Hooks[0]
	hook, home, err := b.fillHook(job, ref)
	if err != nil {
		if b.err != nil {
			return
		}
		job.Hooks = job.Hooks[1:]
		b.hookSaid(job, ref, &machine.Error{Error: fmt.Sprintf("the hook %s could not be started: %v", ref.Name, err)}, nil, false, a)
		return
	}
	if b.st.Asked == nil {
		b.st.Asked = map[string]int{}
	}
	b.st.Asked[hook.Name]++
	going := &instance.Going{Job: *hook, Asked: b.st.Asked[hook.Name], Attempt: 1, For: job.Key()}
	if failure := b.admit(going, home); failure != nil || b.err != nil {
		if b.err != nil {
			return
		}
		job.Hooks = job.Hooks[1:]
		b.hookSaid(job, ref, &machine.Error{Error: fmt.Sprintf("the hook %s could not be started: %s", ref.Name, failure.Error)}, nil, false, a)
		return
	}
	b.st.Jobs[going.Key()] = going
	b.launch(going)
}

// fillHook fills a hook's job in, from the input of the machine that
// declares it and from the job it runs for. Its script or machine is in the
// definition that declares it, and its job has the layers of that machine
// and, as a job of that definition does, the lists written for the whole of
// it.
func (b *build) fillHook(job *instance.Going, ref instance.HookRef) (*machine.Job, *jobHome, error) {
	hooks, input, run := b.st.Hooks, b.st.Input, b.hookRun(ref.Level)
	home := &jobHome{beside: b.st.Definition, join: true}
	if ref.Level >= 0 {
		above := b.st.Above.Hooks[ref.Level]
		hooks, input, home.beside = above.Hooks, above.Input, above.Definition
		var err error
		if home.def, err = b.p.definitionAt(home.beside); err != nil {
			if !errors.Is(err, machine.ErrDefinition) {
				b.err = err
			}
			return nil, nil, err
		}
		// The lists written for the whole definition, and why they could
		// not be filled in where they could not.
		if home.allow, err = b.allowOf(home.def, input, run, b.seed("hook-allow", fmt.Sprint(ref.Level))); err != nil {
			home.unfilled = err.Error()
		}
	} else {
		if err := b.load(true); err != nil {
			return nil, nil, err
		}
		home.def, home.allow, home.unfilled = b.def, b.read.Allow, b.read.Unfilled
	}
	spec, place := hooks[ref.Name].Before, "hooks."+ref.Name+".before"
	if ref.After {
		spec, place = hooks[ref.Name].After, "hooks."+ref.Name+".after"
	}
	scope := b.hookScope(job, input, ref.After)
	name := job.Name + "." + ref.Name
	eval := machine.NewEvaluator(b.time, b.seed("hook", fmt.Sprint(b.step.Number), job.Full(), ref.Name), run)
	filled, err := spec.Fill(eval, scope, place, name)
	if err != nil {
		return nil, nil, err
	}
	// A hook that writes no input is given the job, and after it the output.
	if spec.Input == nil && !filled.IsSend() {
		given := map[string]any{"job": scope["job"]}
		if ref.After {
			given["output"] = scope["output"]
		}
		filled.Input = given
	}
	filled.Name, filled.Hook, filled.Above, filled.Level = name, ref.Name, ref.Level >= 0, max(ref.Level, 0)
	return filled, home, nil
}

// load reads the instance's definition where no step of the machine has
// read it and, with lists, the lists written for the whole of it. It gives
// what is wrong with a definition that cannot be read, which each caller
// acts on in its own way; an error of the store is the step's. An
// expression of a machine made while running is never evaluated in the
// controller, so its lists are not read.
func (b *build) load(lists bool) error {
	if b.def == nil {
		def, err := b.p.definition(b.st)
		if err != nil {
			if !errors.Is(err, machine.ErrDefinition) {
				b.err = err
			}
			return err
		}
		b.def = def
	}
	if lists && b.read == nil {
		b.read = &stepOut{}
		if !b.st.Above.Made {
			var err error
			if b.read.Allow, err = b.definitionAllow(); err != nil {
				b.read.Unfilled = err.Error()
			}
		}
	}
	return nil
}

// hookEnded acts on how a hook's job ended. { ok: true } is a yes. Any other
// result, and a failure, is a no. A send returns nothing, so a hook that is
// one says yes. A hook refused something passes the denial up unchanged.
func (b *build) hookEnded(hook *instance.Going, outcome machine.Event, a *arrival) {
	b.use(a)
	b.record(machine.Event{Name: outcome.Name, From: hook.Full(), Data: outcome.Data}, a, true)
	job, ok := b.st.Jobs[hook.For]
	if !ok || len(job.Hooks) == 0 || hook.Hook != job.Hooks[0].Name || hook.Name != job.Name+"."+hook.Hook {
		return
	}
	ref := job.Hooks[0]
	job.Hooks = job.Hooks[1:]
	said, _ := outcome.Data.(map[string]any)
	yes := outcome.Name == machine.Done && (said["ok"] == true || hook.IsSend())
	note, _ := said["note"].(string)
	var failure *machine.Error
	switch {
	case yes:
	case outcome.Name == machine.Failed:
		failure = &machine.Error{Error: fmt.Sprintf("the hook %s failed: %v", ref.Name, said["error"])}
		if said["status"] == machine.StatusDenied {
			failure.Status = machine.StatusDenied
			failure.Refused, _ = said["refused"].(string)
			failure.Layer, _ = said["layer"].(string)
			failure.Fix, _ = said["fix"].(string)
		}
	case said["ok"] != false:
		failure = &machine.Error{Error: fmt.Sprintf("the hook %s gave neither { ok: true } nor { ok: false, note }", ref.Name)}
	case note == "":
		failure = &machine.Error{Error: fmt.Sprintf("the hook %s refused it", ref.Name)}
	default:
		failure = &machine.Error{Error: fmt.Sprintf("the hook %s refused it: %s", ref.Name, note)}
	}
	key := "input"
	if ref.After {
		key = "output"
	}
	replace, has := said[key]
	b.hookSaid(job, ref, failure, replace, has && yes, a)
}

// commandAgain checks a command whose input a hook gave, as admit checked
// the job's own. It gives the failure of a command that cannot be done.
func (b *build) commandAgain(job *instance.Going) *machine.Error {
	if err := b.load(false); err != nil {
		return &machine.Error{Error: err.Error()}
	}
	refused, err := b.commandFor(job, b.def.Name)
	if err != nil {
		b.err = err
	}
	return refused
}

// hookSaid acts on a hook's answer for a job: a yes, or a no with its
// failure. Before a job, a yes lets it go on to its next hook and then
// start, with the input the hook gave in place of its own, and a no denies
// it. After a job, a yes gives the machine the job's outcome, with the
// output the hook gave in place of its own, and a no fails the job with an
// error. A denial the hook passes up keeps its status.
func (b *build) hookSaid(job *instance.Going, ref instance.HookRef, failure *machine.Error, replace any, has bool, a *arrival) {
	if !ref.After {
		switch {
		case failure != nil:
			failure.Status = machine.StatusDenied
			job.Held, job.Hooks = false, nil
			b.outcome(job, failure, a)
			return
		case has:
			if !job.Changed {
				job.Changed, job.Given = true, job.Input
			}
			job.Input = replace
			// A command names its tree or its run in its input, so the input
			// a hook gave is checked as the job's own was. No hook is a
			// command, so the job is written in the run's own definition.
			if job.IsCommand() {
				refused := b.commandAgain(job)
				if b.err != nil {
					return
				}
				if refused != nil {
					refused.Status = machine.StatusDenied
					job.Held, job.Hooks = false, nil
					b.outcome(job, refused, a)
					return
				}
			}
		}
		if len(job.Hooks) > 0 {
			b.startHook(job, a)
			return
		}
		job.Held = false
		b.launch(job)
		return
	}
	switch {
	case failure != nil:
		if failure.Status == "" {
			failure.Status = machine.StatusError
		}
		job.Hooks = nil
		b.outcome(job, failure, a)
		return
	case has:
		job.Outcome = &machine.Event{Name: machine.Done, From: job.Name, Data: replace}
	}
	if len(job.Hooks) > 0 {
		b.startHook(job, a)
		return
	}
	b.forget(job)
	b.record(*job.Outcome, a, false)
	b.events = append(b.events, *job.Outcome)
	b.sources = append(b.sources, a)
}

// outcome gives the machine the failure of a job a hook refused: in this
// step where the step is acting on an arrival, and as a message otherwise.
func (b *build) outcome(job *instance.Going, failure *machine.Error, a *arrival) {
	if a == nil {
		b.ask(instance.Ask{Kind: instance.AskFail, Name: job.Full(), Message: b.message("fail"), Error: failure})
		return
	}
	b.forget(job)
	event := machine.Event{Name: machine.Failed, From: job.Name, Data: failure.Value()}
	b.record(event, a, false)
	b.events = append(b.events, event)
	b.sources = append(b.sources, a)
}

// stop ends a job that is no longer wanted, and the hooks running for it:
// each is cancelled, its wake is removed, and it is forgotten.
func (b *build) stop(job *instance.Going) {
	b.cancel(job)
	b.unwakeJob(job)
	b.forget(job)
	for _, key := range sortedKeys(b.st.Jobs) {
		if hook := b.st.Jobs[key]; hook.For == job.Key() {
			b.stop(hook)
		}
	}
}
