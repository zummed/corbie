package client_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zummed/corbie/client"
)

// written writes files into a directory of their own, and gives it.
func written(t *testing.T, contents map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range contents {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// cases runs every case of a test file, and gives how each went by its name.
func cases(t *testing.T, file string) map[string]*client.Result {
	t.Helper()
	f, err := client.ReadTests(file)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]*client.Result{}
	for _, c := range f.Cases {
		got[c.Name] = f.Run(ctx, c, func(role string, err error) { t.Logf("%s: %v", role, err) })
	}
	return got
}

// went checks that each case went as wanted, and that each reason wanted is
// among the lines the case gave.
func went(t *testing.T, got map[string]*client.Result, want map[string][2]string) {
	t.Helper()
	for name, w := range want {
		r := got[name]
		switch {
		case r == nil:
			t.Errorf("there is no case %q", name)
		case r.Outcome != w[0] || !strings.Contains(strings.Join(r.Why, "\n"), w[1]):
			t.Errorf("the case %q is %s, want %s with %q:\n%s", name, r.Outcome, w[0], w[1], strings.Join(r.Why, "\n"))
		}
	}
}

// A refund is approved by a ticket and paid by an http job.
const refund = `statechart: refund
input: { order: string, amount: number }
initial: asking
states:
  asking:
    ticket: approve
    on:
      approve:
        - { go: paying, when: "${event.data.ok}" }
        - refused
  paying:
    job: { script: ./pay.js, input: { order: "${input.order}" }, allow: [net:pay.example.com] }
    on: { done: paid, failed: unpaid }
  paid: { end: done, output: { paid: "${input.amount}", receipt: "${event.data.id}" } }
  refused: { end: done, output: { paid: 0 } }
  unpaid: { end: failed }
`

const pay = `return http.post("https://pay.example.com/refunds", { json: input, as: "json" }).body`

func Test_client_stand_ins_take_a_jobs_place(t *testing.T) {
	dir := written(t, map[string]string{
		"refund.yaml": refund,
		"pay.js":      pay,
		// A flow with a hook, a child and a call of a location of its tree.
		"order.yaml": `flow: order
hooks:
  check:
    before: { script: ./pay.js }
stages:
  price:
    job: { call: lookup, allow: [send:lookup] }
  kid:
    job: { machine: ./kid.yaml }
output: { price: "${stages.price.output}", kid: "${stages.kid.output}" }
`,
		"lookup.yaml": "flow: lookup\nstages:\n  fetch: { job: { script: ./pay.js } }\noutput: ${stages.fetch.output}\n",
		"kid.yaml":    "flow: kid\nstages:\n  fetch: { job: { script: ./pay.js } }\noutput: ${stages.fetch.output}\n",
		"agent.yaml": `agent: helper
model: { name: claude-sonnet-5-5, service: anthropic, secret: anthropic }
prompt: Where is order A1?
tools:
  lookup:
    description: Look up an order
    args: { order: string }
    job: { script: ./pay.js, input: { order: "${args.order}" }, allow: [net:shop.example.com] }
`,
		"urgent.yaml": `decision: urgent
input: { text: string }
model: { name: jev-latest, secret: TYPESAFE_KEY }
state: ${input.text}
questions:
  urgent: { type: noul, instructions: The customer cannot use the product. }
`,
		"urgent.test.yaml": `test: urgent.yaml
cases:
  urgent:
    input: { text: Checkout fails. }
    jobs: { decide: { output: { answers: { urgent: { noul: 0.99, type: noul } } } } }
    expect: { output: { answers: { urgent: { noul: 0.99, type: noul } } } }
`,
		"refund.test.yaml": `test: refund.yaml
cases:
  paid:
    input: { order: A1, amount: 30 }
    jobs: { paying: { output: { id: r-77 } } }
    steps: [{ reply: approve, value: { ok: true } }]
    expect: { output: { paid: 30, receipt: r-77 } }
  declined:
    input: { order: A1, amount: 30 }
    jobs: { paying: { error: card declined } }
    steps: [{ reply: approve, value: { ok: true } }]
    expect:
      status: failed
      record: [{ machine: refund, event: { name: failed, data: { error: card declined } } }]
  not stood in:
    input: { order: A1, amount: 30 }
    steps: [{ reply: approve, value: { ok: true } }]
    expect:
      status: failed
      record: [{ machine: refund, event: { name: failed, data: { error: { <contains>: pay.example.com } } } }]
  no such job:
    input: { order: A1, amount: 30 }
    jobs: { payment: { output: 1 } }
`,
		"order.test.yaml": `test: order.yaml
in: .
cases:
  every kind:
    jobs: { check: { output: { ok: true } }, price: { output: 9 }, kid: { output: 1 } }
    expect: { output: { price: 9, kid: 1 } }
  called and run:
    jobs: { check: { output: { ok: true } }, fetch: { output: 2 } }
  hook not stood in:
    jobs: { price: { output: 9 }, kid: { output: 1 } }
    expect: { status: failed, failure: denied, error: the hook check failed }
`,
		"agent.test.yaml": `test: agent.yaml
cases:
  looks up:
    jobs:
      turn:
        replies:
          - calls: [{ id: c1, name: lookup, args: { order: A1 } }]
          - text: Order A1 was sent on Monday.
      lookup: { output: { sent: monday } }
    expect:
      output: { reply: Order A1 was sent on Monday., conversation: <any>, tokens: <any> }
      record:
        - { machine: helper, ask: { kind: script, name: turn#2 } }
  too few replies:
    jobs:
      turn: { replies: [{ calls: [{ id: c1, name: lookup, args: { order: A1 } }] }] }
      lookup: { output: { sent: monday } }
    expect: { status: failed, error: no reply for turn 2 }
`,
		// The same agent read in its tree, which holds two other agents.
		"tree.test.yaml": `test: agent.yaml
in: .
cases:
  looks up in its tree:
    jobs:
      turn: { replies: [{ text: Order A1 was sent on Monday. }] }
    expect: { output: { reply: Order A1 was sent on Monday., conversation: <any>, tokens: <any> } }
`,
		// An agent whose tool runs another agent by its file.
		"boss.yaml": `agent: boss
model: { name: claude-sonnet-5-5, secret: K }
prompt: hi
tools:
  aide: { machine: ./aide.yaml }
`,
		"aide.yaml": `agent: aide
description: helps
model: { name: claude-sonnet-5-5, secret: K }
prompt: help
`,
		"boss.test.yaml": `test: boss.yaml
cases:
  aide stood in:
    jobs:
      aide: { output: helped }
      turn: { replies: [{ calls: [{ id: c1, name: aide, args: {} }] }, { text: fin }] }
    expect: { output: { reply: fin, conversation: <any>, tokens: <any> } }
  aide runs:
    jobs: { turn: { replies: [{ text: fin }] } }
`,
	})
	went(t, cases(t, filepath.Join(dir, "refund.test.yaml")), map[string][2]string{
		"paid":         {client.CaseOK, ""},
		"declined":     {client.CaseOK, ""},
		"not stood in": {client.CaseOK, ""},
		"no such job":  {client.CaseFails, "jobs.payment: no job of the machines of the case is named payment"},
	})
	went(t, cases(t, filepath.Join(dir, "order.test.yaml")), map[string][2]string{
		"every kind":        {client.CaseOK, ""},
		"called and run":    {client.CaseFails, "the machines kid (stages.fetch.job) and lookup (stages.fetch.job) each have a job named fetch"},
		"hook not stood in": {client.CaseOK, ""},
	})
	went(t, cases(t, filepath.Join(dir, "urgent.test.yaml")), map[string][2]string{"urgent": {client.CaseOK, ""}})
	went(t, cases(t, filepath.Join(dir, "agent.test.yaml")), map[string][2]string{
		"looks up":        {client.CaseOK, ""},
		"too few replies": {client.CaseOK, ""},
	})
	went(t, cases(t, filepath.Join(dir, "tree.test.yaml")), map[string][2]string{"looks up in its tree": {client.CaseOK, ""}})
	went(t, cases(t, filepath.Join(dir, "boss.test.yaml")), map[string][2]string{
		"aide stood in": {client.CaseOK, ""},
		"aide runs":     {client.CaseFails, "the machines aide (turn) and boss (turn) each have a job named turn"},
	})
}

func Test_client_steps_wait_until_the_run_takes_them(t *testing.T) {
	dir := written(t, map[string]string{
		"refund.yaml": refund,
		"pay.js":      pay,
		// A chart that is sent go only once its job has ended.
		"door.yaml": `statechart: door
initial: opening
states:
  opening:
    job: { script: ./slow.js }
    on: { done: open }
  open:
    on: { go: shut }
  shut: { end: done, output: shut }
`,
		"slow.js": "const until = Date.now() + 300\nwhile (Date.now() < until) {}\nreturn 1\n",
		"refund.test.yaml": `test: refund.yaml
cases:
  wrong ticket:
    input: { order: A1, amount: 30 }
    steps:
      - { reply: nope, ticket: approve, refused: not waiting on that ticket }
      - { reply: approve, value: { ok: false } }
      - { reply: approve, status: done, refused: has ended }
    expect: { output: { paid: 0 } }
  waits for a ticket that never comes:
    input: { order: A1, amount: 30 }
    steps:
      - { reply: confirm }
      - { reply: approve, value: { ok: false } }
  cancelled:
    input: { order: A1, amount: 30 }
    steps:
      - { ticket: approve }
      - { cancel: true }
    expect: { status: cancelled }
  a refusal wanted:
    input: { order: A1, amount: 30 }
    steps:
      - { reply: approve, value: { ok: false }, refused: not waiting }
`,
		// A keyed chart that answers a call only once it is sent go.
		"box.yaml": `statechart: box
lifetime: keyed
initial: open
states:
  open:
    on: { call: holding }
  holding:
    output: "${event.from}"
    on:
      go: { go: open, send: { to: "${states.holding.output}", event: got, data: 7 } }
`,
		"ask.yaml": `flow: ask
allow: [send:box]
stages:
  read:
    job: { call: box, key: a, timeout: 5m }
output: ${stages.read.output}
`,
		// A step is taken while the call waits for its answer.
		"ask.test.yaml": `test: ask.yaml
in: .
at: /shop
cases:
  answered after a send:
    steps: [{ send: go, to: "/shop/box#a" }]
    expect: { output: 7 }
  times out:
    steps: [{ wait: 6m }]
    expect: { status: failed, error: no answer came within the job's time }
`,
		"door.test.yaml": `test: door.yaml
cases:
  sent once still:
    steps: [{ send: go }]
    expect: { output: shut }
  sent to no rule:
    steps: [{ send: knock }]
    expect: { status: running }
`,
	})
	went(t, cases(t, filepath.Join(dir, "refund.test.yaml")), map[string][2]string{
		"wrong ticket":                        {client.CaseOK, ""},
		"waits for a ticket that never comes": {client.CaseFails, "step 1 (reply confirm): waited for the run tested waiting on the ticket confirm, and no job, timer or message is outstanding"},
		"cancelled":                           {client.CaseOK, ""},
		"a refusal wanted":                    {client.CaseFails, `the reply was taken, and is to be refused with "not waiting"`},
	})
	went(t, cases(t, filepath.Join(dir, "door.test.yaml")), map[string][2]string{
		"sent once still": {client.CaseOK, ""},
		"sent to no rule": {client.CaseFails, "; the machine had no rule for it"},
	})
	went(t, cases(t, filepath.Join(dir, "ask.test.yaml")), map[string][2]string{
		"answered after a send": {client.CaseOK, ""},
		"times out":             {client.CaseOK, ""},
	})
	// The steps stop at one that never came, and the run is checked as it
	// stands.
	if why := cases(t, filepath.Join(dir, "refund.test.yaml"))["waits for a ticket that never comes"].Why; len(why) != 2 || !strings.Contains(why[1], "status is running, want done: it waits on the ticket approve") {
		t.Errorf("a case whose step never came gave:\n%s", strings.Join(why, "\n"))
	}
}

func Test_client_the_case_clock_moves_timers(t *testing.T) {
	dir := written(t, map[string]string{
		"night.yaml": `statechart: night
initial: day
states:
  day:
    timers: { dark: "22:00 UTC" }
    on: { dark: evening }
  evening:
    job: { script: ./now.js }
    timers: { late: 15m }
    on: { late: over }
  over: { end: done, output: "${states.evening.output}" }
`,
		"now.js": "return new Date().getUTCFullYear()\n",
		"retry.yaml": `statechart: retry
initial: trying
states:
  trying:
    job: { script: ./now.js, restart: { limit: 2, delay: 1h } }
    on: { failed: broken }
  broken: { end: failed }
`,
		"retry.test.yaml": `test: retry.yaml
cases:
  waits out the delays:
    jobs: { trying: { error: not yet } }
    steps: [{ wait: 1h }, { wait: 1h }]
    expect: { status: failed }
  still waiting:
    jobs: { trying: { error: not yet } }
    steps: [{ wait: 1h }]
    expect: { status: running }
`,
		"night.test.yaml": `test: night.yaml
cases:
  at ten:
    clock: 2026-11-30T21:59:00Z
    steps:
      - wait: 2m
      - wait: 15m
    expect: { output: ` + time.Now().UTC().Format("2006") + ` }
  too soon:
    clock: 2026-11-30T21:59:00Z
    steps:
      - wait: 2m
      - wait: 13m
    expect: { status: running }
`,
	})
	went(t, cases(t, filepath.Join(dir, "night.test.yaml")), map[string][2]string{
		"at ten":   {client.CaseOK, ""},
		"too soon": {client.CaseOK, ""},
	})
	went(t, cases(t, filepath.Join(dir, "retry.test.yaml")), map[string][2]string{
		"waits out the delays": {client.CaseOK, ""},
		"still waiting":        {client.CaseOK, ""},
	})
}

func Test_client_expect_checks_how_the_run_ended(t *testing.T) {
	dir := written(t, map[string]string{
		"refund.yaml": refund,
		"pay.js":      pay,
		"bad.yaml":    "statechart: bad\nstates:\n  a: { on: { go: b } }\n  b: { end: done }\n",
		"steady.yaml": "statechart: steady\nlifetime: singleton\ninitial: idle\nstates:\n  idle: { on: { poke: idle } }\n",
		"refund.test.yaml": `test: refund.yaml
cases:
  wrong output:
    input: { order: A1, amount: 30 }
    jobs: { paying: { output: { id: r-77 } } }
    steps: [{ reply: approve, value: { ok: true } }]
    expect: { output: { paid: 30, receipt: r-78 } }
  wrong status:
    input: { order: A1, amount: 30 }
    jobs: { paying: { error: card declined } }
    steps: [{ reply: approve, value: { ok: true } }]
  in the record:
    input: { order: A1, amount: 30 }
    jobs: { paying: { output: { id: r-77 } } }
    steps: [{ reply: approve, value: { ok: true } }]
    expect:
      output: { paid: 30, receipt: { <contains>: r- } }
      record:
        - { machine: refund, event: { name: approve } }
        - { machine: refund, event: { name: timer }, absent: true }
  not absent:
    input: { order: A1, amount: 30 }
    jobs: { paying: { output: { id: r-77 } } }
    steps: [{ reply: approve, value: { ok: true } }]
    expect:
      output: <any>
      record: [{ machine: refund, event: { name: approve }, absent: true }]
  known to be wrong:
    input: { order: A1, amount: 30 }
    steps: [{ reply: approve, value: { ok: false } }]
    expect: { output: { paid: 1 } }
    finding: the refund pays nothing
  marked and right:
    input: { order: A1, amount: 30 }
    steps: [{ reply: approve, value: { ok: false } }]
    expect: { output: { paid: 0 } }
    finding: the refund pays nothing
`,
		"bad.test.yaml":    "test: bad.yaml\ncases:\n  refused:\n    expect: { refused: initial }\n  run:\n    expect: {}\n",
		"steady.test.yaml": "test: steady.yaml\ncases:\n  stays:\n    steps: [{ send: poke }]\n    expect: { status: running }\n",
	})
	went(t, cases(t, filepath.Join(dir, "refund.test.yaml")), map[string][2]string{
		"wrong output":      {client.CaseFails, "output.receipt is \"r-77\", want \"r-78\"\n  the output is {\"paid\":30,\"receipt\":\"r-77\"}\n  want          {\"paid\":30,\"receipt\":\"r-78\"}"},
		"wrong status":      {client.CaseFails, "status is failed, want done: the chart reached unpaid"},
		"in the record":     {client.CaseOK, ""},
		"not absent":        {client.CaseFails, `record: {"machine":"refund","event":{"name":"approve"},"absent":true} is there, and should not be`},
		"known to be wrong": {client.CaseFinding, "finding: the refund pays nothing"},
		"marked and right":  {client.CaseFails, "the case passes, and is marked as a finding: the refund pays nothing"},
	})
	went(t, cases(t, filepath.Join(dir, "bad.test.yaml")), map[string][2]string{
		"refused": {client.CaseOK, ""},
		"run":     {client.CaseFails, "the machine has a problem, and nothing runs"},
	})
	went(t, cases(t, filepath.Join(dir, "steady.test.yaml")), map[string][2]string{"stays": {client.CaseOK, ""}})
}

// A case whose run waits names each send that was not delivered, and a
// machine tested alone that sent to a location of its tree is told to give
// in:.
func Test_client_a_waiting_case_names_the_send_not_delivered(t *testing.T) {
	const asker = `statechart: asker
allow: [send:server]
initial: asking
states:
  asking:
    entry: { send: { to: { at: server }, event: request } }
    on: { reply: answered }
  answered: { end: done }
`
	dir := written(t, map[string]string{
		"asker.yaml":             asker,
		"asker.test.yaml":        "test: asker.yaml\ncases:\n  alone: {}\n",
		"closed/asker.yaml":      asker,
		"closed/server.yaml":     "statechart: server\nlifetime: singleton\nreceive: [other]\ninitial: ready\nstates:\n  ready: { on: { request: ready } }\n",
		"closed/asker.test.yaml": "test: asker.yaml\nin: .\ncases:\n  refused: {}\n",
	})
	const waits = "status is running, want done: no job, timer or message is outstanding\n  the event request sent to "
	alone := cases(t, filepath.Join(dir, "asker.test.yaml"))
	went(t, alone, map[string][2]string{"alone": {client.CaseFails, waits + "/asker/server was not delivered: nothing is recorded at /asker/server\n" +
		"  asker.yaml ran alone: give in:, the directory of the tree it is in"}})
	refused := cases(t, filepath.Join(dir, "closed", "asker.test.yaml"))
	went(t, refused, map[string][2]string{"refused": {client.CaseFails, waits + "/closed/server was not delivered: "}})
	if why := strings.Join(refused["refused"].Why, "\n"); strings.Contains(why, "ran alone") {
		t.Errorf("a case with in: is told to give it:\n%s", why)
	}
}

// Each case runs with roles and a store of its own: a value one case sets
// is not there in the next.
func Test_client_test_cases_share_nothing(t *testing.T) {
	dir := written(t, map[string]string{
		"reads.yaml": "flow: reads\nstages:\n  read: { job: { script: ./echo.js, input: { hub: \"${values.HUB}\" } } }\noutput: ${stages.read.output}\n",
		"echo.js":    "return input",
		"reads.test.yaml": `test: reads.yaml
cases:
  set:
    values: { HUB: here }
    expect: { output: { hub: here } }
  not set:
    expect: { status: failed, error: HUB }
`,
	})
	went(t, cases(t, filepath.Join(dir, "reads.test.yaml")), map[string][2]string{
		"set":     {client.CaseOK, ""},
		"not set": {client.CaseOK, ""},
	})
}

// A step is taken when the run can take it, however long its job takes: a
// send waits for the job before it, and no step waits a fixed time.
func Test_client_test_step_waits_for_the_run(t *testing.T) {
	dir := written(t, map[string]string{
		"door.yaml": `statechart: door
initial: opening
states:
  opening:
    job: { script: ./slow.js }
    on: { done: open }
  open:
    on: { go: shut }
  shut: { end: done, output: shut }
`,
		"slow.js":        "const until = Date.now() + 2500\nwhile (Date.now() < until) {}\nreturn 1\n",
		"door.test.yaml": "test: door.yaml\ncases:\n  slow job:\n    steps: [{ send: go }]\n    expect: { output: shut }\n",
	})
	went(t, cases(t, filepath.Join(dir, "door.test.yaml")), map[string][2]string{"slow job": {client.CaseOK, ""}})
}

// A test file has no location: a tree's directory holds it, and no machine
// of the tree is at its path.
func Test_machine_test_file_has_no_location(t *testing.T) {
	dir := written(t, map[string]string{
		"hello.yaml":           "flow: hello\nstages:\n  say: { job: { script: ./echo.js } }\n",
		"echo.js":              "return input",
		"hello.test.yaml":      "test: hello.yaml\ncases:\n  says: {}\n",
		"deep/other.test.yaml": "not a machine at all: [",
	})
	tree, err := client.ReadTree(dir, "/t")
	if err != nil {
		t.Fatal(err)
	}
	if len(tree.Machines) != 1 || tree.Machines[0].Path != "hello.yaml" || strings.Join(tree.Tests, " ") != "deep/other.test.yaml hello.test.yaml" {
		t.Errorf("the tree has the machines %v and the tests %v", tree.Machines, tree.Tests)
	}
}

// A test file for a script gives the script's job its permissions, and one
// for a definition takes none.
func Test_client_a_scripts_test_file_gives_its_permissions(t *testing.T) {
	dir := written(t, map[string]string{
		"reads.js":          `return fs.read(input.file)`,
		"note.txt":          "hello",
		"hello.yaml":        "flow: hello\nstages:\n  say: { job: { script: ./reads.js } }\n",
		"allowed.test.yaml": "test: reads.js\nallow: [fs.read:FILE]\ncases:\n  reads:\n    input: { file: FILE }\n    expect: { output: hello }\n",
		"denied.test.yaml":  "test: reads.js\ncases:\n  reads:\n    input: { file: FILE }\n    expect: { status: failed, failure: denied }\n",
		"machine.test.yaml": "test: hello.yaml\nallow: [fs.read:FILE]\ncases:\n  says: {}\n",
	})
	for _, name := range []string{"allowed.test.yaml", "denied.test.yaml", "machine.test.yaml"} {
		src, _ := os.ReadFile(filepath.Join(dir, name))
		text := strings.ReplaceAll(string(src), "FILE", filepath.Join(dir, "note.txt"))
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	went(t, cases(t, filepath.Join(dir, "allowed.test.yaml")), map[string][2]string{"reads": {client.CaseOK, ""}})
	went(t, cases(t, filepath.Join(dir, "denied.test.yaml")), map[string][2]string{"reads": {client.CaseOK, ""}})
	_, err := client.ReadTests(filepath.Join(dir, "machine.test.yaml"))
	if err == nil || err.Error() != "allow: applies to a script; a definition gives its jobs their own" {
		t.Errorf("a definition's test file with allow: is refused with %v", err)
	}
}

// A test file's directory is the directory its case is run from: a script
// outside it is read in its own directory, as corbie test reads one.
func TestATestFileReadsAScriptOutsideItsDirectory(t *testing.T) {
	dir := written(t, map[string]string{
		"src/sq.js":           `return require("./lib/m.js").sq(input.n)`,
		"src/lib/m.js":        `exports.sq = n => n * n`,
		"tests/sq.test.yaml":  "test: ../src/sq.js\nfiles: [./lib/m.js]\ncases:\n  nine: { input: { n: 3 }, expect: { output: 9 } }\n",
		"tests/bad.yaml":      "flow: bad\nstages:\n  s: { job: { script: ./s.js } }\n  t: { nope: 1 }\n",
		"tests/bad.test.yaml": "test: bad.yaml\ncases:\n  stood: { jobs: { s: { output: 1 } } }\n",
	})
	went(t, cases(t, filepath.Join(dir, "tests", "sq.test.yaml")), map[string][2]string{"nine": {client.CaseOK, ""}})
	// A machine with a problem gives its problem, not that a stand-in has no job.
	got := cases(t, filepath.Join(dir, "tests", "bad.test.yaml"))
	if why := strings.Join(got["stood"].Why, "\n"); strings.Contains(why, "no job") || !strings.Contains(why, "nope") {
		t.Errorf("the machine with a problem gave %s", why)
	}
}

// A case is named by its key as it is written, and keeps what it is given.
func Test_client_a_case_is_named_as_its_key_is_written(t *testing.T) {
	dir := written(t, map[string]string{
		"echo.yaml": "flow: echo\ninput: { v: number }\nstages:\n  e: { job: { script: ./e.js, input: \"${input}\" } }\noutput: ${stages.e.output}\n",
		"e.js":      "return input.v\n",
		"echo.test.yaml": `test: echo.yaml
cases:
  null: { input: { v: 5 }, expect: { output: 5 } }
  ~: { input: { v: 6 }, expect: { output: 6 } }
`,
	})
	f, err := client.ReadTests(filepath.Join(dir, "echo.test.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Cases) != 2 || f.Cases[0].Name != "null" || f.Cases[1].Name != "~" {
		t.Fatalf("the cases are %+v", f.Cases)
	}
	went(t, cases(t, filepath.Join(dir, "echo.test.yaml")), map[string][2]string{
		"null": {client.CaseOK, ""},
		"~":    {client.CaseOK, ""},
	})
}

// A case gives a file as input, and a stand-in emits, gives a file as a
// blob, and fails as the runner fails a job: past its time, or refused.
func TestAFileOfACaseIsNamedFromTheTestFilesDirectory(t *testing.T) {
	outside := written(t, map[string]string{"in.csv": "a,b\n"})
	absolute, _ := json.Marshal(filepath.Join(outside, "in.csv"))
	dir := written(t, map[string]string{
		"f.yaml": `flow: f
input: { report: blob }
stages:
  gen: { job: { script: ./gen.js } }
  count: { job: { script: ./count.js, input: "${input.report}" } }
output: "${stages.count.output}"
`,
		"gen.js":     `return { n: 1 }`,
		"count.js":   `return blobs.read(input).length`,
		"sub/in.csv": "a,b\n1,2\n",
		"sub/f.test.yaml": `test: ../f.yaml
cases:
  above:
    files: { report: ../sub/in.csv }
    expect: { output: 8 }
  absolute:
    files: { report: ` + string(absolute) + ` }
  stood in:
    files: { report: in.csv }
    jobs: { gen: { output: {}, files: { body: ` + string(absolute) + ` } } }
`,
	})
	refused := "is absolute: a file is named from the test file's directory"
	went(t, cases(t, filepath.Join(dir, "sub", "f.test.yaml")), map[string][2]string{
		"above": {"ok", ""}, "absolute": {"fails", refused}, "stood in": {"fails", refused},
	})
}

func TestACaseGivesFilesAndAStandInEmitsAndFails(t *testing.T) {
	dir := written(t, map[string]string{
		"f.yaml": `flow: f
input: { report: blob }
stages:
  gen: { job: { script: ./gen.js, timeout: 30s } }
  use: { each: { emitted: gen }, job: { script: ./use.js, input: "${item}" } }
  count: { job: { script: ./count.js, input: { report: "${input.report}", made: "${stages.gen.output}" } } }
  late:
    when: "${stages.gen.failed}"
    job: { script: ./use.js, input: "${stages.gen.status}" }
output: { got: "${stages.use.output}", n: "${stages.count.output}", late: "${stages.late.output}" }
`,
		"gen.js":   `emit("n", 1); return { body: blobs.make("x") }`,
		"use.js":   `return input + "0"`,
		"count.js": `return [blobs.read(input.report).length, input.made && blobs.read(input.made.body)]`,
		"in.csv":   "a,b\n1,2\n",
		"f.test.yaml": `test: f.yaml
cases:
  real:
    files: { report: in.csv }
    expect: { output: { got: [{ item: 1, output: "10" }], n: [8, x], late: null } }
  stood in:
    files: { report: in.csv }
    jobs:
      gen: { output: { n: 1 }, files: { body: in.csv }, emit: [{ name: n, data: 2 }, { name: n, data: 3 }] }
    expect:
      output: { got: [{ item: 2, output: "20" }, { item: 3, output: "30" }], n: [8, "a,b\n1,2\n"], late: null }
  timed out:
    files: { report: in.csv }
    jobs: { gen: { failure: timeout } }
    expect: { output: { got: [], n: null, late: timeout0 } }
  denied:
    files: { report: in.csv }
    jobs: { gen: { failure: denied } }
    expect: { output: { got: [], n: null, late: denied0 } }
  no file:
    files: { report: missing.csv }
`,
		"bad.test.yaml": `test: f.yaml
cases:
  both:
    jobs: { gen: { failure: timeout, error: x } }
`,
	})
	went(t, cases(t, filepath.Join(dir, "f.test.yaml")), map[string][2]string{
		"real": {"ok", ""}, "stood in": {"ok", ""}, "timed out": {"ok", ""}, "denied": {"ok", ""},
		"no file": {"fails", "missing.csv"},
	})
	if _, err := client.ReadTests(filepath.Join(dir, "bad.test.yaml")); err == nil ||
		!strings.Contains(err.Error(), "a stand-in gives one of output:, error:, failure: and replies:") {
		t.Fatalf("a stand-in with a failure and an error gave %v", err)
	}
}
