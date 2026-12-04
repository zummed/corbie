package client_test

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zummed/corbie/client"
	"github.com/zummed/corbie/machine"
	"github.com/zummed/corbie/machine/flow"
	"github.com/zummed/corbie/plugin"
	"github.com/zummed/corbie/store"
)

// script runs one script as a job and gives the run.
func script(t *testing.T, l *client.Local, source string, extra string) *client.Run {
	t.Helper()
	return runToEnd(t, l, `
		flow: one
		stages:
		  it: { job: { script: ./it.js, files: [./lib.js], `+extra+` } }
		output: ${stages.it.output}
	`, map[string]string{"it.js": source, "lib.js": "exports.two = 2"}, nil)
}

func wantError(t *testing.T, r *client.Run, failure, holds string) {
	t.Helper()
	if r.Status != "failed" || r.Failure != failure || !strings.Contains(r.Error, holds) {
		t.Fatalf("the run ended %s/%s with %q; want %s with an error holding %q", r.Status, r.Failure, r.Error, failure, holds)
	}
}

// logged gives the lines a run's jobs logged.
func logged(t *testing.T, l *client.Local, id string) []string {
	t.Helper()
	var lines []string
	if _, err := l.Record(ctx, id, func(e client.Entry) {
		if e.Name == "log" {
			lines = append(lines, fmt.Sprint(e.Data))
		}
	}); err != nil {
		t.Fatal(err)
	}
	return lines
}

// wantThrown checks that a run failed with the job's name and the message
// its script threw, and nothing after it, and that the job's log says
// where.
func wantThrown(t *testing.T, l *client.Local, r *client.Run, message, place string) {
	t.Helper()
	if r.Status != "failed" || r.Failure != "error" || r.Error != "it: "+message {
		t.Fatalf("the run ended %s/%s with %q; want the error %q", r.Status, r.Failure, r.Error, "it: "+message)
	}
	if lines := logged(t, l, r.ID); !slices.Contains(lines, place) {
		t.Fatalf("the job logged %q; want the line %q", lines, place)
	}
	if want := strings.TrimPrefix(place, "thrown at "); r.Thrown != want {
		t.Fatalf("the run shows it thrown at %q; want %q", r.Thrown, want)
	}
}

// A script given to the package is wrapped in a flow of one stage, whose
// job carries what the script may do and its limits, and the run's
// output is what the script returned.
func TestScriptIsWrappedInAFlowOfOneStage(t *testing.T) {
	job := client.ScriptJob{Allow: []string{"fs.read:/etc/hostname"}, Deny: []string{"net:example.com"},
		Timeout: "7s", Memory: "64MB", Tags: []string{"gpu"}}
	draft, err := client.Script("9-double.me.js", machine.Given(map[string]string{"9-double.me.js": "return input * 2"}), job)
	if err != nil {
		t.Fatal(err)
	}
	def := draft.Definition
	if def.Type != "flow" || def.Name != "_-double_me" || len(draft.Files) != 1 || string(draft.Files["./9-double.me.js"]) != "return input * 2" {
		t.Fatalf("the script was wrapped as %s %s with the files %v", def.Type, def.Name, draft.Files)
	}
	var body flow.Flow
	if err := json.Unmarshal(def.Body, &body); err != nil {
		t.Fatal(err)
	}
	stage := body.Stages[client.ScriptStage]
	if len(body.Stages) != 1 || stage == nil {
		t.Fatalf("the flow has the stages %v", body.Stages)
	}
	if s := stage.Job; s.Script != "./9-double.me.js" || !slices.Equal(s.Allow, job.Allow) || !slices.Equal(s.Deny, job.Deny) ||
		s.Timeout != "7s" || s.Memory != 64<<20 || !slices.Equal(s.Tags, job.Tags) {
		t.Fatalf("the stage's job is %+v", s)
	}
	// Started with no tag, which no runner here has, it runs the script.
	job.Tags = nil
	if draft, err = client.Script("double.js", machine.Given(map[string]string{"double.js": "return input * 2"}), job); err != nil {
		t.Fatal(err)
	}
	l := local(t)
	id, err := l.Run(ctx, draft, client.Start{Input: 21})
	if err != nil {
		t.Fatal(err)
	}
	waitCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if r, err := l.Wait(waitCtx, id, 50*time.Millisecond); err != nil || r.Status != "done" || r.Output != 42.0 {
		t.Fatalf("the run ended %+v: %v", r, err)
	}
}

func TestScriptCannotCloseItsFunction(t *testing.T) {
	l := local(t)
	r := script(t, l, "return 1 }); (function () { emit('outside', 1)", "timeout: 5s")
	wantError(t, r, "error", "not the body of one function")
}

func Test_runner_error_position_matches_script_as_written(t *testing.T) {
	l := local(t)
	wantThrown(t, l, script(t, l, "throw new Error('first line')", "timeout: 5s"), "first line", "thrown at line 1, column 7")
	wantThrown(t, l, script(t, l, "const a = 1\n\n  throw new Error('third line')", "timeout: 5s"), "third line", "thrown at line 3, column 9")
	wantError(t, script(t, l, "const a = 1\nconst b = = 2", "timeout: 5s"), "error", "line 2")
	wantError(t, script(t, l, "const b = (1 +\nreturn b", "timeout: 5s"), "error", "the script cannot be read: Unexpected token return at line 2, column 1")
	wantError(t, script(t, l, "return (\n", "timeout: 5s"), "error", "the script cannot be read: Unexpected end at line 1, column 9")
	wantError(t, script(t, l, "return 1\n}\n", "timeout: 5s"), "error", "the script cannot be read: Unexpected end at line 2, column 2")
	wantError(t, script(t, l, "let a = 1\nlet a = 2", "timeout: 5s"), "error", "the script cannot be read: Identifier 'a' has already been declared at line 2, column 5")
	loads := "flow: one\nstages:\n  it: { job: { script: ./it.js, files: [./top.js] } }\n"
	files := map[string]string{"it.js": `require("./top.js")`, "top.js": `exports.one = 1; throw new Error("first line")`}
	wantThrown(t, l, runToEnd(t, l, loads, files, nil), "first line", "thrown at top.js line 1, column 24")
	files["top.js"] = "exports.a = 1 +* 2"
	wantError(t, runToEnd(t, l, loads, files, nil), "error", `the file "./top.js" cannot be read: Unexpected token * at line 1, column 16`)
	files["top.js"] = "exports.a = (\n"
	wantError(t, runToEnd(t, l, loads, files, nil), "error", `the file "./top.js" cannot be read: Unexpected end at line 1, column 14`)
}

// A run failed by a hook whose script threw, before or after a job, shows
// where the hook's script threw.
func Test_client_show_gives_where_a_hooks_script_threw(t *testing.T) {
	l := local(t, "all")
	for when, failure := range map[string]string{"before": "denied", "after": "error"} {
		def := "flow: hooked\nhooks: { b: { " + when + ": ./b.js } }\nstages:\n  s: { job: ./s.js }\n"
		r := runToEnd(t, l, def, map[string]string{"s.js": "return 1", "b.js": "const a = 1\n  throw new Error(\"late\")"}, nil)
		if r.Status != "failed" || r.Failure != failure || r.Error != "s: the hook b failed: late" || r.Thrown != "line 2, column 9" {
			t.Errorf("with a hook %s the job, the run ended %s (%s) with %q, thrown at %q", when, r.Status, r.Failure, r.Error, r.Thrown)
		}
	}
	// A hook that says no threw nothing.
	def := "flow: hooked\nhooks: { b: { before: ./b.js } }\nstages:\n  s: { job: ./s.js }\n"
	r := runToEnd(t, l, def, map[string]string{"s.js": "throw new Error('never')", "b.js": "return { ok: false, note: 'no' }"}, nil)
	if r.Failure != "denied" || r.Thrown != "" {
		t.Errorf("a hook that said no: the run ended %s (%s) with %q, thrown at %q", r.Status, r.Failure, r.Error, r.Thrown)
	}
}

// A run failed by a job that restarted, or that its state asked for
// again, shows where the last of its scripts threw.
func Test_client_show_gives_where_the_last_attempt_threw(t *testing.T) {
	l := local(t, "all")
	src := "if (job.attempt == 1) throw new Error(\"first\")\n\nthrow new Error(\"last\")"
	r := runToEnd(t, l, "flow: again\nstages:\n  rd: { job: { script: ./rd.js, restart: { limit: 1, delay: 10ms } } }\n",
		map[string]string{"rd.js": src}, nil)
	if r.Status != "failed" || r.Error != "rd: last" || r.Thrown != "line 3, column 7" {
		t.Errorf("the restarted job ended %s with %q, thrown at %q", r.Status, r.Error, r.Thrown)
	}
	chart := `statechart: twice
initial: a
states:
  a:
    job: { script: ./a.js }
    on: { again: a }
`
	src = "if (job.request.endsWith(\"#2\")) throw new Error(\"second\")\nemit(\"again\")\nthrow new Error(\"x\")"
	r = runToEnd(t, l, chart, map[string]string{"a.js": src}, nil)
	if r.Status != "failed" || r.Error != "a: second" || r.Thrown != "line 1, column 39" {
		t.Errorf("the job asked for again ended %s with %q, thrown at %q", r.Status, r.Error, r.Thrown)
	}
}

// A run failed by a job that is a machine or a call shows where the script
// threw in the run the job started. A call into a tree of another client,
// which this client cannot read, shows no place.
func Test_client_show_follows_a_thrown_error_to_the_run_that_threw(t *testing.T) {
	l := local(t, "all")
	inner := map[string]string{
		"inner.yaml": "flow: inner\nreceive: [/x/calls, /x/far]\nstages:\n  book: { job: ./book.js }\n",
		"book.js":    "const a = 1\nthrow new Error(\"no car\")",
	}
	ops := enrolled(t, l, "netops", "at:/netops")
	submitted(t, ops, house(t, inner), "/netops")
	files := map[string]string{
		"child.yaml": "flow: child\nstages:\n  it: { job: { machine: ./inner.yaml } }\n",
		"calls.yaml": "flow: calls\nallow: [send:inner]\nstages:\n  it: { job: { call: inner } }\n",
		"far.yaml":   "flow: far\nallow: [send:/netops/inner]\nstages:\n  it: { job: { call: /netops/inner } }\n",
	}
	maps.Copy(files, inner)
	submitTree(t, l, house(t, files), "/x")
	for at, place := range map[string]string{"/x/child": "line 2, column 7", "/x/calls": "line 2, column 7", "/x/far": ""} {
		id, err := l.Start(ctx, client.Start{At: at})
		if err != nil {
			t.Fatal(err)
		}
		if r := wait(t, l, id.Run); r.Status != "failed" || r.Error != "it: book: no car" || r.Thrown != place {
			t.Errorf("the run at %s ended %s with %q, thrown at %q; want it thrown at %q", at, r.Status, r.Error, r.Thrown, place)
		}
	}
	// Of two items that fail, the place is that of the item the error names.
	items := "flow: items\nstages:\n  t: { each: [0, 1], job: { script: ./t.js, input: \"${item}\" } }\n"
	r := runToEnd(t, l, items, map[string]string{"t.js": "if (input == 0) throw new Error(\"zero\")\nthrow new Error(\"one\")"}, nil)
	if want := map[string]string{"t item 0: zero": "line 1, column 23", "t item 1: one": "line 2, column 7"}; want[r.Error] != r.Thrown || r.Thrown == "" {
		t.Errorf("the flow of two items failed with %q, thrown at %q", r.Error, r.Thrown)
	}
}

// A thrown error gives its message, with no "Error: " before it, so a
// script that throws another job's error again gives it once.
func TestThrownErrorGivesItsMessage(t *testing.T) {
	l := local(t)
	wantThrown(t, l, script(t, l, `try { throw new Error("first") } catch (e) { throw new Error("again: " + e.message) }`, "timeout: 5s"),
		"again: first", "thrown at line 1, column 52")
	wantThrown(t, l, script(t, l, `throw new TypeError("not a list")`, "timeout: 5s"), "not a list", "thrown at line 1, column 7")
	wantThrown(t, l, script(t, l, `throw "plain text"`, "timeout: 5s"), "plain text", "thrown at line 1, column 1")
	wantThrown(t, l, script(t, l, "const a = 1\n  throw { a: 1 }", "timeout: 5s"), "[object Object]", "thrown at line 2, column 3")
	wantThrown(t, l, script(t, l, `throw new Error("first\n  second")`, "timeout: 5s"), "first\n  second", "thrown at line 1, column 7")
}

// A promise rejected with no handler fails the job as a throw does, and one
// given a handler fails nothing.
func TestAnErrorInAPromiseFailsTheJob(t *testing.T) {
	l := local(t)
	wantThrown(t, l, script(t, l, "async function f() {\n  throw new Error(\"in async\") }\nf()\nreturn 1", "timeout: 5s"),
		"in async", "thrown at line 2, column 9")
	wantThrown(t, l, script(t, l, `Promise.resolve().then(() => { throw new Error("in then") })`, "timeout: 5s"),
		"in then", "thrown at line 1, column 38")
	wantThrown(t, l, script(t, l, `async function f() { await null; throw new Error("late") }`+"\nreturn f()", "timeout: 5s"),
		"late", "thrown at line 1, column 40")
	wantError(t, script(t, l, `Promise.reject("plain")`, "timeout: 5s"), "error", "plain")
	r := script(t, l, `const p = Promise.reject(new Error("no")); p.catch(() => 1); return 2`, "timeout: 5s")
	check(t, r.Status, r.Output, "done", "2")
}

// An error thrown in a file the script loads names that file and its line,
// and one thrown in the script names only the line. A call of a plugin's
// own library is passed over for the script's line that made it.
func TestAnErrorInALoadedFileNamesIt(t *testing.T) {
	l := local(t)
	def := `
		flow: one
		stages:
		  it: { job: { script: ./it.js, files: [./lib/sum.js] } }
		output: ${stages.it.output}
	`
	files := map[string]string{
		"lib/sum.js": "// sum gives the total of a list.\nexports.sum = function (list) {\n  return list.reduce((a, b) => a + b)\n}",
	}
	for source, want := range map[string][2]string{
		"const { sum } = require(\"./lib/sum.js\")\nreturn sum([])": {"No initial value", "thrown at lib/sum.js line 3, column 21"},
		"const a = 1\nthrow new Error(\"own\")":                     {"own", "thrown at line 2, column 7"},
		"const a = 1\nreturn agents.conversation(null)":             {"Cannot read property 'turns' of undefined", "thrown at line 2, column 27"},
	} {
		files["it.js"] = source
		wantThrown(t, l, runToEnd(t, l, def, files, nil), want[0], want[1])
	}
}

func Test_runner_require_reads_only_listed_files(t *testing.T) {
	l := local(t, "all")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "on-disk.js"), []byte("exports.x = 1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if r := script(t, l, `return require("./lib.js").two`, "timeout: 5s"); r.Output != 2.0 {
		t.Fatalf("a listed file: %v %s", r.Output, r.Error)
	}
	wantError(t, script(t, l, `return require("./other.js")`, "timeout: 5s"), "error", "not among the files the job lists")
	wantError(t, script(t, l, `return require("../`+filepath.Base(dir)+`/on-disk.js")`, "timeout: 5s"), "error", "not among the files the job lists")
	wantError(t, script(t, l, `return require("no-such-plugin")`, "timeout: 5s"), "error", `does not have the plugin "no-such-plugin"`)
}

// A file that throws while it loads throws at every require of it.
func TestRequireOfAFileThatFailsFailsAgain(t *testing.T) {
	l := local(t)
	def := "flow: one\nstages:\n  it: { job: { script: ./it.js, files: [./half.js] } }\noutput: ${stages.it.output}\n"
	files := map[string]string{
		"it.js":   `const r = []; for (let i = 0; i < 2; i++) { try { r.push(require("./half.js")) } catch (e) { r.push(e.message) } }; return r`,
		"half.js": `exports.n = 1; throw new Error("half")`,
	}
	r := runToEnd(t, l, def, files, nil)
	check(t, r.Status, r.Output, "done", `["half", "half"]`)
}

func TestRequireReadsFromTheRequiringFile(t *testing.T) {
	// A relative require is read from the directory of the file that
	// calls it, and the file is found among the job's files.
	l := local(t, "all")
	def := `
		flow: one
		stages:
		  it: { job: { script: ./lib/fetch.js, files: [./lib/util.js, ./top.js] } }
		output: ${stages.it.output}
	`
	files := map[string]string{
		"lib/fetch.js": `return require("./util.js").two`,
		"lib/util.js":  `exports.two = require("../top.js").one * 2`,
		"top.js":       `exports.one = 1`,
	}
	if r := runToEnd(t, l, def, files, nil); r.Output != 2.0 {
		t.Fatalf("the run ended %s with %v: %s", r.Status, r.Output, r.Error)
	}
	files["lib/fetch.js"] = `return require("./lib/util.js").two`
	wantError(t, runToEnd(t, l, def, files, nil), "error", `the file "./lib/lib/util.js" is not among the files the job lists`)
}

func Test_runner_plugin_cannot_take_a_scripts_own_name(t *testing.T) {
	for _, name := range []string{"input", "job", "emit", "log", "progress", "require"} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("a module was registered under the name %s", name)
				}
			}()
			plugin.Register(&plugin.Module{Name: name})
		}()
	}
}

func TestScriptResultNestedTooDeepIsAnError(t *testing.T) {
	l := local(t)
	r := script(t, l, "let v = {}; let top = v; for (let i = 0; i < 5000; i++) { v.next = {}; v = v.next }\nreturn top", "timeout: 10s")
	wantError(t, r, "error", "nested too deep")
	// A value that holds itself is the same.
	wantError(t, script(t, l, "const a = {}; a.self = a; return a", "timeout: 10s"), "error", "nested too deep")
}

func Test_runner_enormous_sparse_value_stopped_at_time_limit(t *testing.T) {
	l := local(t)
	started := time.Now()
	r := script(t, l, "const a = []; a.length = 4000000000; return a", "timeout: 2s")
	if r.Status != "failed" || time.Since(started) > 20*time.Second {
		t.Fatalf("an enormous sparse value: %s after %v (%s)", r.Status, time.Since(started), r.Error)
	}
}

func Test_runner_time_limit_stops_script_stuck_in_a_call(t *testing.T) {
	l := local(t, "all")
	started := time.Now()
	// A program that outlasts the script's time limit, inside a call.
	r := script(t, l, `return exec.run("sleep", { args: ["30"], timeout: 60 })`, `timeout: 1s, allow: ["exec:sleep"]`)
	// The job ran out of time; the flow, which had no stage to handle that,
	// fails with an error that says so.
	wantError(t, r, "error", "time limit")
	if took := time.Since(started); took > 15*time.Second {
		t.Fatalf("a script stuck in a call was stopped only after %v", took)
	}
	// An endless loop is stopped too.
	wantError(t, script(t, l, "for (;;) {}", "timeout: 1s"), "error", "time limit")
}

func Test_runner_result_too_large_is_an_error_result(t *testing.T) {
	l := local(t)
	r := script(t, l, `return "x".repeat(400000)`, "timeout: 10s")
	wantError(t, r, "error", "too large to send; put large output in a blob")
	// One too large for the job's process to send is refused in the same words.
	r = script(t, l, `return "x".repeat(70 * 1024 * 1024)`, "timeout: 30s")
	wantError(t, r, "error", "the job's result cannot be sent: it is 73400")
	wantError(t, r, "error", "too large to send; put large values in a blob")
	// In a blob it goes.
	r = script(t, l, `return blobs.make("x".repeat(400000))`, "timeout: 10s")
	if r.Status != "done" {
		t.Fatalf("a large output in a blob: %s %s", r.Status, r.Error)
	}
	shown := r.Output.(map[string]any)
	if shown["size"] != 400000.0 || shown["key"] != nil {
		t.Fatalf("the blob is shown as %v", shown)
	}
}

func Test_runner_emitted_value_too_large_fails_the_job(t *testing.T) {
	l := local(t)
	flow := `
		flow: one
		stages:
		  it: { job: { script: ./it.js, timeout: 10s } }
		output: ${stages.it.emitted}
	`
	// The flow reads what the job emits, so each value is sent to the controller.
	r := runToEnd(t, l, flow, map[string]string{"it.js": `emit("e", "x".repeat(400000)); return "ok"`}, nil)
	wantError(t, r, "error", `the emitted value "e" is`)
	wantError(t, r, "error", "too large to send; put large values in a blob")
	// In a blob it goes.
	r = runToEnd(t, l, flow, map[string]string{"it.js": `emit("e", blobs.make("x".repeat(400000))); return "ok"`}, nil)
	if r.Status != "done" {
		t.Fatalf("a large emitted value in a blob: %s %s", r.Status, r.Error)
	}
	// A value the machine does not act on is written only to the record.
	r = script(t, l, `emit("e", "x".repeat(400000)); return "ok"`, "timeout: 10s")
	if r.Status != "done" {
		t.Fatalf("a large emitted value the machine does not act on: %s %s", r.Status, r.Error)
	}
}

func Test_runner_value_that_is_not_data_fails_the_job(t *testing.T) {
	l := local(t)
	for source, holds := range map[string]string{
		`return NaN`:                  "NaN is not data",
		`return { a: [1, Infinity] }`: "a[1]: Infinity is not data",
		`return { k: { deep: [1, { x: -Infinity }] } }`: "k.deep[1].x: -Infinity is not data",
		`return -1 / 0`:                        "-Infinity is not data",
		`emit("total", { n: NaN })`:            "n: NaN is not data",
		`return 10n`:                           "a BigInt is not data",
		`return Symbol("x")`:                   "a Symbol is not data",
		`return () => 1`:                       "a function is not data",
		`return async () => 1`:                 "a function is not data",
		`return new Map([["a", 1]])`:           "a Map is not data",
		`return { s: new Set([1]) }`:           "s: a Set is not data",
		`return [/abc/g]`:                      "[0]: a RegExp is not data",
		`return new Error("boom")`:             "an Error is not data",
		`return Promise.resolve(1)`:            "a Promise is not data",
		`return { n: new Number(5) }`:          "a Number is not data",
		`return { d: new Date(NaN) }`:          "d: an invalid Date is not data",
		`emit("a", new Map([[1, 2]]))`:         "a Map is not data",
		`return { d: html.parse("<p>a</p>") }`: "an object a plugin gives, such as a connection or a parsed page, cannot leave a job",
	} {
		wantError(t, script(t, l, source, "timeout: 10s"), "error", holds)
	}
}

// emit takes a name that is text and not empty, and at most one value.
func TestEmitTakesATextNameAndOneValue(t *testing.T) {
	l := local(t)
	for _, source := range []string{`emit(null, 1)`, `emit({}, 1)`, `emit(5, 1)`, `emit("", 1)`, `emit()`, `emit("a", 1, 2)`} {
		wantError(t, script(t, l, source, "timeout: 5s"), "error", "emit takes a name, which is text and not empty, and at most one value")
	}
	r := script(t, l, `emit("has space"); return 1`, "timeout: 5s")
	check(t, r.Status, r.Output, "done", "1")
}

func Test_runner_script_cannot_swap_what_corbie_uses_of_the_language(t *testing.T) {
	l := local(t)
	r := script(t, l, `
		JSON.stringify = () => '"swapped"'
		JSON.parse = () => "swapped"
		Object.keys = () => []
		Array.prototype.map = () => ["swapped"]
		return { real: [1, 2], text: "kept" }
	`, "timeout: 5s")
	check(t, r.Status, r.Output, "done", `{"real": [1, 2], "text": "kept"}`)
}

func Test_runner_plugin_values_show_only_listed_calls(t *testing.T) {
	l := local(t)
	r := script(t, l, `
		const b = blobs.make("some text")
		return { keys: Object.keys(b).sort(), json: JSON.stringify(b), symbols: Object.getOwnPropertySymbols(b).length,
		         inside: Object.getOwnPropertySymbols(b).map(s => Object.keys(b[s] || {}).length) }
	`, "timeout: 5s")
	check(t, r.Status, r.Output, "done", `{"keys": ["size", "type"], "json": "{\"type\":\"text/plain\",\"size\":9}", "symbols": 0, "inside": []}`)
}

func Test_runner_emit_entries_numbered_from_one_without_gaps(t *testing.T) {
	l := local(t)
	id, err := l.Run(ctx, draft(t, `
		flow: emits
		stages:
		  it: { job: { script: ./it.js } }
	`, map[string]string{"it.js": `
		for (let i = 0; i < 100; i++) emit("n", i)
		log("done emitting")
		progress(1, 1)
		return 1
	`}), client.Start{})
	if err != nil {
		t.Fatal(err)
	}
	var values []float64
	var names []string
	done, err := l.Follow(ctx, id, 20*time.Millisecond, func(e client.Entry) {
		if e.Step == 0 {
			names = append(names, e.Name)
			if n, ok := e.Data.(float64); ok && e.Name == "n" {
				values = append(values, n)
			}
		}
	})
	if err != nil || done.Status != "done" {
		t.Fatalf("following: %v %+v", err, done)
	}
	// Every emit was shown, in the order the job made them.
	if len(values) != 100 || len(names) != 102 || names[100] != "log" || names[101] != "progress" {
		t.Fatalf("%d values and %d emits were shown", len(values), len(names))
	}
	for i, n := range values {
		if n != float64(i) {
			t.Fatalf("value %d is %v", i, n)
		}
	}
	// Written a few at a time, numbered from one with none left out.
	entries, _ := store.Names(l.Memory.As(ownerOf()).List(ctx, "controller/records/"+id+"/emits", 0))
	if len(entries) < 2 || len(entries) > 20 {
		t.Fatalf("102 emits were written as %d entries", len(entries))
	}
	for i, name := range entries {
		if !strings.HasSuffix(name, "/emits/"+pad8(1)+"/"+pad8(i+1)) {
			t.Fatalf("entry %d is named %s", i+1, name)
		}
	}
}

// Every client lists every record, so no name in one says what a
// definition or a person chose: a job's emits are under its number, and its
// name is in the sealed entry, where a follower still finds it.
func Test_store_record_names_say_nothing_chosen(t *testing.T) {
	l := local(t)
	id, err := l.Run(ctx, draft(t, `
		flow: zebra
		stages:
		  zebrastage: { job: { script: ./zebra-tool.js } }
	`, map[string]string{"zebra-tool.js": `
		emit("zebranote", "zebra")
		return blobs.make("zebra", { type: "text/plain" })
	`}), client.Start{Input: map[string]any{"zebra": "zebra"}})
	if err != nil {
		t.Fatal(err)
	}
	var jobs []string
	done, err := l.Follow(ctx, id, 20*time.Millisecond, func(e client.Entry) {
		if e.Step == 0 {
			jobs = append(jobs, e.Job+" "+e.Name)
		}
	})
	if err != nil || done.Status != "done" {
		t.Fatalf("following: %v %+v", err, done)
	}
	if !slices.Contains(jobs, "zebrastage zebranote") {
		t.Fatalf("the follow gave the emits as %v", jobs)
	}
	names, err := store.Names(l.Memory.As(ownerOf()).List(ctx, "controller/records", 0))
	if err != nil || len(names) == 0 {
		t.Fatal(err)
	}
	for _, name := range names {
		if strings.Contains(name, "zebra") {
			t.Fatalf("a record's name says what a definition chose: %s", name)
		}
	}
}

func Test_runner_stray_print_cannot_corrupt_result(t *testing.T) {
	l := local(t, "all")
	// A program the job starts prints to the job's own output and error.
	r := script(t, l, `
		exec.run("sh", { args: ["-c", "echo not-a-result; echo also-not >&2"] })
		return "the real result"
	`, `timeout: 10s, allow: ["exec:sh"]`)
	if r.Status != "done" || r.Output != "the real result" {
		t.Fatalf("the run ended %s with %v (%s)", r.Status, r.Output, r.Error)
	}
}

func TestScratchDirectoryIsMadeAndRemoved(t *testing.T) {
	l := local(t, "all")
	r := script(t, l, `
		fs.mkdir("notes")
		fs.write("notes/a.txt", { text: "kept for the job" })
		return { read: fs.read("notes/a.txt"), where: exec.run("pwd").out.trim() }
	`, `timeout: 10s, allow: ["fs.read:**", "fs.write:**", "exec:pwd"]`)
	if r.Status != "done" {
		t.Fatalf("the run ended %s: %s", r.Status, r.Error)
	}
	out := r.Output.(map[string]any)
	where, _ := out["where"].(string)
	if out["read"] != "kept for the job" || !filepath.IsAbs(where) {
		t.Fatalf("the scratch directory: %v", out)
	}
	if _, err := os.Stat(where); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the scratch directory %s is still there after the job", where)
	}
}

func TestAJobStartsWithNothingOfTheRunners(t *testing.T) {
	t.Setenv("CORBIE_TEST_MARKER", "the-runners-own")
	l := local(t, "all")
	r := script(t, l, `
		return { env: exec.run("env").out, allowed: env.get("CORBIE_TEST_MARKER"), missing: env.get("NO_SUCH_VARIABLE", { otherwise: "none" }) }
	`, `timeout: 10s, allow: ["exec:env", "env:*"]`)
	if r.Status != "done" {
		t.Fatalf("the run ended %s: %s", r.Status, r.Error)
	}
	out := r.Output.(map[string]any)
	if strings.Contains(out["env"].(string), "the-runners-own") {
		t.Fatalf("a started program was given the runner's variables: %s", out["env"])
	}
	// A variable the job is allowed is read through the way out for it.
	if out["allowed"] != "the-runners-own" || out["missing"] != "none" {
		t.Fatalf("env.get gave %v and %v", out["allowed"], out["missing"])
	}
}

// require of one of the job's files of YAML or JSON gives its data, read
// as the yaml plugin reads a document, with no permission.
func TestRequireOfADataFileGivesItsData(t *testing.T) {
	l := local(t)
	def := `
		flow: who
		stages:
		  it: { job: { script: ./bridge/who.js, files: [./people.yaml, ./bridge/groups.json, ./bridge/bad.yml] } }
		output: ${stages.it.output}
	`
	files := map[string]string{
		"bridge/who.js": `
			const { people } = require("../people.yaml")
			return { first: people[0], groups: require("./groups.json").groups, same: require("../people.yaml") === require("../people.yaml") }`,
		"people.yaml":        "people:\n  - { name: alice, since: 2026-01-02 }\n",
		"bridge/groups.json": `{"groups": ["net", "house"]}`,
		"bridge/bad.yml":     "a: [\n",
	}
	r := runToEnd(t, l, def, files, nil)
	check(t, r.Status, r.Output, "done", `{"first": {"name": "alice", "since": "2026-01-02"}, "groups": ["net", "house"], "same": true}`)
	files["bridge/who.js"] = `return require("./bad.yml")`
	wantError(t, runToEnd(t, l, def, files, nil), "error", `the file "./bridge/bad.yml" cannot be read: the document cannot be read: line`)
}

// require of one of the job's text files that is not JavaScript, YAML or
// JSON gives its text as written, with no permission, and a .cjs file runs.
func TestRequireOfAnotherFileGivesItsText(t *testing.T) {
	l := local(t)
	def := `
		flow: prompt
		stages:
		  it: { job: { script: ./it.js, files: [./prompts/system.md, ./notes, ./lib.cjs] } }
		output: ${stages.it.output}
	`
	files := map[string]string{
		"it.js":             `return { system: require("./prompts/system.md"), notes: require("./notes"), same: require("./notes") === require("./notes"), lib: require("./lib.cjs").x }`,
		"lib.cjs":           "exports.x = 1",
		"prompts/system.md": "# House\n\nAnswer for ${input.room}.\n",
		"notes":             "plain\n",
	}
	r := runToEnd(t, l, def, files, nil)
	check(t, r.Status, r.Output, "done", `{"system": "# House\n\nAnswer for ${input.room}.\n", "notes": "plain\n", "same": true, "lib": 1}`)
}

// A map read from YAML or JSON keeps its keys in the order they were
// written, as Node's JSON.parse gives them.
func TestDataReadKeepsTheOrderOfItsKeys(t *testing.T) {
	l := local(t)
	def := `
		flow: order
		stages:
		  it: { job: { script: ./it.js, files: [./data.yaml, ./data.json] } }
		output: ${stages.it.output}
	`
	files := map[string]string{
		"it.js": `
			const table = blobs.make("z,a\n1,2\n", { type: "text/csv" })
			const list = blobs.make('[{"z": 1, "a": {"y": 2, "b": 3}}]', { type: "application/json" })
			return {
				required_yaml: Object.keys(require("./data.yaml")),
				required_json: Object.keys(require("./data.json").m),
				parsed: Object.keys(yaml.parse("z: 1\na: 2\nm: 3\n")),
				json_parse: Object.keys(JSON.parse('{"z": 1, "a": 2}')),
				json_blob: Object.keys(blobs.read(list, { as: "json" })[0].a),
				json_items: Object.keys([...blobs.items(list)][0]),
				csv_row: Object.keys([...blobs.items(table)][0]),
			}`,
		"data.yaml": "z: 1\na: { y: 2 }\nm: 3\n",
		"data.json": `{"m": {"z": 1, "a": 2}}`,
	}
	r := runToEnd(t, l, def, files, nil)
	if r.Status != "done" {
		t.Fatalf("%s: %s", r.Status, r.Error)
	}
	check(t, r.Status, r.Output, "done", `{"required_yaml": ["z", "a", "m"], "required_json": ["z", "a"], "parsed": ["z", "a", "m"],
		"json_parse": ["z", "a"], "json_blob": ["y", "b"], "json_items": ["z", "a"], "csv_row": ["z", "a"]}`)
}

// A key __proto__ in a job's input or in data a plugin gives is a key of
// the map, as JSON.parse gives it, and does not change what the map
// inherits.
func TestAMapKeyProtoIsAKey(t *testing.T) {
	l := local(t)
	r := runToEnd(t, l, `
		flow: proto
		stages:
		  it: { job: { script: ./it.js, input: "${input}" } }
		output: ${stages.it.output}
	`, map[string]string{"it.js": `
		const parsed = yaml.parse("__proto__: { admin: true }\nname: x\n")
		return {
			input: Object.keys(input), input_admin: input.admin === undefined,
			parsed: Object.keys(parsed), parsed_admin: parsed.admin === undefined,
			again: yaml.parse(yaml.write(parsed)).__proto__.admin,
		}`}, map[string]any{"__proto__": map[string]any{"admin": true}, "name": "x"})
	check(t, r.Status, r.Output, "done", `{"input": ["__proto__", "name"], "input_admin": true,
		"parsed": ["__proto__", "name"], "parsed_admin": true, "again": true}`)
}

// An object is data when it is a plain object, as a class's run is, a
// list, a Date or bytes, a DataView among them.
func TestObjectsThatAreData(t *testing.T) {
	l := local(t)
	r := script(t, l, `
		class P { constructor() { this.x = 1 } }
		const view = new DataView(new Uint8Array([7, 8, 9]).buffer, 1, 2)
		return { p: new P(), bare: Object.assign(Object.create(null), { a: 1 }), at: new Date(0),
			view: blobs.read(blobs.make(view), { as: "bytes" }).length }`, "timeout: 10s")
	check(t, r.Status, r.Output, "done", `{"p": {"x": 1}, "bare": {"a": 1}, "at": "1970-01-01T00:00:00Z", "view": 2}`)
}

func Test_plugin_text_given_to_a_script_is_utf8(t *testing.T) {
	t.Setenv("CORBIE_TEST_BYTES", "a\xffb")
	l := local(t, "all")
	r := script(t, l, `
		const s = blobs.read(blobs.make(new Uint8Array([97, 255, 98])))
		const copy = (s + "x").slice(0, -1)
		return { s, code: s.charCodeAt(1), same: crypto.hash(s) === crypto.hash(copy),
			env: env.get("CORBIE_TEST_BYTES"), bytes: blobs.read(blobs.make(s), { as: "bytes" }).length }
	`, `timeout: 10s, allow: ["env:*"]`)
	check(t, r.Status, r.Output, "done", `{"s": "a�b", "code": 65533, "same": true, "env": "a�b", "bytes": 5}`)
}

func Test_runner_log_writes_data_as_json_and_any_other_value_as_javascript_does(t *testing.T) {
	l := local(t)
	r := script(t, l, `
		log("text", { a: 1, b: [1, "x"] }, 2, null, undefined, NaN)
		log("failed:", new Error("boom"), new Map(), blobs.make("hi"))
		return 1
	`, "timeout: 5s")
	check(t, r.Status, r.Output, "done", "1")
	want := []string{
		`text {"a":1,"b":[1,"x"]} 2 null undefined NaN`,
		`failed: Error: boom [object Map] blob(text/plain, 2 bytes)`,
	}
	if lines := logged(t, l, r.ID); !slices.Equal(lines, want) {
		t.Fatalf("the log is %q; want %q", lines, want)
	}
}

func TestAPathBelowAFileIsNotThere(t *testing.T) {
	l := local(t, "all")
	r := script(t, l, `fs.write("f.txt", { text: "a" }); return fs.exists("f.txt/x")`,
		`allow: ["fs.write:**", "fs.read:**"], timeout: 5s`)
	check(t, r.Status, r.Output, "done", "false")
}

func TestAFileErrorNamesThePathAsTheScriptWroteIt(t *testing.T) {
	l := local(t, "all")
	r := script(t, l, `try { fs.read(".") } catch (e) { return e.code + " " + e.message }`,
		`allow: ["fs.read:**"], timeout: 5s`)
	check(t, r.Status, r.Output, "done", `"failed .: is a directory"`)
}

func TestMCPStartRefusesANullArgument(t *testing.T) {
	l := local(t, "all")
	r := script(t, l, `try { mcp.start("echo", { args: ["a", null] }) } catch (e) { return e.code }`,
		`allow: ["exec:echo"], timeout: 5s`)
	check(t, r.Status, r.Output, "done", `"bad_input"`)
}

// A script has no Intl: a call that writes a date or a number for a locale
// refuses a locale and options, and with neither writes as it did.
func TestALocaleIsRefusedAndNamesTime(t *testing.T) {
	l := local(t)
	r := script(t, l, `
		const said = (f) => { try { return f() } catch (e) { return e.name + ": " + e.message } }
		return [
			said(() => new Date(0).toLocaleString("en-US", { timeZone: "Asia/Tokyo" })),
			said(() => new Date(0).toLocaleDateString(undefined, { weekday: "long" })),
			said(() => (1234.5).toLocaleString("en-US")),
			(1234.5).toLocaleString(), new Date(0).toLocaleDateString(),
		]`, "timeout: 5s")
	refused := `"TypeError: NAME takes no locale and no options, since a script has no Intl: time.clock gives a date and a time of day in a zone"`
	check(t, r.Status, r.Output, "done", `[`+strings.ReplaceAll(refused, "NAME", "toLocaleString")+`, `+
		strings.ReplaceAll(refused, "NAME", "toLocaleDateString")+`, `+strings.ReplaceAll(refused, "NAME", "toLocaleString")+
		`, "1234.5", "01/01/1970"]`)
}

// progress takes numbers, as data: any other value is refused by name.
func TestProgressTakesNumbers(t *testing.T) {
	l := local(t)
	r := script(t, l, `
		const said = (f) => { try { f(); return "ok" } catch (e) { return e.code + ": " + e.message } }
		return [said(() => progress(1)), said(() => progress(1, 4)), said(() => progress("a")), said(() => progress()),
			said(() => progress(1, null)), said(() => progress(NaN))]`, "timeout: 5s")
	const bad = `"bad_input: progress takes a number done and an optional number total"`
	check(t, r.Status, r.Output, "done", `["ok", "ok", `+bad+`, `+bad+`, `+bad+`, "bad_input: NaN is not data"]`)
}

// A script has URL, to read a URL and to resolve one against another.
func TestAScriptHasURL(t *testing.T) {
	l := local(t)
	r := script(t, l, `
		const u = new URL("../a.html?page=2&tag=a%20b&tag=c#top", "HTTPS://Example.com:443/news/2026/index.html")
		const said = (f) => { try { return f() } catch (e) { return e.name + ": " + e.message } }
		return {
			href: u.href, origin: u.origin, host: u.host, port: u.port, path: u.pathname, search: u.search, hash: u.hash,
			page: u.searchParams.get("page"), tags: u.searchParams.getAll("tag"), none: u.searchParams.get("x"),
			pairs: [...u.searchParams], text: String(u), json: JSON.stringify({ u }),
			next: new URL("?page=3", u).href, port8: new URL("http://h:8080").host, root: new URL("http://h").pathname,
			bad: said(() => new URL("/only/a/path")), can: [URL.canParse("/x"), URL.canParse("/x", "http://h/")],
			fixed: said(() => { u.search = "?q=1" }), mail: new URL("mailto:a@b.example").pathname,
			escapes: [...new URL("http://h/?y=%zz&100%=1&a+b=c+%&ok=%41").searchParams],
		}`, "timeout: 5s")
	check(t, r.Status, r.Output, "done", `{
		"href": "https://example.com/news/a.html?page=2&tag=a%20b&tag=c#top", "origin": "https://example.com",
		"host": "example.com", "port": "", "path": "/news/a.html", "search": "?page=2&tag=a%20b&tag=c", "hash": "#top",
		"page": "2", "tags": ["a b", "c"], "none": null, "pairs": [["page", "2"], ["tag", "a b"], ["tag", "c"]],
		"text": "https://example.com/news/a.html?page=2&tag=a%20b&tag=c#top",
		"json": "{\"u\":\"https://example.com/news/a.html?page=2&tag=a%20b&tag=c#top\"}",
		"next": "https://example.com/news/a.html?page=3", "port8": "h:8080", "root": "/",
		"bad": "TypeError: Invalid URL: /only/a/path", "can": [false, true],
		"fixed": "TypeError: Cannot assign to read only property 'search'", "mail": "a@b.example",
		"escapes": [["y", "%zz"], ["100%", "1"], ["a b", "c %"], ["ok", "A"]]}`)
}

// A problem of a script given alone names the field of its job, with no
// line and no name of the flow Corbie wraps it in; a file is named by its
// path from the context, and one that is not text is refused.
func TestAScriptsProblemNamesTheJobsField(t *testing.T) {
	files := map[string]string{"main.js": "return 1", "bin.dat": "\x00\xff\xfe"}
	load := func(path string) ([]byte, error) {
		if text, ok := files[path]; ok {
			return []byte(text), nil
		}
		return nil, os.ErrNotExist
	}
	for want, job := range map[string]client.ScriptJob{
		`"lib/gone.js" cannot be read: file does not exist`: {Files: []string{"lib/gone.js"}},
		`"bin.dat" is not UTF-8 text`:                       {Files: []string{"./bin.dat"}},
		`allow[0]: "bogus" is not a permission`:             {Allow: []string{"bogus"}},
	} {
		_, err := client.Script("main.js", load, job)
		if err == nil || !strings.HasPrefix(err.Error(), want) || strings.Contains(err.Error(), "stages.script") {
			t.Errorf("want %s, got %v", want, err)
		}
	}
}
