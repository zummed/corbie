package machine

import "maps"

// A ToolSpec is a tool as an agent's tools: and a toolkit's both write
// it: in place, with a description, arguments and a job, or by the machine
// it names, whose description and input give them.
type ToolSpec struct {
	Description string         `json:"description,omitzero"`
	Args        map[string]any `json:"args,omitzero"`
	Job         *JobSpec       `json:"job"`
	// Machine is the file of the machine the tool names, and Call its
	// location. Job runs it with the input the tool fixes.
	Machine string `json:"machine,omitzero"`
	Call    string `json:"call,omitzero"`
}

// Named says the tool names a machine, by its file or its location.
func (t *ToolSpec) Named() bool { return t.Machine != "" || t.Call != "" }

// OnlyNamed reads fields that belong to a tool that names a machine, in a
// tool written in place, and notes each as a problem.
func (p *Parser) OnlyNamed(tf *Fields, place string, fields ...string) {
	for _, field := range fields {
		if tf.Has(field) {
			p.Problem(place+"."+field, "%s: belongs to a tool or toolkit with machine: or call:; a tool with job: writes its input, approve and meta in the job", field)
		}
		// Each is read as its own kind, so that the reader's account of a
		// tool's fields holds.
		if field == "approve" || field == "open" {
			tf.Bool(field)
		} else {
			tf.Value(field)
		}
	}
}

// Tool reads a tool written in place: its description, its arguments in the
// short form of the place, and its job.
func (p *Parser) Tool(tf *Fields, place string, form ShortForm) ToolSpec {
	p.OnlyNamed(tf, place, "input", "approve", "meta")
	tool := ToolSpec{Description: tf.Text("description")}
	args, _ := tf.Map("args")
	tool.Args = p.Args(place+".args", form, args)
	if job, ok := tf.Value("job"); ok {
		tool.Job = p.Job(place+".job", job)
	}
	return tool
}

// Args gives a tool's arguments in full form, and notes what is wrong with
// them as written.
func (p *Parser) Args(place string, form ShortForm, shape map[string]any) map[string]any {
	out, err := form.Full(shape)
	if err != nil {
		p.Problem(place, "%v", err)
		return shape
	}
	return out
}

// Tool reports what is wrong with a tool in full form, at its place.
func (c *Checker) Tool(place string, tool *ToolSpec) {
	if tool == nil || tool.Job == nil {
		c.Problem(place, "a tool needs a job")
		return
	}
	if tool.Named() {
		// What the machine gives was checked as it was read. One that could
		// not be read has its problem, and one at a location in full is
		// read when the run starts.
		if tool.Args != nil {
			if _, err := CompileShape(tool.Args); err != nil {
				c.Problem(place, "%v", err)
			}
		}
		c.Job(place, tool.Job, "input")
		return
	}
	if tool.Description == "" {
		c.Problem(place+".description", "a tool says what it is for, for the model to choose by")
	} else if HasExpr(tool.Description) {
		c.Problem(place+".description", "a description is plain text, with no expression")
	}
	if _, err := CompileShape(tool.Args); err != nil {
		c.Problem(place+".args", "%v", err)
	}
	c.Job(place+".job", tool.Job, "args", "input")
	// A job that reads an argument the shape does not name would always
	// find it missing: the model is never told of it, whatever else the
	// shape allows.
	properties, _ := tool.Args["properties"].(map[string]any)
	for _, read := range ReadsIn(append([]any{tool.Job.Input}, tool.Job.Addressed()...), "args") {
		if _, named := properties[read.Name]; !named {
			c.Problem(place+".job", "it reads \"args.%s\", which the tool's args do not name", read.Name)
		}
	}
}

// NamedTool reads a tool written with machine: or call:, and the machine
// it names. Nothing else of a tool is written for it: its job runs the
// machine with the input the tool fixes, and one written call: holds send:
// for the location. The machine is nil where it cannot be read, and for a
// location in full, which the run reads as it starts.
func (p *Parser) NamedTool(tf *Fields, place string) (ToolSpec, *Definition) {
	for _, field := range []string{"description", "args", "job"} {
		if tf.Has(field) {
			p.Problem(place+"."+field, "a tool or toolkit with machine: or call: has no %s: the description and arguments come from the machine it names", field)
		}
	}
	tf.Text("description")
	tf.Map("args")
	tf.Value("job")
	var tool ToolSpec
	var target *Definition
	tool.Job, tool.Machine, tool.Call, target = p.Named(tf, place)
	return tool, target
}

// Where gives the place of a tool's machine: or call:, under the tool's,
// and the words that name its machine, as "the machine at gitlab/files/read".
func (t *ToolSpec) Where() (at, the string) {
	if t.Call != "" {
		return ".call", "the machine at " + t.Call
	}
	return ".machine", "the machine " + t.Machine
}

// Read gives a tool that names a machine its description and arguments
// from what is read of that machine, and says what is wrong. Its arguments
// are the machine's input without the names the tool fixes, and no other
// name.
func (t *ToolSpec) Read(m Recorded) []Wrong {
	at, the := t.Where()
	if m.Refused != "" {
		return []Wrong{{At: at, Text: m.Refused}}
	}
	t.Description = m.Description
	out := m.Named(at, the, t.Call != "")
	fixed, _ := t.Job.Input.(map[string]any)
	args, more := m.Args(at, the, fixed)
	t.Args = args
	return append(out, more...)
}

// Start gives the job a call of the tool starts, named name, with the
// arguments the call gives, which fit the tool's. A tool written in place
// fills its job with args in the scope. A tool that names a machine gives
// the machine the arguments as they were given, with the input the tool
// fixes over them. place is the tool's place.
func (t *ToolSpec) Start(eval *Evaluator, scope Scope, place, name string, args map[string]any) (*Job, error) {
	if !t.Named() {
		scope = maps.Clone(scope)
		scope["args"] = args
		return t.Job.Fill(eval, scope, place+".job", name)
	}
	job, err := t.Job.Fill(eval, scope, place, name)
	if err != nil {
		return nil, err
	}
	input := maps.Clone(args)
	if input == nil {
		input = map[string]any{}
	}
	fixed, _ := job.Input.(map[string]any)
	maps.Copy(input, fixed)
	job.Input = input
	return job, nil
}
