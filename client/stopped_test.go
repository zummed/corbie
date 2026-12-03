package client_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/zummed/corbie/client"
	"github.com/zummed/corbie/run"
	"github.com/zummed/corbie/runner"
)

// stopped runs the first file of a tree at a prefix until nothing can move
// any run, and gives the run and how the runs then stand.
func stopped(t *testing.T, prefix string, files map[string]string, first string) (string, client.Stopped) {
	t.Helper()
	l, err := client.NewTest(ctx, func(role string, err error) {
		fmt.Fprintf(os.Stderr, "%s: %v\n", role, err)
	})
	if err != nil {
		t.Fatal(err)
	}
	l.Runner.Command = []string{os.Args[0], runner.JobArg}
	t.Cleanup(l.Close)
	tree := &client.Tree{Prefix: prefix}
	for path, src := range files {
		if strings.HasSuffix(path, ".yaml") {
			name := strings.TrimSuffix(path, ".yaml")
			tree.Machines = append(tree.Machines, &client.Machine{Path: path, Location: prefix + "/" + name, Draft: draft(t, src, files)})
		}
	}
	within, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	id, err := l.RunTree(within, tree, prefix+"/"+strings.TrimSuffix(first, ".yaml"), client.Start{})
	if err != nil {
		t.Fatal(err)
	}
	moving, stop := l.WhileMoving(within)
	defer stop()
	<-moving.Done()
	if cause := context.Cause(moving); !errors.Is(cause, client.ErrStill) {
		t.Fatalf("the runs of %s stopped with %v", first, cause)
	}
	s, err := l.Stopped(ctx, tree, id, true)
	if err != nil {
		t.Fatal(err)
	}
	return id, s
}

// Once nothing in this process can move a run, a test gives the other runs
// worth printing, a line for each send not delivered and each ticket a run
// waits on, and whether a send went to another location of its tree.
func Test_client_test_stops_when_nothing_can_move(t *testing.T) {
	_, door := stopped(t, "/door", map[string]string{"door.yaml": `
		statechart: door
		initial: closed
		states:
		  closed: { on: { open: opened } }
		  opened: { end: done }
	`}, "door.yaml")
	if len(door.Others)+len(door.Why) > 0 || door.SentInTree {
		t.Errorf("a chart waiting on an event gave %+v", door)
	}

	id, ask := stopped(t, "/ask", map[string]string{"ask.yaml": `
		statechart: ask
		initial: waiting
		states:
		  waiting:
		    ticket: verdict
		    on: { verdict: finished }
		  finished: { end: done }
	`}, "ask.yaml")
	if want := []string{"the run " + id + " waits on the ticket verdict: without --json, corbie test asks for its answer at a terminal, and a test file gives it with reply: verdict"}; !reflect.DeepEqual(ask.Why, want) {
		t.Errorf("a chart waiting on a ticket gave %q, want %q", ask.Why, want)
	}

	const root = `
		statechart: root
		allow: [send:worker]
		initial: asking
		states:
		  asking:
		    entry: { send: { to: { at: worker }, event: job } }
		    on: { result: finished }
		  finished: { end: done }
	`
	_, alone := stopped(t, "/root", map[string]string{"root.yaml": root}, "root.yaml")
	if want := []string{"the event job sent to /root/worker was not delivered: nothing is recorded at /root/worker"}; !reflect.DeepEqual(alone.Why, want) || !alone.SentInTree {
		t.Errorf("a chart whose send was not delivered gave %+v", alone)
	}

	_, failed := stopped(t, "/tree", map[string]string{
		"root.yaml": root,
		"worker.yaml": `
			statechart: worker
			lifetime: singleton
			initial: ready
			states:
			  ready: { on: { job: working } }
			  working: { job: ./bad.js }
		`,
		"bad.js": `throw new Error("the worker broke")`,
	}, "root.yaml")
	if len(failed.Others) != 1 || failed.Others[0].Location != "/tree/worker" || failed.Others[0].Status != run.Failed || failed.SentInTree {
		t.Errorf("a root waiting on a failed singleton gave %+v", failed)
	}
}

// A run's ticket is given before the tickets of the runs it started, though
// both were named in the same millisecond.
func TestUnansweredParentFirst(t *testing.T) {
	id, s := stopped(t, "/family", map[string]string{
		"parent.yaml": `
		statechart: parent
		initial: waiting
		states:
		  waiting:
		    ticket: a
		    job: { machine: ./child.yaml }
		    on: { a: finished }
		  finished: { end: done }
	`,
		"child.yaml": `
		statechart: child
		initial: waiting
		states:
		  waiting:
		    ticket: b
		    on: { b: finished }
		  finished: { end: done }
	`}, "parent.yaml")
	if len(s.Why) != 2 || !strings.Contains(s.Why[0], "the run "+id+" waits on the ticket a:") || !strings.Contains(s.Why[1], "waits on the ticket b:") {
		t.Fatalf("a parent and its child waiting on tickets gave %q", s.Why)
	}
}
