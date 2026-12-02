package client

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/zummed/corbie/machine"
	"github.com/zummed/corbie/permission"
	"github.com/zummed/corbie/run"
)

// Unsent gives, by machine, each send and call of the tree's machines that
// the controller would refuse or not deliver, whatever else it holds: one
// to a location whose lifetime the address does not fit, or whose receive:
// does not list the sender, or for which the sender's own allow: and deny:
// do not hold send:. A send whose location is an expression or in another
// tree, or that names a run, is not checked, and neither is a list with an
// expression in it. empty gives each location of the tree with no machine
// that a send or a call names, with where: such a send may be one a
// condition leaves out, or wait for a file still to come.
func (t *Tree) Unsent() (problems map[*Machine][]string, empty map[string][]string) {
	at := map[string]*Machine{}
	for _, m := range t.Machines {
		at[m.Location] = m
	}
	problems, empty = map[*Machine][]string{}, map[string][]string{}
	for _, m := range t.Machines {
		if m.Draft == nil {
			continue
		}
		s := &sender{tree: t, at: at, from: m.Location, path: m.Path}
		s.draft(m.Draft, m.Path, "", nil)
		if len(s.problems) > 0 {
			problems[m] = s.problems
		}
		for _, e := range s.empty {
			if !slices.Contains(empty[e.at], e.place) {
				empty[e.at] = append(empty[e.at], e.place)
			}
		}
	}
	return problems, empty
}

// A sender checks the sends of one machine of a tree, and of the machines
// it starts, which run at its location.
type sender struct {
	tree     *Tree
	at       map[string]*Machine
	from     string
	path     string // the machine's file
	problems []string
	empty    []struct{ at, place string }
}

// draft checks a definition's sends and those of its children. file and
// place say where the definition is written, and above are the lists of the
// jobs that started it, each of which narrows it.
func (s *sender) draft(d *machine.Draft, file, place string, above []permission.Layer) {
	def := d.Definition
	name := fmt.Sprintf("the definition of %q", def.Name)
	own := permission.Layer{Name: name, Allow: def.Allow, Deny: def.Deny, Fix: "add the line %s to the allow list of " + name}
	for _, send := range machine.Sends(def) {
		layer := own
		if job := send.Job; job != nil {
			// A job has the definition's lists with its own.
			at := strings.TrimSuffix(strings.TrimSuffix(send.Place, ".send.to"), ".call")
			layer.Name = fmt.Sprintf("the job %s in the definition of %q", at, def.Name)
			layer.Fix = "add the line %s to the allow list of " + layer.Name
			layer.Allow = append(append([]string{}, def.Allow...), job.Allow...)
			layer.Deny = append(append([]string{}, def.Deny...), job.Deny...)
		}
		why, empty := s.check(send, append([]permission.Layer{layer}, above...))
		if why != "" {
			line := place + send.Place + ": " + why
			if file != s.path {
				line = file + ": " + line
			}
			if !slices.Contains(s.problems, line) {
				s.problems = append(s.problems, line)
			}
		}
		if empty != "" {
			s.empty = append(s.empty, struct{ at, place string }{empty, file + " " + place + send.Place})
		}
	}
	for _, job := range machine.Jobs(def) {
		child := d.Children[job.Job.Machine]
		if child == nil {
			continue
		}
		narrowed := above
		if len(job.Job.Allow)+len(job.Job.Deny) > 0 {
			name := fmt.Sprintf("the job %s in the definition of %q", job.Place, def.Name)
			narrowed = append([]permission.Layer{{Name: name, Allow: job.Job.Allow, Deny: job.Job.Deny, Fix: "add the line %s to the allow list of " + name}}, above...)
		}
		if strings.HasPrefix(job.Job.Machine, "in-place-") {
			s.draft(child, file, place+job.Place+".machine.", narrowed)
		} else {
			s.draft(child, strings.TrimPrefix(job.Job.Machine, "./"), "", narrowed)
		}
	}
}

// check gives why a send or a call is refused or not delivered, or "", and
// the location it names where the tree has no machine there.
func (s *sender) check(send machine.PlacedSend, layers []permission.Layer) (why, empty string) {
	to := send.To
	if to.Expr != "" || to.Run != "" || machine.HasExpr(to.At) {
		return "", ""
	}
	at := machine.Resolve(s.tree.Prefix, to.At)
	if at != s.tree.Prefix && !strings.HasPrefix(at, s.tree.Prefix+"/") {
		return "", ""
	}
	var known []permission.Layer
	for _, layer := range layers {
		if !hasExpr(layer.Allow) {
			known = append(known, layer)
		}
	}
	if r := (&permission.Set{Layers: known, Prefix: s.tree.Prefix}).Check(permission.Send, at); r != nil {
		return r.Error(), ""
	}
	target := s.at[at]
	switch {
	case target == nil:
		return "", at
	case target.Draft == nil:
		return "", ""
	}
	def := target.Draft.Definition
	sender := &machine.Address{At: s.from}
	if send.Job != nil && send.Job.IsCall() {
		keyed := to.Key != ""
		switch {
		case !keyed && def.Lifetime == machine.LifetimeKeyed:
			return fmt.Sprintf("%s is keyed: a call to it names a key, with key: beside call:", at), ""
		case keyed && def.Lifetime != machine.LifetimeKeyed:
			return fmt.Sprintf("%s is not keyed", at), ""
		case def.Lifetime != machine.LifetimeTransient && !machine.Receives(def):
			return fmt.Sprintf("%s is a %s, which takes no sent event", at, def.Type), ""
		case !machine.ReceivesFrom(def, s.tree.Prefix, sender, machine.Call):
			return fmt.Sprintf("%s does not receive a call from %s", at, s.from), ""
		}
		return "", ""
	}
	if why := machine.Addressable(at, def.Lifetime, to.Key != ""); why != "" {
		return why, ""
	}
	if !machine.Receives(def) && def.Lifetime != machine.LifetimeTransient {
		// A send to a transient flow or agent starts a run of it.
		return fmt.Sprintf("%s is a %s, which takes no sent event", at, def.Type), ""
	}
	if machine.Owns(def, send.Event) {
		return fmt.Sprintf("%q is the name of an event %s gives itself", send.Event, at), ""
	}
	if !machine.ReceivesFrom(def, s.tree.Prefix, sender, send.Event) {
		return fmt.Sprintf("%s does not receive %s from %s", at, send.Event, s.from), ""
	}
	return "", ""
}

// hasExpr says whether a list has an entry with an expression, which only
// a run fills in.
func hasExpr(list []string) bool {
	for _, entry := range list {
		if machine.HasExpr(entry) {
			return true
		}
	}
	return false
}

// An Undelivered is a send that the record of a run says was not delivered.
type Undelivered struct {
	// Text names the event, where it was sent and why it was not delivered.
	Text string
	// Location is the location the send named, where the step that sent
	// it knew the send would not be delivered.
	Location string
}

// SentTo is where a step sent an event, as the record's lines write it.
func SentTo(ask *run.Ask) string {
	switch {
	case ask.Location != "" && ask.Key != "":
		return ask.Location + "#" + ask.Key
	case ask.Location != "":
		return ask.Location
	case ask.Client != "":
		return "client:" + ask.Client
	case ask.Direct:
		return ask.To
	case ask.Name != "":
		return ask.Name
	}
	return "its parent"
}

// Undelivered gives each send that was not delivered, from the record of
// every run this client lists and of everything below each: a send the
// step that sent it knew would not be delivered, and one the controller
// noted afterwards. A send whose note is in the record is given once, by
// its note, which is named for the send's message.
func (c *Client) Undelivered(ctx context.Context) ([]Undelivered, error) {
	runs, err := c.List(ctx, Filter{Finished: true})
	if err != nil {
		return nil, err
	}
	// found is each in the order of the records, with the message it is
	// about: the message a note is named for, or a step's send.
	type found struct {
		Undelivered
		message string
		note    bool
	}
	var all []found
	add := func(e Entry) {
		for _, event := range e.Events {
			text, _ := event.Data.(string)
			if event.Own && event.Name == run.KindNote && strings.Contains(text, " was not delivered: ") {
				name := event.Source[strings.LastIndexByte(event.Source, '/')+1:]
				all = append(all, found{Undelivered: Undelivered{Text: text}, message: strings.TrimSuffix(name, ".note"), note: true})
			}
		}
		for _, ask := range e.Asks {
			if ask.Kind == run.AskEvent && ask.Undelivered {
				text := fmt.Sprintf("the event %s sent to %s was not delivered: %s", ask.Event.Name, SentTo(&ask), cmp.Or(ask.Text, "it is not running"))
				all = append(all, found{Undelivered: Undelivered{Text: text, Location: ask.Location}, message: ask.Message})
			}
		}
	}
	for _, r := range runs {
		if r.Parent != "" {
			continue
		}
		if _, err := c.Record(ctx, r.ID, add); err != nil {
			return nil, err
		}
	}
	noted, located := map[string]bool{}, map[string]string{}
	for _, f := range all {
		if f.note {
			noted[f.message] = true
		} else if f.message != "" {
			located[f.message] = f.Location
		}
	}
	var sends []Undelivered
	for _, f := range all {
		switch {
		case f.note:
			f.Location = located[f.message]
			sends = append(sends, f.Undelivered)
		case !noted[f.message] || f.message == "":
			sends = append(sends, f.Undelivered)
		}
	}
	return sends, nil
}

// Problems gives what is wrong with each file of the tree that is no
// machine, by its location: nothing, where every file is one.
func (t *Tree) Problems() map[string]string {
	var out map[string]string
	for _, m := range t.Machines {
		if m.Problem != nil {
			if out == nil {
				out = map[string]string{}
			}
			out[m.Location] = m.Problem.Error()
		}
	}
	return out
}

// A SubmitAnswer is the answer to a submit, as the command line's --json and
// a gateway give it: whether the controller took it, why not, what it did
// to the tree, what is wrong with each file that is no machine, by its
// location, and each *.yaml file that names no type.
type SubmitAnswer struct {
	Taken    bool              `json:"taken"`
	Refused  string            `json:"refused,omitzero"`
	Tree     *run.Submitted    `json:"tree,omitzero"`
	Problems map[string]string `json:"problems,omitzero"`
	NoType   []string          `json:"no_type,omitzero"`
}

// Answer gives the answer to a submit of the tree, from its receipt.
func (t *Tree) Answer(receipt *run.Receipt) SubmitAnswer {
	return SubmitAnswer{Taken: receipt.Taken, Refused: receipt.Refused, Tree: receipt.Tree, Problems: t.Problems(), NoType: t.NoType}
}

// Submitted waits for what a taken submit or removal leaves going: each run
// it cancelled has ended, and each run it started has been taken up.
func (c *Client) Submitted(ctx context.Context, done *run.Submitted, interval time.Duration) error {
	for _, id := range done.Cancelled {
		if _, err := c.Wait(ctx, id, interval); err != nil {
			return err
		}
	}
	for _, row := range done.Locations {
		if row.Run != "" {
			if err := c.Started(ctx, row.Run, interval); err != nil {
				return err
			}
		}
	}
	return nil
}

// RunsAt gives the client's runs that are running at an address, a location
// with #key at a keyed one, and that no other run started: the runs a
// cancel at the address cancels.
func (c *Client) RunsAt(ctx context.Context, address string) ([]*Run, error) {
	at, key, _ := strings.Cut(address, "#")
	runs, err := c.List(ctx, Filter{Location: at, Key: key, Status: run.Running})
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(runs, func(r *Run) bool { return r.Parent != "" }), nil
}
