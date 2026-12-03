package controller_test

import (
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zummed/corbie/secret"
	"github.com/zummed/corbie/store"
)

// layout is every line of the store's drawing, as a pattern.
var layout = []*regexp.Regexp{
	regexp.MustCompile(`^version$`),
	regexp.MustCompile(`^ctl/inbox/[^/]+/[^/]+$`),
	regexp.MustCompile(`^ctl/receipts/[^/]+/[^/]+/(receipt|result|blobs/[^/]+)$`),
	regexp.MustCompile(`^ctl/(running|finished)/[^/]+/[^/]+$`),
	regexp.MustCompile(`^ctl/records/[^/]+/[^/]+/steps/\d{8}$`),
	regexp.MustCompile(`^ctl/records/[^/]+/[^/]+/emits/\d{8}/\d{8}$`),
	regexp.MustCompile(`^ctl/records/[^/]+/[^/]+/blobs/[^/]+$`),
	regexp.MustCompile(`^ctl/records/[^/]+/[^/]+/(carried|tried)$`),
	regexp.MustCompile(`^ctl/wakes/\d{8}T\d{6}\.\d{3}Z/[^/]+/[^/]+/[^/]+$`),
	regexp.MustCompile(`^ctl/trust/[^/]+$`),
	regexp.MustCompile(`^ctl/locations(/[^/+]+)*/\+/(tree|file|blobs/[^/]+|keys/[0-9a-f]{64}|secrets/[^/]+|values/[^/]+)$`),
	regexp.MustCompile(`^ctl/uploads/[^/]+/[^/]+/[^/]+$`),
	// A client's keys, until a send names a location.
	regexp.MustCompile(`^ctl/keys/[^/]+/[0-9a-f]{64}$`),
}

// A whole run, with children, events, a ticket, a timer and receipts, keeps
// to what the store's overview promises of every run.
func Test_machine_what_every_run_keeps_to(t *testing.T) {
	w := newWorld(t)
	const marker = "MARKER-IN-A-VALUE"
	for _, value := range []string{marker, marker + " again"} {
		if err := secret.Set(ctx, w.ctrl.Store, w.ctl, "/", "K", value); err != nil {
			t.Fatal(err)
		}
		if err := secret.SetValue(ctx, w.ctrl.Store, w.ctl, "/home/.work", "V", value); err != nil {
			t.Fatal(err)
		}
	}
	door := w.submit(door, nil, map[string]any{"greeting": marker})
	fam := w.submit(family, nil, map[string]any{"note": marker})
	w.settle()
	if _, err := w.client.Send(ctx, w.to(door), "open", map[string]any{"said": marker}, 0); err != nil {
		t.Fatal(err)
	}
	w.settle()
	var ticket string
	for _, k := range w.latest(door).State.Tickets {
		ticket = k.Value
	}
	if _, err := w.client.Reply(ctx, door, ticket, 42, 0); err != nil {
		t.Fatal(err)
	}
	for range 6 {
		w.settle()
		w.tick(500 * time.Millisecond)
	}
	for _, run := range []string{door, fam} {
		if head := w.head(run); head == nil || head.Status != "done" {
			t.Fatalf("the run %s ended as %+v", run, head)
		}
	}
	if title := w.latest(door).State.Title; title != "door "+marker {
		t.Fatalf("the door's title is %q", title)
	}
	w.mu.Lock()
	ops := w.ops
	w.mu.Unlock()
	heads := map[string]bool{}
	for _, op := range ops {
		if !op.Done || op.Access == store.AccessRead || op.Access == store.AccessList {
			continue
		}
		// The drawing is the whole layout: no name is written that it does
		// not draw.
		drawn := false
		for _, line := range layout {
			drawn = drawn || line.MatchString(op.Name)
		}
		if !drawn {
			t.Errorf("a name the layout does not draw was written: %s", op.Name)
		}
		// Only the head of a running run, a trust entry, a key's
		// file, and a tree, a file, a secret and a value at a location are
		// ever rewritten.
		rewritable := strings.HasPrefix(op.Name, "ctl/running/") || strings.HasPrefix(op.Name, "ctl/trust/") || strings.HasPrefix(op.Name, "ctl/keys/") ||
			strings.HasPrefix(op.Name, "ctl/locations/") && !strings.Contains(op.Name, "/+/blobs/")
		if op.Access == store.AccessRewrite && !rewritable {
			t.Errorf("%s was rewritten (%s)", op.Name, op.How)
		}
		// Everything in a record is written once.
		if strings.HasPrefix(op.Name, "ctl/records/") && op.Access == store.AccessRewrite {
			t.Errorf("a record's entry was rewritten: %s", op.Name)
		}
		isHead := strings.HasPrefix(op.Name, "ctl/running/") || strings.HasPrefix(op.Name, "ctl/finished/")
		if isHead && op.Access != store.AccessDelete {
			heads[op.Name] = true
			// The head holds nothing the run was given or produced, no
			// title and no ticket's value.
			if strings.Contains(string(op.Value), marker) || strings.Contains(string(op.Value), ticket) {
				t.Errorf("a version of the head %s holds a value of the run's", op.Name)
			}
		}
		// What is sealed cannot be read by whoever runs the store.
		sealed := strings.HasPrefix(op.Name, "ctl/inbox/") || strings.HasPrefix(op.Name, "ctl/receipts/") || strings.HasPrefix(op.Name, "ctl/records/") ||
			strings.HasPrefix(op.Name, "ctl/locations/") || strings.HasPrefix(op.Name, "ctl/keys/")
		if sealed && op.Value != nil && (strings.Contains(string(op.Value), marker) || strings.Contains(string(op.Value), ticket)) {
			t.Errorf("%s shows a value of the run's to whoever reads the store", op.Name)
		}
	}
	for _, name := range []string{store.Secret("ctl", "/", "K"), store.Value("ctl", "/home/.work", "V")} {
		if !slices.ContainsFunc(ops, func(op store.Noted) bool { return op.Name == name && op.Access == store.AccessRewrite }) {
			t.Errorf("%s was not set again", name)
		}
	}
	if len(heads) < 4 {
		t.Fatalf("only %d heads were written", len(heads))
	}
	// A run is never without a head: its finished head was written
	// before its running one was removed.
	finished := map[string]bool{}
	for _, op := range ops {
		if !op.Done {
			continue
		}
		if rest, ok := strings.CutPrefix(op.Name, "ctl/finished/"); ok && op.Access != store.AccessDelete && op.Access != store.AccessRead {
			finished[rest] = true
		}
		if rest, ok := strings.CutPrefix(op.Name, "ctl/running/"); ok && op.Access == store.AccessDelete && !finished[rest] {
			t.Errorf("the running head of %s was removed before its finished head was written", rest)
		}
	}
}
