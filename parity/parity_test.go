// Package parity_test runs the parity cases through every role in one
// process, as corbie test runs a test file, and checks how each ends.
//
// A case is a directory of parity/machines, with root.yaml and a test file
// root.test.yaml of one case, which corbie manual tests describes. One that
// is written a second way has a directory for that way inside it, which
// holds the same files and whose name starts with a dot.
package parity_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zummed/corbie/client"
	"github.com/zummed/corbie/runner"

	_ "github.com/zummed/corbie/machine/agent"
	_ "github.com/zummed/corbie/machine/flow"
	_ "github.com/zummed/corbie/machine/statechart"
	_ "github.com/zummed/corbie/plugin/bundled"
)

// The test binary stands in for the process a runner starts for a job. The
// secrets of the cases are read from one environment variable.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == runner.JobArg {
		runner.JobMain()
		return
	}
	if err := os.Setenv("CORBIE_PARITY_TOKEN", "not-a-real-token"); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}

func TestParity(t *testing.T) {
	cases, err := filepath.Glob("machines/*/root.test.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("there are no cases")
	}
	// A case written a second way has a directory for it inside the case.
	ways, err := filepath.Glob("machines/*/*/root.test.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range append(cases, ways...) {
		dir := filepath.Dir(file)
		name := strings.ReplaceAll(strings.TrimPrefix(filepath.ToSlash(dir), "machines/"), "/", "-")
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, err := client.ReadTests(file)
			if err != nil {
				t.Fatal(err)
			}
			for _, c := range f.Cases {
				r := f.Run(context.Background(), c, func(role string, err error) {
					fmt.Fprintf(os.Stderr, "%s: %v\n", role, err)
				})
				switch r.Outcome {
				case client.CaseFails:
					t.Fatal(strings.Join(r.Why, "\n"))
				case client.CaseFinding:
					t.Skip(strings.Join(r.Why, "\n"))
				}
			}
		})
	}
}
