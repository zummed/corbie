package store

import (
	"fmt"
	"reflect"
	"sort"
	"strings"
)

// Shapes gives the JSON fields of every struct of Corbie's the values hold,
// with their types, one struct after another in order of name. A test
// compares it with the shapes of Version, so that a change to what is stored
// raises Version.
func Shapes(values ...any) string {
	seen := map[reflect.Type]bool{}
	var out []string
	var visit func(reflect.Type)
	visit = func(t reflect.Type) {
		for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice || t.Kind() == reflect.Array || t.Kind() == reflect.Map {
			if t.Kind() == reflect.Map {
				visit(t.Key())
			}
			t = t.Elem()
		}
		if t.Kind() != reflect.Struct || seen[t] || !strings.HasPrefix(t.PkgPath(), "github.com/zummed/corbie") {
			return
		}
		seen[t] = true
		out = append(out, t.String()+"\n"+fields(t))
		for i := range t.NumField() {
			if f := t.Field(i); f.IsExported() && f.Tag.Get("json") != "-" {
				visit(f.Type)
			}
		}
	}
	for _, v := range values {
		visit(reflect.TypeOf(v))
	}
	sort.Strings(out)
	return strings.Join(out, "")
}

// fields gives a struct's exported fields as JSON writes them, one a line.
func fields(t reflect.Type) string {
	var b strings.Builder
	for i := range t.NumField() {
		f := t.Field(i)
		name := f.Tag.Get("json")
		if !f.IsExported() || name == "-" {
			continue
		}
		if name == "" {
			name = f.Name
		}
		if f.Anonymous && f.Tag.Get("json") == "" {
			name = "(embedded)"
		}
		fmt.Fprintf(&b, "  %s %s\n", name, f.Type)
	}
	return b.String()
}
