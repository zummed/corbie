package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// A refund is approved by a ticket and paid by an http job, which each case
// stands in for.
var refundFiles = map[string]string{
	"refund.yaml": `statechart: refund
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
`,
	"pay.js": `return http.post("https://pay.example.com/refunds", { json: input, as: "json" }).body`,
	"refund.test.yaml": `test: refund.yaml
cases:
  approved:
    input: { order: A1, amount: 30 }
    jobs:
      paying: { output: { id: r-77 } }
    steps:
      - reply: approve
        value: { ok: true }
    expect:
      output: { paid: 30, receipt: r-77 }
  refused:
    input: { order: A1, amount: 30 }
    steps:
      - reply: approve
        value: { ok: false }
    expect:
      output: { paid: 0 }
`,
}

func Test_client_test_file_runs_its_cases(t *testing.T) {
	m := machine{t, filepath.Join(t.TempDir(), "config")}
	dir := files(t, refundFiles)
	file := filepath.Join(dir, "refund.test.yaml")
	want := file + "\n  approved  ok\n  refused   ok\n2 of 2 cases ok\n"
	if out := m.ok("", "test", file); out != want {
		t.Errorf("corbie test printed:\n%s\nwant:\n%s", out, want)
	}
	var printed struct {
		Tests []struct {
			File  string
			Cases []struct{ Case, Outcome string }
		}
	}
	if err := json.Unmarshal([]byte(m.ok("", "test", file, "--json")), &printed); err != nil || len(printed.Tests) != 1 ||
		len(printed.Tests[0].Cases) != 2 || printed.Tests[0].Cases[1].Outcome != "ok" {
		t.Errorf("corbie test --json printed %+v (%v)", printed, err)
	}
	// A case that fails names the field, the value and the value wanted,
	// and the command fails.
	wrong := files(t, map[string]string{"refund.yaml": refundFiles["refund.yaml"], "pay.js": refundFiles["pay.js"],
		"refund.test.yaml": strings.Replace(refundFiles["refund.test.yaml"], "receipt: r-77 }", "receipt: r-78 }", 1)})
	file = filepath.Join(wrong, "refund.test.yaml")
	status, out, said := m.run("", "test", file)
	want = file + `
  approved  fails
    output.receipt is "r-77", want "r-78"
      the output is {"paid":30,"receipt":"r-77"}
      want          {"paid":30,"receipt":"r-78"}
  refused   ok
1 of 2 cases ok
`
	if status != 1 || out != want || said != "" {
		t.Errorf("corbie test ended %d and printed:\n%s%s\nwant:\n%s", status, out, said, want)
	}
	// A test file written wrong says each thing wrong with it, and runs no
	// case.
	bad := files(t, map[string]string{"x.test.yaml": "test: refund.yaml\ncases:\n  one:\n    steps: [{ reply: a, send: b }]\n  two:\n    expect: { status: over }\n"})
	status, out, _ = m.run("", "test", filepath.Join(bad, "x.test.yaml"))
	if status != 1 || !strings.Contains(out, "cases.one: steps[0]: a step is one of reply:") || !strings.Contains(out, `cases.two: expect.status: "over" is done`) || strings.Contains(out, "cases ok") {
		t.Errorf("corbie test of a test file written wrong ended %d and printed:\n%s", status, out)
	}
	// A field of the wrong kind is named by its line and its place, as
	// the file writes it.
	bad = files(t, map[string]string{"x.test.yaml": "test: refund.yaml\ncases:\n  one:\n    clock: { at: 1 }\n    steps: [{ wait: [1] }]\n    nope: 1\n  two: [\n"})
	status, out, _ = m.run("", "test", filepath.Join(bad, "x.test.yaml"))
	if want := filepath.Join(bad, "x.test.yaml") + "\n    line 7: did not find expected node content\n"; status != 1 || out != want {
		t.Errorf("corbie test of a test file that is not YAML ended %d and printed:\n%s", status, out)
	}
	bad = files(t, map[string]string{"x.test.yaml": "test: refund.yaml\ncases:\n  one:\n    clock: { at: 1 }\n    steps: [{ wait: [1] }]\n    nope: 1\n    jobs: { turn: { replies: [{ txt: hi }] } }\n"})
	status, out, _ = m.run("", "test", filepath.Join(bad, "x.test.yaml"))
	want = filepath.Join(bad, "x.test.yaml") + `
    line 4: cases.one.clock: takes one value, and a mapping is written
    line 5: cases.one.steps[0].wait: takes one value, and a list is written
    line 6: cases.one.nope: no field has this name
    line 7: cases.one.jobs.turn.replies[0].txt: no field has this name
`
	if status != 1 || out != want {
		t.Errorf("corbie test of a test file with fields of the wrong kind ended %d and printed:\n%s", status, out)
	}
	if status, _, said := m.run("", "test", file, "--input", "{}"); status != 2 || !strings.Contains(said, "a directory or a test file takes no flag of a start") {
		t.Errorf("corbie test with a test file and --input ended %d and said %q", status, said)
	}
}

func Test_client_test_runs_the_test_files_of_a_directory(t *testing.T) {
	m := machine{t, filepath.Join(t.TempDir(), "config")}
	dir := t.TempDir()
	for name, text := range refundFiles {
		if err := os.MkdirAll(filepath.Join(dir, "shop"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "shop", name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	from, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(from) }()
	status, out, said := m.run("", "test", "shop")
	want := `shop/refund.yaml  ok
shop/refund.test.yaml
  approved  ok
  refused   ok
2 of 2 cases ok
`
	if status != 0 || out != want {
		t.Errorf("corbie test <dir> ended %d and printed:\n%s%s\nwant:\n%s", status, out, said, want)
	}
	// A machine with a problem fails the command, and the cases still run.
	if err := os.WriteFile(filepath.Join(dir, "shop", "broken.yaml"), []byte("flow: broken\nstages: 3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	status, out, said = m.run("", "test", "shop")
	if status != 1 || !strings.Contains(out, "shop/broken.yaml\n    line 2: stages:") || !strings.HasSuffix(out, "2 of 2 cases ok\n") ||
		!strings.Contains(said, "1 of 2 files have problems") {
		t.Errorf("corbie test <dir> with a broken machine ended %d and printed:\n%s%s", status, out, said)
	}
}

// A path and a used entry with a control character are printed in quotes,
// escaped, each in its own line.
func TestAControlCharacterIsPrintedEscaped(t *testing.T) {
	m := machine{t, filepath.Join(t.TempDir(), "config")}
	dir := files(t, map[string]string{
		"t/c\rd.yaml": "flow: d\nstages: { s: { job: { script: ./w.js } } }\n",
		"t/w.js":      "return 1\n",
		"w.js":        "fs.write('n\\r\\nm.txt', { text: 'x' })\nreturn 1\n",
	})
	status, out, said := m.run("", "test", filepath.Join(dir, "t"))
	if want := strconv.Quote(filepath.ToSlash(filepath.Join(dir, "t", "c\rd.yaml"))) + "\n    not a name a store can hold"; status != 1 || !strings.HasPrefix(out, want) {
		t.Errorf("corbie test of a directory ended %d and printed:\n%q%s\nwant:\n%q", status, out, said, want)
	}
	status, out, said = m.run("", "test", filepath.Join(dir, "w.js"), "--allow", "all")
	if want := `  used: "fs.write:n\r\nm.txt"` + "\n"; status != 0 || !strings.HasSuffix(out, want) {
		t.Errorf("corbie test of a script ended %d and printed:\n%q%s", status, out, said)
	}
}

// A machine only a test runs, under a directory whose name starts with a
// dot, runs with the test file's directory as its context, when corbie test
// is given that directory by a relative path.
func TestTestOfARelativeDirectory(t *testing.T) {
	m := machine{t, filepath.Join(t.TempDir(), "config")}
	dir := files(t, map[string]string{
		"shop/price.yaml":       "flow: price\nstages:\n  a: { job: ./a.js }\noutput: ${stages.a.output}\n",
		"shop/a.js":             "return 3",
		"shop/.test/drive.yaml": "flow: drive\nstages:\n  p: { job: { machine: price.yaml } }\noutput: ${stages.p.output}\n",
		"shop/drive.test.yaml":  "test: .test/drive.yaml\ncases:\n  one:\n    expect: { output: 3 }\n",
	})
	t.Chdir(dir)
	if out := m.ok("", "test", "shop"); !strings.Contains(out, "1 of 1 cases ok") {
		t.Errorf("corbie test printed:\n%s", out)
	}
}
