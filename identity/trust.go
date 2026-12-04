package identity

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/zummed/corbie/permission"
	"github.com/zummed/corbie/store"
)

// Trust is what one party holds about another it has taken the card of:
// the card, and the limit trust was given with. A controller gives a client
// a ceiling and a runner its tags and prefixes; a runner gives a controller
// a ceiling and the same prefixes, and notes the address of that
// controller's store, as a client does. A runner is sent, and takes, only
// the jobs of runs at or under one of its prefixes; none is "/".
//
// A removed party stays on record with its key, so its name stays tied to
// that key.
type Trust struct {
	Card     Card             `json:"card"`
	Ceiling  permission.Layer `json:"ceiling,omitzero"`
	Tags     []string         `json:"tags,omitzero"`
	Prefixes []string         `json:"prefixes,omitzero"`
	Store    string           `json:"store,omitzero"`
	Removed  bool             `json:"removed,omitzero"`
}

// Trusted says whether anything from the party is accepted.
func (t *Trust) Trusted() bool { return t != nil && !t.Removed }

// Take is what trusting a card gives, given what is on record under its
// name. A name stays tied to the key it was first taken with, also after
// the party was removed: a different key is refused unless replace says it
// takes the old one's place. The same key keeps its ceiling and tags on
// record, and what another key was given is not carried over; a runner's
// prefixes and the address of a controller's store are kept for either.
func Take(old *Trust, card Card, want Kind, replace bool) (Trust, error) {
	if card.Kind != want && want != "" {
		return Trust{}, fmt.Errorf("this is the card of a %s, and a %s's is needed", card.Kind, want)
	}
	if old != nil && !old.Card.Same(card) && !replace {
		return Trust{}, fmt.Errorf("the name %q is already used with another key (%s); to let this card (%s) take its place, say --replace",
			card.Name, old.Card.Fingerprint(), card.Fingerprint())
	}
	if old == nil {
		return Trust{Card: card}, nil
	}
	t := Trust{Card: card, Prefixes: old.Prefixes, Store: old.Store}
	if old.Card.Same(card) {
		t.Ceiling, t.Tags = old.Ceiling, old.Tags
	}
	return t, nil
}

// ReadTrust reads what a controller holds about a party from its store. It
// is read afresh each time it is asked for.
func ReadTrust(ctx context.Context, s store.Store, ctl Card, party string) (*Trust, error) {
	if err := CheckName(party); err != nil {
		return nil, nil
	}
	name := store.Trust(ctl.Name, party)
	data, mark, err := s.Read(ctx, name)
	if err != nil || mark == store.None {
		return nil, err
	}
	var t Trust
	if _, err := Read(data, name, ctl, nil, &t); err != nil {
		return nil, fmt.Errorf("the trust held for %s: %w", party, err)
	}
	if t.Card.Name != party {
		return nil, fmt.Errorf("the trust held for %s: %w", party, ErrAltered)
	}
	return &t, nil
}

// WriteTrust writes what a controller holds about a party into its store.
func WriteTrust(ctx context.Context, s store.Store, ctl *Identity, t Trust) error {
	name := store.Trust(ctl.Name, t.Card.Name)
	data, err := ctl.Write(name, time.Now(), time.Time{}, t)
	if err != nil {
		return err
	}
	_, err = s.Write(ctx, name, bytes.NewReader(data), store.Overwrite)
	return err
}

// TrustOwn writes the controller's trust of its own runner and client: the
// runner's with no ceiling, the client's with the ceiling and at:/**, so
// the client may submit a tree at any prefix. A name stays tied to the key
// it was first trusted with, and both are read and checked before either
// is written.
func TrustOwn(ctx context.Context, s store.Store, ctl *Identity, runner, client Card, ceiling permission.Layer) error {
	clientCeiling := ceiling
	clientCeiling.Allow = append(slices.Clone(ceiling.Allow), permission.At+":/**")
	trusted := []Trust{{Card: runner}, {Card: client, Ceiling: clientCeiling}}
	for _, t := range trusted {
		old, err := ReadTrust(ctx, s, ctl.Card, t.Card.Name)
		if err != nil {
			return err
		}
		if _, err := Take(old, t.Card, "", false); err != nil {
			return err
		}
	}
	for _, t := range trusted {
		if err := WriteTrust(ctx, s, ctl, t); err != nil {
			return err
		}
	}
	return nil
}

// ListTrust reads everything a controller holds about other parties.
func ListTrust(ctx context.Context, s store.Store, ctl Card) ([]Trust, error) {
	listed, err := s.List(ctx, store.TrustList(ctl.Name), 0)
	if err != nil {
		return nil, err
	}
	var all []Trust
	for _, l := range listed {
		t, err := ReadTrust(ctx, s, ctl, l.Name[strings.LastIndexByte(l.Name, '/')+1:])
		if err != nil {
			return nil, err
		}
		if t != nil {
			all = append(all, *t)
		}
	}
	return all, nil
}

// HasTags says whether the party was given every one of the tags.
func (t Trust) HasTags(tags []string) bool {
	for _, tag := range tags {
		if !slices.Contains(t.Tags, tag) {
			return false
		}
	}
	return true
}

// At gives the prefixes a runner is sent jobs under: "/" where none is
// kept, as Holds reads none.
func (t Trust) At() []string {
	if len(t.Prefixes) == 0 {
		return []string{"/"}
	}
	return t.Prefixes
}

// Holds says whether one of the prefixes holds the location: whether it is
// the location or above it. No prefix is "/", which holds every location.
func Holds(prefixes []string, location string) bool {
	if len(prefixes) == 0 {
		return true
	}
	above := store.Above(location)
	for _, prefix := range prefixes {
		if prefix == "/" || slices.Contains(above, prefix) {
			return true
		}
	}
	return false
}
