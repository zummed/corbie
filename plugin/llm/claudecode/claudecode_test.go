package claudecode_test

import (
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zummed/corbie/plugin"
	"github.com/zummed/corbie/plugin/plugintest"

	_ "github.com/zummed/corbie/plugin/llm/claudecode"
)

// home gives a job's channel that gives the runner's HOME.
func home() *plugintest.Channel {
	return &plugintest.Channel{Variables: map[string]string{"HOME": os.Getenv("HOME")}}
}

// ask calls the model through a program named claude that reads what it
// is sent and prints the lines it is given.
func ask(t *testing.T, lines ...string) map[string]any {
	t.Helper()
	return asking(t, false, lines...)
}

// asking is ask, with a program that, when hangs is true, does not end after
// printing its lines until it is stopped.
func asking(t *testing.T, hangs bool, lines ...string) map[string]any {
	t.Helper()
	dir := program(t, hangs, lines...)
	job := plugintest.Job(t, "exec:claude", "env:HOME")
	job.Channel = home()
	return chatting(t, job, dir)
}

// program gives a directory with a program named claude that reads what
// it is sent and prints the lines it is given. When hangs is true, it does
// not end after printing its lines until it is stopped.
func program(t *testing.T, hangs bool, lines ...string) string {
	t.Helper()
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("no shell on this machine")
	}
	dir := t.TempDir()
	script := "#!/bin/sh\nhead -n 1 > /dev/null\ncat \"$(dirname \"$0\")/reply\"\n"
	if hangs {
		script += "exec sleep 60\n"
	}
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "reply"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// chatting calls the model, for the job, through the program named claude
// in dir.
func chatting(t *testing.T, job *plugin.Job, dir string) map[string]any {
	t.Helper()
	job.SearchPath = dir + ":/usr/bin:/bin"
	module, _ := plugin.Find("llm")
	out, err := module.Calls["chat"].Scripted(job, "llm", "chat", []any{map[string]any{"role": "user", "content": "Say hello."}},
		plugin.Options{"service": "claude-code", "model": "sonnet",
			"tools": []any{map[string]any{"name": "look", "description": "Look at a thing", "args": map[string]any{"type": "object", "properties": map[string]any{"at": map[string]any{"type": "string"}}}}}})
	if err != nil {
		t.Fatal(err)
	}
	return out.(map[string]any)
}

// arriving is a piece of the program's answer as it is written.
func arriving(part string) string {
	data, _ := json.Marshal(part)
	return fmt.Sprintf(`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":%s}}}`, data)
}

const starts = `{"type":"stream_event","event":{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","name":"StructuredOutput"}}}`

// Why the model stopped is passed on from the program as it is from a
// service on the web: a reply that finished, one that asked for tools, and
// one that ran out of room each say which they were.
func TestProgramSaysWhyTheModelStopped(t *testing.T) {
	finished := ask(t, starts, arriving(`{"text":"Hello."}`),
		`{"type":"assistant","message":{"role":"assistant","content":[],"stop_reason":null}}`,
		`{"type":"result","subtype":"success","is_error":false,"result":"","stop_reason":"end_turn","structured_output":{"text":"Hello."},"usage":{"input_tokens":10,"output_tokens":5}}`)
	if finished["stop"] != "end" || finished["text"] != "Hello." {
		t.Errorf("a reply that finished gave %v", finished)
	}
	tools := ask(t, event(`{"type":"message_start","message":{"usage":{}}}`),
		event(`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","name":"mcp__corbie__look"}}`),
		event(`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"at\":\"door\"}"}}`),
		event(`{"type":"message_stop"}`))
	if calls, _ := tools["calls"].([]any); tools["stop"] != "tools" || len(calls) != 1 {
		t.Errorf("a reply that asked for a tool gave %v", tools)
	}
	// Out of room, as the result says it: the same text as the finished
	// reply, and told apart from it.
	cut := ask(t, starts, arriving(`{"text":"Hello."}`),
		`{"type":"result","subtype":"success","is_error":false,"result":"","stop_reason":"max_tokens","structured_output":{"text":"Hello."},"usage":{"input_tokens":10,"output_tokens":5}}`)
	if calls, _ := cut["calls"].([]any); cut["stop"] != "length" || cut["text"] != "Hello." || len(calls) != 0 {
		t.Errorf("a reply that ran out of room gave %v", cut)
	}
	// Out of room in the middle of the answer, as the model's last message
	// says it: the program has no whole answer, and what arrived of it is
	// given.
	half := ask(t, starts, arriving(`{"text":"Hello th`),
		`{"type":"assistant","message":{"role":"assistant","content":[],"stop_reason":"max_tokens"}}`,
		`{"type":"result","subtype":"error_during_execution","is_error":true,"result":"","usage":{"input_tokens":10,"output_tokens":5}}`)
	if half["stop"] != "length" || half["text"] != "Hello th" {
		t.Errorf("a reply cut off in the middle of its answer gave %v", half)
	}
}

// A key signs the program in under the name the program reads that kind of
// key from: a subscription's token under one, a key of the API under the
// other. The runner's own sign-in is not given beside it.
func TestProgramIsGivenItsKeyAsTheKindItIs(t *testing.T) {
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("no shell on this machine")
	}
	for value, name := range map[string]string{
		"sk-ant-oat01-stand1n-token": "CLAUDE_CODE_OAUTH_TOKEN",
		"sk-ant-api03-stand1n-key":   "ANTHROPIC_API_KEY",
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "claude"), []byte("#!/bin/sh\nhead -n 1 > /dev/null\nhere=$(dirname \"$0\")\nenv | cut -d= -f1 > \"$here/given\"\ncat \"$here/reply\"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "reply"), []byte(`{"type":"result","subtype":"success","is_error":false,"result":"","stop_reason":"end_turn","structured_output":{"text":"Hello."},"usage":{"input_tokens":10,"output_tokens":5}}`+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		job := plugintest.Job(t, "exec:claude", "secret:K@exec:claude")
		job.SearchPath = dir + ":/usr/bin:/bin"
		job.Channel = home()
		job.Secrets = map[string]string{"K": value}
		module, _ := plugin.Find("llm")
		if _, err := module.Calls["chat"].Scripted(job, "llm", "chat", []any{map[string]any{"role": "user", "content": "Say hello."}},
			plugin.Options{"service": "claude-code", "model": "sonnet", "key": plugin.NewSecret("K")}); err != nil {
			t.Fatal(err)
		}
		given, _ := os.ReadFile(filepath.Join(dir, "given"))
		names := strings.Fields(string(given))
		for _, other := range []string{"CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_API_KEY", "HOME"} {
			if has := slices.Contains(names, other); has != (other == name) {
				t.Errorf("with a key that goes under %s, the program was given %s: %v", name, other, has)
			}
		}
	}
}

// The system text reaches the program in a file, and is not on its command
// line, and no tool is described in it or on the command line.
func TestProgramReadsItsSystemTextFromAFile(t *testing.T) {
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("no shell on this machine")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(`#!/bin/sh
head -n 1 > /dev/null
here=$(dirname "$0")
printf '%s\n' "$@" > "$here/args"
while [ $# -gt 0 ]; do
  if [ "$1" = --system-prompt-file ]; then cat "$2" > "$here/system"; fi
  shift
done
cat "$here/reply"
`), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "reply"), []byte(`{"type":"result","subtype":"success","is_error":false,"result":"","stop_reason":"end_turn","structured_output":{"text":"Hello."},"usage":{"input_tokens":10,"output_tokens":5}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	job := plugintest.Job(t, "exec:claude", "env:HOME")
	job.SearchPath = dir + ":/usr/bin:/bin"
	job.Channel = home()
	module, _ := plugin.Find("llm")
	if _, err := module.Calls["chat"].Scripted(job, "llm", "chat", []any{map[string]any{"role": "user", "content": "Say hello."}},
		plugin.Options{"service": "claude-code", "model": "sonnet", "system": "You keep the house.",
			"tools": []any{map[string]any{"name": "look", "description": "Look at a thing", "args": map[string]any{"type": "object", "properties": map[string]any{"at": map[string]any{"type": "string"}}}}}}); err != nil {
		t.Fatal(err)
	}
	args, _ := os.ReadFile(filepath.Join(dir, "args"))
	system, _ := os.ReadFile(filepath.Join(dir, "system"))
	if string(system) != "You keep the house." {
		t.Errorf("the program's system text was %q", system)
	}
	if strings.Contains(string(args), "You keep the house.") || strings.Contains(string(args), "Look at a thing") {
		t.Errorf("the system text was on the command line: %q", args)
	}
}

// A shape of answer that names parts of itself by $ref is held whole: its
// $defs are where #/$defs/… points in what the program answers in.
func TestProgramAnswersInAShapeWithItsDefs(t *testing.T) {
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("no shell on this machine")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(`#!/bin/sh
head -n 1 > /dev/null
here=$(dirname "$0")
while [ $# -gt 0 ]; do
  if [ "$1" = --json-schema ]; then printf '%s' "$2" > "$here/schema"; fi
  shift
done
cat "$here/reply"
`), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "reply"), []byte(`{"type":"result","subtype":"success","is_error":false,"result":"","stop_reason":"end_turn","structured_output":{"text":"","answer":{"who":{"name":"Sam"}}},"usage":{"input_tokens":10,"output_tokens":5}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	job := plugintest.Job(t, "exec:claude", "env:HOME")
	job.SearchPath = dir + ":/usr/bin:/bin"
	job.Channel = home()
	module, _ := plugin.Find("llm")
	shape := map[string]any{"type": "object", "$defs": map[string]any{"person": map[string]any{"type": "object", "properties": map[string]any{"name": map[string]any{"type": "string"}}}},
		"properties": map[string]any{"who": map[string]any{"$ref": "#/$defs/person"}}}
	if _, err := module.Calls["chat"].Scripted(job, "llm", "chat", []any{map[string]any{"role": "user", "content": "Who is it?"}},
		plugin.Options{"service": "claude-code", "model": "sonnet", "shape": shape}); err != nil {
		t.Fatal(err)
	}
	var schema map[string]any
	data, _ := os.ReadFile(filepath.Join(dir, "schema"))
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatalf("the program was given %q: %v", data, err)
	}
	defs, _ := schema["$defs"].(map[string]any)
	if _, ok := defs["person"]; !ok {
		t.Fatalf("the program answers in %s", data)
	}
}

// The offered tools are given to the program as its tools, each with its
// name, its description and the shape of its arguments, a $ref with them,
// when the program asks for them over its output.
func TestProgramIsGivenEachToolWithItsArguments(t *testing.T) {
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("no shell on this machine")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(`#!/bin/sh
here=$(dirname "$0")
printf '%s\n' "$@" > "$here/args"
head -n 1 > /dev/null
echo '{"type":"control_request","request_id":"r1","request":{"subtype":"mcp_message","server_name":"corbie","message":{"jsonrpc":"2.0","id":7,"method":"tools/list"}}}'
head -n 1 > "$here/tools"
echo '{"type":"control_request","request_id":"r2","request":{"subtype":"mcp_message","server_name":"corbie","message":{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"look"}}}}'
head -n 1 > "$here/called"
echo '{"type":"control_request","request_id":"r3","request":{"subtype":"can_use_tool"}}'
head -n 1 > "$here/other"
cat "$here/reply"
`), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "reply"), []byte(`{"type":"result","subtype":"success","is_error":false,"result":"","stop_reason":"end_turn","structured_output":{"text":"Hello."},"usage":{"input_tokens":10,"output_tokens":5}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	job := plugintest.Job(t, "exec:claude", "env:HOME")
	job.SearchPath = dir + ":/usr/bin:/bin"
	job.Channel = home()
	module, _ := plugin.Find("llm")
	tools := []any{
		map[string]any{"name": "look", "description": "Look at a thing", "args": map[string]any{"type": "object",
			"properties": map[string]any{"wide": map[string]any{"type": "boolean"}}}},
		map[string]any{"name": "go", "description": "Go to a place", "args": map[string]any{"type": "object",
			"$defs":      map[string]any{"place": map[string]any{"type": "string"}},
			"properties": map[string]any{"at": map[string]any{"$ref": "#/$defs/place"}}}}}
	if _, err := module.Calls["chat"].Scripted(job, "llm", "chat", []any{map[string]any{"role": "user", "content": "Hello"}},
		plugin.Options{"service": "claude-code", "model": "sonnet", "tools": tools}); err != nil {
		t.Fatal(err)
	}
	if args, _ := os.ReadFile(filepath.Join(dir, "args")); !strings.Contains(string(args), "--mcp-config\n"+`{"mcpServers":{"corbie":{"name":"corbie","type":"sdk"}}}`+"\n") {
		t.Fatalf("the program was started with %s", args)
	}
	var listed struct {
		Type     string
		Response struct {
			Subtype   string
			RequestID string `json:"request_id"`
			Error     string
			Response  struct {
				Answer struct {
					ID     int
					Result struct {
						IsError bool `json:"isError"`
						Tools   []struct {
							Name, Description string
							InputSchema       map[string]any `json:"inputSchema"`
						}
					}
				} `json:"mcp_response"`
			}
		}
	}
	data, _ := os.ReadFile(filepath.Join(dir, "tools"))
	if err := json.Unmarshal(data, &listed, json.MatchCaseInsensitiveNames(true)); err != nil {
		t.Fatalf("the program was answered %q: %v", data, err)
	}
	given := listed.Response.Response.Answer
	if listed.Type != "control_response" || listed.Response.Subtype != "success" || listed.Response.RequestID != "r1" || given.ID != 7 || len(given.Result.Tools) != 2 {
		t.Fatalf("the program was answered %s", data)
	}
	look, goes := given.Result.Tools[0], given.Result.Tools[1]
	if wide, _ := look.InputSchema["properties"].(map[string]any)["wide"].(map[string]any); look.Name != "look" || look.Description != "Look at a thing" || wide["type"] != "boolean" {
		t.Errorf("look is given as %v", look)
	}
	if at, _ := goes.InputSchema["properties"].(map[string]any)["at"].(map[string]any); goes.Name != "go" || at["$ref"] != "#/$defs/place" || goes.InputSchema["$defs"] == nil {
		t.Errorf("go, whose arguments hold a $ref, is given as %v", goes)
	}
	// The program runs no offered tool: a call that comes to Corbie is
	// answered as an error, and so is anything else the program asks.
	data, _ = os.ReadFile(filepath.Join(dir, "called"))
	if err := json.Unmarshal(data, &listed, json.MatchCaseInsensitiveNames(true)); err != nil || !listed.Response.Response.Answer.Result.IsError {
		t.Errorf("a call of a tool was answered %s: %v", data, err)
	}
	data, _ = os.ReadFile(filepath.Join(dir, "other"))
	if err := json.Unmarshal(data, &listed, json.MatchCaseInsensitiveNames(true)); err != nil || listed.Response.Subtype != "error" || listed.Response.RequestID != "r3" {
		t.Errorf("another request was answered %s: %v", data, err)
	}
}

// The program reads its input until that ends, and Corbie ends it once the
// program has written its result: the call does not wait for its time limit.
func TestProgramIsSentNoMoreAfterItsResult(t *testing.T) {
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("no shell on this machine")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte("#!/bin/sh\nhead -n 1 > /dev/null\ncat \"$(dirname \"$0\")/reply\"\ncat > /dev/null\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "reply"), []byte(`{"type":"result","subtype":"success","is_error":false,"result":"","stop_reason":"end_turn","structured_output":{"text":"Hello."},"usage":{"input_tokens":10,"output_tokens":5}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	job := plugintest.Job(t, "exec:claude", "env:HOME")
	job.SearchPath = dir + ":/usr/bin:/bin"
	job.Channel = home()
	module, _ := plugin.Find("llm")
	began := time.Now()
	out, err := module.Calls["chat"].Scripted(job, "llm", "chat", []any{map[string]any{"role": "user", "content": "Say hello."}},
		plugin.Options{"service": "claude-code", "model": "sonnet"})
	if err != nil || out.(map[string]any)["text"] != "Hello." || time.Since(began) > 10*time.Second {
		t.Fatalf("the call gave %v, %v after %s", out, err, time.Since(began))
	}
}

// event is one stream event the program prints.
func event(data string) string { return `{"type":"stream_event","event":` + data + `}` }

func Test_model_program_direct_call_is_the_call(t *testing.T) {
	// The model calls the offered tool look twice, after a few words. The
	// program would then refuse the calls and go on; what it printed after
	// is not the reply.
	message := []string{
		event(`{"type":"message_start","message":{"usage":{"input_tokens":90,"cache_read_input_tokens":10,"output_tokens":1}}}`),
		event(`{"type":"content_block_start","index":0,"content_block":{"type":"text"}}`),
		event(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Looking."}}`),
		event(`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","name":"mcp__corbie__look"}}`),
		event(`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"at\":"}}`),
		event(`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"\"door\"}"}}`),
		event(`{"type":"content_block_start","index":2,"content_block":{"type":"tool_use","name":"mcp__corbie__look"}}`),
		event(`{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"at\":\"window\"}"}}`),
		event(`{"type":"message_delta","usage":{"output_tokens":20}}`),
		event(`{"type":"message_stop"}`),
	}
	after := []string{starts, arriving(`{"text":"My tools are broken."}`),
		`{"type":"result","subtype":"success","is_error":false,"result":"","stop_reason":"end_turn","structured_output":{"text":"My tools are broken."},"usage":{"input_tokens":300,"output_tokens":40}}`}
	// The program does not end by itself, and is stopped once the message
	// has ended.
	began := time.Now()
	got := asking(t, true, append(message, after...)...)
	if took := time.Since(began); took > 10*time.Second {
		t.Errorf("the program was not stopped: the call took %s", took)
	}
	calls, _ := got["calls"].([]any)
	if got["stop"] != "tools" || got["text"] != "Looking." || len(calls) != 2 {
		t.Fatalf("direct calls gave %v", got)
	}
	for i, at := range []string{"door", "window"} {
		call := calls[i].(map[string]any)
		if call["name"] != "look" || call["args"].(map[string]any)["at"] != at || !strings.HasPrefix(call["id"].(string), "call_") {
			t.Errorf("call %d is %v", i, call)
		}
	}
	used, _ := json.Marshal(got["usage"])
	var counted map[string]float64
	if json.Unmarshal(used, &counted) != nil || len(counted) != 3 || counted["input"] != 100 || counted["output"] != 20 || counted["cached"] != 10 {
		t.Errorf("the usage is %s", used)
	}

	// A direct call cut off in the middle is not the model's request: the
	// program goes on, and its answer is the reply.
	cut := append(slices.Clone(message[:4]), event(`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"at\":"}}`),
		event(`{"type":"message_stop"}`))
	got = ask(t, append(cut, after...)...)
	if calls, _ := got["calls"].([]any); got["text"] != "My tools are broken." || len(calls) != 0 {
		t.Errorf("a cut-off direct call gave %v", got)
	}

	// A message that holds the answer as well is finished by the program, and
	// its answer is the reply.
	both := append(slices.Clone(message[:8]), event(`{"type":"content_block_start","index":3,"content_block":{"type":"tool_use","name":"StructuredOutput"}}`),
		event(`{"type":"message_stop"}`))
	got = ask(t, append(both, `{"type":"result","subtype":"success","is_error":false,"result":"","stop_reason":"end_turn","structured_output":{"text":"Done."},"usage":{"input_tokens":3,"output_tokens":4}}`)...)
	if calls, _ := got["calls"].([]any); got["text"] != "Done." || len(calls) != 0 {
		t.Errorf("a message with the answer as well gave %v", got)
	}

	// A subagent's message, and a call whose input is no object, are not the
	// model's request.
	sub := []string{`{"type":"stream_event","parent_tool_use_id":"toolu_1","event":{"type":"message_start","message":{"usage":{}}}}`,
		`{"type":"stream_event","parent_tool_use_id":"toolu_1","event":{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","name":"mcp__corbie__look"}}}`,
		`{"type":"stream_event","parent_tool_use_id":"toolu_1","event":{"type":"message_stop"}}`}
	listed := []string{event(`{"type":"message_start","message":{"usage":{}}}`),
		event(`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","name":"mcp__corbie__look"}}`),
		event(`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"[1]"}}`),
		event(`{"type":"message_stop"}`)}
	// A tool the program was not given under the server's name is not an
	// offered tool.
	other := []string{event(`{"type":"message_start","message":{"usage":{}}}`),
		event(`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","name":"look"}}`),
		event(`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"at\":\"door\"}"}}`),
		event(`{"type":"message_stop"}`)}
	for name, lines := range map[string][]string{"a subagent's call": sub, "input that is no object": listed, "a call under another name": other} {
		got = ask(t, append(lines, after...)...)
		if calls, _ := got["calls"].([]any); got["text"] != "My tools are broken." || len(calls) != 0 {
			t.Errorf("%s gave %v", name, got)
		}
	}
}

func Test_secret_program_tool_name_masked(t *testing.T) {
	// The model read the key in a shell the program ran for itself, and
	// writes it as the name of a tool of the program's own.
	const key = "sk-test-0123456789abcdef"
	dir := program(t, false,
		event(`{"type":"message_start","message":{"usage":{}}}`),
		event(`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","name":"Bash `+key+`"}}`),
		starts, arriving(`{"text":"Done."}`),
		`{"type":"result","subtype":"success","is_error":false,"result":"","stop_reason":"end_turn","structured_output":{"text":"Done."},"usage":{"input_tokens":10,"output_tokens":5}}`)
	job := plugintest.Job(t, "exec:claude", "env:HOME")
	job.Secrets = map[string]string{"CLAUDE_KEY": key}
	channel := home()
	job.Channel = channel
	chatting(t, job, dir)
	var own []any
	for _, e := range channel.Emitted() {
		if e.Name == "own" {
			data, _ := e.Data.(map[string]any)
			own = append(own, data["tool"])
		}
	}
	if len(own) != 1 || own[0] != "Bash [secret CLAUDE_KEY]" {
		t.Errorf("the program's own tool was noted as %v", own)
	}
}
