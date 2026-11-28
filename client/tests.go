package client

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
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
	At    string   `yaml:"at"`    // the tree's prefix, as --at gives it
	Files []string `yaml:"files"` // a script's files:
	Cases []*Case  `yaml:"-"`     // in the order they are written
}

// A Case is one run of the machine tested: what it is given, what a client
// does while it runs, and how it should end.
type Case struct {
	Name    string              `yaml:"-"`
	Input   any                 `yaml:"input"`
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
// error, or, for an agent's turn, the model's replies in order.
type StandIn struct {
	Output  yaml.Node `yaml:"output"`
	Error   *string   `yaml:"error"`
	Replies []any     `yaml:"replies"`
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

// ReadTests reads a test file, and says everything wrong with it at once,
// a line for each.
func ReadTests(file string) (*TestFile, error) {
	src, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	f := &TestFile{Path: file}
	var whole struct {
		TestFile `yaml:",inline"`
		Cases    map[string]*Case `yaml:"cases"`
	}
	dec := yaml.NewDecoder(bytes.NewReader(src))
	dec.KnownFields(true)
	if err := dec.Decode(&whole); err != nil {
		return nil, err
	}
	*f = whole.TestFile
	f.Path = file
	// The cases are run in the order they are written.
	var doc yaml.Node
	if err := yaml.Unmarshal(src, &doc); err != nil {
		return nil, err
	}
	for _, name := range caseNames(&doc) {
		c := whole.Cases[name]
		if c == nil {
			c = &Case{}
		}
		c.Name = name
		f.Cases = append(f.Cases, c)
	}
	var wrong []string
	switch {
	case f.Test == "":
		wrong = append(wrong, "test: names the machine or script tested, from the test file's directory")
	case f.In != "" && strings.HasSuffix(f.Test, ".js"):
		wrong = append(wrong, "in: gives a definition its tree; a script runs alone")
	case len(f.Files) > 0 && !strings.HasSuffix(f.Test, ".js"):
		wrong = append(wrong, "files: applies to a script; a definition gives its jobs their own")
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

// caseNames gives the names of a test file's cases, in the order they are
// written.
func caseNames(doc *yaml.Node) []string {
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil
	}
	top := doc.Content[0].Content
	for i := 0; i+1 < len(top); i += 2 {
		if top[i].Value != "cases" || top[i+1].Kind != yaml.MappingNode {
			continue
		}
		var names []string
		for j := 0; j+1 < len(top[i+1].Content); j += 2 {
			names = append(names, top[i+1].Content[j].Value)
		}
		return names
	}
	return nil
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
		for _, is := range []bool{s.Output.Kind != 0, s.Error != nil, s.Replies != nil} {
			if is {
				given++
			}
		}
		switch {
		case given != 1:
			wrong = append(wrong, fmt.Sprintf("jobs.%s: a stand-in gives one of output:, error: and replies:", name))
		case s.Replies != nil && name != "turn":
			wrong = append(wrong, fmt.Sprintf("jobs.%s: replies: stands in for an agent's turn", name))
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
