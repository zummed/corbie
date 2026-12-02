package main

import (
	"fmt"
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

// unwritten lists each test a rule under root names that is not spelled
// Test_<area>_<words>, or Test_ui_<area>_<words> for a UI area, or is not
// written in a test file: each name in a rule's *Test:* list, and each test's
// name written anywhere in a rule.
func unwritten(t *testing.T, root string) []string {
	t.Helper()
	tests := map[string]bool{}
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
			tests[m[1]+m[2]+m[3]] = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var rules []string
	areas := map[string]bool{}
	for dir, prefix := range map[string]string{"specs/rules": "", "specs/ui/rules": "ui_"} {
		found, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(dir), "*.md"))
		if err != nil {
			t.Fatal(err)
		}
		for _, path := range found {
			areas[prefix+strings.TrimSuffix(filepath.Base(path), ".md")] = true
		}
		rules = append(rules, found...)
	}
	var found []string
	for _, path := range rules {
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
		for _, name := range slices.Compact(names) {
			if s := spelled.FindStringSubmatch(name); s == nil || !areas[s[1]] {
				found = append(found, fmt.Sprintf("%s: %s is not spelled Test_<area>_<words> or Test_ui_<area>_<words>", path, name))
			} else if !tests[name] {
				found = append(found, fmt.Sprintf("%s: %s is written in no test file", path, name))
			}
		}
	}
	return found
}

func Test_specs_every_test_a_rule_names_exists(t *testing.T) {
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

func Test_specs_every_rule_referenced_is_defined(t *testing.T) {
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
