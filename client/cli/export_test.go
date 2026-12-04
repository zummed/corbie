package cli_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// corbie run export writes a tree's files into a directory: every file the
// directory held when it was submitted, a file no machine names among them.
// It writes only the files that differ, removes none, and prints each file
// of the directory that the tree does not hold.
func Test_client_export_writes_a_trees_files(t *testing.T) {
	m, _ := working(t, "all")
	dir := files(t, map[string]string{
		"home/hello.yaml":     hello,
		"home/greet.js":       `return "hello, " + input.name`,
		"home/notes/README":   "what the house is for\n",
		"home/.packs/a.yaml":  "notes: []\n",
		"home/.git/HEAD":      "ref: refs/heads/main\n",
		"home/.corbie/config": "private\n",
	})
	home := filepath.Join(dir, "home")
	m.ok("", "run", "submit", home)

	out := filepath.Join(t.TempDir(), "copy")
	printed := m.ok("", "run", "export", "/home", out)
	want := regexp.MustCompile(`^\.packs/a\.yaml   written\ngreet\.js        written\nhello\.yaml      written\nnotes/README    written\n/home is at version [0-9a-f]{64}\n$`)
	if !want.MatchString(printed) {
		t.Fatalf("the export printed:\n%s", printed)
	}
	for name, contents := range map[string]string{"hello.yaml": hello, "greet.js": `return "hello, " + input.name`, "notes/README": "what the house is for\n", ".packs/a.yaml": "notes: []\n"} {
		if got, err := os.ReadFile(filepath.Join(out, name)); err != nil || string(got) != contents {
			t.Errorf("the export wrote %s as %q: %v", name, got, err)
		}
	}
	for _, name := range []string{".git", ".corbie"} {
		if _, err := os.Stat(filepath.Join(out, name)); err == nil {
			t.Errorf("the export wrote %s", name)
		}
	}
	version := printed[strings.LastIndex(printed, " ")+1:]

	// Done again, it writes the one file that differs and names the one the
	// tree does not hold.
	if err := os.WriteFile(filepath.Join(out, "greet.js"), []byte("return 1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(out, "extra.txt"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	if again := m.ok("", "run", "export", "/home", out); again != "greet.js    written\nextra.txt   not in the tree\n/home is at version "+version {
		t.Fatalf("the second export printed:\n%s", again)
	}
	if got, _ := os.ReadFile(filepath.Join(out, "extra.txt")); string(got) != "mine" {
		t.Errorf("the export changed extra.txt to %q", got)
	}

	// The tree's version follows its files, and is the same for the same
	// files.
	if err := os.WriteFile(filepath.Join(home, "notes/README"), []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.ok("", "run", "submit", home)
	if changed := m.ok("", "run", "export", "/home", t.TempDir()); strings.HasSuffix(changed, version) || !strings.Contains(changed, "notes/README    written\n") {
		t.Fatalf("after a changed file the export printed:\n%s", changed)
	}

	if status, out, said := m.run("", "run", "export", "/nowhere", t.TempDir()); status == 0 || !strings.Contains(out+said, "no tree is recorded at /nowhere") {
		t.Errorf("an export of no tree ended %d, printed %s and said %s", status, out, said)
	}
	for says, args := range map[string][]string{
		"name the prefix of one tree, as /home, and":               {"run", "export"},
		"/ is never a tree":                                        {"run", "export", "/"},
		`the location "home" does not start with /`:                {"run", "export", "home"},
		"name the prefix of one tree, as /home, and the directory": {"run", "export", "/a", "b", "c"},
	} {
		if status, _, said := m.run("", args...); status != 2 || !strings.Contains(said, says) {
			t.Errorf("corbie %s ended %d and said %s", strings.Join(args, " "), status, said)
		}
	}
}

// corbie run diff compares a tree's files with a directory and writes
// nothing: it ends 0 when they hold the same files. corbie run submit
// --force marks the submit forced, which a tree that no job changed takes
// as any other.
func Test_client_diff_compares_a_tree_with_a_directory(t *testing.T) {
	m, _ := working(t, "all")
	dir := files(t, map[string]string{"home/hello.yaml": hello, "home/greet.js": `return "hello, " + input.name`,
		"home/.corbieignore": "node_modules/\n", "home/node_modules/x/index.js": "x"})
	home := filepath.Join(dir, "home")
	m.ok("", "run", "submit", home)
	// A path .corbieignore lists is not sent, and the diff and the export
	// pass over it.
	if err := os.WriteFile(filepath.Join(home, "node_modules", "y.js"), []byte("y"), 0o644); err != nil {
		t.Fatal(err)
	}
	same := m.ok("", "run", "diff", "/home", home)
	if !regexp.MustCompile(`^/home is at version [0-9a-f]{64}\n$`).MatchString(same) {
		t.Fatalf("the diff of the same files printed:\n%s", same)
	}
	if out := m.ok("", "run", "export", "/home", home); strings.Contains(out, "node_modules") {
		t.Fatalf("the export printed:\n%s", out)
	}
	// A file the tree holds from before it was listed is not written over
	// the directory's own.
	if err := os.WriteFile(filepath.Join(home, ".env"), []byte("KEY=old"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.ok("", "run", "submit", home)
	for name, text := range map[string]string{".env": "KEY=new", ".corbieignore": "node_modules/\n.env\n"} {
		if err := os.WriteFile(filepath.Join(home, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if out := m.ok("", "run", "export", "/home", home); strings.Contains(out, ".env ") {
		t.Fatalf("the export printed:\n%s", out)
	}
	if got, _ := os.ReadFile(filepath.Join(home, ".env")); string(got) != "KEY=new" {
		t.Fatalf("the export wrote .env as %q", got)
	}
	m.ok("", "run", "submit", home)
	if err := os.WriteFile(filepath.Join(home, "greet.js"), []byte("return 1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if status, out, _ := m.run("", "run", "diff", "/home", home); status != 1 || !strings.HasPrefix(out, "greet.js   differs\n/home is at version ") {
		t.Fatalf("the diff ended %d: %s", status, out)
	}
	if got, _ := os.ReadFile(filepath.Join(home, "greet.js")); string(got) != "return 1" {
		t.Errorf("the diff changed greet.js to %q", got)
	}
	m.ok("", "run", "submit", home, "--force")
	m.ok("", "run", "diff", "/home", home)
}
