package cli

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/zummed/corbie/client"
	"github.com/zummed/corbie/machine"
	"github.com/zummed/corbie/permission"
	"github.com/zummed/corbie/run"
	"github.com/zummed/corbie/secret"
	"github.com/zummed/corbie/store"
)

// list is a flag that may be given several times.
type list []string

func (l *list) String() string     { return strings.Join(*l, ",") }
func (l *list) Set(v string) error { *l = append(*l, v); return nil }

// starting is everything a start may be given on the command line, and
// the secrets corbie test sets.
type starting struct {
	input, life, timeout, memory          string
	labels, allow, deny, tags, inputFiles list
	files, secrets, secretsFromEnv        list
	wait, watch                           bool
	// opened are the files given as input, open until the start is sent.
	opened []*os.File
}

// close closes the files given as input.
func (s *starting) close() {
	for _, file := range s.opened {
		_ = file.Close()
	}
}

// flags sets every flag of a start and of a script file's job, which corbie
// test takes.
func (s *starting) flags(e *Env) {
	s.startFlags(e)
	s.jobFlags(e)
}

// startFlags sets the flags of a start.
func (s *starting) startFlags(e *Env) {
	e.Flags.StringVar(&s.input, "input", "", "")
	e.Flags.Var(&s.inputFiles, "input-file", "")
	e.Flags.Var(&s.labels, "label", "")
	e.Flags.Var(&s.allow, "allow", "")
	e.Flags.Var(&s.deny, "deny", "")
	e.Flags.StringVar(&s.life, "life", "", "")
	e.Flags.StringVar(&s.timeout, "timeout", "", "")
	e.Flags.BoolVar(&s.watch, "watch", false, "")
}

// jobFlags sets the flags of a script file's job that a start does not
// take. --allow, --deny and --timeout are a start's too.
func (s *starting) jobFlags(e *Env) {
	e.Flags.StringVar(&s.memory, "memory", "", "")
	e.Flags.Var(&s.tags, "tag", "")
	e.Flags.Var(&s.files, "files", "")
}

// startOnly lists the flags that are for starting a run, and scriptOnly
// those that set a script file's job.
var (
	startOnly  = []string{"input", "input-file", "label", "allow", "deny", "life", "timeout", "memory", "tag", "files", "watch"}
	scriptOnly = []string{"allow", "deny", "timeout", "memory", "tag", "files"}
)

// given lists the flags given of those named, as they are written.
func given(e *Env, names []string) []string {
	var out []string
	e.Flags.Visit(func(f *flag.Flag) {
		if slices.Contains(names, f.Name) {
			out = append(out, "--"+f.Name)
		}
	})
	return out
}

// isScript says whether a file is a script file, which is wrapped in a flow
// of one stage.
func isScript(file string) bool { return strings.HasSuffix(file, ".js") }

// job gives what a script file's job may do and its limits, which the
// command line gives. A flag that has no effect on what was given is a
// mistake.
func (s *starting) job(file string) (client.ScriptJob, error) {
	if !isScript(file) {
		for name, given := range map[string]bool{"--memory": s.memory != "", "--tag": len(s.tags) > 0, "--files": len(s.files) > 0} {
			if given {
				return client.ScriptJob{}, Mistake("%s applies only to a script file; a definition gives its jobs their own", name)
			}
		}
	}
	return client.ScriptJob{Allow: s.allow, Deny: s.deny, Timeout: s.timeout, Memory: s.memory, Tags: s.tags, Files: s.files}, nil
}

// record reads a file as a tree of one file at the prefix at: by default /
// and the file's name without its extension. takesAt says whether the
// command takes --at. A file with a problem is an error: nothing is
// uploaded and nothing is sent, so its location keeps what was recorded
// before.
func (s *starting) record(file, at string, takesAt bool) (*client.Tree, error) {
	if at == "" {
		at = client.PrefixOf(file)
		if err := store.CheckPrefix(at); err != nil {
			fix := "give the file another name"
			if takesAt {
				fix += ", or give --at"
			}
			return nil, Mistake("the file's name gives the location %s, which cannot be one: %s", at, fix)
		}
	}
	job, err := s.job(file)
	if err != nil {
		return nil, err
	}
	context, rel, err := contextOf(file)
	if err != nil {
		return nil, err
	}
	tree, err := client.ReadFile(context, rel, at, job)
	if err != nil {
		return nil, Mistake("%v", err)
	}
	if problem := tree.Machines[0].Problem; problem != nil {
		return nil, problem
	}
	return tree, nil
}

// start gathers what a start carries. For a script file --allow, --deny and
// --timeout are its job's, and not the start's.
func (s *starting) start(e *Env, script bool) (client.Start, error) {
	var start client.Start
	// The start's own list, which narrows the run and everything below.
	if !script && len(s.allow)+len(s.deny) > 0 {
		start.Allow = &permission.Layer{Allow: s.allow, Deny: s.deny}
		// The package refuses a list it cannot read; the command line says
		// so first, as a mistake in the line.
		if err := start.Allow.Check(); err != nil {
			return start, Mistake("--%v", err)
		}
	}
	if s.input != "" {
		text := []byte(s.input)
		if name, isFile := strings.CutPrefix(s.input, "@"); isFile {
			var err error
			if text, err = os.ReadFile(name); err != nil {
				return start, err
			}
		}
		if err := json.Unmarshal(text, &start.Input); err != nil {
			return start, Mistake("--input is JSON, or @file naming a file of JSON: %v", err)
		}
	}
	// A file is given as input at a place: --input-file files[0].file=a.pdf.
	files := map[string]client.InputFile{}
	for _, given := range s.inputFiles {
		place, at, ok := strings.Cut(given, "=")
		if !ok || place == "" || at == "" {
			return start, Mistake("--input-file takes place=path: the place the file has in the input, such as report or files[0].file, and where the file is")
		}
		if _, twice := files[place]; twice {
			return start, Mistake("--input-file gives two files at %q", place)
		}
		file, err := os.Open(at)
		if err != nil {
			return start, err
		}
		s.opened = append(s.opened, file)
		files[place] = client.InputFile{Name: filepath.Base(at), Contents: file}
	}
	var err error
	if start.Input, err = client.WithFiles(start.Input, files); err != nil {
		return start, err
	}
	labels, err := client.ParseLabels(s.labels)
	if err != nil {
		return start, Mistake("--label: %v", err)
	}
	for _, l := range labels {
		if start.Labels == nil {
			start.Labels = map[string]string{}
		}
		start.Labels[l.Name] = l.Value
	}
	for flagName, text := range map[string]string{"--timeout": s.timeout, "--life": s.life} {
		if text == "" {
			continue
		}
		d, err := machine.ParseDuration(text)
		if err != nil {
			return start, Mistake("%s: %v", flagName, err)
		}
		if flagName == "--timeout" {
			// A script's timeout is its job's, given above.
			if !script {
				start.Timeout = time.Duration(d)
			}
		} else {
			start.Life = time.Duration(d)
		}
	}
	return start, nil
}

// testSecrets reads the secrets corbie test is given: the variables before
// anything is typed. It comes after every other flag is read, so that every
// other mistake is found before a person types a value.
func (s *starting) testSecrets(e *Env) (map[string]string, error) {
	given := map[string]string{}
	for _, name := range slices.Concat(s.secretsFromEnv, s.secrets) {
		if err := checkSecretName(name); err != nil {
			return nil, err
		}
		if _, twice := given[name]; twice {
			return nil, Mistake("the secret %q is given twice: give it once", name)
		}
		given[name] = ""
	}
	for _, name := range s.secretsFromEnv {
		value, err := secretFromEnv(name)
		if err != nil {
			return nil, err
		}
		given[name] = value
	}
	for _, name := range s.secrets {
		value, err := secretTyped(e, name, "--secret-env reads it from the environment variable")
		if err != nil {
			return nil, err
		}
		given[name] = value
	}
	return given, nil
}

// interval is how often a command that waits looks again at a store that
// cannot tell it when something was written.
const interval = time.Second

// valuesGiven reads the values corbie test and corbie up are given, each
// NAME=VALUE, or a name whose value is the environment variable of that
// name, which are set with the secrets at / of the controller.
func valuesGiven(values, fromEnv []string) (map[string]string, error) {
	set := map[string]string{}
	for _, name := range fromEnv {
		if err := secret.CheckValueName(name); err != nil {
			return nil, Mistake("--value-env: %v", err)
		}
		if _, twice := set[name]; twice {
			return nil, Mistake("the value %q is given twice: give it once", name)
		}
		value, err := secretFromEnv(name)
		if err != nil {
			return nil, err
		}
		set[name] = value
	}
	for _, given := range values {
		name, value, ok := strings.Cut(given, "=")
		if !ok {
			return nil, Mistake("--value takes NAME=VALUE")
		}
		if err := secret.CheckValueName(name); err != nil {
			return nil, Mistake("--value: %v", err)
		}
		if _, twice := set[name]; twice {
			return nil, Mistake("the value %q is given twice: give it once", name)
		}
		set[name] = value
	}
	return set, nil
}

func cmdTest(e *Env, args []string) error {
	var s starting
	var values, valuesFromEnv list
	var definition bool
	var in string
	s.flags(e)
	e.Flags.Var(&values, "value", "")
	e.Flags.Var(&valuesFromEnv, "value-env", "")
	e.Flags.Var(&s.secrets, "secret", "")
	e.Flags.Var(&s.secretsFromEnv, "secret-env", "")
	e.Flags.BoolVar(&definition, "definition", false, "")
	e.Flags.StringVar(&in, "in", "", "")
	files, err := e.Parse(args)
	if err != nil {
		return err
	}
	checks, err := directories(files)
	if err != nil {
		return err
	}
	ofAStart := append(slices.Clone(startOnly), "value", "value-env", "secret", "secret-env")
	if checks {
		if given := given(e, append(ofAStart, "in", "definition")); len(given) > 0 {
			return Mistake("%s applies to one definition; a directory or a test file takes no flag of a start", strings.Join(given, ", "))
		}
		return e.checkMachines(files)
	}
	if len(files) != 1 {
		return Mistake("name directories and test files, or one definition, or one script file")
	}
	if definition {
		return e.printDefinition(files[0], in, given(e, ofAStart))
	}
	set, err := valuesGiven(values, valuesFromEnv)
	if err != nil {
		return err
	}
	defer s.close()
	var tree *client.Tree
	var m *client.Machine
	if in == "" {
		if tree, err = s.record(files[0], "", false); err == nil {
			m = tree.Machines[0]
		}
	} else {
		tree, m, err = recordIn(e, files[0], in)
	}
	if err != nil {
		return err
	}
	// A singleton is started by the submit, and a start carries nothing to
	// it. A keyed file's runs start only at a send.
	switch m.Draft.Definition.Lifetime {
	case machine.LifetimeKeyed:
		return fmt.Errorf("%s is keyed: a run starts there when an event is sent to a key, so corbie test starts none; submit it in a tree with the machine that sends to it", files[0])
	case machine.LifetimeSingleton:
		if given := given(e, []string{"input", "input-file", "label", "allow", "deny", "timeout"}); len(given) > 0 {
			return Mistake("%s does not apply to a singleton: the submit starts its run", strings.Join(given, ", "))
		}
	}
	start, err := s.start(e, isScript(files[0]))
	if err != nil {
		return err
	}
	secrets, err := s.testSecrets(e)
	if err != nil {
		return err
	}
	local, err := client.NewTest(e.ctx, func(role string, err error) {
		e.Say("%s: %v", role, err)
	})
	if err != nil {
		return err
	}
	defer local.Close()
	for name, value := range set {
		if err := local.SetValue(e.ctx, "/", name, value); err != nil {
			return err
		}
	}
	for name, value := range secrets {
		if err := local.SetSecret(e.ctx, "/", name, value); err != nil {
			return err
		}
	}
	id, err := local.RunTree(e.ctx, tree, m.Location, start)
	if err != nil {
		return err
	}
	var tell func(client.Entry)
	if s.watch {
		tell = e.entryOnce()
	}
	// At a terminal, a person answers a ticket each time nothing else can
	// move the runs, and the runs go on.
	var r *client.Run
	var still bool
	for {
		if r, still, err = e.untilStill(local, id, tell); err != nil {
			return err
		}
		if !still || !e.terminal || e.json {
			break
		}
		tickets, err := local.Unanswered(e.ctx)
		if err != nil {
			return err
		}
		if len(tickets) == 0 {
			break
		}
		typed, err := e.answerTicket(local.Client, tickets[0])
		if e.ctx.Err() != nil {
			// Cut short by the person: the run is printed as it stands.
			still = false
			break
		}
		if err != nil {
			return err
		}
		if !typed {
			break
		}
	}
	stopped, err := local.Stopped(context.WithoutCancel(e.ctx), tree, id, still)
	if err != nil {
		return err
	}
	if err := e.printTested(r, stopped.Others, isScript(files[0])); err != nil {
		return err
	}
	switch {
	case still:
		lines := stopped.Why
		if in == "" && stopped.SentInTree {
			lines = append(lines, files[0]+" ran alone: give --in, the directory of the tree it is in")
		}
		return fmt.Errorf("%w%s", client.ErrStill, client.Indented(lines))
	case r.HasEnded() && r.Status != run.Done:
		return errRunFailed
	}
	return nil
}

// untilStill waits for a run while anything can move the runs, following
// its record with tell where given, and says whether nothing can move them.
func (e *Env) untilStill(local *client.Local, id string, tell func(client.Entry)) (*client.Run, bool, error) {
	moving, stop := local.WhileMoving(e.ctx)
	defer stop()
	r, err := e.wait(moving, local.Client, id, tell)
	if err != nil {
		return nil, false, err
	}
	// A run that has not ended, and was not cut short by the person, waits
	// on what nothing can move, or the look at the store failed.
	cause := context.Cause(moving)
	if cause == nil || r.HasEnded() || e.ctx.Err() != nil {
		return r, false, nil
	}
	if !errors.Is(cause, client.ErrStill) {
		return nil, false, cause
	}
	return r, true, nil
}

// answerTicket asks the person at the terminal for a ticket's answer, read
// as corbie run reply reads it, and replies with it. It gives false once
// nothing more can be typed. A refused reply is printed, and fails the
// command.
func (e *Env) answerTicket(c *client.Client, t client.Ticket) (bool, error) {
	_, _ = fmt.Fprintf(e.Err, "The run %s waits on the ticket %s. Type its answer, as JSON or text: ", t.Run, t.Name)
	line, err := e.typedLine(false)
	switch {
	case errors.Is(err, io.EOF):
		return false, nil
	case err != nil:
		return false, err
	}
	// An empty line answers with no value.
	var answer any
	if line != "" {
		answer = value([]string{line}, 0)
	}
	sent, err := c.Reply(e.ctx, t.Run, t.Value, answer, 0)
	if err != nil {
		return false, err
	}
	if _, err := e.taken(sent, 0, receiptOf); err != nil {
		return false, err
	}
	return true, nil
}

// recordIn reads a directory as a tree, as a submit with no --at reads it,
// and gives the tree and the machine of a file in it. A file of the tree
// with a problem is printed, and fails the read.
func recordIn(e *Env, file, dir string) (*client.Tree, *client.Machine, error) {
	if isScript(file) {
		return nil, nil, Mistake("--in reads a definition with its tree; a script file runs alone")
	}
	tree, err := client.ReadTree(dir, "")
	if err != nil {
		return nil, nil, Mistake("%v", err)
	}
	rel, inside, err := client.Within(tree.Directory, file)
	if err != nil {
		return nil, nil, err
	}
	i := slices.IndexFunc(tree.Machines, func(m *client.Machine) bool { return m.Path == rel })
	switch {
	case !inside:
		return nil, nil, Mistake("%s is not in %s", file, dir)
	case i >= 0:
	case machine.NoLocation(rel) != "":
		return nil, nil, Mistake("%s is no machine of the tree in %s: it %s", file, dir, machine.NoLocation(rel))
	case slices.Contains(tree.NoType, rel):
		return nil, nil, Mistake("%s is no machine of the tree in %s: it names no type", file, dir)
	default:
		return nil, nil, Mistake("%s is no machine of the tree in %s: the directory has no file %s", file, dir, rel)
	}
	if err := reportProblems(e, tree); err != nil {
		return nil, nil, err
	}
	return tree, tree.Machines[i], nil
}

// printDefinition prints a definition file written out, each value with
// its file and line, and runs nothing. Given a directory in, it reads the
// file in that directory's tree.
func (e *Env) printDefinition(file, in string, starts []string) error {
	if len(starts) > 0 {
		return Mistake("%s applies to a run; --definition runs nothing", strings.Join(starts, ", "))
	}
	if isScript(file) {
		return Mistake("--definition prints a definition written out, and %s is a script file", file)
	}
	var draft *machine.Draft
	if in != "" {
		_, m, err := recordIn(e, file, in)
		if err != nil {
			return err
		}
		draft = m.Draft
	} else {
		context, rel, err := contextOf(file)
		if err != nil {
			return err
		}
		if draft, err = client.ReadMachine(context, rel); err != nil {
			return err
		}
	}
	return e.Print(draft.Definition, func() string { return string(draft.WrittenOut()) })
}

func cmdSubmit(e *Env, args []string) error {
	var s starting
	var at string
	e.Flags.Var(&s.allow, "allow", "")
	e.Flags.Var(&s.deny, "deny", "")
	e.Flags.StringVar(&s.timeout, "timeout", "", "")
	s.jobFlags(e)
	e.Flags.StringVar(&at, "at", "", "")
	force := false
	e.Flags.BoolVar(&force, "force", false, "")
	names, err := e.Parse(args)
	if err != nil {
		return err
	}
	if len(names) != 1 {
		return Mistake("name one directory, one definition or one script file: each directory or file is a tree of its own")
	}
	name := names[0]
	if err := e.atGiven(at); err != nil {
		return err
	}
	// The flags are a script file's job's. A definition gives its jobs
	// their own.
	if given := given(e, scriptOnly); len(given) > 0 && !isScript(name) {
		return Mistake("%s applies only to a script file; a definition gives its jobs their own", strings.Join(given, ", "))
	}
	info, err := os.Stat(name)
	if err != nil {
		return err
	}
	if info.IsDir() {
		tree, err := client.ReadTree(name, at)
		if err != nil {
			return Mistake("%v", err)
		}
		tree.Force = force
		return e.submit(tree)
	}
	tree, err := s.record(name, at, true)
	if err != nil {
		return err
	}
	tree.Force = force
	return e.submit(tree)
}

// cmdRunStart starts a run of a location.
func cmdRunStart(e *Env, args []string) error {
	var s starting
	s.startFlags(e)
	e.Flags.BoolVar(&s.wait, "wait", false, "")
	names, err := e.Parse(args)
	if err != nil {
		return err
	}
	if len(names) != 1 {
		return Mistake("name one location")
	}
	if !strings.HasPrefix(names[0], "/") {
		return Mistake("%s is not a location: a location starts with /, as /title; corbie run submit records a file or a directory", names[0])
	}
	if s.wait && s.watch {
		return Mistake("--wait and --watch are two ways of staying; give one")
	}
	defer s.close()
	c, err := e.Client()
	if err != nil {
		return err
	}
	start, err := s.start(e, false)
	if err != nil {
		return err
	}
	start.At = names[0]
	sent, err := c.Start(e.ctx, start)
	if err != nil {
		return err
	}
	return e.started(c, sent, &s, start.Life)
}

// started waits for a start's receipt, for no longer than a controller may
// take a start sent with the life given. It prints the refusal, or the run's
// ID, or with --wait or --watch stays until the run ends.
func (e *Env) started(c *client.Client, sent client.Sent, s *starting, life time.Duration) error {
	id := sent.Run
	withID := func(r *run.Receipt) any { return client.RunReceipt{Receipt: r, ID: id} }
	receipt, err := e.taken(sent, life, withID)
	if err != nil {
		return err
	}
	if !s.wait && !s.watch {
		// The ID and nothing else: other commands take it.
		return e.Print(withID(receipt), func() string { return id + "\n" })
	}
	e.Say("%s", id)
	return e.await(c, id, s.watch, false)
}

// directories tells whether the names are all directories, and refuses
// directories named beside a file.
func directories(names []string) (bool, error) {
	checks := 0
	for _, name := range names {
		if info, err := os.Stat(name); err == nil && info.IsDir() || client.IsTest(name) {
			checks++
		}
	}
	if checks > 0 && checks < len(names) {
		return false, Mistake("name directories and test files, or one definition, or one script file; not both")
	}
	return checks > 0, nil
}

// quiet is how long a command waits for a controller before it says what it
// waits for: longer than a running controller takes.
const quiet = 2 * time.Second

// taken waits for a controller to take a message sent with a life, and
// gives its receipt. A refusal is printed, and the command fails.
func (e *Env) taken(sent client.Sent, life time.Duration, answer func(*run.Receipt) any) (*run.Receipt, error) {
	var receipt *run.Receipt
	err := e.waiting(life, func() (err error) {
		receipt, err = sent.Wait(e.ctx)
		return err
	})
	return receipt, e.refusal(err, answer)
}

// refusal prints the refusal a wait gave, as text or as the JSON answer
// makes of its receipt, and fails the command. Any other error it gives
// back as it is.
func (e *Env) refusal(err error, answer func(*run.Receipt) any) error {
	var refused *client.Refused
	if !errors.As(err, &refused) {
		return err
	}
	if err := e.Print(answer(refused.Receipt), func() string { return refused.Error() + "\n" }); err != nil {
		return err
	}
	return errRunFailed
}

// receiptOf is the JSON of a refusal: its receipt.
func receiptOf(r *run.Receipt) any {
	return r
}

// waiting runs a wait for a controller to take a message sent with a life.
// A wait that goes on says once what it waits for and for how long, so that
// a setup with no controller running does not look like a command that has
// hung.
func (e *Env) waiting(life time.Duration, wait func() error) error {
	got, said := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(said)
		timer := time.NewTimer(quiet)
		defer timer.Stop()
		select {
		case <-got:
		case <-timer.C:
			e.Say("waiting up to %s for a controller to take it: is one running?", short(client.Taking(life)))
		}
	}()
	err := wait()
	close(got)
	<-said
	return err
}

// short writes a length of time without the units that are zero at its
// end: 15m, and not 15m0s.
func short(d time.Duration) string {
	text := d.String()
	if strings.HasSuffix(text, "m0s") {
		text = strings.TrimSuffix(text, "0s")
	}
	if strings.HasSuffix(text, "h0m") {
		text = strings.TrimSuffix(text, "0m")
	}
	return text
}

// submit records a tree, and stays until each run it cancelled has ended and
// each run it started has been taken up.
func (e *Env) submit(tree *client.Tree) error {
	c, err := e.Client()
	if err != nil {
		return err
	}
	sent, err := c.Submit(e.ctx, tree, 0)
	if err != nil {
		return err
	}
	// The JSON is the answer a gateway gives to a submit, with the problems
	// by location, as the text gives them under each file.
	receipt, err := e.taken(sent, 0, func(r *run.Receipt) any { return tree.Answer(r) })
	if err != nil {
		return err
	}
	printed := tree.Answer(receipt)
	done := receipt.Tree
	if err := c.Submitted(e.ctx, done, interval); err != nil {
		return err
	}
	err = e.Print(printed, func() string {
		var b strings.Builder
		if done.Before != "" {
			fmt.Fprintf(&b, "%s: last submitted from %s\n", tree.Prefix, done.Before)
		}
		width := 0
		for _, row := range done.Locations {
			width = max(width, len(row.Location))
		}
		for _, row := range done.Locations {
			what := row.What
			if row.Run != "" {
				what += " " + row.Run
			}
			fmt.Fprintf(&b, "%-*s   %-9s   %s\n", width, row.Location, row.Lifetime, what)
		}
		for _, name := range tree.NoType {
			fmt.Fprintf(&b, "no type: %s\n", name)
		}
		for _, id := range done.Cancelled {
			fmt.Fprintf(&b, "cancelled: %s\n", id)
		}
		for _, m := range tree.Machines {
			if m.Problem != nil {
				fmt.Fprintf(&b, "%s\n", m.Path)
				for _, line := range strings.Split(m.Problem.Error(), "\n") {
					fmt.Fprintf(&b, "    %s\n", line)
				}
			}
		}
		for _, name := range done.Missing {
			fmt.Fprintf(&b, "not set at its location or above: %s\n", name)
		}
		for _, name := range done.Untrusted {
			fmt.Fprintf(&b, "not a client the controller trusts: %s\n", name)
		}
		return b.String()
	})
	if err == nil && len(printed.Problems) > 0 {
		return fmt.Errorf("%d of %d files have problems, and their locations keep what was recorded before", len(printed.Problems), len(tree.Machines))
	}
	return err
}

// atGiven refuses an --at that was given with nothing in it: a command with
// no --at names its tree by the directory's or the file's name.
func (e *Env) atGiven(at string) error {
	if e.Given("at") && at == "" {
		return Mistake("--at is empty: a prefix is / and the names of one or more directories, as /home")
	}
	return nil
}

// treeAndDirectory reads what an export and a diff compare: the files of the
// tree at the prefix the arguments name, and those of the directory they
// name, by default the current one. An export makes the directory where
// there is none.
func (e *Env) treeAndDirectory(args []string, made bool) (prefix, dir string, tree *client.Exported, held map[string][]byte, err error) {
	rest, err := e.Parse(args)
	if err != nil {
		return "", "", nil, nil, err
	}
	if len(rest) < 1 || len(rest) > 2 {
		return "", "", nil, nil, Mistake("name the prefix of one tree, as /home, and the directory that holds its files")
	}
	if err := store.CheckPrefix(rest[0]); err != nil {
		return "", "", nil, nil, Mistake("%v", err)
	}
	dir = "."
	if len(rest) == 2 {
		dir = rest[1]
	}
	if made {
		if err := os.MkdirAll(dir, 0o777); err != nil {
			return "", "", nil, nil, err
		}
	}
	if dir, err = filepath.Abs(dir); err != nil {
		return "", "", nil, nil, err
	}
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		return "", "", nil, nil, err
	}
	c, err := e.Client()
	if err != nil {
		return "", "", nil, nil, err
	}
	err = e.waiting(0, func() (err error) {
		tree, err = c.Export(e.ctx, rest[0], 0)
		return err
	})
	if err != nil {
		return "", "", nil, nil, err
	}
	// A file the directory's .corbieignore lists is compared with nothing,
	// and an export does not write it over the directory's own.
	listed, err := client.Listed(dir)
	if err != nil {
		return "", "", nil, nil, err
	}
	maps.DeleteFunc(tree.Files, func(name string, _ []byte) bool { return listed(name) })
	held, err = client.DirectoryFiles(dir)
	return rest[0], dir, tree, held, err
}

// cmdDiff compares the files of the tree at a prefix with those of a
// directory, by default the current one, and writes nothing. It fails when
// they differ.
func cmdDiff(e *Env, args []string) error {
	prefix, dir, tree, held, err := e.treeAndDirectory(args, false)
	if err != nil {
		return err
	}
	done := struct {
		Version   string   `json:"version"`
		Differs   []string `json:"differs,omitzero"`
		Tree      []string `json:"tree,omitzero"`
		Directory []string `json:"directory,omitzero"`
	}{Version: tree.Version}
	for _, name := range slices.Sorted(maps.Keys(tree.Files)) {
		switch was, has := held[name]; {
		case !has:
			done.Tree = append(done.Tree, name)
		case !bytes.Equal(was, tree.Files[name]):
			done.Differs = append(done.Differs, name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(held)) {
		if _, has := tree.Files[name]; !has {
			done.Directory = append(done.Directory, name)
		}
	}
	err = e.Print(done, func() string {
		var b strings.Builder
		width := 0
		for _, name := range slices.Concat(done.Differs, done.Tree, done.Directory) {
			width = max(width, len(name))
		}
		for _, name := range done.Differs {
			fmt.Fprintf(&b, "%-*s   differs\n", width, name)
		}
		for _, name := range done.Tree {
			fmt.Fprintf(&b, "%-*s   only in the tree\n", width, name)
		}
		for _, name := range done.Directory {
			fmt.Fprintf(&b, "%-*s   only in the directory\n", width, name)
		}
		fmt.Fprintf(&b, "%s is at version %s\n", prefix, tree.Version)
		return b.String()
	})
	if n := len(done.Differs) + len(done.Tree) + len(done.Directory); err == nil && n > 0 {
		return fmt.Errorf("%d files are not the same in the tree %s and in %s", n, prefix, dir)
	}
	return err
}

// cmdExport writes the files of the tree at a prefix into a directory, by
// default the current one. It removes no file: it prints each file of the
// directory that the tree does not hold.
func cmdExport(e *Env, args []string) error {
	prefix, dir, tree, held, err := e.treeAndDirectory(args, true)
	if err != nil {
		return err
	}
	// A file is written inside the directory and nowhere else.
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	done := struct {
		Version string   `json:"version"`
		Written []string `json:"written,omitzero"`
		Other   []string `json:"other,omitzero"`
	}{Version: tree.Version}
	for _, name := range slices.Sorted(maps.Keys(tree.Files)) {
		if was, has := held[name]; has && bytes.Equal(was, tree.Files[name]) {
			continue
		}
		file := filepath.FromSlash(name)
		if err := root.MkdirAll(filepath.Dir(file), 0o777); err != nil {
			return err
		}
		if err := root.WriteFile(file, tree.Files[name], 0o666); err != nil {
			return err
		}
		done.Written = append(done.Written, name)
	}
	for _, name := range slices.Sorted(maps.Keys(held)) {
		if _, has := tree.Files[name]; !has {
			done.Other = append(done.Other, name)
		}
	}
	return e.Print(done, func() string {
		var b strings.Builder
		width := 0
		for _, name := range slices.Concat(done.Written, done.Other) {
			width = max(width, len(name))
		}
		for _, name := range done.Written {
			fmt.Fprintf(&b, "%-*s   written\n", width, name)
		}
		for _, name := range done.Other {
			fmt.Fprintf(&b, "%-*s   not in the tree\n", width, name)
		}
		fmt.Fprintf(&b, "%s is at version %s\n", prefix, tree.Version)
		return b.String()
	})
}

// cmdRemoveTree removes the tree at a prefix, and stays until each run the
// removal cancelled has ended.
func cmdRemoveTree(e *Env, args []string) error {
	rest, err := e.Parse(args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return Mistake("name the prefix of one tree, as /home")
	}
	if err := store.CheckPrefix(rest[0]); err != nil {
		return Mistake("%v", err)
	}
	c, err := e.Client()
	if err != nil {
		return err
	}
	sent, err := c.RemoveTree(e.ctx, rest[0], 0)
	if err != nil {
		return err
	}
	receipt, err := e.taken(sent, 0, receiptOf)
	if err != nil {
		return err
	}
	done := receipt.Tree
	if err := c.Submitted(e.ctx, done, interval); err != nil {
		return err
	}
	return e.Print(done, func() string {
		var b strings.Builder
		width := 0
		for _, row := range done.Locations {
			width = max(width, len(row.Location))
		}
		for _, row := range done.Locations {
			fmt.Fprintf(&b, "%-*s   %-9s   %s\n", width, row.Location, row.Lifetime, row.What)
		}
		for _, id := range done.Cancelled {
			fmt.Fprintf(&b, "cancelled: %s\n", id)
		}
		for _, name := range done.Removed {
			fmt.Fprintf(&b, "removed: %s\n", name)
		}
		if len(done.Locations)+len(done.Removed) == 0 {
			fmt.Fprintf(&b, "nothing was recorded or set at %s or under it\n", rest[0])
		}
		return b.String()
	})
}

// contextOf gives the context of a file named from the current directory,
// and its path from there.
func contextOf(file string) (context, rel string, err error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", "", err
	}
	return client.ContextOf(dir, file)
}

// checkMachines prints each machine of each directory ok or its problems,
// among them the sends and calls the controller would refuse, then runs each
// test file of the directories and each test file named. It fails if a
// machine has a problem or a case fails.
func (e *Env) checkMachines(names []string) error {
	var paths, problems, noType, tests []string
	nothing := map[string][]string{}
	for _, dir := range names {
		if client.IsTest(dir) {
			tests = append(tests, dir)
			continue
		}
		tree, err := client.ReadTree(dir, "")
		if err != nil {
			return err
		}
		unsent, empty := tree.Unsent()
		for at, from := range empty {
			for _, f := range from {
				nothing[at] = append(nothing[at], filepath.ToSlash(filepath.Join(dir, f)))
			}
		}
		for _, m := range tree.Machines {
			var lines []string
			if m.Problem != nil {
				lines = append(lines, m.Problem.Error())
			}
			lines = append(lines, unsent[m]...)
			paths = append(paths, filepath.ToSlash(filepath.Join(dir, m.Path)))
			problems = append(problems, strings.Join(lines, "\n"))
		}
		for _, name := range tree.NoType {
			noType = append(noType, filepath.ToSlash(filepath.Join(dir, name)))
		}
		for _, name := range tree.Tests {
			tests = append(tests, filepath.ToSlash(filepath.Join(dir, name)))
		}
	}
	bad := 0
	report := struct {
		Files   map[string]string   `json:"files"`
		NoType  []string            `json:"no_type,omitzero"`
		Nothing map[string][]string `json:"nothing_at,omitzero"`
		Tests   []tested            `json:"tests,omitzero"`
	}{map[string]string{}, noType, nothing, e.runTests(tests)}
	width := 0
	for i, path := range paths {
		width = max(width, len(shown(path)))
		report.Files[path] = "ok"
		if problems[i] != "" {
			bad++
			report.Files[path] = problems[i]
		}
	}
	err := e.Print(report, func() string {
		var b strings.Builder
		for i, path := range paths {
			if problems[i] == "" {
				fmt.Fprintf(&b, "%-*s  ok\n", width, shown(path))
				continue
			}
			fmt.Fprintf(&b, "%s\n", shown(path))
			for _, line := range strings.Split(problems[i], "\n") {
				fmt.Fprintf(&b, "    %s\n", line)
			}
		}
		for _, path := range noType {
			fmt.Fprintf(&b, "no type: %s\n", shown(path))
		}
		for _, at := range slices.Sorted(maps.Keys(nothing)) {
			fmt.Fprintf(&b, "nothing in the tree is at %s, named by %s\n", at, strings.Join(nothing[at], ", "))
		}
		b.WriteString(testsText(report.Tests))
		return b.String()
	})
	switch {
	case err != nil:
		return err
	case bad > 0:
		return fmt.Errorf("%d of %d files have problems", bad, len(paths))
	case failing(report.Tests):
		return errRunFailed
	}
	return nil
}

// await stays until a run ends and prints it, following its record on the
// way if asked to. A command that waits for a run fails on a run that
// ended badly.
func (e *Env) await(c *client.Client, id string, watch, script bool) error {
	var tell func(client.Entry)
	if watch {
		tell = e.entry
	}
	r, err := e.wait(e.ctx, c, id, tell)
	if err != nil {
		return err
	}
	if err := e.printRun(r, script); err != nil {
		return err
	}
	// A wait that was cut short has printed the run as it stands, and that
	// is no failure of the run's.
	if r.HasEnded() && r.Status != run.Done {
		return errRunFailed
	}
	return nil
}

// wait stays until a run ends, or the context does, and gives the run as it
// stands, giving each entry of its record to tell on the way where given.
func (e *Env) wait(ctx context.Context, c *client.Client, id string, tell func(client.Entry)) (*client.Run, error) {
	if tell != nil {
		return c.Follow(ctx, id, interval, tell)
	}
	return c.Wait(ctx, id, interval)
}

// entryOnce gives what prints each entry of a record once, however often
// the record is followed.
func (e *Env) entryOnce() func(client.Entry) {
	printed := map[string]bool{}
	return func(entry client.Entry) {
		key := fmt.Sprint(entry.ID, entry.Step, entry.Job, entry.Name, entry.Time.UnixNano())
		if !printed[key] {
			printed[key] = true
			e.entry(entry)
		}
	}
}

// printTested prints the run corbie test ran and, after it, the others it
// shows. In JSON they are one value: the run, with the others as others.
func (e *Env) printTested(r *client.Run, others []*client.Run, script bool) error {
	tested := struct {
		*client.Run `json:",inline"`
		Others      []*client.Run `json:"others,omitzero"`
	}{r, others}
	return e.Print(tested, func() string {
		text := runText(r, script)
		for _, other := range others {
			text += runText(other, false)
		}
		return text
	})
}

// printRun prints a run in the one shape.
func (e *Env) printRun(r *client.Run, script bool) error {
	return e.Print(r, func() string { return runText(r, script) })
}

// runText is a run in the one shape, as text.
func runText(r *client.Run, script bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s  %s", r.ID, r.Status)
	if r.Failure != "" {
		fmt.Fprintf(&b, " (%s)", r.Failure)
	}
	if r.Machine != "" {
		fmt.Fprintf(&b, "  %s %s", r.Type, r.Machine)
	}
	if r.Step > 0 {
		fmt.Fprintf(&b, "  step %d", r.Step)
	}
	b.WriteString("\n")
	if r.Title != "" {
		fmt.Fprintf(&b, "  title: %s\n", r.Title)
	}
	if len(r.State.States) > 0 {
		fmt.Fprintf(&b, "  states: %s\n", strings.Join(r.State.States, " "))
	}
	if len(r.State.Stages) > 0 {
		var stages []string
		for _, name := range slices.Sorted(maps.Keys(r.State.Stages)) {
			stages = append(stages, name+" "+r.State.Stages[name])
		}
		fmt.Fprintf(&b, "  stages: %s\n", strings.Join(stages, ", "))
	}
	if r.State.Turn > 0 {
		fmt.Fprintf(&b, "  turn: %d\n", r.State.Turn)
	}
	if waits := waitingOn(r); waits != "" && !r.HasEnded() {
		fmt.Fprintf(&b, "  waiting on %s\n", waits)
	}
	if r.Location != "" {
		fmt.Fprintf(&b, "  at: %s\n", r.Location)
	}
	if r.Key != "" {
		fmt.Fprintf(&b, "  key: %q\n", r.Key)
	}
	if r.Cause.Run != "" {
		fmt.Fprintf(&b, "  cause: %s step %d\n", r.Cause.Run, r.Cause.Step)
	}
	if r.Cause.Principal != "" {
		fmt.Fprintf(&b, "  principal: %q\n", r.Cause.Principal)
	}
	if len(r.Labels) > 0 {
		fmt.Fprintf(&b, "  labels: %s\n", labelsOf(r))
	}
	// A refusal is printed once, as its three parts: the error's text
	// says the same again.
	if r.Error != "" && r.Refused == "" {
		fmt.Fprintf(&b, "  error: %s\n", r.Error)
	}
	if r.Thrown != "" {
		fmt.Fprintf(&b, "  thrown at: %s\n", r.Thrown)
	}
	if r.Refused != "" {
		fmt.Fprintf(&b, "  refused: %s\n  by: %s\n  fix: %s\n", r.Refused, r.Layer, r.Fix)
		if script && strings.HasPrefix(r.Layer, wrapped) {
			// A submitted script has no definition to change: what
			// allows it, or what denies it, is on the command line. A
			// layer further out is not changed there, and its own fix
			// says how it is.
			if entry, denied := strings.CutPrefix(r.Fix, "take the deny entry "); denied {
				entry, _, _ = strings.Cut(entry, " out of ")
				fmt.Fprintf(&b, "  for a script file, take off the command: --deny %s\n", entry)
			} else {
				fmt.Fprintf(&b, "  for a script file, add to the command: --allow %s\n", r.Refused)
			}
		}
		// What the error says past the refusal, such as the stages that
		// read the failure and were skipped, is printed on its own line.
		if _, more, _ := strings.Cut(r.Error, "To allow it: "+r.Fix+"; "); more != "" {
			fmt.Fprintf(&b, "  %s\n", more)
		}
	}
	if r.Input != nil {
		in, _ := json.Marshal(r.Input, json.Deterministic(true))
		fmt.Fprintf(&b, "  input: %s\n", in)
	}
	if r.State.Outputs != nil {
		outputs, _ := json.Marshal(r.State.Outputs, json.Deterministic(true))
		fmt.Fprintf(&b, "  outputs: %s\n", outputs)
	}
	if r.Output != nil {
		out, _ := json.Marshal(r.Output, json.Deterministic(true))
		fmt.Fprintf(&b, "  output: %s\n", out)
	}
	if len(r.Used) > 0 {
		b.WriteString("  used:")
		for _, entry := range r.Used {
			b.WriteString(" " + shown(entry))
		}
		b.WriteString("\n")
	}
	return b.String()
}

// wrapped is how a refusal names the layer of a script file's own list,
// which is that of the one stage it is wrapped in.
const wrapped = `the job "` + client.ScriptStage + `" in the definition of `

// labelsOf prints a run's labels: each name with its value, or alone if it
// has none.
func labelsOf(r *client.Run) string {
	var labels []string
	for _, name := range sortedKeys(r.Labels) {
		labels = append(labels, strings.TrimSuffix(name+"="+r.Labels[name], "="))
	}
	return strings.Join(labels, " ")
}

func waitingOn(r *client.Run) string {
	var parts []string
	if r.Jobs > 0 {
		parts = append(parts, client.Counted(r.Jobs, "job"))
	}
	if r.Timers > 0 {
		parts = append(parts, client.Counted(r.Timers, "timer"))
	}
	if len(r.Tickets) > 0 {
		parts = append(parts, "ticket "+strings.Join(r.Tickets, ", "))
	}
	return strings.Join(parts, ", ")
}

// entry prints one entry of a record as it is followed: the entries are
// what was asked for, and go where a result goes.
func (e *Env) entry(entry client.Entry) {
	if e.json {
		data, _ := json.Marshal(entry, json.Deterministic(true))
		_, _ = fmt.Fprintln(e.Out, string(data))
		return
	}
	at := entry.Time.Format("15:04:05")
	short := entry.ID[strings.LastIndexByte(entry.ID, '-')+1:]
	for _, line := range entry.Lines() {
		switch line.Way {
		case "emit":
			_, _ = fmt.Fprintf(e.Out, "%s %s  %s\n", at, short, line.Text)
		case "in":
			_, _ = fmt.Fprintf(e.Out, "%s %s  step %d  <- %s\n", at, short, entry.Step, line.Text)
		case "out":
			_, _ = fmt.Fprintf(e.Out, "%s %s  step %d  -> %s\n", at, short, entry.Step, line.Text)
		default:
			_, _ = fmt.Fprintf(e.Out, "%s %s  step %d  %s\n", at, short, entry.Step, line.Text)
		}
	}
}

func cmdLs(e *Env, args []string) error {
	var labels list
	var filter client.Filter
	var watch bool
	e.Flags.Var(&labels, "label", "")
	e.Flags.StringVar(&filter.Status, "status", "", "")
	e.Flags.StringVar(&filter.Parent, "parent", "", "")
	e.Flags.BoolVar(&filter.Finished, "all", false, "")
	e.Flags.BoolVar(&watch, "watch", false, "")
	rest, err := e.Parse(args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return Mistake("run ls takes no run; corbie run show <id> shows one")
	}
	if filter.Labels, err = client.ParseLabels(labels); err != nil {
		return Mistake("--label: %v", err)
	}
	if err := filter.Check(); err != nil {
		return Mistake("--%v", err)
	}
	c, err := e.Client()
	if err != nil {
		return err
	}
	row := func(r *client.Run) string {
		line := fmt.Sprintf("%s  %-9s  %s %s  step %d", r.ID, r.Status, r.Type, r.Machine, r.Step)
		if !r.Stepped.IsZero() {
			line += "  " + ago(time.Since(r.Stepped))
		}
		if waits := waitingOn(r); waits != "" {
			line += "  waiting on " + waits
		}
		if r.Location != "" {
			line += "  at " + r.Location
		}
		if r.Parent != "" {
			line += "  under " + r.Parent
		}
		if r.Key != "" {
			line += fmt.Sprintf("  key %q", r.Key)
		}
		if len(r.Labels) > 0 {
			line += "  labels: " + labelsOf(r)
		}
		return line + "\n"
	}
	if watch {
		// A watch ends when what it prints cannot be written.
		ctx, stop := context.WithCancel(e.ctx)
		defer stop()
		var printed error
		err := c.Watch(ctx, filter, interval, func(u client.Update) {
			if printed != nil {
				return
			}
			printed = e.Print(u, func() string {
				if u.Listed {
					return "-- everything that already existed is above --\n"
				}
				return row(u.Run)
			})
			if printed != nil {
				stop()
			}
		})
		return errors.Join(err, printed)
	}
	runs, err := c.List(e.ctx, filter)
	if err != nil {
		return err
	}
	if runs == nil {
		runs = []*client.Run{}
	}
	return e.Print(runs, func() string {
		var b strings.Builder
		for _, r := range runs {
			b.WriteString(row(r))
		}
		return b.String()
	})
}

func cmdShow(e *Env, args []string) error {
	var record, watch, wait, definition, tickets bool
	var step int
	var save string
	e.Flags.BoolVar(&record, "record", false, "")
	e.Flags.BoolVar(&watch, "watch", false, "")
	e.Flags.BoolVar(&wait, "wait", false, "")
	e.Flags.BoolVar(&definition, "definition", false, "")
	e.Flags.BoolVar(&tickets, "tickets", false, "")
	e.Flags.IntVar(&step, "step", 0, "")
	e.Flags.StringVar(&save, "save", "", "")
	rest, err := e.Parse(args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return Mistake("name one run by its ID, or a location")
	}
	// Each of these asks for something else to be printed: only one of
	// them would have its way.
	var asked []string
	for _, name := range []string{"record", "watch", "wait", "definition", "tickets", "step", "save"} {
		if e.Given(name) {
			asked = append(asked, "--"+name)
		}
	}
	if len(asked) > 1 {
		return Mistake("%s each ask for something else: give one", strings.Join(asked, " and "))
	}
	id := rest[0]
	c, err := e.Client()
	if err != nil {
		return err
	}
	if strings.HasPrefix(id, "/") {
		if id, err = e.runAt(c, id); err != nil {
			return err
		}
	}
	switch {
	case definition:
		def, err := c.Definition(e.ctx, id)
		if err != nil {
			return err
		}
		data, err := json.Marshal(def, json.Deterministic(true))
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(e.Out, string(data))
		return err
	case tickets:
		// A ticket's value is the whole right to answer. It is in the
		// record, which only the client of the run's tree can read.
		held, err := c.Tickets(e.ctx, id)
		if err != nil {
			return err
		}
		if held == nil {
			held = map[string]string{}
		}
		return e.Print(held, func() string {
			var b strings.Builder
			for _, name := range sortedKeys(held) {
				fmt.Fprintf(&b, "%s  %s\n", name, held[name])
			}
			return b.String()
		})
	case step > 0:
		entry, err := c.Step(e.ctx, id, step)
		if err != nil {
			return err
		}
		data, err := json.Marshal(entry, json.Deterministic(true))
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(e.Out, string(data))
		return err
	case save != "":
		return e.save(c, id, save)
	case record:
		// What --watch prints, without staying: the entries so far, then
		// the run as it stands.
		r, err := c.Record(e.ctx, id, func(entry client.Entry) { e.entry(entry) })
		if err != nil {
			return err
		}
		return e.printRun(r, false)
	case watch || wait:
		return e.await(c, id, watch, false)
	}
	r, err := c.Show(e.ctx, id)
	if err != nil {
		return err
	}
	return e.printRun(r, false)
}

// save writes the files of a run's result into a directory. Every name is
// checked before any file is written: names come from a run's output, and a
// run must not choose where on the disk a file lands.
func (e *Env) save(c *client.Client, id, dir string) error {
	files, err := c.Files(e.ctx, id)
	if err != nil {
		return err
	}
	names := map[string]string{}
	for _, p := range sortedKeys(files) {
		// A file is saved under the name it has in the value that holds it.
		name := files[p].Name
		if name == "." || name == ".." || name == "" || strings.ContainsAny(name, `/\`) {
			return fmt.Errorf("the result names a file %q, which cannot be saved under that name", name)
		}
		if other, taken := names[name]; taken {
			return fmt.Errorf("two files of the result, at %q and %q, would be saved under the one name %q", other, p, name)
		}
		names[name] = p
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	saved := []string{}
	for _, name := range sortedKeys(names) {
		contents, _, err := c.Fetch(e.ctx, id, names[name])
		if err != nil {
			return err
		}
		file, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		_, err = io.Copy(file, contents)
		if cerr := file.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
		saved = append(saved, filepath.Join(dir, name))
	}
	// Where each file was saved.
	return e.Print(saved, func() string {
		if len(saved) == 0 {
			return ""
		}
		return strings.Join(saved, "\n") + "\n"
	})
}

// value reads an optional argument as JSON, or as plain text if it is not.
func value(args []string, at int) any {
	if len(args) <= at {
		return nil
	}
	var v any
	if err := json.Unmarshal([]byte(args[at]), &v); err != nil {
		return args[at]
	}
	return v
}

// answered sends a message and prints what became of it: the receipt. The
// message is good for the life given with --life, and the command waits for
// its receipt no longer than a controller may take it.
func (e *Env) answered(args []string, usage string, takes func(n int) bool, send func(c *client.Client, rest []string, life time.Duration) (client.Sent, error)) error {
	var lifeText string
	e.Flags.StringVar(&lifeText, "life", "", "")
	rest, err := e.Parse(args)
	if err != nil {
		return err
	}
	if !takes(len(rest)) {
		return Mistake("%s", usage)
	}
	var life time.Duration
	if lifeText != "" {
		d, err := machine.ParseDuration(lifeText)
		if err != nil {
			return Mistake("--life: %v", err)
		}
		life = time.Duration(d)
	}
	c, err := e.Client()
	if err != nil {
		return err
	}
	sent, err := send(c, rest, life)
	if err != nil {
		return err
	}
	receipt, err := e.taken(sent, life, receiptOf)
	if err != nil {
		return err
	}
	return e.Print(receipt, func() string { return receipt.Text() + "\n" })
}

func cmdCancel(e *Env, args []string) error {
	var lifeText string
	if len(args) > 0 && strings.HasPrefix(args[0], "/") {
		e.Flags.StringVar(&lifeText, "life", "", "")
		rest, err := e.Parse(args)
		if err != nil {
			return err
		}
		if len(rest) != 1 {
			return Mistake("name one run by its ID, one location, or a location and a key as /location#key")
		}
		return e.cancelAt(rest[0], lifeText)
	}
	return e.answered(args, "name one run by its ID, one location, or a location and a key as /location#key", func(n int) bool { return n == 1 },
		func(c *client.Client, rest []string, life time.Duration) (client.Sent, error) {
			return c.Cancel(e.ctx, rest[0], life)
		})
}

// cancelAt cancels every run of this client's running at a location, or
// the one of a key given as /location#key: each root, whose cancel ends
// everything below it.
func (e *Env) cancelAt(location, lifeText string) error {
	var life time.Duration
	if lifeText != "" {
		d, err := machine.ParseDuration(lifeText)
		if err != nil {
			return Mistake("--life: %v", err)
		}
		life = time.Duration(d)
	}
	c, err := e.Client()
	if err != nil {
		return err
	}
	keyed := strings.Contains(location, "#")
	runs, err := c.RunsAt(e.ctx, location)
	if err != nil {
		return err
	}
	receipts := []client.RunReceipt{}
	refused := false
	for _, r := range runs {
		sent, err := c.Cancel(e.ctx, r.ID, life)
		if err != nil {
			return err
		}
		var receipt *run.Receipt
		err = e.waiting(life, func() (err error) {
			receipt, err = sent.WaitReceipt(e.ctx)
			return err
		})
		if err != nil {
			return err
		}
		refused = refused || !receipt.Taken
		receipts = append(receipts, client.RunReceipt{Receipt: receipt, ID: r.ID})
	}
	if len(receipts) == 0 && keyed {
		return fmt.Errorf("no run of this client's is running at %s", location)
	}
	if len(receipts) == 0 {
		e.Say("no run of this client's is running at %s", location)
	}
	text := func() string {
		var lines strings.Builder
		for _, r := range receipts {
			lines.WriteString(r.ID + "  " + r.Text() + "\n")
		}
		return lines.String()
	}
	if err := e.Print(receipts, text); err != nil {
		return err
	}
	if refused {
		return errRunFailed
	}
	return nil
}

// runAt gives the one run of this client's running at a location, or with
// the key given as /location#key.
func (e *Env) runAt(c *client.Client, text string) (string, error) {
	runs, err := c.RunsAt(e.ctx, text)
	if err != nil {
		return "", err
	}
	var ids []string
	for _, r := range runs {
		ids = append(ids, r.ID)
	}
	switch len(ids) {
	case 0:
		return "", fmt.Errorf("no run of this client's is running at %s", text)
	case 1:
		return ids[0], nil
	}
	return "", fmt.Errorf("%d runs are running at %s: name one by its ID (%s)", len(ids), text, strings.Join(ids, ", "))
}

func cmdSend(e *Env, args []string) error {
	return e.answered(args, "name a run or a location, then an event, and optionally its data", func(n int) bool { return n == 2 || n == 3 },
		func(c *client.Client, rest []string, life time.Duration) (client.Sent, error) {
			to, err := c.Address(e.ctx, rest[0])
			if errors.Is(err, client.ErrOthers) {
				return client.Sent{}, err
			}
			if err != nil {
				return client.Sent{}, Mistake("%v", err)
			}
			return c.Send(e.ctx, to, rest[1], value(rest, 2), life)
		})
}

func cmdReply(e *Env, args []string) error {
	return e.answered(args, "name a run, the ticket, and optionally the answer", func(n int) bool { return n == 2 || n == 3 },
		func(c *client.Client, rest []string, life time.Duration) (client.Sent, error) {
			return c.Reply(e.ctx, rest[0], rest[1], value(rest, 2), life)
		})
}

// ago gives how long ago something was, in its largest whole unit: 40s, 12m,
// 3h or 9d, then "ago".
func ago(d time.Duration) string {
	switch {
	case d >= 24*time.Hour:
		return fmt.Sprintf("%dd ago", d/(24*time.Hour))
	case d >= time.Hour:
		return fmt.Sprintf("%dh ago", d/time.Hour)
	case d >= time.Minute:
		return fmt.Sprintf("%dm ago", d/time.Minute)
	}
	return fmt.Sprintf("%ds ago", max(d, 0)/time.Second)
}
