package client

import (
	"context"
	"encoding/json/v2"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/zummed/corbie/controller"
	"github.com/zummed/corbie/identity"
	"github.com/zummed/corbie/store"
)

// The controller shows runs to a job that does a client's act by the code
// that shows them to a client: a Client with the controller's key, which
// reads as the client that owns the tree of the job's run.
func init() {
	controller.ListRuns = listFor
	controller.ShowRun = showFor
}

// readingAs gives a Client that holds the controller's key and reads the
// runs a named client reads.
func readingAs(s store.Store, ctl *identity.Identity, as string) *Client {
	return &Client{ID: ctl, Controller: ctl.Card, Store: s, Now: time.Now, as: as}
}

// listFor gives the runs a client reads at a prefix or under it, the newest
// first and at most limit of them.
func listFor(ctx context.Context, s store.Store, ctl *identity.Identity, as, at string, limit int) (any, error) {
	all, err := readingAs(s, ctl, as).List(ctx, Filter{Finished: true})
	if err != nil {
		return nil, err
	}
	runs := []*Run{}
	for _, run := range all {
		if run.Location == at || at == "/" && run.Location != "" || strings.HasPrefix(run.Location, at+"/") {
			runs = append(runs, run)
		}
	}
	slices.SortStableFunc(runs, func(a, b *Run) int { return b.Started.Compare(a.Started) })
	return runs[:min(limit, len(runs))], nil
}

// showFor gives one run as a client is shown it, and with record the
// entries of its record, as a JSON list. refused is why that client is
// shown no such run.
func showFor(ctx context.Context, s store.Store, ctl *identity.Identity, as, id string, record bool) (any, []byte, error, error) {
	c := readingAs(s, ctl, as)
	refuse := func(err error) (any, []byte, error, error) {
		if errors.Is(err, ErrNoRun) || errors.Is(err, ErrNoRecord) || errors.Is(err, ErrCalled) || errors.Is(err, identity.ErrNotForUs) {
			return nil, nil, err, nil
		}
		return nil, nil, nil, err
	}
	if err := c.readable(ctx, id); err != nil {
		return refuse(err)
	}
	if !record {
		run, err := c.Show(ctx, id)
		if err != nil {
			return refuse(err)
		}
		return run, nil, nil, nil
	}
	entries := []Entry{}
	run, err := c.Record(ctx, id, func(entry Entry) { entries = append(entries, entry) })
	if err != nil {
		return refuse(err)
	}
	data, err := json.Marshal(entries, json.Deterministic(true))
	return run, data, nil, err
}
