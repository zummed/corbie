package client

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/zummed/corbie/machine"
	"github.com/zummed/corbie/permission"
	"github.com/zummed/corbie/run"
)

// How long a case may take, and how often it looks again at what it waits
// for.
var (
	caseLimit   = time.Minute
	casePoll    = 20 * time.Millisecond
	settleLimit = 3 * time.Second
)

// The outcomes of a case.
const (
	CaseOK      = "ok"
	CaseFails   = "fails"
	CaseFinding = "finding"
)

// A Result is how a case went: ok, fails or finding, and why.
type Result struct {
	Case    string   `json:"case"`
	Outcome string   `json:"outcome"`
	Why     []string `json:"why,omitzero"`
}

// Run runs one case with every role in this process and the store in
// memory, as corbie test runs a machine, and says how it went. A case
// marked as a finding, or that has a check marked as one, is a finding
// while those checks fail as they say, and fails once they pass. report is
// told of each pass of a role that failed.
func (f *TestFile) Run(ctx context.Context, c *Case, report func(role string, err error)) *Result {
	// The roles run with no deadline: a runner takes one for its host's.
	within, cancel := context.WithTimeout(ctx, caseLimit)
	defer cancel()
	t := &tester{f: f, c: c, ctx: within, seen: map[string]map[string]string{}}
	err := t.run(ctx, report)
	r := &Result{Case: c.Name, Outcome: CaseOK}
	if err != nil {
		t.wrong = append(t.wrong, err.Error())
	}
	switch {
	case c.Finding != "" && len(t.wrong) == 0:
		r.Outcome, r.Why = CaseFails, []string{"the case passes, and is marked as a finding: " + c.Finding}
	case c.Finding != "":
		r.Outcome, r.Why = CaseFinding, append([]string{"finding: " + c.Finding}, append(t.findings, t.wrong...)...)
	case len(t.wrong) > 0:
		r.Outcome, r.Why = CaseFails, t.wrong
	case len(t.findings) > 0:
		r.Outcome, r.Why = CaseFinding, t.findings
	}
	return r
}

// tester is the client of one case: it starts the run, takes each step and
// checks how the run ended.
type tester struct {
	f    *TestFile
	c    *Case
	ctx  context.Context
	l    *Local
	tree *Tree    // the tree last submitted
	m    *Machine // the machine tested
	root string   // the run tested, once there is one
	// seen is each ticket a run was seen waiting on, by the run.
	seen map[string]map[string]string

	wrong, findings []string
}

// say notes something that is not as the case expects, and mark sorts the
// outcome of a check that may be marked as a finding.
func (t *tester) say(format string, args ...any) {
	t.wrong = append(t.wrong, fmt.Sprintf(format, args...))
}

func (t *tester) mark(finding, problem string) {
	switch {
	case finding == "" && problem != "":
		t.wrong = append(t.wrong, problem)
	case finding != "" && problem == "":
		t.wrong = append(t.wrong, "a check passes, and is marked as a finding: "+finding)
	case finding != "":
		t.findings = append(t.findings, "finding: "+finding+"\n  "+problem)
	}
}

// dir is the test file's directory, which its paths are from.
func (t *tester) dir() string { return filepath.Dir(t.f.Path) }

func (t *tester) run(ctx context.Context, report func(role string, err error)) error {
	tree, m, err := t.read(t.dir(), true)
	if err != nil {
		return err
	}
	t.m = m
	if m.Problem != nil {
		return t.refused(m.Problem.Error())
	}
	if len(t.c.Expect.Refused) == 0 {
		var wrong []string
		for _, other := range tree.Machines {
			if other.Problem != nil {
				wrong = append(wrong, fmt.Sprintf("%s: %v", other.Path, other.Problem))
			}
		}
		if len(wrong) > 0 {
			return fmt.Errorf("a file of the tree has a problem, and nothing runs:\n%s", strings.Join(wrong, "\n"))
		}
	}
	t.l, err = NewLocal(ctx, permission.Layer{Allow: []string{"all"}}, report)
	if err != nil {
		return err
	}
	defer t.l.Close()
	t.l.Controller.AnyRunner = true
	t.l.Client.Interval = casePoll
	if t.c.Clock != "" {
		at, _ := time.Parse(time.RFC3339, t.c.Clock)
		t.l.SetClock(at)
	}
	if err := t.set(t.c.Values, t.c.Secrets); err != nil {
		return err
	}
	done, problem := t.submit(tree, nil)
	if problem != "" {
		return errors.New(problem)
	}
	if err := t.start(done); err != nil || len(t.c.Expect.Refused) > 0 {
		return err
	}
	// A step that waited for what never came stops the steps, and how the
	// run then stands is checked.
	for i, step := range t.c.Steps {
		problem, waited := t.take(step)
		if problem != "" {
			problem = fmt.Sprintf("step %d (%s): %s", i+1, step.what(), problem)
		}
		t.mark(step.Finding, problem)
		if waited {
			break
		}
	}
	return t.expect()
}

// read reads the tree of the machine tested, first, or the one in a
// directory a step submits, with the case's stand-ins in place. It gives the
// machine tested.
func (t *tester) read(dir string, first bool) (*Tree, *Machine, error) {
	tested := filepath.Join(t.dir(), t.f.Test)
	var tree *Tree
	var err error
	switch {
	case t.f.In == "" && first:
		at := t.f.At
		if at == "" {
			at = PrefixOf(tested)
		}
		// The test file's directory is the directory the case is run from.
		var context, rel string
		if _, err := os.Stat(tested); err != nil {
			return nil, nil, fmt.Errorf("test: %q cannot be read: %w", t.f.Test, err)
		}
		if context, rel, err = ContextOf(dir, tested); err != nil {
			return nil, nil, err
		}
		tree, err = ReadFile(absolute(context), rel, at, ScriptJob{Files: t.f.Files, Allow: t.f.Allow})
	case t.f.In == "":
		return nil, nil, errors.New("submit: needs in:, the directory of the tree the machine tested is in")
	case first:
		tree, err = ReadTree(filepath.Join(t.dir(), t.f.In), t.f.At)
	default:
		tree, err = ReadTree(dir, t.tree.Prefix)
	}
	if err != nil {
		return nil, nil, err
	}
	rel, err := filepath.Rel(tree.Directory, absolute(tested))
	if err != nil {
		return nil, nil, err
	}
	var m *Machine
	for _, one := range tree.Machines {
		if one.Path == filepath.ToSlash(rel) {
			m = one
		}
	}
	if m == nil && first {
		return nil, nil, fmt.Errorf("%s is no machine of the tree in %s", t.f.Test, t.f.In)
	}
	if m != nil && m.Problem != nil {
		// A machine with a problem has no jobs to stand in for: its problem
		// is what the case reports.
		return tree, m, nil
	}
	return tree, m, standIns(tree, m, t.c.Jobs, t.dir())
}

// absolute gives a file's path from /, every link followed where it can be.
func absolute(file string) string {
	full, err := filepath.Abs(file)
	if err != nil {
		return file
	}
	if real, err := filepath.EvalSymlinks(full); err == nil {
		return real
	}
	return full
}

// refused checks a refusal of the machine tested against what the case
// expects.
func (t *tester) refused(problems string) error {
	if len(t.c.Expect.Refused) == 0 {
		return fmt.Errorf("the machine has a problem, and nothing runs:\n%s", problems)
	}
	for _, text := range t.c.Expect.Refused {
		if !strings.Contains(problems, text) {
			t.say("refused: the problems do not hold %q:\n%s", text, problems)
		}
	}
	return nil
}

// set sets values and secrets, each by its name at / or by its location and
// name. A secret's value is read from the environment variable named.
func (t *tester) set(values, secrets map[string]string) error {
	for key, value := range values {
		at, name := placed(key)
		if err := t.l.SetValue(t.ctx, at, name, value); err != nil {
			return fmt.Errorf("values: %s: %w", key, err)
		}
	}
	for key, variable := range secrets {
		value, ok := os.LookupEnv(variable)
		if !ok {
			return fmt.Errorf("secrets: %s: the environment variable %s is not set", key, variable)
		}
		at, name := placed(key)
		if err := t.l.SetSecret(t.ctx, at, name, value); err != nil {
			return fmt.Errorf("secrets: %s: %w", key, err)
		}
	}
	return nil
}

// submit submits a tree and waits for its receipt, which must say taken
// unless the step says it is refused. It gives what the submit did, or what
// was not as wanted.
func (t *tester) submit(tree *Tree, step *Step) (*run.Submitted, string) {
	sent, err := t.l.Submit(t.ctx, tree, 0)
	if err != nil {
		return nil, err.Error()
	}
	receipt, err := t.answer(sent)
	if err != nil {
		return nil, "the submit's receipt: " + err.Error()
	}
	if problem := receiptAs(receipt, step, "submit"); problem != "" || !receipt.Taken {
		return nil, problem
	}
	t.tree = tree
	return receipt.Tree, ""
}

// start finds the run tested: the one the submit started, for a singleton,
// and otherwise one started at the location with the case's input. A keyed
// location's run is started by a step's send, and found then.
func (t *tester) start(done *run.Submitted) error {
	singleton := StartedAt(done, t.m.Location) != ""
	keyed := t.m.Draft.Definition.Lifetime == machine.LifetimeKeyed
	if (singleton || keyed) && t.c.Input != nil {
		return fmt.Errorf("input: a %s is given no input", t.m.Draft.Definition.Lifetime)
	}
	if keyed {
		return nil
	}
	if singleton {
		var err error
		t.root, err = t.l.RunAt(t.ctx, done, t.m.Location, Start{})
		return err
	}
	files, closeAll, err := inputFiles(t.dir(), t.c.Files)
	defer closeAll()
	if err != nil {
		return fmt.Errorf("files: %w", err)
	}
	input, err := WithFiles(t.c.Input, files)
	if err != nil {
		return err
	}
	sent, err := t.l.Start(t.ctx, Start{At: t.m.Location, Input: input})
	if err != nil {
		return err
	}
	if len(t.c.Expect.Refused) > 0 {
		// The client's read let it through: the controller checks it again
		// as the run starts, and says in the start's receipt whether it
		// took it.
		receipt, err := t.answer(sent)
		if err != nil {
			return err
		}
		if !receipt.Taken {
			return t.refused(receipt.Refused + "\n" + receipt.Problems.Error())
		}
		t.say("refused: the machine passed its check and its start was taken")
		return nil
	}
	t.root = sent.Run
	return nil
}

// receiptAs says what about a receipt is not as a step wants: taken, and for
// a send acted on, unless the step says it is refused.
func receiptAs(receipt *run.Receipt, step *Step, what string) string {
	refused := ""
	if step != nil {
		refused = step.Refused
	}
	switch {
	case refused == "" && !receipt.Taken:
		return fmt.Sprintf("the %s was %s", what, receipt.Text())
	case refused != "" && receipt.Taken:
		return fmt.Sprintf("the %s was taken, and is to be refused with %q", what, refused)
	case refused != "" && !strings.Contains(receipt.Refused, refused):
		return fmt.Sprintf("the %s was refused with %q, which does not hold %q", what, receipt.Refused, refused)
	case refused == "" && what == "send" && receipt.Acted != nil && !*receipt.Acted:
		return fmt.Sprintf("the %s was %s", what, receipt.Text())
	}
	return ""
}

// what says what a step does, for a report.
func (s *Step) what() string {
	switch {
	case s.Reply != nil:
		return "reply " + *s.Reply
	case s.Send != nil:
		return "send " + *s.Send
	case s.Cancel != nil:
		return "cancel"
	case s.Wait != "":
		return "wait " + s.Wait
	case s.Submit != "":
		return "submit " + s.Submit
	case s.Remove != "":
		return "remove " + s.Remove
	case s.Values != nil:
		return "values"
	case s.Secrets != nil:
		return "secrets"
	}
	return "wait for a run"
}

// needsRun says whether a step acts on a run or waits for one.
func (s *Step) needsRun() bool {
	return s.Machine != "" || s.Input != nil || s.Ticket != "" || s.Status != "" ||
		s.Reply != nil || s.Cancel != nil || s.Send != nil && s.To == ""
}

// awaited says what a step waits for, for a report.
func (s *Step) awaited() string {
	var b strings.Builder
	if s.needsRun() {
		if s.Machine != "" {
			b.WriteString("a run of " + s.Machine)
		} else {
			b.WriteString("the run tested")
		}
		if s.Input != nil {
			b.WriteString(" whose input holds " + jsonOf(s.Input))
		}
		switch ticket := s.ticket(); {
		case s.Status != "":
			b.WriteString(" with the status " + s.Status)
		case ticket != "":
			b.WriteString(" waiting on the ticket " + ticket)
		}
	}
	if s.Send != nil || s.Wait != "" {
		if b.Len() > 0 {
			b.WriteString(", and ")
		}
		b.WriteString("no job running")
	}
	return b.String()
}

// ticket is the ticket a step waits for the run to wait on: the one it
// names, or a reply's own unless it waits for a status.
func (s *Step) ticket() string {
	if s.Ticket == "" && s.Status == "" && s.Reply != nil {
		return *s.Reply
	}
	return s.Ticket
}

// take waits until a step can be taken and takes it. It says what was not
// as wanted, or nothing, and whether it waited for what never came.
func (t *tester) take(s *Step) (string, bool) {
	id, problem := t.await(s)
	if problem != "" {
		return problem, true
	}
	return t.act(s, id), false
}

// act takes a step on the run it acts on.
func (t *tester) act(s *Step, id string) string {
	var sent Sent
	var err error
	switch {
	case s.Reply != nil:
		ticket := t.seen[id][*s.Reply]
		if ticket == "" {
			ticket = *s.Reply // no ticket the run waited on
		}
		sent, err = t.l.Reply(t.ctx, id, ticket, s.Value, 0)
	case s.Send != nil:
		to := s.To
		if to == "" {
			to = id
		}
		var address machine.Address
		if address, err = t.l.Address(t.ctx, to); err == nil {
			sent, err = t.l.Send(t.ctx, address, *s.Send, s.Data, 0)
		}
	case s.Cancel != nil:
		sent, err = t.l.Cancel(t.ctx, id, 0)
	case s.Wait != "":
		t.l.MoveClock(s.wait)
		return ""
	case s.Submit != "":
		tree, _, err := t.read(filepath.Join(t.dir(), s.Submit), false)
		if err != nil {
			return err.Error()
		}
		_, problem := t.submit(tree, s)
		return problem
	case s.Remove != "":
		rel, err := filepath.Rel(t.tree.Directory, absolute(filepath.Join(t.dir(), s.Remove)))
		if err != nil {
			return err.Error()
		}
		tree := *t.tree
		tree.Machines = slices.DeleteFunc(slices.Clone(tree.Machines), func(m *Machine) bool { return m.Path == filepath.ToSlash(rel) })
		if len(tree.Machines) == len(t.tree.Machines) {
			return "the tree has no machine " + s.Remove
		}
		_, problem := t.submit(&tree, s)
		return problem
	case s.Values != nil || s.Secrets != nil:
		if err := t.set(s.Values, s.Secrets); err != nil {
			return err.Error()
		}
		return ""
	default:
		return ""
	}
	if err != nil {
		return err.Error()
	}
	receipt, err := t.answer(sent)
	if err != nil {
		return "the receipt: " + err.Error()
	}
	return receiptAs(receipt, s, strings.Fields(s.what())[0])
}

// await waits until a step can be taken, and gives the run it acts on. A
// reply waits until the run waits on its ticket; a send and a wait until no
// job runs and only a timer or a ticket is outstanding; a step that names a
// ticket or a status until the run waits on that ticket or has that status.
// One still waiting when no job, timer or message is outstanding is not as
// wanted at once.
func (t *tester) await(s *Step) (string, string) {
	for t.ctx.Err() == nil {
		idle, err := t.l.Idle(t.ctx)
		timed := idle
		if err == nil && !timed && (s.Send != nil || s.Wait != "") {
			timed, err = t.l.Timed(t.ctx)
		}
		var id string
		if err == nil {
			id, err = t.runFor(s)
		}
		switch {
		case t.ctx.Err() != nil:
		case err != nil:
			return "", err.Error()
		case (id != "" || !s.needsRun()) && (timed || s.Send == nil && s.Wait == ""):
			return id, ""
		case idle:
			return "", fmt.Sprintf("waited for %s, and no job, timer or message is outstanding%s", s.awaited(), t.undelivered())
		}
		select {
		case <-t.ctx.Done():
		case <-time.After(casePoll):
		}
	}
	return "", fmt.Sprintf("waited %s for %s, and it never came", caseLimit, s.awaited())
}

// runFor finds the run a step acts on, as it stands: none while no run is
// as the step waits for.
func (t *tester) runFor(s *Step) (string, error) {
	if !s.needsRun() {
		return "", nil
	}
	runs, err := t.l.List(t.ctx, Filter{Finished: true})
	if err != nil {
		return "", err
	}
	t.keyed(runs)
	for _, r := range runs {
		switch {
		case s.Machine == "" && r.ID != t.root:
			continue
		case s.Machine != "" && r.Machine != s.Machine:
			continue
		}
		if s.Input != nil {
			first, err := t.l.Step(t.ctx, r.ID, 1)
			if err != nil || len(first.Events) == 0 || !within(data(s.Input), data(first.Events[0].Data)) {
				continue
			}
		}
		if s.Status != "" {
			// The record is ahead of the head, and is what is right.
			shown, err := t.l.Show(t.ctx, r.ID)
			if err != nil || shown.Status != s.Status {
				continue
			}
		}
		ticket := s.ticket()
		if ticket == "" && s.Reply == nil {
			return r.ID, nil
		}
		tickets, err := t.l.Tickets(t.ctx, r.ID)
		if err == nil && t.seen[r.ID] == nil {
			t.seen[r.ID] = map[string]string{}
		}
		for name, value := range tickets {
			t.seen[r.ID][name] = value
		}
		if _, ok := tickets[ticket]; ok || ticket == "" {
			return r.ID, nil
		}
	}
	return "", nil
}

// keyed finds the run tested at a keyed location, which a step's send
// started: the first run there.
func (t *tester) keyed(runs []*Run) {
	if t.root != "" {
		return
	}
	var first *Run
	for _, r := range runs {
		if r.Location == t.m.Location && r.Parent == "" && (first == nil || r.Started.Before(first.Started)) {
			first = r
		}
	}
	if first != nil {
		t.root = first.ID
	}
}

// expect waits for the run tested to end, or with the status running for
// nothing but a clock or a client to be able to move it, and checks it.
func (t *tester) expect() error {
	want := t.c.Expect
	if want.Status == "" {
		want.Status = run.Done
	}
	r, err := t.settled(want.Status == run.Running)
	if err != nil {
		return err
	}
	if r == nil {
		t.say("status: nothing was started at %s", t.m.Location)
		return nil
	}
	if r.Status != want.Status {
		t.say("status is %s, want %s%s", r.Status, want.Status, standing(r)+t.waits(r))
	}
	if want.Failure != "" && r.Failure != want.Failure {
		t.say("failure is %q, want %q%s", r.Failure, want.Failure, standing(r))
	}
	for _, text := range want.Error {
		if !strings.Contains(r.Error, text) {
			t.say("error is %q, and does not hold %q", r.Error, text)
		}
	}
	if want.Output.Kind != 0 {
		var output any
		if err := want.Output.Decode(&output); err != nil {
			return err
		}
		output, got := data(output), data(r.Output)
		if at := differ(output, got, "output"); at != "" {
			t.say("%s\n  the output is %s\n  want          %s", at, jsonOf(got), jsonOf(output))
		}
	}
	if len(want.Record) > 0 {
		for i, problem := range t.record(want.Record) {
			t.mark(want.Record[i].Finding, problem)
		}
	}
	return nil
}

// standing says how a run stands, after what is not as wanted of it.
func standing(r *Run) string {
	switch {
	case r.Error != "":
		return ": " + r.Error
	case len(r.Tickets) > 0:
		return ": it waits on the ticket " + strings.Join(r.Tickets, ", ")
	case r.Status == run.Running && r.Jobs+r.Timers > 0:
		return fmt.Sprintf(": the case ran for %s, and a job or a timer is outstanding", caseLimit)
	case r.Status == run.Running:
		return ": no job, timer or message is outstanding"
	}
	return ""
}

// waits names, for a run that waits with nothing outstanding, each send of
// the case's runs that was not delivered.
func (t *tester) waits(r *Run) string {
	if r.Status != run.Running || r.Error != "" || len(r.Tickets) > 0 || r.Jobs+r.Timers > 0 {
		return ""
	}
	return t.undelivered()
}

// undelivered names each send of the case's runs that was not delivered,
// a line each. A machine tested alone that sent to another location of its
// tree is told to give in:.
func (t *tester) undelivered() string {
	sends, err := t.l.Undelivered(context.WithoutCancel(t.ctx))
	if err != nil {
		return "\n  reading the record: " + err.Error()
	}
	text, alone := "", false
	for _, send := range sends {
		text += "\n  " + send.Text
		alone = alone || t.f.In == "" && strings.HasPrefix(send.Location, t.tree.Prefix+"/")
	}
	if alone {
		text += "\n  " + t.f.Test + " ran alone: give in:, the directory of the tree it is in"
	}
	return text
}

// settled waits until the run tested has ended, or nothing but a client can
// move it, and gives it as it then stands. With timed, it waits until
// nothing but the clock or a client can move it.
func (t *tester) settled(timed bool) (*Run, error) {
	for t.ctx.Err() == nil {
		still, err := t.l.Idle(t.ctx)
		if err == nil && !still && timed {
			still, err = t.l.Timed(t.ctx)
		}
		if err == nil && t.root == "" {
			var runs []*Run
			if runs, err = t.l.List(t.ctx, Filter{Finished: true}); err == nil {
				t.keyed(runs)
			}
		}
		if err != nil && t.ctx.Err() == nil {
			return nil, err
		}
		if t.root == "" && still {
			return nil, nil
		}
		if t.root != "" && err == nil {
			r, err := t.l.Show(t.ctx, t.root)
			if err != nil && t.ctx.Err() == nil {
				return nil, err
			}
			if err == nil && (still || !timed && r.HasEnded()) {
				return r, nil
			}
		}
		select {
		case <-t.ctx.Done():
		case <-time.After(casePoll):
		}
	}
	if t.root == "" {
		return nil, nil
	}
	return t.l.Show(context.WithoutCancel(t.ctx), t.root)
}

func jsonOf(v any) string {
	b, err := json.Marshal(v, json.Deterministic(true))
	if err != nil {
		return err.Error()
	}
	return string(b)
}

// data is a value as JSON gives it: maps, lists, text, numbers.
func data(v any) any {
	d, _ := plain(v)
	return d
}

// differ says where a value is not what is wanted, or nothing. In what is
// wanted, "<any>" is any value, "<blob>" is any blob, and { "<contains>":
// "text" } is any text that holds the text.
func differ(want, got any, at string) string {
	switch w := want.(type) {
	case string:
		switch w {
		case "<any>":
			return ""
		case "<blob>":
			if m, ok := got.(map[string]any); ok && m["$blob"] != nil {
				return ""
			}
			return at + " is not a blob"
		}
	case map[string]any:
		if text, ok := w["<contains>"].(string); ok && len(w) == 1 {
			if s, isText := got.(string); isText && strings.Contains(s, text) {
				return ""
			}
			return fmt.Sprintf("%s does not hold %q", at, text)
		}
		g, ok := got.(map[string]any)
		if !ok {
			return fmt.Sprintf("%s is %s, want a map", at, jsonOf(got))
		}
		for _, name := range sortedNames(w) {
			if _, has := g[name]; !has && w[name] != nil {
				return fmt.Sprintf("%s.%s is missing, want %s", at, name, jsonOf(w[name]))
			}
			if d := differ(w[name], g[name], at+"."+name); d != "" {
				return d
			}
		}
		for _, name := range sortedNames(g) {
			if _, has := w[name]; !has && g[name] != nil {
				return fmt.Sprintf("%s.%s is %s, and is not wanted", at, name, jsonOf(g[name]))
			}
		}
		return ""
	case []any:
		g, ok := got.([]any)
		if !ok || len(g) != len(w) {
			return fmt.Sprintf("%s is %s, want a list of %d", at, jsonOf(got), len(w))
		}
		for i := range w {
			if d := differ(w[i], g[i], fmt.Sprintf("%s[%d]", at, i)); d != "" {
				return d
			}
		}
		return ""
	}
	if jsonOf(want) != jsonOf(got) {
		return fmt.Sprintf("%s is %s, want %s", at, jsonOf(got), jsonOf(want))
	}
	return ""
}

// within says whether everything in a pattern is in a value: a map may
// hold more than the pattern names, and everything else is as differ
// wants it.
func within(pattern, value any) bool {
	switch p := pattern.(type) {
	case map[string]any:
		if text, ok := p["<contains>"].(string); ok && len(p) == 1 {
			return strings.Contains(jsonOf(value), text)
		}
		v, ok := value.(map[string]any)
		if !ok {
			return false
		}
		for name, want := range p {
			if !within(want, v[name]) {
				return false
			}
		}
		return true
	case []any:
		v, ok := value.([]any)
		if !ok || len(v) != len(p) {
			return false
		}
		for i := range p {
			if !within(p[i], v[i]) {
				return false
			}
		}
		return true
	}
	return differ(pattern, value, "") == ""
}

// record reads the record of every run of the case and of everything below
// each, and says for
// each thing looked for what is not as wanted, or nothing.
func (t *tester) record(looks []*Look) []string {
	wrong := make([]string, len(looks))
	all := func(text string) []string {
		for i := range wrong {
			wrong[i] = text
		}
		return wrong
	}
	// A machine that ends cancels what is below it, and that takes the
	// controller a pass or two more: the record is read once nothing but a
	// client can move any run, or after a while if something keeps going.
	for until := time.Now().Add(settleLimit); time.Now().Before(until) && t.ctx.Err() == nil; time.Sleep(casePoll) {
		if idle, err := t.l.Idle(t.ctx); err != nil || idle {
			break
		}
	}
	ctx := context.WithoutCancel(t.ctx)
	// Every run with no parent is a root: the one tested, and each that a
	// submit, a send or a call started. A root that has ended is followed
	// to the end of everything below it, and one still running is read as
	// it stands.
	runs, err := t.l.List(ctx, Filter{Finished: true})
	if err != nil {
		return all("listing the runs: " + err.Error())
	}
	var entries []Entry
	add := func(e Entry) { entries = append(entries, e) }
	for _, r := range runs {
		switch {
		case r.Parent != "":
			continue
		case r.HasEnded():
			_, err = t.l.Follow(ctx, r.ID, casePoll, add)
		default:
			_, err = t.l.Record(ctx, r.ID, add)
		}
		if err != nil {
			return all("reading the record: " + err.Error())
		}
	}
	machines := map[string]string{}
	for _, r := range runs {
		machines[r.ID] = r.Machine
	}
	for i, look := range looks {
		found, order, statuses := false, []string{}, []string{}
		given, early := false, false // the event of not_before was given; the ask came before it
		for _, r := range runs {
			if look.Machine == "" || r.Machine == look.Machine {
				if shown, err := t.l.Show(ctx, r.ID); err == nil {
					statuses = append(statuses, shown.Status)
				}
			}
		}
		for _, e := range entries {
			if look.Machine != "" && machines[e.ID] != look.Machine {
				continue
			}
			if look.Emit != nil && e.Job != "" && within(data(look.Emit), data(e)) {
				found = true
			}
			for _, event := range e.Events {
				if look.Event != nil && within(data(look.Event), data(event)) {
					found = true
				}
				if slices.Contains(look.Order, event.Name) && !event.Own {
					order = append(order, event.Name)
				}
				if look.NotBefore != nil && within(data(look.NotBefore), data(event)) {
					given = true
				}
			}
			for _, ask := range e.Asks {
				if look.Ask != nil && within(data(look.Ask), data(ask)) {
					found = true
					early = early || !given
				}
			}
		}
		what := jsonOf(look)
		switch {
		case look.Status != "":
			if len(statuses) == 0 {
				wrong[i] = fmt.Sprintf("record: there is no run of %s", look.Machine)
			}
			for _, status := range statuses {
				if status != look.Status {
					wrong[i] = fmt.Sprintf("record: the runs of %s are %v, want %s", look.Machine, statuses, look.Status)
					break
				}
			}
		case look.Order != nil:
			if !slices.Equal(order, look.Order) {
				wrong[i] = fmt.Sprintf("record: %s was given %v, want %v", look.Machine, order, look.Order)
			}
		case look.NotBefore != nil && early:
			wrong[i] = "record: it came before the event: " + what
		case found && look.Absent:
			wrong[i] = "record: " + what + " is there, and should not be"
		case !found && !look.Absent:
			wrong[i] = "record: there is no " + what
		}
	}
	return wrong
}

// answer waits for the controller's answer to a message, taken or refused.
func (t *tester) answer(sent Sent) (*run.Receipt, error) {
	receipt, err := sent.Wait(t.ctx)
	var refused *Refused
	if errors.As(err, &refused) {
		return refused.Receipt, nil
	}
	return receipt, err
}
