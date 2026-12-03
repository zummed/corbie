package main

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var (
	named   = regexp.MustCompile("\\*Test:\\*\\s*(`[^`]+`(?:(?:,\\s*|,?\\s+and\\s+)`[^`]+`)*)")
	written = regexp.MustCompile(`(?m)^func (Test\w+)\(|\bt\.Run\("(Test\w+)"|\btest\("(Test\w+)"`)
	quoted  = regexp.MustCompile("`([^`]+)`")
	spelled = regexp.MustCompile(`^Test_((?:ui_)?[a-z]+)_\w+$`)
	// mentioned is a test's name anywhere in a rule's text.
	mentioned = regexp.MustCompile("`(Test\\w*)`")
)

// read gives each test written in a test file under root, with the files it
// is written in, and each rules file under root, with the tests' names it
// names: each name in a rule's *Test:* list, and each test's name written
// anywhere in a rule. It gives the areas that have a rules file, a UI area's
// with ui_ before it.
func read(t *testing.T, root string) (tests, rules map[string][]string, areas map[string]bool) {
	t.Helper()
	tests = map[string][]string{}
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != root && (d.Name() == "testdata" || d.Name() == "assets" || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, "_test.go") && !strings.HasSuffix(path, "_test.js") {
			return nil
		}
		source, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, m := range written.FindAllStringSubmatch(string(source), -1) {
			name := m[1] + m[2] + m[3]
			if !slices.Contains(tests[name], path) {
				tests[name] = append(tests[name], path)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	rules = map[string][]string{}
	areas = map[string]bool{}
	for dir, prefix := range map[string]string{"specs/rules": "", "specs/ui/rules": "ui_"} {
		found, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(dir), "*.md"))
		if err != nil {
			t.Fatal(err)
		}
		for _, path := range found {
			areas[prefix+strings.TrimSuffix(filepath.Base(path), ".md")] = true
			source, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, m := range named.FindAllStringSubmatch(string(source), -1) {
				for _, q := range quoted.FindAllStringSubmatch(m[1], -1) {
					names = append(names, q[1])
				}
			}
			for _, m := range mentioned.FindAllStringSubmatch(string(source), -1) {
				names = append(names, m[1])
			}
			slices.Sort(names)
			rules[path] = slices.Compact(names)
		}
	}
	return tests, rules, areas
}

// unwritten lists each test a rule under root names that is not spelled
// Test_<area>_<words>, or Test_ui_<area>_<words> for a UI area, or is not
// written in a test file.
func unwritten(t *testing.T, root string) []string {
	t.Helper()
	tests, rules, areas := read(t, root)
	var found []string
	for _, path := range slices.Sorted(maps.Keys(rules)) {
		for _, name := range rules[path] {
			if s := spelled.FindStringSubmatch(name); s == nil || !areas[s[1]] {
				found = append(found, fmt.Sprintf("%s: %s is not spelled Test_<area>_<words> or Test_ui_<area>_<words>", path, name))
			} else if tests[name] == nil {
				found = append(found, fmt.Sprintf("%s: %s is written in no test file", path, name))
			}
		}
	}
	return found
}

// unnamed lists each test written under root, spelled Test_<area>_<words> or
// Test_ui_<area>_<words>, that no rule names.
func unnamed(t *testing.T, root string) []string {
	t.Helper()
	tests, rules, _ := read(t, root)
	names := map[string]bool{}
	for _, list := range rules {
		for _, name := range list {
			names[name] = true
		}
	}
	var found []string
	for _, name := range slices.Sorted(maps.Keys(tests)) {
		if spelled.MatchString(name) && !names[name] {
			for _, path := range tests[name] {
				found = append(found, fmt.Sprintf("%s: %s is named by no rule", path, name))
			}
		}
	}
	return found
}

func TestEveryTestARuleNamesExists(t *testing.T) {
	// Rules that name a missing test and a test spelled another way are found.
	bad := t.TempDir()
	write := func(path, source string) {
		path = filepath.Join(bad, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(source), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("specs/rules/store.md", "**C-store-01** x. *Test:* `Test_store_here`, `Test_store_gone` and `store_old`\n")
	write("specs/ui/rules/page.md", "**C-ui-page-01** x. *Test:* `Test_ui_page_in_chrome` and `Test_page_old`. *Accept:* as `TestOldSpelling` checks, and `Test_ui_page_after_prose`.\n")
	write("store/store_test.go", "package store\n\nfunc Test_store_here(t *testing.T) {}\n")
	write("ui/page/page_test.js", "test(\"Test_ui_page_in_chrome\", async () => {});\ntest(\"Test_page_old\", async () => {});\n")
	found := strings.Join(unwritten(t, bad), "\n")
	for _, want := range []string{"Test_store_gone is written in no test file", "store_old is not spelled", "Test_page_old is not spelled", "TestOldSpelling is not spelled", "Test_ui_page_after_prose is written in no test file"} {
		if !strings.Contains(found, want) {
			t.Errorf("the check did not find %q:\n%s", want, found)
		}
	}
	for _, not := range []string{"Test_store_here", "Test_ui_page_in_chrome"} {
		if strings.Contains(found, not) {
			t.Errorf("the check found %s:\n%s", not, found)
		}
	}

	for _, finding := range unwritten(t, filepath.Join("..", "..")) {
		t.Error(finding)
	}
}

func TestEveryTestSpelledForARuleIsNamed(t *testing.T) {
	// A test spelled for a rule that no rule names is found, with its file,
	// in Go, as a subtest and in JavaScript, and so is one spelled for an
	// area with no rules file.
	bad := t.TempDir()
	write := func(path, source string) {
		path = filepath.Join(bad, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(source), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("specs/rules/store.md", "**C-store-01** x. *Test:* `Test_store_here`. As `Test_store_in_prose` checks.\n")
	write("specs/ui/rules/page.md", "**C-ui-page-01** x. *Test:* `Test_ui_page_in_chrome`.\n")
	write("store/store_test.go", "package store\n\nfunc Test_store_here(t *testing.T) {}\n\n"+
		"func Test_store_in_prose(t *testing.T) {}\n\nfunc Test_store_x(t *testing.T) {\n"+
		"\tt.Run(\"Test_store_sub\", func(t *testing.T) {})\n}\n\n"+
		"func TestPlain(t *testing.T) {}\n\nfunc Test_nowhere_x(t *testing.T) {}\n")
	write("ui/page/page_test.js", "test(\"Test_ui_page_in_chrome\", async () => {});\n"+
		"test(\"Test_ui_page_unnamed\", async () => {});\ntest(\"plain\", async () => {});\n")
	found := strings.Join(unnamed(t, bad), "\n")
	for _, want := range []string{
		filepath.Join(bad, "store", "store_test.go") + ": Test_store_x is named by no rule",
		filepath.Join(bad, "store", "store_test.go") + ": Test_store_sub is named by no rule",
		filepath.Join(bad, "store", "store_test.go") + ": Test_nowhere_x is named by no rule",
		filepath.Join(bad, "ui", "page", "page_test.js") + ": Test_ui_page_unnamed is named by no rule",
	} {
		if !strings.Contains(found, want) {
			t.Errorf("the check did not find %q:\n%s", want, found)
		}
	}
	for _, not := range []string{"Test_store_here", "Test_store_in_prose", "Test_ui_page_in_chrome", "TestPlain", "plain"} {
		if strings.Contains(found, not+" ") {
			t.Errorf("the check found %s:\n%s", not, found)
		}
	}

	for _, finding := range unnamed(t, filepath.Join("..", "..")) {
		t.Error(finding)
	}
}

var (
	defined    = regexp.MustCompile(`(?m)^\*\*([RC]-(?:ui-)?[a-z]+-\d+)\*\*`)
	referenced = regexp.MustCompile(`\b([RC]-(?:ui-)?[a-z]+-\d+)\b`)
)

// undefined lists each rule ID a file of the specs or of the parity cases
// under root names that no rule under root defines.
func undefined(t *testing.T, root string) []string {
	t.Helper()
	ids := map[string]bool{}
	texts := map[string]string{}
	for _, dir := range []string{"specs", "parity"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			source, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			texts[path] = string(source)
			for _, m := range defined.FindAllStringSubmatch(string(source), -1) {
				ids[m[1]] = true
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	var found []string
	for path, text := range texts {
		for _, m := range referenced.FindAllStringSubmatch(text, -1) {
			if !ids[m[1]] {
				found = append(found, fmt.Sprintf("%s: %s is defined by no rule", path, m[1]))
			}
		}
	}
	slices.Sort(found)
	return slices.Compact(found)
}

func TestEveryRuleReferencedIsDefined(t *testing.T) {
	// A reference to a rule no file defines is found, in the specs and in
	// a parity case.
	bad := t.TempDir()
	write := func(path, source string) {
		path = filepath.Join(bad, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(source), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("specs/rules/store.md", "**R-store-01** x, as R-store-02 says.\n\n**R-store-02** y (R-store-09).\n")
	write("specs/ui/rules/runs.md", "**R-ui-runs-01** x, as R-ui-runs-02 says.\n")
	write("parity/machines/1-case/root.test.yaml", "# R-store-01, C-store-07\n")
	found := strings.Join(undefined(t, bad), "\n")
	for _, want := range []string{"R-store-09 is defined by no rule", "C-store-07 is defined by no rule", "R-ui-runs-02 is defined by no rule"} {
		if !strings.Contains(found, want) {
			t.Errorf("the check did not find %q:\n%s", want, found)
		}
	}
	for _, not := range []string{"R-store-01 ", "R-store-02 ", "R-ui-runs-01 "} {
		if strings.Contains(found, not) {
			t.Errorf("the check found %s:\n%s", not, found)
		}
	}

	for _, finding := range undefined(t, filepath.Join("..", "..")) {
		t.Error(finding)
	}
}
