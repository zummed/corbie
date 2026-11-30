package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A job that names a tree reads the tree's files, finds what is wrong with a
// file that is no machine, and submits the tree: a file written, a file
// added and a file removed, the others as they were. The changed machine
// then runs, an export gives the new files, and a submit from the tree's
// directory is refused until the export has written them there.
func TestJobReadsAndSubmitsATree(t *testing.T) {
	m, _ := working(t, "all")
	dir := files(t, map[string]string{
		"home/hall.yaml":      "# The hall's light.\nflow: hall\nstages:\n  say: { job: { script: ./hall.js } }\noutput: ${stages.say.output}\n",
		"home/hall.js":        `return "the hall is dark"`,
		"home/notes.md":       "The hall has one light.\n",
		"builder/change.yaml": "flow: change\nstages:\n  change:\n    job:\n      script: ./change.js\n      trees: [/home]\n      allow: [at:/home]\noutput: ${stages.change.output}\n",
		"builder/change.js": `
			const tree = trees.list("/home")
			const text = trees.read("/home", { path: "hall.yaml" })
			const wrong = trees.check("/home", { files: { "stairs.yaml": "flow: stairs\nstages: 3\n" } })
			const stairs = "flow: stairs\nstages:\n  say: { job: { script: ./hall.js } }\n"
			trees.submit("/home", { files: { "hall.js": 'return "the hall is lit"', "stairs.yaml": stairs, "notes.md": null } })
			return { paths: tree.paths, version: tree.version.length, first: text.split("\n")[0], wrong }
		`,
	})
	home := filepath.Join(dir, "home")
	m.ok("", "run", "submit", home)
	m.ok("", "run", "submit", filepath.Join(dir, "builder"))

	out := m.ok("", "run", "start", "/builder/change", "--wait", "--json")
	var run struct {
		Status string
		Error  string
		Output struct {
			Paths   []string
			Version int
			First   string
			Wrong   []string
		}
	}
	if err := json.Unmarshal([]byte(out), &run); err != nil {
		t.Fatalf("the run printed %s: %v", out, err)
	}
	got := run.Output
	if run.Status != "done" || strings.Join(got.Paths, " ") != "hall.js hall.yaml notes.md" || got.Version != 64 || got.First != "# The hall's light." ||
		len(got.Wrong) != 1 || !strings.HasPrefix(got.Wrong[0], "stairs.yaml: ") {
		t.Fatalf("the job ended %s with %+v: %s", run.Status, got, run.Error)
	}
	// The controller records the tree after the job's result, in its next
	// pass.
	until(t, "the changed hall", func() bool {
		_, out, _ := m.run("", "run", "start", "/home/hall", "--wait")
		return strings.Contains(out, `output: "the hall is lit"`)
	})
	if out := m.ok("", "run", "start", "/home/stairs", "--wait"); !strings.Contains(out, "  done  ") {
		t.Errorf("the new machine ended %s", out)
	}
	copied := filepath.Join(t.TempDir(), "copy")
	if out := m.ok("", "run", "export", "/home", copied); !strings.Contains(out, "hall.js       written\nhall.yaml     written\nstairs.yaml   written\n") || strings.Contains(out, "notes.md") {
		t.Fatalf("the export printed:\n%s", out)
	}
	if text, _ := os.ReadFile(filepath.Join(copied, "hall.yaml")); !strings.HasPrefix(string(text), "# The hall's light.\n") {
		t.Errorf("the export wrote hall.yaml as %q", text)
	}
	// The directory lacks the job's change until an export.
	if status, out, said := m.run("", "run", "submit", home); status == 0 || !strings.Contains(out+said, "corbie run export /home "+home) {
		t.Fatalf("the directory's submit ended %d: %s%s", status, out, said)
	}
	m.ok("", "run", "export", "/home", home)
	if err := os.Remove(filepath.Join(home, "notes.md")); err != nil {
		t.Fatal(err)
	}
	if out := m.ok("", "run", "submit", home); !strings.Contains(out, "/home/stairs   transient   recorded") {
		t.Fatalf("after the export the directory's submit printed %s", out)
	}
}

// A job reads and submits a tree only when it names the tree in trees: and
// its own allow: holds at: for it. A script that reads a tree its job does
// not name, removes a file the tree lacks, or submits a file that is no
// machine fails, and the tree is as it was.
func TestJobNeedsToNameATreeAndBeAllowedIt(t *testing.T) {
	m, _ := working(t, "all")
	job := func(script, rest string) string {
		return "flow: f\nstages:\n  s:\n    job:\n      script: ./" + script + "\n" + rest + "output: ${stages.s.output}\n"
	}
	dir := files(t, map[string]string{
		"home/hall.yaml":    "flow: hall\nstages:\n  say: { job: { script: ./hall.js } }\noutput: ${stages.say.output}\n",
		"home/hall.js":      `return "dark"`,
		"b/unallowed.yaml":  job("list.js", "      trees: [/home]\n"),
		"b/unnamed.yaml":    job("list.js", "      allow: [at:/home]\n"),
		"b/list.js":         `return trees.list("/home").paths`,
		"b/absent.yaml":     job("absent.js", "      trees: [/home]\n      allow: [at:/home]\n"),
		"b/absent.js":       `trees.submit("/home", { files: { "nothing.md": null } })`,
		"b/broken.yaml":     job("broken.js", "      trees: [/home]\n      allow: [at:/home]\n"),
		"b/broken.js":       `trees.submit("/home", { files: { "hall.yaml": "flow: hall\nstages: 3\n" } })`,
		"b/outside.yaml":    job("outside.js", "      trees: [/home]\n      allow: [at:/home]\n"),
		"b/outside.js":      `trees.submit("/home", { files: { "../other/x.yaml": "flow: x\n" } })`,
		"b/twice.yaml":      job("twice.js", "      trees: [/home]\n      allow: [at:/home]\n"),
		"b/twice.js":        `trees.submit("/home", { files: {} }); trees.submit("/home", { files: {} })`,
		"b/fresh.yaml":      job("fresh.js", "      trees: [/made]\n      allow: [at:/made]\n"),
		"b/fresh.js":        `const t = trees.list("/made"); trees.submit("/made", { files: { "hello.yaml": "flow: hello\nstages:\n  s: { job: { script: ./hello.js } }\noutput: ${stages.s.output}\n", "hello.js": 'return "made"' } }); return t`,
		"b/expression.yaml": job("list.js", "      trees: [\"${stages.s.output}\"]\n"),
		"b/chosen.yaml":     "flow: chosen\ninput: { at: string }\nstages:\n  s:\n    job:\n      script: ./chosen.js\n      input: { at: \"${input.at}\" }\n      trees: [\"${input.at}\"]\n      allow: [\"at:${input.at}\"]\noutput: ${stages.s.output}\n",
		"b/chosen.js":       `return trees.list(input.at).paths`,
		"b/relative.yaml":   job("list.js", "      trees: [home]\n"),
		"b/of-a-call.yaml":  "flow: f\nstages:\n  s: { job: { call: unnamed, trees: [/home] } }\n",
	})
	m.ok("", "run", "submit", filepath.Join(dir, "home"))
	status, out, said := m.run("", "run", "submit", filepath.Join(dir, "b"))
	for _, want := range []string{"a tree's prefix is written out, or filled from the machine's input and from nothing else", `"home" is a tree, and a tree is named once by its prefix`, "memory, tags, files and trees belong to a script; a call has none"} {
		if status == 0 || !strings.Contains(out+said, want) {
			t.Errorf("the submit ended %d and lacks %q:\n%s%s", status, want, out, said)
		}
	}
	for at, want := range map[string]string{
		"/b/unallowed": "refused: at:/home",
		"/b/unnamed":   "the job does not name the tree /home",
		"/b/absent":    "the tree /home holds no file nothing.md to remove",
		"/b/broken":    "has a file that is no machine, and nothing is submitted: hall.yaml: ",
		"/b/outside":   "is not the path of a file in the tree /home",
		"/b/twice":     "a job submits a tree once",
	} {
		if status, out, said := m.run("", "run", "start", at, "--wait"); status == 0 || !strings.Contains(out+said, want) {
			t.Errorf("%s ended %d and lacks %q:\n%s%s", at, status, want, out, said)
		}
	}
	if out := m.ok("", "run", "start", "/home/hall", "--wait"); !strings.Contains(out, `output: "dark"`) {
		t.Errorf("after the refused jobs the hall gave %s", out)
	}
	// A tree's prefix may be filled from the machine's input, within what
	// the job's allow: and the ceiling hold.
	if out := m.ok("", "run", "start", "/b/chosen", "--input", `{"at": "/home"}`, "--wait"); !strings.Contains(out, `output: ["hall.js","hall.yaml"]`) {
		t.Errorf("a tree chosen by the input gave %s", out)
	}
	for _, at := range []string{"/", "home", "/ho*"} {
		if status, out, said := m.run("", "run", "start", "/b/chosen", "--input", `{"at": "`+at+`"}`, "--wait"); status == 0 || !strings.Contains(out+said, "failed") {
			t.Errorf("the tree %q ended %d: %s%s", at, status, out, said)
		}
	}
	// A prefix that holds no tree gives no files, and a submit there makes
	// the tree.
	if out := m.ok("", "run", "start", "/b/fresh", "--wait"); !strings.Contains(out, `output: {"paths":[],"version":""}`) {
		t.Fatalf("a job at a prefix with no tree gave %s", out)
	}
	until(t, "the made tree", func() bool {
		_, out, _ := m.run("", "run", "start", "/made/hello", "--wait")
		return strings.Contains(out, `output: "made"`)
	})
}
