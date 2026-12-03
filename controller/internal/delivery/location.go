package delivery

import (
	"context"
	"fmt"

	"github.com/zummed/corbie/blob"
	"github.com/zummed/corbie/identity"
	"github.com/zummed/corbie/store"
)

// A Location is the file a submit records at a location: the tree and its
// client, the definition, and how runs start there.
type Location struct {
	Tree       string   `json:"tree"`
	Client     string   `json:"client"`
	Definition blob.Ref `json:"definition"`
	Hash       string   `json:"hash"`
	Lifetime   string   `json:"lifetime"`
	// Runs is how many runs of a keyed or transient file may be running at
	// once: no limit where it is none.
	Runs int `json:"runs,omitzero"`
}

// ReadLocation reads the file recorded at a location with the controller's
// key: nil where there is none.
func ReadLocation(ctx context.Context, s store.Store, id *identity.Identity, location string) (*Location, error) {
	at := store.LocationFile(id.Name, location)
	data, mark, err := s.Read(ctx, at)
	if err != nil || mark == store.None {
		return nil, err
	}
	var file Location
	if _, err := identity.Read(data, at, id.Card, id, &file); err != nil {
		return nil, fmt.Errorf("the file at %s: %w", location, err)
	}
	return &file, nil
}
