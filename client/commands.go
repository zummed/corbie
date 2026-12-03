package client

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/zummed/corbie/controller"
	"github.com/zummed/corbie/identity"
	"github.com/zummed/corbie/store"
)

// Reads is how a controller shows runs to a job that runs a command: by the
// code that shows them to a client, a Client with the controller's key,
// which reads as the client that owns the tree of the job's run.
func Reads() controller.Reads { return controller.Reads{List: listFor, Show: showFor} }

// readingAs gives a Client that holds the controller's key and reads the
// runs a named client reads.
func readingAs(s store.Store, ctl *identity.Identity, as string) *Client {
	return throughStore(&Client{ID: ctl, Controller: ctl.Card, Store: s, Now: time.Now, as: as})
}

// listFor gives the runs a client reads at a prefix or under it, the newest
// first and at most limit of them.
func listFor(ctx context.Context, s store.Store, ctl *identity.Identity, as, at string, limit int) (any, error) {
	runs, err := readingAs(s, ctl, as).List(ctx, Filter{Finished: true, Under: at, Newest: limit})
	if runs == nil {
		runs = []*Run{}
	}
	return runs, err
}

// showFor gives one run as a client is shown it, and with record the
// entries of its record, as a JSON list of at most max bytes. refused is why
// that client is shown no such run, or that the record is larger.
func showFor(ctx context.Context, s store.Store, ctl *identity.Identity, as, id string, record bool, max int) (any, []byte, error, error) {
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
	list, size := [][]byte{}, 2
	var failed error
	run, err := c.Record(ctx, id, func(entry Entry) {
		data, err := json.Marshal(entry, json.Deterministic(true))
		size += len(data) + 1
		failed = cmp.Or(failed, err)
		if size <= max {
			list = append(list, data)
		}
	})
	if err != nil {
		return refuse(err)
	}
	if failed != nil {
		return nil, nil, nil, failed
	}
	if size > max {
		return nil, nil, fmt.Errorf("the record of the run %s is larger than %d MiB, the most a job is given of one", id, max>>20), nil
	}
	return run, slices.Concat([]byte("["), bytes.Join(list, []byte(",")), []byte("]")), nil, nil
}
