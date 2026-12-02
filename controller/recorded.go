package controller

import (
	"context"

	"github.com/zummed/corbie/blob"
	"github.com/zummed/corbie/controller/internal/delivery"
	"github.com/zummed/corbie/identity"
	"github.com/zummed/corbie/store"
)

// A Tree is a tree the controller recorded, as a reader that holds the
// controller's key is given it: the client that owns it, the directory
// last submitted there, and its locations.
type Tree struct {
	Client    string
	Directory string
	Locations map[string]Location
}

// A Location is what a tree's entry keeps of one of its locations: the
// hash of the file recorded there, and its lifetime.
type Location struct {
	Hash     string
	Lifetime string
}

// A Recorded is the file recorded at a location: where its definition is
// stored, and its hash.
type Recorded struct {
	Definition blob.Ref
	Hash       string
}

// ReadTree reads the tree recorded at a prefix, with the controller's key.
// It gives nil where there is none.
func ReadTree(ctx context.Context, s store.Store, ctl *identity.Identity, prefix string) (*Tree, error) {
	entry, _, err := readTreeEntry(ctx, s, ctl, prefix)
	if err != nil || entry == nil {
		return nil, err
	}
	t := &Tree{Client: entry.Client, Directory: entry.Directory, Locations: map[string]Location{}}
	for at, file := range entry.Files {
		t.Locations[at] = Location{Hash: file.Hash, Lifetime: file.Lifetime}
	}
	return t, nil
}

// ReadRecorded reads the file recorded at a location, with the controller's
// key. It gives nil where there is none.
func ReadRecorded(ctx context.Context, s store.Store, ctl *identity.Identity, location string) (*Recorded, error) {
	file, err := delivery.ReadLocation(ctx, s, ctl, location)
	if err != nil || file == nil {
		return nil, err
	}
	return &Recorded{Definition: file.Definition, Hash: file.Hash}, nil
}
