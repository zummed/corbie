package client

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"reflect"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/zummed/corbie/machine"
)

// IsTest says whether a file is a test file, by its name: one that ends in
// .test.yaml. A test file is no machine, and has no location.
func IsTest(file string) bool { return strings.HasSuffix(file, ".test.yaml") }

// A TestFile is a file of cases, each a run of one machine or script and how
// it should end. Its paths are from the test file's directory.
type TestFile struct {
	Path  string   `yaml:"-"`
	Test  string   `yaml:"test"`  // the machine or script tested
	In    string   `yaml:"in"`    // the directory of the tree it is in; by default it is alone
	At    string   `yaml:"at"`    // the tree's prefix, as corbie run submit --at gives it
	Files []string `yaml:"files"` // a script's files:
	Allow []string `yaml:"allow"` // the permissions a script's job is given
	Cases []*Case  `yaml:"-"`     // in the order they are written
}

// A Case is one run of the machine tested: what it is given, what a client
// does while it runs, and how it should end.
type Case struct {
	Name    string              `yaml:"-"`
	Input   any                 `yaml:"input"`
	Files   map[string]string   `yaml:"files"`   // a file given as input at each place, by its path
	Values  map[string]string   `yaml:"values"`  // a value by its name, or by its location and name
	Secrets map[string]string   `yaml:"secrets"` // the environment variable each secret's value is read from
	Clock   string              `yaml:"clock"`   // the time every role's clock is at when the run starts
	Jobs    map[string]*StandIn `yaml:"jobs"`    // a stand-in for each job named
	Steps   []*Step             `yaml:"steps"`
	Expect  Expect              `yaml:"expect"`
	// Finding marks a case in which Corbie does not do what its specs say.
	Finding string `yaml:"finding"`
}

// A StandIn is what a job gives in place of what it does: an output, an
// error, a failure the runner gives, or, for an agent's turn, the model's
// replies in order. Before an output or an error it emits each of Emit.
type StandIn struct {
	Output  yaml.Node         `yaml:"output"`
	Files   map[string]string `yaml:"files"`   // a blob of a file at each place of the output, by its path
	Error   *string           `yaml:"error"`
	Failure string            `yaml:"failure"` // timeout or denied
	Emit    []Emitted         `yaml:"emit"`
	Replies []Reply           `yaml:"replies"`
}

// Emitted is a value a stand-in emits under a name.
type Emitted struct {
	Name string `yaml:"name"`
	Data any    `yaml:"data"`
}

// A Reply is the model's reply for one turn: its text and the tools it calls.
type Reply struct {
	Text  string `yaml:"text" json:"text,omitzero"`
	Calls []Call `yaml:"calls" json:"calls,omitzero"`
}

// A Call is one call of a tool in a reply, as a model writes it.
type Call struct {
	ID   string `yaml:"id" json:"id,omitzero"`
	Name string `yaml:"name" json:"name,omitzero"`
	Args any    `yaml:"args" json:"args,omitzero"`
}

// A Step is one thing a client does while the case runs, taken once it can
// be. A step with no action only waits.
type Step struct {
	Reply   *string           `yaml:"reply"` // a ticket answered, with Value
	Value   any               `yaml:"value"`
	Send    *string           `yaml:"send"` // an event sent, with Data, to To or the step's run
	Data    any               `yaml:"data"`
	To      string            `yaml:"to"`
	Cancel  *bool             `yaml:"cancel"`
	Wait    string            `yaml:"wait"`    // how far the clock moves on
	Submit  string            `yaml:"submit"`  // a directory submitted in place of the tree
	Remove  string            `yaml:"remove"`  // a file left out of the tree, submitted again
	Values  map[string]string `yaml:"values"`  // values set, as the case's are
	Secrets map[string]string `yaml:"secrets"` // secrets set, as the case's are

	// The run the step acts on or waits for: the run tested, or with
	// Machine the first run of that machine whose input holds Input. The
	// step waits until it waits on Ticket or has Status.
	Machine string `yaml:"machine"`
	Input   any    `yaml:"input"`
	Ticket  string `yaml:"ticket"`
	Status  string `yaml:"status"`

	// Refused is text the step's refusal holds: the step is to be refused.
	Refused string `yaml:"refused"`
	Finding string `yaml:"finding"`

	wait time.Duration
}

// Expect is how the run should end, or that it is refused before it runs.
type Expect struct {
	Status  string    `yaml:"status"`  // done by default
	Failure string    `yaml:"failure"` // error, timeout or denied
	Output  yaml.Node `yaml:"output"`
	Error   Texts     `yaml:"error"`   // texts the error holds
	Refused Texts     `yaml:"refused"` // texts the refusal of the definition holds
	Record  []*Look   `yaml:"record"`
}

// Texts is one text or a list of them.
type Texts []string

func (t *Texts) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		*t = Texts{node.Value}
		return nil
	}
	return node.Decode((*[]string)(t))
}

// A Look is one thing looked for in the record of the runs of a case.
type Look struct {
	Machine string         `yaml:"machine" json:"machine,omitempty"`
	Status  string         `yaml:"status" json:"status,omitempty"`   // every run of the machine ended so
	Event   map[string]any `yaml:"event" json:"event,omitempty"`     // a run of it was given such an event
	Ask     map[string]any `yaml:"ask" json:"ask,omitempty"`         // a step of it asked for this
	Emit    map[string]any `yaml:"emit" json:"emit,omitempty"`       // a job of it emitted this
	Order   []string       `yaml:"order" json:"order,omitempty"`     // of the events so named, it was given these, in order
	Absent  bool           `yaml:"absent" json:"absent,omitempty"`   // there is no such event, ask or emit
	Finding string         `yaml:"finding" json:"finding,omitempty"` // the check fails, as a finding says
	// NotBefore is an event the ask looked for comes after, if at all.
	NotBefore map[string]any `yaml:"not_before" json:"not_before,omitempty"`
}

// written is the shape of a test file as it is written: its fields, and its
// cases by their names.
type written struct {
	TestFile `yaml:",inline"`
	Cases    map[string]*Case `yaml:"cases"`
}

// The kinds of value a field of a test file takes, as a refusal names them.
var kindNames = map[yaml.Kind]string{yaml.ScalarNode: "one value", yaml.SequenceNode: "a list", yaml.MappingNode: "a mapping"}

// misshapen adds a line for each value under node that its field of type t
// does not take, and for each name that is no field or is written twice.
// Each line gives the value's line and its place in the file.
func misshapen(node *yaml.Node, t reflect.Type, at string, wrong *[]string) {
	if node.Kind == yaml.AliasNode {
		node = node.Alias
	}
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == reflect.TypeFor[yaml.Node]() || t.Kind() == reflect.Interface || node.Tag == "!!null" {
		return
	}
	want := yaml.ScalarNode
	switch t.Kind() {
	case reflect.Struct, reflect.Map:
		want = yaml.MappingNode
	case reflect.Slice:
		want = yaml.SequenceNode
	}
	switch {
	case t == reflect.TypeFor[Texts]() && node.Kind == yaml.ScalarNode:
		return // one text is a list of one
	case node.Kind != want:
		*wrong = append(*wrong, fmt.Sprintf("line %d: %s: takes %s, and %s is written", node.Line, at, kindNames[want], kindNames[node.Kind]))
		return
	case t.Kind() == reflect.Bool && node.Decode(new(bool)) != nil:
		*wrong = append(*wrong, fmt.Sprintf("line %d: %s: takes true or false", node.Line, at))
		return
	}
	seen := map[string]bool{}
	for i := 0; i+1 < len(node.Content) && want == yaml.MappingNode; i += 2 {
		name, value := node.Content[i], node.Content[i+1]
		inside := strings.TrimPrefix(at+"."+name.Value, "the file.")
		of := t.Elem
		if t.Kind() == reflect.Struct {
			of = func() reflect.Type { return fieldNamed(t, name.Value) }
		}
		switch {
		case seen[name.Value]:
			*wrong = append(*wrong, fmt.Sprintf("line %d: %s: is written twice", name.Line, inside))
		case of() == nil:
			*wrong = append(*wrong, fmt.Sprintf("line %d: %s: no field has this name", name.Line, inside))
		default:
			misshapen(value, of(), inside, wrong)
		}
		seen[name.Value] = true
	}
	for i, item := range node.Content {
		if want == yaml.SequenceNode {
			misshapen(item, t.Elem(), fmt.Sprintf("%s[%d]", at, i), wrong)
		}
	}
}

// fieldNamed gives the type of the field a struct reads from a name of a
// mapping, or nil when it has none.
func fieldNamed(t reflect.Type, name string) reflect.Type {
	for i := range t.NumField() {
		f := t.Field(i)
		tag, _, _ := strings.Cut(f.Tag.Get("yaml"), ",")
		switch {
		case f.Anonymous:
			if found := fieldNamed(f.Type, name); found != nil {
				return found
			}
		case tag == name && f.IsExported():
			return f.Type
		}
	}
	return nil
}

// ReadTests reads a test file, and says everything wrong with it at once,
// a line for each.
func ReadTests(file string) (*TestFile, error) {
	src, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	// The document is read whole, checked against the fields, and then
	// decoded: a field of the wrong kind is named by its place.
	var doc yaml.Node
	if err := yaml.Unmarshal(src, &doc); err != nil {
		return nil, errors.New(strings.TrimPrefix(err.Error(), "yaml: "))
	}
	f := &TestFile{}
	if len(doc.Content) > 0 {
		var wrong []string
		misshapen(doc.Content[0], reflect.TypeFor[written](), "the file", &wrong)
		if len(wrong) > 0 {
			return nil, errors.New(strings.Join(wrong, "\n"))
		}
		if err := decode(doc.Content[0], f); err != nil {
			return nil, err
		}
		if f.Cases, err = readCases(doc.Content[0]); err != nil {
			return nil, err
		}
	}
	f.Path = file
	var wrong []string
	switch {
	case f.Test == "":
		wrong = append(wrong, "test: names the machine or script tested, from the test file's directory")
	case f.In != "" && strings.HasSuffix(f.Test, ".js"):
		wrong = append(wrong, "in: gives a definition its tree; a script runs alone")
	case len(f.Files) > 0 && !strings.HasSuffix(f.Test, ".js"):
		wrong = append(wrong, "files: applies to a script; a definition gives its jobs their own")
	case len(f.Allow) > 0 && !strings.HasSuffix(f.Test, ".js"):
		wrong = append(wrong, "allow: applies to a script; a definition gives its jobs their own")
	}
	if len(f.Cases) == 0 {
		wrong = append(wrong, "cases: holds at least one case")
	}
	for _, c := range f.Cases {
		for _, problem := range c.check() {
			wrong = append(wrong, fmt.Sprintf("cases.%s: %s", c.Name, problem))
		}
	}
	if len(wrong) > 0 {
		return nil, errors.New(strings.Join(wrong, "\n"))
	}
	return f, nil
}

// decode decodes a node into a value, and gives each value of the wrong
// type on a line of its own.
func decode(node *yaml.Node, v any) error {
	err := node.Decode(v)
	var each *yaml.TypeError
	if errors.As(err, &each) {
		return errors.New(strings.Join(each.Errors, "\n"))
	}
	return err
}

// readCases reads a test file's cases in the order they are written, each
// named by its key as written.
func readCases(top *yaml.Node) ([]*Case, error) {
	var cases []*Case
	for i := 0; i+1 < len(top.Content); i += 2 {
		if top.Content[i].Value != "cases" || top.Content[i+1].Kind != yaml.MappingNode {
			continue
		}
		all := top.Content[i+1].Content
		for j := 0; j+1 < len(all); j += 2 {
			c := &Case{}
			if err := decode(all[j+1], c); err != nil {
				return nil, err
			}
			c.Name = all[j].Value
			cases = append(cases, c)
		}
	}
	return cases, nil
}

// check says what is wrong with a case as it is written.
func (c *Case) check() []string {
	var wrong []string
	if c.Clock != "" {
		if _, err := time.Parse(time.RFC3339, c.Clock); err != nil {
			wrong = append(wrong, fmt.Sprintf("clock: %q is a time written as 2026-11-30T21:59:00Z", c.Clock))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(c.Jobs)) {
		s, given := c.Jobs[name], 0
		if s == nil {
			s = &StandIn{}
			c.Jobs[name] = s
		}
		for _, is := range []bool{s.Output.Kind != 0, s.Error != nil, s.Failure != "", s.Replies != nil} {
			if is {
				given++
			}
		}
		switch {
		case given != 1:
			wrong = append(wrong, fmt.Sprintf("jobs.%s: a stand-in gives one of output:, error:, failure: and replies:", name))
		case s.Replies != nil && name != "turn":
			wrong = append(wrong, fmt.Sprintf("jobs.%s: replies: stands in for an agent's turn", name))
		case s.Failure != "" && s.Failure != machine.StatusTimeout && s.Failure != machine.StatusDenied:
			wrong = append(wrong, fmt.Sprintf("jobs.%s.failure: %q is timeout or denied", name, s.Failure))
		case s.Files != nil && s.Output.Kind == 0:
			wrong = append(wrong, fmt.Sprintf("jobs.%s.files: a file is at a place of output:", name))
		case s.Emit != nil && s.Replies != nil:
			wrong = append(wrong, fmt.Sprintf("jobs.%s.emit: a stand-in for a turn emits nothing", name))
		}
		for i, e := range s.Emit {
			if e.Name == "" {
				wrong = append(wrong, fmt.Sprintf("jobs.%s.emit[%d]: an emit has a name:", name, i))
			}
		}
	}
	for i, step := range c.Steps {
		if problem := step.check(); problem != "" {
			wrong = append(wrong, fmt.Sprintf("steps[%d]: %s", i, problem))
		}
	}
	switch c.Expect.Status {
	case "", "done", "failed", "cancelled", "running":
	default:
		wrong = append(wrong, fmt.Sprintf("expect.status: %q is done, failed, cancelled or running", c.Expect.Status))
	}
	switch c.Expect.Failure {
	case "", machine.StatusError, machine.StatusTimeout, machine.StatusDenied:
	default:
		wrong = append(wrong, fmt.Sprintf("expect.failure: %q is error, timeout or denied", c.Expect.Failure))
	}
	return wrong
}

// check says what is wrong with a step as it is written.
func (s *Step) check() string {
	if s == nil {
		return "a step is a mapping"
	}
	acts := 0
	for _, is := range []bool{s.Reply != nil, s.Send != nil, s.Cancel != nil, s.Wait != "", s.Submit != "", s.Remove != "",
		s.Values != nil, s.Secrets != nil} {
		if is {
			acts++
		}
	}
	switch {
	case acts > 1:
		return "a step is one of reply:, send:, cancel:, wait:, submit:, remove:, values: and secrets:"
	case acts == 0 && s.Machine == "" && s.Input == nil && s.Ticket == "" && s.Status == "":
		return "a step acts with reply:, send:, cancel:, wait:, submit:, remove:, values: or secrets:, or waits with machine:, input:, ticket: or status:"
	case s.Value != nil && s.Reply == nil:
		return "value: is a reply's"
	case (s.Data != nil || s.To != "") && s.Send == nil:
		return "data: and to: are a send's"
	case s.Cancel != nil && !*s.Cancel:
		return "cancel: is true"
	case s.Refused != "" && s.Reply == nil && s.Send == nil && s.Cancel == nil && s.Submit == "" && s.Remove == "":
		return "refused: is a reply's, a send's, a cancel's, a submit's or a remove's"
	}
	switch s.Status {
	case "", "running", "done", "failed", "cancelled":
	default:
		return fmt.Sprintf("status: %q is running, done, failed or cancelled", s.Status)
	}
	if s.Wait != "" {
		d, err := machine.ParseDuration(s.Wait)
		if err != nil {
			return "wait: " + err.Error()
		}
		s.wait = time.Duration(d)
	}
	return ""
}

// placed splits a value's or a secret's key into the location it is set at
// and its name: NAME is set at /, and /location/NAME at the location.
func placed(key string) (at, name string) {
	if !strings.HasPrefix(key, "/") {
		return "/", key
	}
	return path.Dir(key), path.Base(key)
}
