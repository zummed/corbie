package machine

// A ToolSpec is a tool as an agent's entry and a toolkit's tool both write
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
// tool written in place, and notes each as a problem. what is the tool as
// its machine's type knows it: "an entry" or "a tool".
func (p *Parser) OnlyNamed(tf *Fields, place, what string, fields ...string) {
	for _, field := range fields {
		if tf.Has(field) {
			p.Problem(place+"."+field, "%s: belongs to %s with machine: or call:; a tool with job: writes its input, approve and meta in the job", field, what)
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
func (p *Parser) Tool(tf *Fields, place, what string, form ShortForm) ToolSpec {
	p.OnlyNamed(tf, place, what, "input", "approve", "meta")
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
