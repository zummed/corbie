package cli_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zummed/corbie/client/cli"
)

// broken is standard output that takes nothing.
type broken struct{}

func (broken) Write([]byte) (int, error) { return 0, errors.New("the pipe is closed") }

// A listing being watched ends when what it prints cannot be written, and
// says why.
func Test_client_watch_ends_when_it_cannot_print(t *testing.T) {
	m := machine{t, filepath.Join(t.TempDir(), "config")}
	m.ok("", "init", "--store", filepath.Join(t.TempDir(), "store"), "--name", "box", "--ceiling", "all")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var said strings.Builder
	status := cli.Run(ctx, cli.Commands, []string{"run", "ls", "--watch", "--config", m.config}, strings.NewReader(""), false, broken{}, &said)
	if ctx.Err() != nil || status != 1 || !strings.Contains(said.String(), "the pipe is closed") {
		t.Errorf("a watch whose output is closed ended %d after %v: %s", status, ctx.Err(), said.String())
	}
}

// Main takes the binary's commands beside Corbie's own on each call, and
// changes no table: called twice, it answers twice alike.
func Test_client_main_answers_alike_each_call(t *testing.T) {
	zap := cli.Command{Name: "zap", Summary: "zap a thing", Run: func(e *cli.Env, args []string) error { return nil }}
	before := len(cli.Commands)
	var said []string
	for range 2 {
		var out, errOut strings.Builder
		if status := cli.Main([]string{"--help"}, strings.NewReader(""), &out, &errOut, zap); status != 0 {
			t.Fatalf("corbie --help ended %d: %s", status, errOut.String())
		}
		said = append(said, out.String())
	}
	if said[0] != said[1] || strings.Count(said[0], "zap a thing") != 1 {
		t.Errorf("corbie --help printed, the first time:\n%s\nand the second:\n%s", said[0], said[1])
	}
	if len(cli.Commands) != before {
		t.Errorf("Main changed Corbie's table of commands from %d to %d", before, len(cli.Commands))
	}
}
