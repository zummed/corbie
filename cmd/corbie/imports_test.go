package main

import (
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// outward lists each import, in the module at root, of a client, cmd or ui
// package by a package that is none of them.
func outward(t *testing.T, root string) []string {
	t.Helper()
	const module = "github.com/zummed/corbie/"
	outer := []string{"client", "cmd", "ui"}
	in := func(path string) bool {
		for _, o := range outer {
			if path == o || strings.HasPrefix(path, o+"/") {
				return true
			}
		}
		return false
	}
	var found []string
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if rel != "." && (in(rel) || d.Name() == "testdata" || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		set := token.NewFileSet()
		file, err := parser.ParseFile(set, path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, imported := range file.Imports {
			name, _ := strconv.Unquote(imported.Path.Value)
			if own, ok := strings.CutPrefix(name, module); ok && in(own) {
				found = append(found, fmt.Sprintf("%s: a core package imports %s", set.Position(imported.Pos()), name))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func Test_core_imports_no_client_cmd_or_ui(t *testing.T) {
	// A core package written to import the client is found.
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
	write("controller/reads.go", "package controller\n\nimport _ \"github.com/zummed/corbie/client\"\n")
	write("machine/flow/ui.go", "package flow\n\nimport _ \"github.com/zummed/corbie/ui/page\"\n")
	write("store/main.go", "package store\n\nimport _ \"github.com/zummed/corbie/cmd/corbie\"\n")
	write("controller/reads_test.go", "package controller_test\n\nimport _ \"github.com/zummed/corbie/client\"\n")
	write("client/cli/cli.go", "package cli\n\nimport _ \"github.com/zummed/corbie/ui/serve\"\n")
	write("store/clients.go", "package store\n\nimport _ \"github.com/zummed/corbie/clients\"\n")
	found := strings.Join(outward(t, bad), "\n")
	for _, want := range []string{"controller/reads.go", "machine/flow/ui.go", "store/main.go"} {
		if !strings.Contains(found, filepath.FromSlash(want)) {
			t.Errorf("%s imports a client, cmd or ui package, and the check found:\n%s", want, found)
		}
	}
	for _, not := range []string{"reads_test.go", "client/cli", "clients.go"} {
		if strings.Contains(found, filepath.FromSlash(not)) {
			t.Errorf("the check found %s, which a core package may have:\n%s", not, found)
		}
	}

	for _, finding := range outward(t, filepath.Join("..", "..")) {
		t.Error(finding)
	}
}
