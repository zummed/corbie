package controller

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json/v2"
	"fmt"
	"math"
	"path"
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

// A job that runs a command
//
//  1. While the step is worked out, the controller checks that every layer
//     of the job, its tree's client's ceiling included, holds the permission
//     the command needs: at: for an export and a submit, runs: for ls and show.
//  2. The carry-out writes the message that client would send into the
//     controller's own inbox, named by the run, the step and the job.
//  3. The message is taken as that client's is, with every check.
//  4. Where the client would be written a receipt, the job is written its
//     result.
//
// ls and show send no message: the carry-out reads the runs as that client
// reads them, by the client's own code, and writes the job's result.

// Reads is how the controller shows runs to a job: as the client package
// shows them to a client. That package sets both, since it uses this one.
var (
	// ListRuns gives the runs a client reads at a prefix or under it, the
	// newest first and at most limit of them.
	ListRuns func(ctx context.Context, s store.Store, ctl *identity.Identity, as, at string, limit int) (any, error)
	// ShowRun gives one run as a client is shown it, and with record its
	// record too, as JSON of at most max bytes. refused is why that client
	// is shown no such run, or that its record is larger.
	ShowRun func(ctx context.Context, s store.Store, ctl *identity.Identity, as, id string, record bool, max int) (run any, entries []byte, refused, err error)
)

// DefaultRuns is how many runs a job's ls gives by default, and MostRuns the
// most its limit asks for.
const (
	DefaultRuns = 100
	MostRuns    = 1000
)

// maxBuilt is the largest a tree a job built may be, written out, and the
// largest record a job is given.
const maxBuilt = 4 << 20

// commandInput gives a text of the input of a command.
func commandInput(job *machine.Job, name string) string {
	input, _ := job.Input.(map[string]any)
	text, _ := input[name].(string)
	return text
}

// commandFor checks a command before anything is asked for: its input, and
// the permission it needs against the job's own lists, the lists the run
// was started under and its tree client's ceiling. It gives the failure of
// a command that cannot be done.
func (b *build) commandFor(job *instance.Going, in string) (*machine.Error, error) {
	kind, value := permission.At, commandInput(&job.Job, "at")
	client := store.InstanceClient(b.inst)
	switch job.Command {
	case machine.CommandExport, machine.CommandSubmit:
		if why := noPrefix(value); why != "" {
			return b.p.failf("input.at: %s", why), nil
		}
		if job.Command == machine.CommandSubmit {
			input, _ := job.Input.(map[string]any)
			if _, ok := blob.AsRef(input["tree"]); !ok {
				return b.p.failf("input.tree: a submit takes the tree that trees.build gave"), nil
			}
		}
	case machine.CommandLs:
		kind = permission.Runs
		if err := store.CheckLocation(value); err != nil && value != "/" {
			return b.p.failf("input.at: %q is not a prefix: it is / and the names of directories, as /home", value), nil
		}
		input, _ := job.Input.(map[string]any)
		if limit, has := input["limit"]; has && limit != nil {
			if n, ok := limit.(float64); !ok || n < 1 || n > MostRuns || n != math.Trunc(n) {
				return b.p.failf("input.limit: a whole number from 1 to %d", MostRuns), nil
			}
		}
	case machine.CommandShow:
		kind = permission.Runs
		id := commandInput(&job.Job, "run")
		if err := store.CheckInstance(id); err != nil {
			return b.p.failf("input.run: %v", err), nil
		}
		head, _, err := instance.ReadHead(b.p.ctx, b.p.store, b.p.c.ID.Card, id)
		if err != nil && !isAltered(err) {
			return nil, err
		}
		switch {
		case head == nil:
			return b.p.failf("%v", instance.ErrNoRun), nil
		case !instance.Reads(id, head, client, false):
			return b.p.failf("%v", instance.Others(id)), nil
		case head.Location == "":
			return b.p.failf("the run %s is at no location", id), nil
		}
		value = head.Location
	default:
		return b.p.failf("%q is no command: the commands are %s", job.Command, strings.Join(machine.Commands, ", ")), nil
	}
	// A refusal names the command, as a person who reads it wrote it.
	refused, err := b.refused(kind, value, layersOf(b.st, &job.Job, in))
	if err == nil && refused == nil && kind == permission.At {
		var why string
		if why, err = b.p.refusePrefix(client, value); why != "" {
			refused = &machine.Error{Status: machine.StatusDenied, Error: fmt.Sprintf("the job names the tree %s: %s", value, why)}
		}
	}
	if refused != nil {
		refused.Error = "command " + job.Command + ": " + refused.Error
	}
	if err != nil || refused != nil {
		return refused, err
	}
	job.Needs = kind + ":" + value
	return nil, nil
}

// command asks for a command to be carried out. The job waits for its
// result until its timeout.
func (b *build) command(job *instance.Going) {
	b.used(job.Needs)
	job.Answer = true
	job.Due = b.sendTime().Add(time.Duration(timeout(job)))
	job.Wake = b.wakeFor(wakeAnswer, job.Full())
	b.index++
	b.ask(instance.Ask{Kind: instance.AskCommand, Name: job.Full(), Job: &job.Job, At: job.Due, Message: store.JobSubmit(b.p.now, b.inst, b.step.Number, b.index)})
	b.ask(instance.Ask{Kind: instance.AskWake, At: job.Due, What: job.Wake})
}

// carryCommand carries out a command: the message the client that owns the
// instance's tree would send, written into the controller's own inbox, or,
// for ls and show, the job's result.
func (p *pass) carryCommand(inst string, step *instance.Step, ask *instance.Ask) error {
	var tree *instance.Submit
	switch ask.Job.Command {
	case machine.CommandExport:
		tree = &instance.Submit{Prefix: commandInput(ask.Job, "at"), Export: true}
	case machine.CommandSubmit:
		built, failure, err := p.built(inst, ask.Job)
		if err != nil {
			return err
		}
		if failure != nil {
			return p.failJob(inst, ask.Name, ask.Message+".failed", failure)
		}
		tree = built
	default:
		output, failure, err := p.read(inst, step, ask)
		if err != nil {
			return err
		}
		return p.commandResult(inst, ask.Name, ask.Message, output, failure)
	}
	tree.Job = ask.Name
	msg := &instance.Message{Kind: instance.KindSubmit, From: inst, Cause: asked(inst, step), Submit: tree}
	// The message is good until the job's result is due, as a client's is
	// good for a time: one taken later is refused.
	failure, err := p.send(store.Message(p.ctl, p.ctl, ask.Message), ask.At, msg, p.c.ID.Card)
	if err != nil || failure == nil {
		return err
	}
	failure.Error = "the tree " + tree.Prefix + " could not be submitted: " + failure.Error
	return p.failJob(inst, ask.Name, ask.Message+".failed", failure)
}

// built reads the tree a job's process built, which the job submits. Nothing
// the process said is taken on trust: the blob is one of the instance's
// record, the tree is the one the job names, and the submit is a client's
// plain one, from no directory. The files it names are checked as a
// client's uploads are, when the message is taken.
func (p *pass) built(inst string, job *machine.Job) (*instance.Submit, *machine.Error, error) {
	at := commandInput(job, "at")
	denied := func(format string, args ...any) (*instance.Submit, *machine.Error, error) {
		return nil, &machine.Error{Status: machine.StatusDenied, Error: fmt.Sprintf(format, args...)}, nil
	}
	input, _ := job.Input.(map[string]any)
	ref, _ := blob.AsRef(input["tree"])
	if path.Dir(ref.At) != store.Blobs(p.ctl, inst) {
		return denied("input.tree is not among the blobs of the run's record")
	}
	data, err := blob.ReadAll(p.ctx, p.store, ref, maxBuilt)
	if err != nil {
		if err = p.blobError(err); err != nil {
			return nil, nil, err
		}
		return denied("input.tree cannot be read as a tree that trees.build gave")
	}
	var tree instance.Submit
	if err := json.Unmarshal(data, &tree); err != nil {
		return denied("input.tree cannot be read as a tree that trees.build gave")
	}
	if tree.Prefix != at {
		return denied("the tree was built for %s, and the job submits %s", tree.Prefix, at)
	}
	given := &instance.Submit{Prefix: at, Files: tree.Files, Problems: tree.Problems, Source: tree.Source, From: tree.From, File: tree.File}
	entry, _, err := p.readTree(at)
	if err != nil && !isAltered(err) {
		return nil, nil, err
	}
	if entry != nil {
		// The tree keeps what it is: a tree of one file, or of many.
		given.File = entry.File
	}
	return given, nil, nil
}

// read does ls or show for a job, as the client that owns the instance's
// tree: the runs that client reads, shaped by the client's own code. A
// run's record is given as a blob in the instance's record.
func (p *pass) read(inst string, step *instance.Step, ask *instance.Ask) (any, *machine.Error, error) {
	job := ask.Job
	if ListRuns == nil || ShowRun == nil {
		return nil, p.failf("this controller was built without the client's code that shows a run"), nil
	}
	as := store.InstanceClient(inst)
	input, _ := job.Input.(map[string]any)
	if job.Command == machine.CommandLs {
		limit := DefaultRuns
		if n, ok := input["limit"].(float64); ok {
			limit = int(n)
		}
		runs, err := ListRuns(p.ctx, p.store, p.c.ID, as, commandInput(job, "at"), limit)
		if err != nil {
			return nil, nil, err
		}
		return map[string]any{"runs": runs}, nil, nil
	}
	record, _ := input["record"].(bool)
	run, entries, refused, err := ShowRun(p.ctx, p.store, p.c.ID, as, commandInput(job, "run"), record, maxBuilt)
	if err != nil {
		return nil, nil, err
	}
	if refused != nil {
		return nil, p.failf("%v", refused), nil
	}
	shown, err := plainValue(run)
	if err != nil {
		return nil, nil, err
	}
	if record {
		// The blob's name and key follow from the ask, so a carry-out done
		// again names the blob the first one wrote.
		mac := hmac.New(sha256.New, step.State.Seed)
		mac.Write([]byte("record\x00" + ask.Message))
		sum := mac.Sum(nil)
		name := store.Stamp(step.Time) + "-" + hex.EncodeToString(sum[:10])
		mac.Write([]byte("\x00key"))
		ref, err := blob.Write(p.ctx, p.store, store.Blob(p.ctl, inst, name), blob.TypeOf("record.json"), base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), bytes.NewReader(entries))
		if err != nil {
			return nil, nil, err
		}
		shown.(map[string]any)["record"] = ref.Value()
	}
	return shown, nil, nil
}

// plainValue gives a value as the plain data its JSON is.
func plainValue(v any) (any, error) {
	data, err := json.Marshal(v, json.Deterministic(true))
	if err != nil {
		return nil, err
	}
	var plain any
	return plain, json.Unmarshal(data, &plain)
}

// commandResult writes the result of a command for its job: the output, or
// why the command was refused. A result too large to be a message fails the
// job, with the reason.
func (p *pass) commandResult(inst, job, message string, output any, failure *machine.Error) error {
	if failure != nil {
		return p.failJob(inst, job, message+".result", failure)
	}
	plain, err := plainValue(output)
	if err != nil {
		return err
	}
	msg := &instance.Message{Kind: instance.KindResult, Instance: inst, From: inst,
		Result: &instance.Result{Job: job, Status: instance.Done, Output: plain, Final: true}}
	large, err := p.send(store.Message(p.ctl, p.ctl, message+".result"), noEnd, msg, p.c.ID.Card)
	if err != nil || large == nil {
		return err
	}
	large.Error = "the result of the command could not be given to the job: " + large.Error
	return p.failJob(inst, job, message+".failed", large)
}

// What differs for a submit or an export a job's step asked for
//
// The message is taken by the steps of a client's. These say the three
// things that differ: where the files are, whether the job still waits for
// the answer, and where the answer goes.

// built says whether a submit or an export is one a job's step asked for.
func (a *arrival) built() bool { return a.job != "" }

// uploaded names where a submit's files are, for a refusal.
func (a *arrival) uploaded() string {
	if a.built() {
		return "the blobs of the job's run: the run that builds a tree submits it"
	}
	return "the submit's uploads"
}

// uploads is where a submit's files are: among the uploads the client sent
// with it, or, for a tree a job built, among the blobs of its run's record.
func (p *pass) uploads(a *arrival) string {
	if a.built() {
		return store.Blobs(p.ctl, a.job)
	}
	return store.Uploaded(p.ctl, a.sender, a.name[strings.LastIndexByte(a.name, '/')+1:])
}

// beside is where an export's files are copied: beside a client's receipt,
// or into the record of a job's run.
func (p *pass) beside(a *arrival, base string) string {
	if a.built() {
		return store.Blobs(p.ctl, a.job)
	}
	return store.ReceiptBlobs(p.ctl, a.sender, base)
}

// cause is what a submit gives as the cause of the runs it starts: the
// client's message, or the step of the run whose job asked.
func (a *arrival) cause(client, base string) *instance.Cause {
	if a.built() && a.msg.Cause != nil {
		return a.msg.Cause
	}
	return &instance.Cause{Client: client, Message: base, Principal: a.msg.Principal}
}

// late says why a submit or an export comes too late, if it does: the
// message is past its time, or the job that asked for it waits no longer,
// timed out or cancelled with its run.
func (p *pass) late(a *arrival) (string, error) {
	// A job's message is named and timed by the controller's own clock, so
	// no allowance is made for clocks that differ.
	if !a.good(p.now) || a.built() && p.now.After(a.until) {
		return tooLate(a), nil
	}
	if !a.built() {
		return "", nil
	}
	head, _, err := instance.ReadHead(p.ctx, p.store, p.c.ID.Card, a.job)
	if err != nil && !isAltered(err) {
		return "", err
	}
	// The head may not be written yet, or may have moved on since it was
	// read: the steps say whether the job waits.
	from := 1
	if head != nil {
		from = head.Step
	}
	latest, err := instance.Latest(p.ctx, p.store, p.c.ID.Card, p.c.ID, a.job, from)
	if err != nil {
		return "", err
	}
	if latest == nil && head != nil && !head.HasEnded() {
		return "", nil
	}
	if latest != nil {
		for _, job := range latest.State.Jobs {
			if job.Full() == a.msg.Submit.Job && job.Outcome == nil {
				return "", nil
			}
		}
	}
	return fmt.Sprintf("the job %s of the run %s no longer waits for it", a.msg.Submit.Job, a.job), nil
}

// answerSubmit answers a submit or an export. A client is written its receipt.
// A job whose step asked for the message is written its result first: what
// the receipt gives as its output, or the refusal as its error.
func (p *pass) answerSubmit(a *arrival, r *instance.Receipt) error {
	if a.built() {
		base := a.name[strings.LastIndexByte(a.name, '/')+1:]
		var output any
		var failure *machine.Error
		switch msg := a.msg.Submit; {
		case !r.Taken:
			failure = p.failf("%s", r.Refused)
		case msg.Export:
			files := map[string]any{}
			for name, ref := range r.Tree.Files {
				files[name] = ref.Value()
			}
			out := map[string]any{"at": msg.Prefix, "version": r.Tree.Version, "files": files}
			if r.Tree.File != "" {
				out["file"] = r.Tree.File
			}
			output = out
		default:
			output = map[string]any{"version": r.Tree.Version, "missing": slices.Concat([]string{}, r.Tree.Missing), "untrusted": slices.Concat([]string{}, r.Tree.Untrusted)}
		}
		if err := p.commandResult(a.job, a.msg.Submit.Job, base, output, failure); err != nil {
			return err
		}
	}
	return p.writeReceipt(a.sender, a.name, r)
}
