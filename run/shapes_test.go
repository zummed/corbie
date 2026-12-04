package run_test

import (
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/zummed/corbie/blob"
	"github.com/zummed/corbie/identity"
	"github.com/zummed/corbie/run"
	"github.com/zummed/corbie/store"
)

var update = flag.Bool("update", false, "write the golden file of the stored shapes when there is none")

// Test_store_shapes_name_their_version compares the JSON fields of what is
// stored, and the store's paths, with the golden file of store.Version.
func Test_store_shapes_name_their_version(t *testing.T) {
	got := shapes(run.Head{}, run.Step{}, run.Message{}, run.Job{}, run.Receipt{},
		run.Emitted{}, run.CallResult{}, identity.Value{}, identity.Trust{}, blob.Ref{}) +
		"\n" + paths()
	golden := filepath.Join("testdata", fmt.Sprintf("shapes-v%d.golden", store.Version))
	want, err := os.ReadFile(golden)
	if errors.Is(err, fs.ErrNotExist) && *update {
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	if err != nil {
		t.Fatalf("read %s: %v: raise store.Version, delete the golden file of the old one, and run go test ./run -run Test_store_shapes -update", golden, err)
	}
	if string(want) != got {
		t.Fatalf("the stored shapes changed: raise store.Version, or, when it was raised since the last release, delete %s; then run go test ./run -run Test_store_shapes -update\n\nwant:\n%s\ngot:\n%s", golden, want, got)
	}
}

// shapes lists every struct of Corbie's that the roots hold, with its JSON
// fields and their types, one struct after another in order of name.
func shapes(roots ...any) string {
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
	for _, r := range roots {
		visit(reflect.TypeOf(r))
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

// paths gives the path of each kind of value in the store, with fixed names.
func paths() string {
	return strings.Join([]string{
		store.VersionName,
		store.Message("party", "sender", "message"),
		store.RunningHead("ctl", "client/run"),
		store.FinishedHead("ctl", "client/run"),
		store.Steps("ctl", "client/run"),
		store.Emits("ctl", "client/run"),
		store.Carried("ctl", "client/run"),
		store.Tried("ctl", "client/run"),
		store.Blob("ctl", "client/run", "name"),
		store.Wakes("ctl"),
		store.Trust("ctl", "party"),
		store.TakenList("runner"),
		store.Upload("ctl", "client", "message", "name"),
		store.Receipt("ctl", "sender", "message"),
		store.Result("ctl", "sender", "message"),
		store.ReceiptBlob("ctl", "sender", "message", "name"),
		store.Tree("ctl", "/home"),
		store.LocationFile("ctl", "/home/boiler"),
		store.LocationBlob("ctl", "/home/boiler", "name"),
		store.SourceBlob("ctl", "/home", "name"),
		store.Key("ctl", "/home/boiler", "kitchen"),
		store.Secret("ctl", "/home", "name"),
		store.Value("ctl", "/home", "name"),
	}, "\n") + "\n"
}
