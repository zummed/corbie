package yaml

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/zummed/corbie/permission"
	"github.com/zummed/corbie/plugin"
)

// A job no layer allows anything: the plugin needs no permission.
func call(t *testing.T, name string, first any) (any, error) {
	t.Helper()
	job := &plugin.Job{
		Context: context.Background(),
		Perms:   &permission.Set{Layers: []permission.Layer{{Name: "test"}}},
		Scratch: t.TempDir(),
	}
	module, _ := plugin.Find("yaml")
	return module.Calls[name].Scripted(job, "yaml", name, first, nil)
}

// unordered gives data with each map as a Go map, to compare whole.
func unordered(v any) any {
	switch v := v.(type) {
	case *plugin.Ordered:
		m := map[string]any{}
		for k, item := range v.Values {
			m[k] = unordered(item)
		}
		return m
	case []any:
		for i, item := range v {
			v[i] = unordered(item)
		}
	}
	return v
}

func code(err error) string {
	var e *plugin.Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

const toolkit = `# a toolkit
description: The firewall and the switch.
base: &base { timeout: 20s }
tools:
  show_status:
    description: >-
      Run one show
      command.
    args: { device: string, n: 3, ok: true, none: ~ }
    job:
      <<: *base
      script: ./tools/show-status.js
      files: [./tools/status.js]
when: 2026-10-29
`

func TestDocumentAsData(t *testing.T) {
	doc, err := call(t, "parse", toolkit)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"description": "The firewall and the switch.",
		"base":        map[string]any{"timeout": "20s"},
		"tools": map[string]any{"show_status": map[string]any{
			"description": "Run one show command.",
			"args":        map[string]any{"device": "string", "n": 3.0, "ok": true, "none": nil},
			"job":         map[string]any{"<<": map[string]any{"timeout": "20s"}, "script": "./tools/show-status.js", "files": []any{"./tools/status.js"}},
		}},
		"when": "2026-10-29",
	}
	if !reflect.DeepEqual(unordered(doc), want) {
		t.Fatalf("parse gave %v", doc)
	}
	// A map's keys are in the order the document writes them.
	if got := fmt.Sprint(doc.(*plugin.Ordered).Keys, doc.(*plugin.Ordered).Values["base"]); got != "[description base tools when] map[timeout:20s]" {
		t.Fatalf("the keys are in the order %s", got)
	}
	if doc, err := call(t, "parse", "z: 1\nm: { b: 2, a: 3 }\na: 4\n"); err != nil || fmt.Sprint(doc) != "map[z:1 m:map[b:2 a:3] a:4]" {
		t.Fatalf("parse gave %v, %v", doc, err)
	}
	// Bytes and a blob are read the same.
	if doc, err := call(t, "parse", plugin.Bytes("a: 1\n")); err != nil || !reflect.DeepEqual(unordered(doc), map[string]any{"a": 1.0}) {
		t.Fatalf("parse of bytes gave %v, %v", doc, err)
	}
	if doc, err := call(t, "parse", ""); err != nil || doc != nil {
		t.Fatalf("parse of nothing gave %v, %v", doc, err)
	}
}

func TestNotADocument(t *testing.T) {
	for document, why := range map[string]string{
		"a: [1, 2":           "did not find expected",
		"a: 1\n---\nb: 2\n":  "more than one document",
		"? [a]\n: 1\n":       "line 1: a key is plain text",
		"a: 1\na: 2\n":       "line 2: the key \"a\" is written twice",
		"a:\n  b: 1\n  b: 2": "line 3: the key \"b\" is written twice",
		"a: 1\n? [a]\n: 1\n": "line 2: a key is plain text",
		"a: &x [*x]\n":       "",
		"a: &a [1]\nb: &b [*a, *a, *a, *a, *a, *a, *a, *a, *a, *a]\nc: &c [*b, *b, *b, *b, *b, *b, *b, *b, *b, *b]\nd: &d [*c, *c, *c, *c, *c, *c, *c, *c, *c, *c]\ne: &e [*d, *d, *d, *d, *d, *d, *d, *d, *d, *d]\nf: &f [*e, *e, *e, *e, *e, *e, *e, *e, *e, *e]\ng: [*f, *f, *f, *f, *f, *f, *f, *f, *f, *f]\n": "far larger",
	} {
		_, err := call(t, "parse", document)
		if code(err) != plugin.BadInput || !strings.Contains(err.Error(), why) {
			t.Errorf("parse of %q gave %v", document, err)
		}
	}
}

// A tag that does not fit its value is refused, and a tag that is not one of
// the five is ignored.
func TestTagThatDoesNotFitItsValueIsRefused(t *testing.T) {
	for document, why := range map[string]string{
		"a: !!int abc":       `line 1: the tag !!int does not fit the value "abc"`,
		"a: 1\nb: !!float x": `line 2: the tag !!float does not fit the value "x"`,
		"a: !!bool abc":      `line 1: the tag !!bool does not fit the value "abc"`,
		"a: !!null abc":      `line 1: the tag !!null does not fit the value "abc"`,
	} {
		_, err := call(t, "parse", document)
		if code(err) != plugin.BadInput || !strings.Contains(err.Error(), why) {
			t.Errorf("parse of %q gave %v", document, err)
		}
	}
	doc, err := call(t, "parse", "a: !!int \"5\"\nb: !!str 5\nc: !foo bar\nd: !!null ~\ne: !!binary aGk=\nf: !!float 1\n")
	want := map[string]any{"a": 5.0, "b": "5", "c": "bar", "d": nil, "e": "aGk=", "f": 1.0}
	if err != nil || !reflect.DeepEqual(unordered(doc), want) {
		t.Errorf("parse gave %v, %v", doc, err)
	}
}

func TestWriteSortsKeysAndRefusesWhatIsNotData(t *testing.T) {
	out, err := call(t, "write", map[string]any{"name": "tea", "sizes": []any{1.0, 2.5}, "hot": "true", "none": nil, "deep": map[string]any{"b": "x", "a": "w"}})
	if err != nil {
		t.Fatal(err)
	}
	want := "deep:\n  a: w\n  b: x\nhot: \"true\"\nname: tea\nnone: null\nsizes:\n  - 1\n  - 2.5\n"
	if out != want {
		t.Fatalf("write gave %q", out)
	}
	// What is written reads back as the same data.
	back, err := call(t, "parse", out)
	if err != nil || back.(*plugin.Ordered).Values["hot"] != "true" || back.(*plugin.Ordered).Values["sizes"].([]any)[1] != 2.5 {
		t.Fatalf("it read back as %v, %v", back, err)
	}
	for what, data := range map[string]any{
		"a handle": map[string]any{"k": plugin.NewSecret("K")},
		"bytes":    []any{plugin.Bytes("x")},
		"a blob":   plugin.NewBlob("text/plain", []byte("x")),
	} {
		if out, err := call(t, "write", data); code(err) != plugin.BadInput {
			t.Errorf("%s was written: %v, %v", what, out, err)
		}
	}
}

// A map is written with its keys in the order the script wrote them, at
// every depth, and reads back in that order.
func Test_plugin_map_written_out_in_its_order(t *testing.T) {
	data := plugin.NewOrdered().Set("name", "tea").Set("sizes", []any{1.0, 2.0}).Set("hot", "true").
		Set("deep", plugin.NewOrdered().Set("b", "x").Set("a", "w"))
	out, err := call(t, "write", data)
	want := "name: tea\nsizes:\n  - 1\n  - 2\nhot: \"true\"\ndeep:\n  b: x\n  a: w\n"
	if err != nil || out != want {
		t.Fatalf("write gave %q, %v", out, err)
	}
	back, err := call(t, "parse", out)
	if err != nil || !reflect.DeepEqual(back, data) {
		t.Fatalf("it read back as %v, %v", back, err)
	}
}
