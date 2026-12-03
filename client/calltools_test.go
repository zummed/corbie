package client_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/zummed/corbie/client"
	"github.com/zummed/corbie/machine"
	llmstandin "github.com/zummed/corbie/plugin/llm/standin"
)

// orders is a tree whose agent has tools that call machines of the tree,
// two of them fixing the project, and a toolkit at a location.
func orders(address string) map[string]string {
	return map[string]string{
		"agents/support.yaml": strings.ReplaceAll(`
			agent: support
			input: { question: any, team: string }
			model: { name: test-model, service: anthropic, address: ADDRESS, secret: TEST_KEY }
			prompt: ${input.question}
			hooks: { check: { before: toolkits/check.js, when: "${job.approve}" } }
			tools:
			  include: toolkits/orders.yaml
			  vm_status: { call: infra/vms/status }
			  kit: { call: kits/orders, input: { team: "${input.team}" } }
		`, "ADDRESS", address),
		"infra/vms/status.yaml": `
			flow: status
			description: The state of every virtual machine.
			stages: { s: { job: ./status.js } }
			output: ${stages.s.output}
		`,
		"infra/vms/status.js": `return "all running"`,
		"toolkits/orders.yaml": `
			read_file: { call: gitlab/files/read, input: { project: group/orders } }
			change_file: { call: gitlab/commits/create, input: { project: "${input.team}" }, approve: true }
		`,
		"toolkits/check.js": `
			const tool = input.job.tool
			const fits = tool.name === "change_file" && tool.args.path === "a.txt" && !("project" in tool.args) && !("toolkit" in tool)
			return { ok: fits, note: "read " + JSON.stringify(tool) }`,
		"kits/orders.yaml": `
			toolkit: orders
			description: Orders and refunds.
			input: { team: string }
			instructions: Refund for ${input.team} only.
			tools:
			  refund:
			    description: Refund an order.
			    args: { order: number }
			    job: { script: ./refund.js, input: { order: "${args.order}", team: "${input.team}" } }
		`,
		"kits/refund.js": `return "refunded " + input.order + " for " + input.team`,
		"gitlab/files/read.yaml": `
			flow: read
			description: Read one file of a project.
			input: { project: string, path: string, ref: "string?" }
			stages: { s: { job: { script: ./given.js, input: "${input}" } } }
			output: ${stages.s.output}
		`,
		"gitlab/files/given.js": `return { given: input }`,
		"gitlab/commits/create.yaml": `
			flow: create
			description: Change one file.
			input: { project: string, path: string, text: string }
			stages: { s: { job: { script: gitlab/files/given.js, input: "${input}" } } }
			output: ${stages.s.output}
		`,
	}
}

// offeredTool gives one tool as a call to the model offered it.
func offeredTool(tools []any, name string) map[string]any {
	for _, tool := range tools {
		if t := tool.(map[string]any); t["name"] == name {
			return t
		}
	}
	return nil
}

// A tool written call: <location> is offered with the description and
// the input of the machine at the location, without the names it fixes. The
// machine is given the fixed input with the model's arguments, and an
// optional argument left out is absent. A call marked approve: true waits for
// the agent's hook, which reads the tool's name and the model's arguments.
// A toolkit at a location is opened and called with no allow: of the agent's.
func Test_agent_tool_calls_a_machine_of_the_tree(t *testing.T) {
	m := newModel(t,
		llmstandin.Reply{Text: "reading", Calls: []llmstandin.ToolCall{
			{ID: "c2", Name: "read_file", Args: `{"path": "a.txt"}`},
			{ID: "c3", Name: "change_file", Args: `{"path": "a.txt", "text": "new"}`},
			{ID: "c5", Name: "vm_status", Args: `{}`},
			{ID: "c6", Name: "open", Args: `{"list": "toolkits", "name": "kit"}`},
		}},
		calls("c7", "kit_refund", `{"order": 7}`),
		says("done"))
	l := local(t, "all")
	setSecret(t, l, "TEST_KEY", "sk-test-key")
	dir := house(t, orders(m.URL))
	submitTree(t, l, dir, "/x")
	id, err := l.Start(ctx, client.Start{At: "/x/agents/support", Input: map[string]any{"question": "q", "team": "group/team"}})
	if err != nil {
		t.Fatal(err)
	}
	if r := wait(t, l, id.Run); r.Status != "done" {
		t.Fatalf("the agent ended %s: %s", r.Status, r.Error)
	}
	if shown := strings.ReplaceAll(jsonOf(m.Calls[0]), `\`, ""); !strings.Contains(shown, `{"description":"Orders and refunds.","name":"kit"}`) {
		t.Errorf("the first turn was shown: %s", shown)
	}
	if shown := lastShown(m.Calls[2]); !strings.Contains(shown, "refunded 7 for group/team") {
		t.Errorf("the toolkit's tool gave: %s", shown)
	}
	read := offeredTool(m.Calls[0].Tools, "read_file")
	want := map[string]any{"type": "object", "properties": map[string]any{"path": map[string]any{"type": "string"}, "ref": map[string]any{"type": "string"}},
		"required": []any{"path"}, "additionalProperties": false}
	if read["description"] != "Read one file of a project." || !reflect.DeepEqual(read["input_schema"], want) {
		t.Fatalf("read_file was offered as %s", jsonOf(read))
	}
	status := offeredTool(m.Calls[0].Tools, "vm_status")
	if !reflect.DeepEqual(status["input_schema"], map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false}) {
		t.Fatalf("vm_status was offered as %s", jsonOf(status))
	}
	shown := lastShown(m.Calls[1])
	if !strings.Contains(shown, "Refund for group/team only.") {
		t.Errorf("the open gave: %s", shown)
	}
	if !strings.Contains(shown, `"content":"all running"`) {
		t.Errorf("vm_status gave: %s", shown)
	}
	if !strings.Contains(shown, `{\"given\":{\"path\":\"a.txt\",\"project\":\"group/orders\"}}`) {
		t.Errorf("read_file gave: %s", shown)
	}
	if !strings.Contains(shown, `{\"given\":{\"path\":\"a.txt\",\"project\":\"group/team\",\"text\":\"new\"}}`) || strings.Contains(shown, "denied") {
		t.Errorf("change_file gave: %s", shown)
	}
}

// A tool that calls a machine takes only the names the machine's input
// gives and the tool does not fix: the model giving a fixed name, or any
// other, does not fit, and runs nothing.
func Test_agent_call_tool_arguments_are_closed(t *testing.T) {
	m := newModel(t,
		llmstandin.Reply{Text: "reading", Calls: []llmstandin.ToolCall{
			{ID: "c2", Name: "read_file", Args: `{"path": "a.txt", "project": "group/secret"}`},
			{ID: "c3", Name: "read_file", Args: `{"path": "a.txt", "branch": "main"}`},
		}},
		says("done"))
	l := local(t, "all")
	setSecret(t, l, "TEST_KEY", "sk-test-key")
	submitTree(t, l, house(t, orders(m.URL)), "/x")
	id, err := l.Start(ctx, client.Start{At: "/x/agents/support", Input: map[string]any{"question": "q", "team": "t"}})
	if err != nil {
		t.Fatal(err)
	}
	if r := wait(t, l, id.Run); r.Status != "done" {
		t.Fatalf("the agent ended %s: %s", r.Status, r.Error)
	}
	shown := lastShown(m.Calls[1])
	if strings.Count(shown, "the arguments do not fit the tool") != 2 || strings.Contains(shown, "given") {
		t.Fatalf("the calls were answered: %s", shown)
	}
}

// A tool that calls an agent is shown what that agent replied.
func Test_agent_tool_calls_an_agent(t *testing.T) {
	m := newModel(t, calls("c1", "helper", `{"question": "how?"}`), says("like this"), says("done"))
	files := orders(m.URL)
	files["agents/support.yaml"] = strings.Replace(files["agents/support.yaml"], "tools:\n", "tools:\n\t\t\t  helper: { call: agents/helper }\n", 1)
	files["agents/helper.yaml"] = strings.ReplaceAll(`
		agent: helper
		description: Answer a question.
		input: { question: string }
		model: { name: test-model, service: anthropic, address: ADDRESS, secret: TEST_KEY }
		prompt: ${input.question}
	`, "ADDRESS", m.URL)
	l := local(t, "all")
	setSecret(t, l, "TEST_KEY", "sk-test-key")
	dir := house(t, files)
	tree, err := client.ReadTree(dir, "/x")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range tree.Machines {
		if m.Problem != nil {
			t.Fatalf("%s: %v", m.Path, m.Problem)
		}
	}
	submitTree(t, l, dir, "/x")
	id, err := l.Start(ctx, client.Start{At: "/x/agents/support", Input: map[string]any{"question": "q", "team": "t"}})
	if err != nil {
		t.Fatal(err)
	}
	if r := wait(t, l, id.Run); r.Status != "done" {
		t.Fatalf("the agent ended %s: %s", r.Status, r.Error)
	}
	if shown := lastShown(m.Calls[2]); !strings.Contains(shown, `"content":"like this"`) || strings.Contains(shown, "conversation") {
		t.Fatalf("the helper was shown as: %s", shown)
	}
}

// A blob in the called machine's input is an argument the model gives as
// the name it was shown.
func TestAgentCallToolTakesABlobByItsName(t *testing.T) {
	files := orders("http://127.0.0.1:1")
	files["gitlab/files/read.yaml"] = strings.Replace(files["gitlab/files/read.yaml"], `ref: "string?"`, "attached: blob", 1)
	tree, err := client.ReadTree(house(t, files), "/x")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range tree.Machines {
		if m.Problem != nil {
			t.Fatalf("%s: %v", m.Path, m.Problem)
		}
		if m.Path != "agents/support.yaml" {
			continue
		}
		var body struct {
			Tools map[string]struct {
				Args map[string]any `json:"args"`
			} `json:"tools"`
		}
		if err := json.Unmarshal(m.Draft.Definition.Body, &body); err != nil {
			t.Fatal(err)
		}
		args := body.Tools["read_file"].Args["properties"].(map[string]any)
		if !reflect.DeepEqual(args["attached"], map[string]any{"type": "string", "format": "blob"}) {
			t.Fatalf("the blob is an argument %v", args["attached"])
		}
	}
}

// What a tool that calls a machine names is checked as the tree is read,
// and a file with any of these problems is not submitted.
func Test_agent_call_tool_is_refused(t *testing.T) {
	cases := []struct {
		name, tool, want string
		files            map[string]string
	}{
		{"no machine", "{ call: nowhere }", "tools.t.call: there is no machine at nowhere: the tree has no file nowhere.yaml", nil},
		{"a file with no type", "{ call: toolkits/orders }", "tools.t.call: there is no machine at toolkits/orders: toolkits/orders.yaml names no type", nil},
		{"a file under a dot directory", "{ call: .packs/read }", "tools.t.call: there is no machine at .packs/read: .packs/read.yaml is under a directory whose name starts with .",
			map[string]string{".packs/read.yaml": "flow: read\ndescription: Read.\nstages: { s: { job: gitlab/files/given.js } }\n"}},
		{"a test file", "{ call: checks/read.test }", "tools.t.call: there is no machine at checks/read.test: checks/read.test.yaml is a test file",
			map[string]string{"checks/read.test.yaml": "flow: read\ndescription: Read.\nstages: { s: { job: gitlab/files/given.js } }\n"}},
		{"a file whose include is missing", "{ call: lost }", "tools.t.call: the machine at lost cannot be read: lost.yaml has problems of its own",
			map[string]string{"lost.yaml": "include: shared/missing.yaml\n"}},
		{"no description", "{ call: plain }", "tools.t.call: the machine at plain has no description:",
			map[string]string{"plain.yaml": "flow: plain\nstages: { s: { job: gitlab/files/given.js } }\n"}},
		{"a fixed name not in the input", "{ call: gitlab/files/read, input: { branch: main } }", `tools.t.input.branch: the machine at gitlab/files/read takes no input named "branch"`, nil},
		{"job beside call", "{ call: gitlab/files/read, job: ./x.js }", "tools.t.job: a tool or toolkit with machine: or call: has no job: the description and arguments come from the machine it names", nil},
		{"args beside call", "{ call: gitlab/files/read, args: { a: string } }", "tools.t.args: a tool or toolkit with machine: or call: has no args:", nil},
		{"description beside call", "{ call: gitlab/files/read, description: Read }", "tools.t.description: a tool or toolkit with machine: or call: has no description:", nil},
		{"a singleton", "{ call: always }", "tools.t.call: the machine at always is singleton: call: names a transient location only",
			map[string]string{"always.yaml": "statechart: always\ndescription: Always.\nlifetime: singleton\ninitial: a\nstates: { a: {} }\n"}},
		{"an expression", `{ call: "${input.where}" }`, "tools.t.call: \"${input.where}\": the location is written out", nil},
		{"input without call", `{ description: D, args: {}, job: gitlab/files/given.js, input: { a: 1 } }`, "tools.t.input: input: belongs to a tool or toolkit with machine: or call:", nil},
		{"approve without call", `{ description: D, args: {}, job: gitlab/files/given.js, approve: true }`, "tools.t.approve: approve: belongs to a tool or toolkit with machine: or call:", nil},
		{"an input written with allOf", "{ call: anyof }", "tools.t.call: the input of the machine at anyof is written with allOf",
			map[string]string{"anyof.yaml": "flow: anyof\ndescription: A.\ninput: { type: object, allOf: [{ required: [a] }] }\nstages: { s: { job: gitlab/files/given.js } }\n"}},
	}
	for _, c := range cases {
		files := orders("http://127.0.0.1:1")
		for name, text := range c.files {
			files[name] = text
		}
		files["agents/support.yaml"] = strings.Replace(files["agents/support.yaml"], "tools:\n", "tools:\n\t\t\t  t: "+c.tool+"\n", 1)
		tree, err := client.ReadTree(house(t, files), "/x")
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range tree.Machines {
			if m.Path == "agents/support.yaml" && (m.Problem == nil || !strings.Contains(m.Problem.Error(), c.want)) {
				t.Errorf("%s: %v", c.name, m.Problem)
			}
		}
	}
}

// A tool that calls a location in the same tree is read with its tree: it
// is refused in a machine made while running, and in a file read alone. One
// that calls a location in full is refused in a machine made while running,
// is read alone, and corbie test names its location where the tree has no
// machine there.
func Test_agent_call_tool_needs_its_tree(t *testing.T) {
	for _, at := range []string{"gitlab/files/read", "/netops/tools/show"} {
		support := dedent(orders("http://127.0.0.1:1")["agents/support.yaml"])
		support = support[:strings.Index(support, "tools:\n")] + "tools:\n  t: { call: " + at + " }\n"
		if _, err := machine.ParseMade([]byte(support), machine.Given(nil)); err == nil || !strings.Contains(err.Error(), "tools.t.call: a machine made while running has no tree, and calls no location") {
			t.Errorf("made while running, calling %s: %v", at, err)
		}
	}
	files := orders("http://127.0.0.1:1")
	files["agents/support.yaml"] = strings.Replace(files["agents/support.yaml"], "tools:\n",
		"tools:\n\t\t\t  show: { call: /netops/tools/show }\n\t\t\t  here: { call: /x/nothing/here }\n", 1)
	dir := house(t, files)
	alone, err := client.ReadFile(dir, "agents/support.yaml", "/alone", client.ScriptJob{})
	if err != nil {
		t.Fatal(err)
	}
	if err := alone.Machines[0].Problem; err == nil || !strings.Contains(err.Error(), "toolkits/orders.yaml:1: tools.read_file.call: the machine at gitlab/files/read is read from the tree this file is in: give the tree's directory, as in corbie test <file> --in <dir>") ||
		strings.Contains(err.Error(), "tools.show") || strings.Contains(err.Error(), "tools.here") {
		t.Errorf("read alone: %v", err)
	}
	tree, err := client.ReadTree(dir, "/x")
	if err != nil {
		t.Fatal(err)
	}
	if _, empty := tree.Unsent(); !reflect.DeepEqual(empty, map[string][]string{"/x/nothing/here": {"agents/support.yaml tools.here.call"}}) {
		t.Errorf("corbie test names %v", empty)
	}
}
