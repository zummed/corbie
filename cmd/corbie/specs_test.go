package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var (
	named   = regexp.MustCompile("\\*Test:\\*\\s*(`[^`]+`(?:(?:,\\s*|,?\\s+and\\s+)`[^`]+`)*)")
	written = regexp.MustCompile(`(?m)^func (Test\w+)\(|\bt\.Run\("(Test\w+)"|\btest\("(Test\w+)"`)
	quoted  = regexp.MustCompile("`([^`]+)`")
	spelled = regexp.MustCompile(`^Test_([a-z]+)_\w+$`)
)

// unwritten lists each test a rule under root names that is not spelled
// Test_<area>_<words> or is not written in a test file.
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
	for _, dir := range []string{"specs/rules", "specs/ui/rules"} {
		found, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(dir), "*.md"))
		if err != nil {
			t.Fatal(err)
		}
		rules = append(rules, found...)
	}
	areas := map[string]bool{}
	for _, path := range rules {
		areas[strings.TrimSuffix(filepath.Base(path), ".md")] = true
	}
	var found []string
	for _, path := range rules {
		source, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range named.FindAllStringSubmatch(string(source), -1) {
			for _, q := range quoted.FindAllStringSubmatch(m[1], -1) {
				name := q[1]
				if s := spelled.FindStringSubmatch(name); s == nil || !areas[s[1]] {
					found = append(found, fmt.Sprintf("%s: %s is not spelled Test_<area>_<words>", path, name))
				} else if !tests[name] {
					found = append(found, fmt.Sprintf("%s: %s is written in no test file", path, name))
				}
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
	write("specs/ui/rules/page.md", "**C-page-01** x. *Test:* `Test_page_in_chrome`: then prose `Test_page_not_named`\n")
	write("store/store_test.go", "package store\n\nfunc Test_store_here(t *testing.T) {}\n")
	write("ui/page/page_test.js", "test(\"Test_page_in_chrome\", async () => {});\n")
	found := strings.Join(unwritten(t, bad), "\n")
	for _, want := range []string{"Test_store_gone is written in no test file", "store_old is not spelled"} {
		if !strings.Contains(found, want) {
			t.Errorf("the check did not find %q:\n%s", want, found)
		}
	}
	for _, not := range []string{"Test_store_here", "Test_page_in_chrome", "Test_page_not_named"} {
		if strings.Contains(found, not) {
			t.Errorf("the check found %s:\n%s", not, found)
		}
	}

	for _, finding := range unwritten(t, filepath.Join("..", "..")) {
		t.Error(finding)
	}
}
