package machine

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"

	"github.com/zummed/corbie/blob"
)

// A Parser fills a written definition out into its full form. Everything
// wrong is gathered and reported together.
type Parser struct {
	problems Problems
	noted    map[Problem]bool // every problem in problems, each once
	load     func(path string) ([]byte, error)
	dir      string           // where the definition's paths start from
	top      string           // the outermost definition's file, which a problem does not name
	source   string           // the machine file being read, which a problem names
	chain    []string         // every file being read, outermost first
	includes *int             // how many files have been included
	reads    map[string]*read // the files included, by their paths from the context
	at       map[string]*node // each value written out, by its place
	draft    *Draft
	inline   int
	limits   *Fields // the definition's limits, for a type to read its own
	// inTree says the definition is a file of a tree being read, whose
	// other files are machines at locations as NoLocation gives them.
	inTree bool
	// noType says the file of a tree being read names no type: it is no
	// machine.
	noType bool
	// inPlace says the definition being read is written in place, and made
	// that it was made while a machine runs: neither is a file at a
	// location.
	inPlace, made bool
	// misshapen is each place where a mapping should be and another kind
	// of value is written.
	misshapen []string
}

// Parse reads a written definition, fills it out, and checks it. load gives
// the contents of a file the definition names, by its path. A definition
// that marks a job for approval and has no hook before a job is refused.
func Parse(src []byte, load func(path string) ([]byte, error)) (*Draft, error) {
	return parse(src, "", load, false, true, false)
}

// ParseIn is Parse for a definition kept in a file of the context, by its
// path from the context. load gives a file by its path from the context.
func ParseIn(file string, src []byte, load func(path string) ([]byte, error)) (*Draft, error) {
	return parse(src, file, load, false, true, false)
}

// ParseAt is ParseIn for a file at a location in a tree. Whether its marked
// jobs have a hook before them is settled when a run starts there: the file
// may run only as another machine's child, under that machine's hooks.
// inTree says the context is the tree's directory, whose files are machines
// at locations; it is false for a file read alone, as a tree of its own. A
// file of a tree that names no type gives errNoType.
func ParseAt(file string, src []byte, load func(path string) ([]byte, error), inTree bool) (*Draft, error) {
	return parse(src, file, load, inTree, false, false)
}

// ParseMade is Parse for a definition made while a machine runs. Whether
// its marked jobs have a hook before them is left open: that is settled by
// what is above it when a job is asked for.
func ParseMade(src []byte, load func(path string) ([]byte, error)) (*Draft, error) {
	return parse(src, "", load, false, false, true)
}

// parse reads a definition. root says one whose marked jobs have no hook
// before them is refused, and made that it was made while a machine runs.
func parse(src []byte, file string, load func(path string) ([]byte, error), inTree, root, made bool) (*Draft, error) {
	p := &Parser{load: load, dir: path.Dir(file), top: file, source: file, noted: map[Problem]bool{}, includes: new(int), reads: map[string]*read{}, inTree: inTree, made: made}
	if file == "" {
		p.dir = ""
	} else {
		p.chain = []string{file}
	}
	draft, needsHook := p.parse(src, "")
	if draft != nil && needsHook && root {
		p.Problem("", "a job needs approval, by approve: true or a permission listed in approve:, and no hook runs before it: give the definition a hook with before:")
	}
	switch {
	case p.noType:
		return nil, errNoType
	case len(p.problems) > 0:
		return nil, p.problems
	}
	return draft, nil
}

// errNoType is given for a file of a tree that names no type, in itself or
// in a file it includes: it is no machine, and has no location.
var errNoType = errors.New("the file names no type")

// treeFile says whether the definition being read at a place is a file of
// a tree, which is a machine only when it names its type.
func (p *Parser) treeFile(place string) bool { return place == "" && p.inTree }

// Problem notes one thing wrong, at a place in the file being read, with
// the file and the line of the value written nearest it.
func (p *Parser) Problem(place, format string, args ...any) {
	p.problemIn(p.written(place), place, format, args...)
}

// problemIn notes one thing wrong, at a place, in the file and at the line
// of a written value. With no value, it is in the file being read. The
// definition's own file is not named.
func (p *Parser) problemIn(n *node, place, format string, args ...any) {
	problem := Problem{Place: place, Text: fmt.Sprintf(format, args...)}
	file := p.source
	if n != nil {
		file, problem.Line = n.file, n.line
	}
	if file != p.top {
		problem.File = file
	}
	p.note(problem)
}

func (p *Parser) note(problem Problem) {
	if !p.noted[problem] {
		p.noted[problem] = true
		p.problems = append(p.problems, problem)
	}
}

// parse reads one written definition. needsHook says whether it, or a child
// that takes its hooks from it, marks a job for approval with no hook before
// a job.
func (p *Parser) parse(src []byte, place string) (draft *Draft, needsHook bool) {
	n, err := readYAML(src, p.source)
	switch {
	case (err == errEmpty || err == errNoMapping) && p.treeFile(place):
		p.noType = true
		return nil, false
	case err != nil:
		p.Problem(place, "%v", err)
		return nil, false
	}
	types := p.typesOf(n, p.chain)
	if len(types) != 1 {
		// Written out as it is, the mapping says what its includes cannot
		// give. With that said, no type is no news. A file of a tree whose
		// includes are read and give no type is no machine.
		before := len(p.problems)
		p.mapping(n, func(string) *Field { return nil }, "", p.chain)
		switch {
		case len(p.problems) > before && len(types) == 0:
		case len(types) == 0 && p.treeFile(place):
			p.noType = true
		default:
			p.untyped(place, types)
		}
		return nil, false
	}
	t := types[0].t
	n = p.mapping(n, whole(t).field, "", p.chain)
	typeFirst(n, t)
	p.at = map[string]*node{}
	p.index(n, "")
	return p.fill(plain(n).(map[string]any), t, place)
}

// fill fills out one definition of a type, read into plain values.
func (p *Parser) fill(written map[string]any, t Type, place string) (draft *Draft, needsHook bool) {
	outer := p.draft
	p.draft = &Draft{Definition: &Definition{Type: t.Name(), Scripts: map[string]blob.Ref{}, Machines: map[string]blob.Ref{}},
		Files: map[string][]byte{}, Children: map[string]*Draft{}}
	defer func() { p.draft = outer }()
	def := p.draft.Definition

	p.draft.written = p.at[""]
	def.Lines = p.lines()
	f := p.Fields("", written, definitionShape(t))
	def.Name = f.Text(t.Name())
	if input, _ := f.Map("input"); input != nil {
		if full, err := InputForm.Full(input); err != nil {
			p.Problem("input", "%v", err)
		} else {
			def.Input = full
		}
	}
	def.Keep = f.Duration("keep")
	limits := f.Fields("limits")
	def.Timeout = limits.text("timeout", KindDuration)
	if limits.Has("depth") {
		depth := limits.Int("depth")
		def.Depth = &depth
	}
	def.Jobs = limits.Int("jobs")
	def.Allow = f.Strings("allow")
	def.Deny = f.Strings("deny")
	if _, isFlag := f.m["approve"].(bool); isFlag {
		f.take("approve", KindList)
		p.Problem("approve", "at the top of a definition, this is a list of the permissions a job may use only after a yes, such as [exec]; approve: true is written in the one job that needs approval")
	} else {
		def.Approve = f.Strings("approve")
	}
	def.Description = f.Text("description")
	hooks, names := f.Map("hooks")
	for _, name := range names {
		place := "hooks." + name
		hf := p.Fields(place, hooks[name], hookShape)
		if hf == nil {
			continue
		}
		h := &HookSpec{When: hf.Cond("when")}
		if v, ok := hf.Value("before"); ok {
			h.Before = p.Job(place+".before", v)
			p.hookMachine(h.Before)
		}
		if v, ok := hf.Value("after"); ok {
			h.After = p.Job(place+".after", v)
			p.hookMachine(h.After)
		}
		hf.Done()
		if def.Hooks == nil {
			def.Hooks = map[string]*HookSpec{}
		}
		def.Hooks[name] = h
	}
	def.Title = f.Text("title")
	def.Meta, _ = f.Value("meta")
	p.location(def, f, limits)
	// What is left is the type's own, read by the type's own shape. A
	// field neither names is one that does not belong.
	f.read()
	outerLimits := p.limits
	p.limits = limits
	own := p.Fields("", f.Rest(), t.Shape())
	if own != nil {
		own.before = f.shape
	}
	body := t.Fill(p, own)
	own.Done()
	limits.Done()
	p.limits = outerLimits
	var err error
	def.Body, err = json.Marshal(body, json.Deterministic(true))
	if err != nil {
		p.Problem("", "%v", err)
	}
	// A step reads a stored definition up to its limit, and one past it
	// could be stored and never read.
	if p.draft.size, err = p.draft.storedSize(); err != nil {
		p.Problem("", "%v", err)
	}
	if p.draft.size > blob.StepLimit {
		p.Problem(place, "the machine as it is stored is %d bytes, and a machine may be at most %d MiB", p.draft.size, blob.StepLimit>>20)
		return nil, false
	}
	// The whole is checked whatever the filling-out found, so that
	// everything wrong is reported together. A value that should have been
	// a mapping was not read, and what the check says of it follows from
	// that.
	problems, approves := Check(def)
	for _, problem := range problems {
		if !inOrBelow(problem.Place, p.misshapen) {
			p.Problem(problem.Place, "%s", problem.Text)
		}
	}
	// A child takes its parent's hooks. A machine run as a hook takes none
	// from above it.
	for _, name := range sortedKeys(p.draft.Children) {
		child := p.draft.Children[name]
		if p.draft.hooks[name] {
			if child.needsHook {
				p.Problem("hooks", "a machine run as a hook has a job that needs approval, or lists permissions in approve:, and has no hook before a job: a machine run as a hook takes no hook from above it")
			}
			continue
		}
		approves = approves || child.needsHook
	}
	p.draft.needsHook = approves && !HasBefore(def.Hooks)
	return p.draft, p.draft.needsHook
}

// inOrBelow says whether a place is one of the places or below one.
func inOrBelow(place string, places []string) bool {
	for _, at := range places {
		if place == at || strings.HasPrefix(place, at+".") || strings.HasPrefix(place, at+"[") {
			return true
		}
	}
	return false
}

// hookMachine notes the machine a hook runs, which takes no hook from above.
func (p *Parser) hookMachine(job *JobSpec) {
	if job.Machine == "" {
		return
	}
	if p.draft.hooks == nil {
		p.draft.hooks = map[string]bool{}
	}
	p.draft.hooks[job.Machine] = true
}

// location reads what a file says of the runs at its location. A machine
// written in place or made while running is no file at a location, and
// says none of it.
func (p *Parser) location(def *Definition, f, limits *Fields) {
	def.Lifetime = f.Text("lifetime")
	def.Update = f.Text("update")
	def.Runs = limits.Int("runs")
	if receive, ok := f.take("receive", KindList); ok {
		def.Receive = p.receive("receive", receive)
	}
	def.Read = f.Strings("read")
	if p.inPlace || p.made {
		for _, name := range []string{"lifetime", "update", "receive", "read"} {
			if f.Has(name) {
				p.Problem(name, "%s belongs to a file at a location, and a machine written in place or made while running has none", name)
			}
		}
		if limits.Has("runs") {
			p.Problem("limits.runs", "runs belongs to a file at a location, and a machine written in place or made while running has none")
		}
		def.Lifetime, def.Update, def.Runs, def.Receive, def.Read = "", "", 0, nil, nil
		return
	}
	// A runs that is no whole number has had its problem: 0 is no reading
	// of it.
	if limits.Has("runs") {
		if n, ok := limits.m["runs"].(float64); ok && n == math.Trunc(n) && n < 1 {
			p.Problem("limits.runs", "runs is at least 1")
		}
	}
	def.Lifetime = LifetimeOf(def.Lifetime)
	if def.Update == "" {
		def.Update = UpdateDrain
		if def.Lifetime == LifetimeSingleton {
			def.Update = UpdateRestart
		}
	}
}

// receive reads who may send to a file's runs: a list for every event, or a
// mapping from an event's name to a list.
func (p *Parser) receive(place string, written any) map[string][]string {
	list := func(place string, v any) []string {
		items, ok := v.([]any)
		if !ok {
			p.Problem(place, "this should be a list of locations and client:<name>, and is %s", describe(v))
			return nil
		}
		out := []string{}
		for i, item := range items {
			text, ok := item.(string)
			if !ok {
				p.Problem(fmt.Sprintf("%s[%d]", place, i), "this should be text, and is %s", describe(item))
				continue
			}
			out = append(out, text)
		}
		return out
	}
	m, ok := written.(map[string]any)
	if !ok {
		return map[string][]string{"": list(place, written)}
	}
	out := map[string][]string{}
	for _, event := range sortedKeys(m) {
		if event == "" {
			p.Problem(place, "an event's name is not empty")
			continue
		}
		out[event] = list(placeOf(place, event), m[event])
	}
	return out
}

// Address reads an address as it is written: a mapping, or exactly one
// expression that gives one.
func (p *Parser) Address(place string, written any) AddressSpec {
	if text, ok := written.(string); ok {
		if !IsOneExpr(text) {
			p.Problem(place, "%q: an address is { at }, { at, key } or { at, run }, or exactly one expression that gives one", text)
		}
		return AddressSpec{Expr: text}
	}
	f := p.Fields(place, written, AddressShape)
	if f == nil {
		return AddressSpec{}
	}
	defer f.Done()
	return AddressSpec{At: f.Text("at"), Key: f.Text("key"), Run: f.Text("run")}
}

// Limits gives the definition's limits, for a type to read those it adds.
func (p *Parser) Limits() *Fields { return p.limits }

// Job reads a job as it is written: a mapping, or just the path of a
// script. It loads the script and its files, or the machine.
func (p *Parser) Job(place string, written any) *JobSpec {
	s := &JobSpec{}
	if text, ok := written.(string); ok {
		written = map[string]any{"script": text}
	}
	f := p.Fields(place, written, JobShape)
	if f == nil {
		return s
	}
	s.Script = p.cleanPath(f.Text("script"))
	for _, file := range f.Strings("files") {
		s.Files = append(s.Files, p.cleanPath(file))
	}
	machine, hasMachine := f.Value("machine")
	if sf := f.Fields("send"); sf != nil {
		to, _ := sf.Value("to")
		s.Send = &SendSpec{To: p.Address(placeOf(place, "send.to"), to), Event: sf.Text("event")}
		s.Send.Data, _ = sf.Value("data")
		sf.Done()
	} else if _, ok := f.m["send"]; ok {
		s.Send = &SendSpec{}
	}
	if f.Has("call") {
		s.Call = &AddressSpec{At: f.CallAt()}
	}
	if key := f.Text("key"); s.Call != nil {
		s.Call.Key = key
	} else if f.Has("key") {
		p.Problem(f.at("key"), "key: is the key of the run a call: goes to, and belongs with call:")
	}
	s.Input, _ = f.Value("input")
	s.Allow = f.Strings("allow")
	s.Deny = f.Strings("deny")
	s.Timeout = f.text("timeout", KindDuration)
	s.Restart = p.restart(f.at("restart"), f.Fields("restart"))
	s.Memory = f.Size("memory")
	s.Tags = f.Strings("tags")
	s.Command = f.Text("command")
	s.Meta, _ = f.Value("meta")
	if _, isList := f.m["approve"].([]any); isList {
		f.take("approve", KindFlag)
		p.Problem(f.at("approve"), "in a job, this is true or false; the permissions a job may use only after a yes are listed in approve: at the top of the definition")
	} else {
		s.Approve = f.Bool("approve")
	}
	f.Done()

	if s.Script != "" && !HasExpr(s.Script) {
		for _, file := range append([]string{s.Script}, s.Files...) {
			p.file(place, file)
		}
	}
	if hasMachine {
		s.Machine = p.Machine(place+".machine", machine)
	}
	return s
}

// Machine reads a machine a definition runs, as it is written: the path of a
// definition, or a definition written in place. It loads it, and gives the
// name the definition has for it.
func (p *Parser) Machine(place string, written any) (name string) {
	switch m := written.(type) {
	case string:
		name = p.cleanPath(m)
		if !HasExpr(m) {
			p.machineFile(place, name)
		}
	case map[string]any:
		// A machine written in place.
		p.inline++
		name = fmt.Sprintf("in-place-%d", p.inline)
		// Written out, it holds every type it gives.
		var types []typed
		for _, kind := range Types() {
			if _, ok := m[kind]; ok {
				t, _ := TypeOf(kind)
				types = append(types, typed{t, p.at[placeOf(place, kind)]})
			}
		}
		if len(types) != 1 {
			p.untyped(place, types)
			return name
		}
		p.child(place, name, func(sub *Parser) (*Draft, bool) {
			sub.at, sub.inPlace = below(p.at, place), true
			return sub.fill(m, types[0].t, place)
		}, p.dir, "")
	default:
		p.Problem(place, "a machine is the path of a definition, or a definition written in place")
	}
	return name
}

// Builtin adds a script that comes with Corbie to the definition's files,
// under a name no path can have.
func (p *Parser) Builtin(name, source string) {
	p.draft.Files[name] = []byte(source)
	p.draft.Definition.Scripts[name] = blob.Ref{}
}

// Given gives a loader of the files handed over with a definition as text,
// each under the path the definition names it by.
func Given(files map[string]string) func(string) ([]byte, error) {
	given := map[string]string{}
	for name, text := range files {
		given[path.Clean(name)] = text
	}
	return func(name string) ([]byte, error) {
		if text, ok := given[name]; ok {
			return []byte(text), nil
		}
		return nil, fmt.Errorf("it was not given with the definition")
	}
}

// MachineType gives the type of a machine the definition names, as a job
// names it, or nothing for one that is not known until it runs.
func (p *Parser) MachineType(name string) string {
	if child := p.draft.Children[name]; child != nil && child.Definition != nil {
		return child.Definition.Type
	}
	return ""
}

// CleanPath gives a path as a definition keeps it, from the context.
func (p *Parser) CleanPath(name string) string { return p.cleanPath(name) }

// File loads a file a type's definition names beside its jobs, from the
// context, as a job's files are loaded, and gives its text.
func (p *Parser) File(place, name string) string {
	p.file(place, name)
	return string(p.draft.Files[name])
}

// MachineNamed gives the definition of a machine the definition names, as
// a job names it, or nothing for one that is not known until it runs.
func (p *Parser) MachineNamed(name string) *Definition {
	if child := p.draft.Children[name]; child != nil {
		return child.Definition
	}
	return nil
}

// Named reads what a tool written with machine: or call: gives beside its
// name: the job that runs the machine with the input the tool fixes, its
// approve: and its meta:, and the machine it names, by its file or by its
// location. One written call: holds send: for the location. The machine is
// nil where it cannot be read, and for a location in full, which no tree
// read gives. what is the tool as a problem names it: "an entry" or "a tool".
func (p *Parser) Named(tf *Fields, place, what string) (job *JobSpec, file, at string, target *Definition) {
	job = &JobSpec{Approve: tf.Bool("approve")}
	job.Meta, _ = tf.Value("meta")
	if written, ok := tf.Value("input"); ok {
		fixed, ok := written.(map[string]any)
		if !ok {
			p.Problem(place+".input", "this should be a mapping of names of the machine's input, and is not one")
		}
		if len(fixed) > 0 {
			job.Input = fixed
		}
	}
	byFile := tf.Has("machine")
	file = tf.Text("machine")
	if tf.Has("call") {
		at = tf.CallAt()
	}
	switch {
	case byFile && at != "":
		p.Problem(place, "%s names its machine by its file with machine:, or by its location with call:, and not both", what)
		return job, "", "", nil
	case byFile:
		file = p.Machine(place+".machine", file)
		job.Machine = file
		return job, file, "", p.MachineNamed(file)
	}
	job.Call = &AddressSpec{At: at}
	target = p.MachineAt(place+".call", at)
	if target != nil || strings.HasPrefix(at, "/") {
		job.Allow = []string{"send:" + at}
	}
	return job, "", at, target
}

// MachineAt reads the machine at a location of the tree being read, as a
// tool that calls it needs it: its type, description, input in full form
// and lifetime, and nothing else. Its includes are joined, and no machine
// or tool it names is read, so two machines that name each other are read
// once each. The location is written out, from the tree's prefix, or in
// full from /, which no tree read gives: it gives nil, and the run reads
// that machine as it starts. Where there is no such machine it notes the
// problem at the place, and gives nil.
func (p *Parser) MachineAt(place, at string) *Definition {
	switch {
	case p.made:
		p.Problem(place, "a machine made while running has no tree, and calls no location")
		return nil
	case HasExpr(at):
		p.Problem(place, "%q: the location is written out", at)
		return nil
	case CheckLocation(at) != nil, strings.HasPrefix(at, "/"):
		return nil // the check says what is wrong with it, or the run reads it
	case !p.inTree:
		p.Problem(place, "the machine at %s is read from the tree this file is in: give the tree's directory, as in corbie test <file> --in <dir>", at)
		return nil
	}
	file := at + ".yaml"
	if why := NoLocation(file); why != "" {
		p.Problem(place, "there is no machine at %s: %s %s", at, file, why)
		return nil
	}
	r := p.loaded(file)
	if errors.Is(r.err, fs.ErrNotExist) {
		p.Problem(place, "there is no machine at %s: the tree has no file %s", at, file)
		return nil
	}
	n, err := r.yaml(file)
	read := &Parser{load: p.load, dir: path.Dir(file), top: file, source: file, chain: []string{file},
		noted: map[Problem]bool{}, includes: new(int), reads: p.reads}
	types := []typed{}
	if err == nil && n.isMap() {
		types = p.typesOf(n, read.chain)
		if len(types) == 0 {
			// Written out, the mapping says what its includes cannot give.
			read.mapping(n, func(string) *Field { return nil }, "", read.chain)
		}
	}
	if err == nil && len(types) == 0 && len(read.problems) == 0 {
		p.Problem(place, "there is no machine at %s: %s names no type", at, file)
		return nil
	}
	if len(types) != 1 {
		p.Problem(place, "the machine at %s cannot be read: %s has problems of its own", at, file)
		return nil
	}
	t := types[0].t
	shape := whole(t)
	written, _ := plain(read.mapping(n, func(name string) *Field {
		if name == "description" || name == "input" || name == "lifetime" {
			return shape.field(name)
		}
		return nil
	}, "", read.chain)).(map[string]any)
	def := &Definition{Type: t.Name()}
	description, okDescription := written["description"].(string)
	lifetime, okLifetime := written["lifetime"].(string)
	input, okInput := written["input"].(map[string]any)
	if input != nil {
		input, err = InputForm.Full(input)
	}
	switch {
	case len(read.problems) > 0, err != nil,
		!okDescription && written["description"] != nil, !okLifetime && written["lifetime"] != nil, !okInput && written["input"] != nil:
		p.Problem(place, "the machine at %s cannot be read: %s has problems of its own", at, file)
		return nil
	}
	def.Description, def.Input, def.Lifetime = description, input, LifetimeOf(lifetime)
	return def
}

// cleanPath gives a path as a definition keeps it: from the context, starting
// with ./, however it was written. A path that leaves the context, an
// expression and one of Corbie's own scripts are given as they are.
func (p *Parser) cleanPath(name string) string {
	switch {
	case name == "", HasExpr(name), strings.HasPrefix(name, "corbie:"), !inContext(name):
		return name
	case fromFile(name):
		return "./" + path.Join(p.dir, name)
	}
	return "./" + path.Clean(name)
}

// fromFile says a path is read from the directory of the file it is in.
func fromFile(name string) bool { return strings.HasPrefix(name, "./") }

// inContext says a path can stay in the context: one that climbs out of a
// directory, or starts at the top of the disk, cannot.
func inContext(name string) bool {
	return !path.IsAbs(name) && !slices.Contains(strings.Split(name, "/"), "..")
}

// kept gives the path from the context of a path as a definition keeps it,
// which is what load is given.
func kept(name string) string { return strings.TrimPrefix(name, "./") }

// outside is what is said of a path that leaves the context.
const outside = "a path is read from the context, or from this file's directory with ./, and has no ../"

// restart reads a job's restart policy.
func (p *Parser) restart(place string, f *Fields) *Restart {
	if f == nil {
		return nil
	}
	r := &Restart{Delay: DefaultDelay, Longest: DefaultLongest}
	switch after := f.Text("after"); after {
	case "", RestartFailure:
	case RestartAlways:
		r.Always = true
	default:
		p.Problem(placeOf(place, "after"), "%q: after is %s or %s", after, RestartFailure, RestartAlways)
	}
	if limit, ok := f.Value("limit"); ok {
		var err error
		if r.Limit, r.Within, err = parseLimit(limit); err != nil {
			p.Problem(placeOf(place, "limit"), "%v", err)
		}
	}
	if delay := f.Text("delay"); delay != "" {
		var err error
		if r.Delay, r.Longest, err = parseDelay(delay); err != nil {
			p.Problem(placeOf(place, "delay"), "%v", err)
		}
	}
	f.Done()
	return r
}

// parseLimit reads a limit: a number, or a number in a length of time.
func parseLimit(written any) (int, Duration, error) {
	if n, ok := written.(float64); ok && n == math.Trunc(n) && n >= 1 && n <= math.MaxInt32 {
		return int(n), 0, nil
	}
	text, ok := written.(string)
	if !ok {
		return 0, 0, fmt.Errorf("a limit is a number of at least 1, such as 3, or a number in a length of time, such as 5 in 1h")
	}
	count, span, ok := strings.Cut(text, " in ")
	n, err := strconv.Atoi(strings.TrimSpace(count))
	if !ok || err != nil || n < 1 {
		return 0, 0, fmt.Errorf("%q: a limit is a number of at least 1, such as 3, or a number in a length of time, such as 5 in 1h", text)
	}
	within, err := ParseDuration(strings.TrimSpace(span))
	if err != nil {
		return 0, 0, err
	}
	if within <= 0 {
		return 0, 0, fmt.Errorf("%q: the length of time of a limit is more than nothing", text)
	}
	return n, within, nil
}

// parseDelay reads a delay: a length of time, or two with to between them.
func parseDelay(text string) (first, longest Duration, err error) {
	from, to, grows := strings.Cut(text, " to ")
	if !grows {
		to = from
	}
	if first, err = ParseDuration(strings.TrimSpace(from)); err != nil {
		return 0, 0, err
	}
	if longest, err = ParseDuration(strings.TrimSpace(to)); err != nil {
		return 0, 0, err
	}
	if first <= 0 || longest < first {
		return 0, 0, fmt.Errorf("%q: a delay is more than nothing, and doubles to a longer one", text)
	}
	return first, longest, nil
}

// file loads a script or a file a script loads.
func (p *Parser) file(place, name string) {
	if _, ok := p.draft.Files[name]; ok {
		return
	}
	if strings.HasPrefix(name, "corbie:") {
		return // one of Corbie's own, added by the type that uses it
	}
	if !fromFile(name) || !inContext(name) {
		p.draft.Definition.Scripts[name] = blob.Ref{}
		p.Problem(place, "%q: %s", name, outside)
		return
	}
	// Named once, it is in the definition's table, read or not: what is
	// wrong with it is said here and not again by the check.
	p.draft.Definition.Scripts[name] = blob.Ref{}
	// A problem names the path from the context, which is where the file was
	// looked for; every file a job lists is given to its script as text.
	contents, ok := p.read(place, kept(name), kept(name))
	switch {
	case !ok:
	case !utf8.Valid(contents):
		p.Problem(place, "%q is not UTF-8 text", kept(name))
	default:
		p.draft.Files[name] = contents
	}
}

// machineFile loads a child definition kept in its own file.
func (p *Parser) machineFile(place, name string) {
	if _, ok := p.draft.Children[name]; ok {
		return
	}
	if !fromFile(name) || !inContext(name) {
		p.draft.Definition.Machines[name] = blob.Ref{}
		p.Problem(place, "%q: %s", name, outside)
		return
	}
	full := kept(name)
	src, ok := p.open(place, full, full)
	if !ok {
		p.draft.Definition.Machines[name] = blob.Ref{}
		return
	}
	p.child(place, name, func(sub *Parser) (*Draft, bool) { return sub.parse(src, "") }, path.Dir(full), full)
}

// open reads a file of the definition, by its full path, that is filled
// in as part of it. A file already being read would lead back to itself.
func (p *Parser) open(place, name, full string) ([]byte, bool) {
	if chain := p.reading(place); slices.Contains(chain, full) {
		p.Problem(place, "the definition leads back to itself: %s -> %s", strings.Join(chain, " -> "), full)
		return nil, false
	}
	return p.read(place, name, full)
}

// read reads a file, by its full path.
func (p *Parser) read(place, name, full string) ([]byte, bool) {
	contents, err := p.load(full)
	if err != nil {
		p.Problem(place, "%q cannot be read: %v", name, err)
		return nil, false
	}
	return contents, true
}

func (p *Parser) child(place, name string, read func(*Parser) (*Draft, bool), dir, file string) {
	p.draft.Definition.Machines[name] = blob.Ref{}
	chain := p.reading(place)
	sub := &Parser{load: p.load, dir: dir, top: p.top, source: p.source, chain: chain, includes: p.includes, reads: p.reads,
		problems: p.problems, noted: p.noted, inline: p.inline * 100, inTree: p.inTree, made: p.made}
	if file != "" {
		sub.source, sub.chain = file, append(chain, file)
	}
	child, _ := read(sub)
	p.problems = sub.problems
	if child != nil {
		p.draft.Children[name] = child
	}
}

// Fields reads the fields of a mapping one at a time, by the mapping's
// shape: it reads no field the shape does not name, and any field left
// when it is done is one that does not belong.
type Fields struct {
	p     *Parser
	place string
	shape *Shape
	// before is the shape the mapping was read by first, where two read it:
	// a definition's type, name and what every type takes, then the type's
	// own fields.
	before *Shape
	m      map[string]any
	taken  map[string]bool
	asked  map[string]bool // the fields the reader has asked for, written or not
}

// Fields starts reading a mapping of a shape. A value that is not a
// mapping is a problem, and gives nil.
func (p *Parser) Fields(place string, v any, shape *Shape) *Fields {
	m, ok := v.(map[string]any)
	if !ok {
		p.misshapen = append(p.misshapen, place)
		what, names := (&Fields{shape: shape}).takes()
		p.Problem(place, "this should be a mapping of fields, and is %s: %s takes %s", describe(v), what, strings.Join(names, ", "))
		return nil
	}
	return &Fields{p: p, place: place, shape: shape, m: m, taken: map[string]bool{}, asked: map[string]bool{}}
}

// named gives the shape's field of a name, for a reader that reads it as
// one of some kinds, or as whatever it is. A reader that reads a field the
// shape does not name, or reads it as a kind the shape does not give it,
// is a fault in Corbie and not in the definition, and is said as one: a
// shape that did not hold its reader would be no account of what is read.
func (f *Fields) named(name string, as ...Kind) *Field {
	f.asked[name] = true
	field := f.shape.field(name)
	switch {
	case field == nil:
		f.p.Problem(f.at(name), "Corbie reads a field %q here that its own account of %s does not name: this is a fault in Corbie", name, f.shape.What)
	case !field.Kind.reads(as):
		f.p.Problem(f.at(name), "Corbie reads the field %q here as another kind of value than its own account of %s gives it: this is a fault in Corbie", name, f.shape.What)
	}
	return field
}

// Fields starts reading the mapping a field holds, by the shape the field
// gives it. A field that is not written gives nil.
func (f *Fields) Fields(name string) *Fields {
	if f == nil {
		return nil
	}
	field := f.named(name, KindFields)
	v, ok := f.m[name]
	f.taken[name] = true
	if !ok || field == nil {
		return nil
	}
	return f.p.Fields(f.at(name), v, field.Holds())
}

// Of gives the shape of the mappings a field holds: of each named thing,
// or of a mapping written where a shorter form could be.
func (f *Fields) Of(name string) *Shape {
	if f == nil {
		return nil
	}
	field := f.named(name)
	if field == nil {
		return nil
	}
	if field.Holds() == nil {
		f.p.Problem(f.at(name), "Corbie reads mappings in the field %q here, and its own account of %s gives them no shape: this is a fault in Corbie", name, f.shape.What)
	}
	return field.Holds()
}

func (f *Fields) at(name string) string { return placeOf(f.place, name) }

// Place is where in the definition the mapping is.
func (f *Fields) Place() string { return f.place }

// Value takes a field that may hold anything: a value, or a job as it is
// written.
func (f *Fields) Value(name string) (any, bool) {
	return f.take(name, KindValue, KindJob)
}

// take takes a field that the shape gives one of some kinds.
func (f *Fields) take(name string, as ...Kind) (any, bool) {
	if f == nil {
		return nil, false
	}
	f.named(name, as...)
	v, ok := f.m[name]
	f.taken[name] = true
	return v, ok
}

// Refuse reports a field that does not belong here, where it is written,
// with why.
func (f *Fields) Refuse(name, why string) {
	if f == nil {
		return
	}
	if _, ok := f.m[name]; ok {
		f.taken[name] = true
		f.p.Problem(f.at(name), "%s", why)
	}
}

// CallAt reads call:, the location a job or a tool calls. One that is
// empty is refused, and so is a mapping, by the location it holds, which
// is given so that nothing follows from the mistake.
func (f *Fields) CallAt() string {
	v, _ := f.take("call", KindWord)
	switch v := v.(type) {
	case string:
		if v == "" {
			f.p.Problem(f.at("call"), "a call names a location, as call: services/weather")
		}
		return v
	case map[string]any:
		at, _ := v["at"].(string)
		if at == "" {
			f.p.Problem(f.at("call"), "a call is written as its location, as call: services/weather")
			return ""
		}
		f.p.Problem(f.at("call"), "a call is written as its location: call: %s", at)
		return at
	}
	f.p.Problem(f.at("call"), "a call is written as its location, as call: services/weather, and this is %s", describe(v))
	return ""
}

// Has says whether the field is written, without taking it.
func (f *Fields) Has(name string) bool {
	if f == nil {
		return false
	}
	f.named(name)
	_, ok := f.m[name]
	return ok
}

// Text takes a field that is text.
func (f *Fields) Text(name string) string {
	return f.text(name, KindWord, KindText)
}

func (f *Fields) text(name string, as ...Kind) string {
	v, ok := f.take(name, as...)
	if !ok {
		return ""
	}
	switch v := v.(type) {
	case string:
		return v
	case float64, bool:
		return fmt.Sprint(v)
	}
	f.p.Problem(f.at(name), "this should be text, and is %s", describe(v))
	return ""
}

// Cond takes a field that is a condition: exactly one expression, written
// ${…}. It gives the expression's source.
func (f *Fields) Cond(name string) string {
	text := f.text(name, KindWord)
	if text == "" {
		return ""
	}
	src, ok := OneExpr(text)
	if !ok {
		f.p.Problem(f.at(name), "%q: a condition is one expression, written ${…}", text)
	}
	return src
}

// Int takes a field that is a whole number.
func (f *Fields) Int(name string) int {
	v, ok := f.take(name, KindNumber)
	if !ok {
		return 0
	}
	if n, ok := v.(float64); ok && n == math.Trunc(n) {
		return int(n)
	}
	f.p.Problem(f.at(name), "this should be a whole number, and is %s", describe(v))
	return 0
}

// Bool takes a field that is true or false.
func (f *Fields) Bool(name string) bool {
	v, ok := f.take(name, KindFlag)
	if !ok {
		return false
	}
	b, ok := v.(bool)
	if !ok {
		f.p.Problem(f.at(name), "this should be true or false, and is %s", describe(v))
	}
	return b
}

// Duration takes a field that is a length of time.
func (f *Fields) Duration(name string) Duration {
	text := f.text(name, KindDuration)
	if text == "" {
		return 0
	}
	d, err := ParseDuration(text)
	if err != nil {
		f.p.Problem(f.at(name), "%v", err)
	}
	return d
}

// Size takes a field that is a size in bytes, written like 256MB.
func (f *Fields) Size(name string) int64 {
	text := f.text(name, KindSize)
	if text == "" {
		return 0
	}
	units := []struct {
		suffix string
		bytes  int64
	}{{"GB", 1 << 30}, {"MB", 1 << 20}, {"KB", 1 << 10}, {"B", 1}, {"", 1}}
	for _, u := range units {
		if number, ok := strings.CutSuffix(text, u.suffix); ok {
			if n, err := strconv.ParseFloat(strings.TrimSpace(number), 64); err == nil && n >= 0 {
				return int64(n * float64(u.bytes))
			}
		}
	}
	f.p.Problem(f.at(name), "%q is not a size (write it like 256MB)", text)
	return 0
}

// Strings takes a field that is a list of texts.
func (f *Fields) Strings(name string) []string {
	v, ok := f.take(name, KindList)
	if !ok || v == nil {
		return nil
	}
	list, ok := v.([]any)
	if !ok {
		f.p.Problem(f.at(name), "this should be a list, and is %s", describe(v))
		return nil
	}
	var out []string
	for i, item := range list {
		s, ok := item.(string)
		if !ok {
			f.p.Problem(fmt.Sprintf("%s[%d]", f.at(name), i), "this should be text, and is %s", describe(item))
			continue
		}
		out = append(out, s)
	}
	return out
}

// Map takes a field that is a mapping, and gives its names in order.
func (f *Fields) Map(name string) (map[string]any, []string) {
	v, ok := f.take(name, KindNamed, KindTypes)
	if !ok || v == nil {
		return nil, nil
	}
	m, ok := v.(map[string]any)
	if !ok {
		f.p.Problem(f.at(name), "this should be a mapping, and is %s", describe(v))
		return nil, nil
	}
	return m, sortedKeys(m)
}

// Rest gives the fields not yet taken, for a type to read.
func (f *Fields) Rest() map[string]any {
	rest := map[string]any{}
	if f == nil {
		return rest
	}
	for k, v := range f.m {
		if !f.taken[k] {
			rest[k] = v
		}
	}
	return rest
}

// Done reports every field not taken as one that is not known here, with
// the fields the mapping takes.
func (f *Fields) Done() {
	if f == nil {
		return
	}
	for _, k := range sortedKeys(f.m) {
		if !f.taken[k] {
			what, names := f.takes()
			f.p.Problem(f.at(k), "%q is not a field that belongs here: %s takes %s", k, what, strings.Join(names, ", "))
		}
	}
	f.read()
}

// takes gives what the mapping is and the names of the fields it takes, in
// the order a person writes them. A mapping of one sort takes the fields
// that sort holds.
func (f *Fields) takes() (what string, names []string) {
	for _, shape := range []*Shape{f.before, f.shape} {
		if shape != nil {
			for _, field := range shape.Fields {
				names = append(names, field.Name)
			}
		}
	}
	if sort := f.shape.Sort(f.m); sort != "" {
		if held, ok := f.shape.Sorts.Fields[sort]; ok {
			return fmt.Sprintf("%s with %s: %s", f.shape.What, f.shape.Sorts.By, sort),
				slices.DeleteFunc(names, func(name string) bool { return !slices.Contains(held, name) })
		}
	}
	return f.shape.What, names
}

// read reports a field the shape names that the reader never asked for.
// Such a field would be named in a problem and then refused, so it is a
// fault in Corbie, found the first time any definition is read.
func (f *Fields) read() {
	for _, field := range f.shape.Fields {
		if !f.asked[field.Name] {
			f.p.Problem(f.place, "Corbie's own account of %s names a field %q that it does not read: this is a fault in Corbie", f.shape.What, field.Name)
		}
	}
}

func describe(v any) string {
	switch v.(type) {
	case nil:
		return "empty"
	case string:
		return "text"
	case float64:
		return "a number"
	case bool:
		return "true or false"
	case []any:
		return "a list"
	case map[string]any:
		return "a mapping"
	}
	return fmt.Sprintf("%T", v)
}

// readYAML reads a written definition, from a file, into its values: mappings,
// lists, text, numbers, true and false. It gives the top mapping, or
// errEmpty or errNoMapping.
func readYAML(src []byte, file string) (*node, error) {
	n, top, err := nodeYAML(src, file)
	switch {
	case err != nil:
		return nil, err
	case top == nil:
		return nil, errEmpty
	case !n.isMap() || len(n.keys) == 0:
		return nil, errNoMapping
	}
	return n, nil
}

var (
	errEmpty     = errors.New("the definition is empty")
	errNoMapping = errors.New("a definition is a mapping")
)

// nodeYAML reads one YAML document of a file into its values, as a
// definition is read: a date stays the text written. It gives its top node,
// or nothing for an empty document. The YAML reader refuses an alias
// that contains itself, or a document whose aliases make far more than it
// writes, only when it decodes: a tree of nodes holds each alias once. So a
// document with an alias is decoded first. Only then, since decoding compares
// every two names of a mapping. A type that does not fit is no fault here, and
// is said of the values.
func nodeYAML(src []byte, file string) (*node, *yaml.Node, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(src, &doc); err != nil {
		return nil, nil, notYAML(err, src)
	}
	if doc.Kind == 0 || len(doc.Content) == 0 {
		return nil, nil, nil
	}
	top := doc.Content[0]
	if aliased(top) {
		var decoded any
		var wrongType *yaml.TypeError
		if err := top.Decode(&decoded); err != nil && !errors.As(err, &wrongType) {
			return nil, nil, fmt.Errorf("this is not YAML that can be read: %s", oneLine(strings.TrimPrefix(err.Error(), "yaml: ")))
		}
	}
	n, err := fromYAML(top, file)
	return n, top, err
}

// notYAML gives the problem of a file the YAML reader refused, naming the
// line it is on.
func notYAML(err error, src []byte) error {
	text := oneLine(strings.TrimPrefix(err.Error(), "yaml: "))
	// The reader counts lines from 0 for a problem its parser finds, and
	// from 1 for one its scanner finds.
	if at, problem, ok := strings.Cut(text, ": "); ok && parserProblems[problem] {
		if line, err := strconv.Atoi(strings.TrimPrefix(at, "line ")); err == nil && strings.HasPrefix(at, "line ") {
			text = fmt.Sprintf("line %d: %s", line+1, problem)
		}
	}
	if strings.Contains(string(src), "${") {
		text += ` (if a value starts with ${ or holds one beside a colon or a brace, put it in quotes: "${…}")`
	}
	return fmt.Errorf("this is not YAML that can be read: %s", text)
}

// parserProblems are the problems the YAML reader's parser finds, as the
// texts of go.yaml.in/yaml/v3 v3.0.5 give them (parserc.go). A new version
// of the reader is checked against this list.
var parserProblems = map[string]bool{
	"did not find expected node content": true, "did not find expected '-' indicator": true,
	"did not find expected key": true, "did not find expected ',' or ']'": true, "did not find expected ',' or '}'": true,
	"did not find expected <stream-start>": true, "did not find expected <document start>": true,
	"found undefined tag handle": true, "found duplicate %YAML directive": true,
	"found incompatible YAML document": true, "found duplicate %TAG directive": true,
}

// aliased says whether a node is an alias or holds one.
func aliased(n *yaml.Node) bool {
	return n.Kind == yaml.AliasNode || slices.ContainsFunc(n.Content, aliased)
}

// fromYAML turns a YAML node of a file into a value.
func fromYAML(n *yaml.Node, file string) (*node, error) {
	out := &node{file: file, line: n.Line}
	switch n.Kind {
	case yaml.AliasNode:
		return fromYAML(n.Alias, file)
	case yaml.MappingNode:
		out.m = map[string]*node{}
		for i := 0; i+1 < len(n.Content); i += 2 {
			k := n.Content[i]
			if k.Kind != yaml.ScalarNode {
				return nil, fmt.Errorf("line %d: the name of a field is plain text", k.Line)
			}
			if _, dup := out.m[k.Value]; dup {
				return nil, fmt.Errorf("line %d: the field %q is written twice", k.Line, k.Value)
			}
			v, err := fromYAML(n.Content[i+1], file)
			if err != nil {
				return nil, err
			}
			// A field's value is at the line its name is written on, where a
			// mapping or a list below it begins on the next.
			v.line = k.Line
			out.set(k.Value, v)
		}
		return out, nil
	case yaml.SequenceNode:
		out.list, out.items = true, make([]*node, 0, len(n.Content))
		for _, item := range n.Content {
			v, err := fromYAML(item, file)
			if err != nil {
				return nil, err
			}
			out.items = append(out.items, v)
		}
		return out, nil
	case yaml.ScalarNode:
		// A plain value YAML would read as a date stays the text written.
		out.value = n.Value
		switch n.ShortTag() {
		case "!!null":
			out.value = nil
		case "!!bool":
			out.value = n.Value == "true" || n.Value == "True" || n.Value == "TRUE"
		case "!!int", "!!float":
			var f float64
			if err := n.Decode(&f); err == nil {
				out.value = f
			}
		}
		return out, nil
	}
	return nil, fmt.Errorf("line %d: this part of the definition cannot be read", n.Line)
}
