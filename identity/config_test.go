package identity

import (
	"context"
	"errors"
	"testing"
)

// A config's controller is its own identity, with its own card, at the store
// the config records.
func TestConfigPartyController(t *testing.T) {
	ctx := context.Background()
	c := Config{Dir: t.TempDir()}
	ctl, err := c.Make(ctx, Controller, "ctl")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.SetControllerStore("/srv/corbie"); err != nil {
		t.Fatal(err)
	}
	p, err := c.Party(ctx, Controller)
	if err != nil {
		t.Fatal(err)
	}
	if p.ID == nil || p.ID.Name != "ctl" || !p.Controller.Same(ctl.Card) || p.Store != "/srv/corbie" {
		t.Fatalf("the controller's party is %+v", p)
	}
}

// A config's client is its identity, with the controller it trusts, at the
// store that trust records.
func TestConfigPartyClient(t *testing.T) {
	ctx := context.Background()
	c := Config{Dir: t.TempDir()}
	me, err := c.Make(ctx, Client, "me")
	if err != nil {
		t.Fatal(err)
	}
	ctl := party(t, "ctl", Controller)
	if err := c.SetTrust(Client, Trust{Card: ctl.Card, Store: "/srv/corbie"}); err != nil {
		t.Fatal(err)
	}
	p, err := c.Party(ctx, Client)
	if err != nil {
		t.Fatal(err)
	}
	if p.ID == nil || !p.ID.Card.Same(me.Card) || !p.Controller.Same(ctl.Card) || p.Store != "/srv/corbie" {
		t.Fatalf("the client's party is %+v", p)
	}
}

// A config with no client identity gives a viewer: no identity, with the
// controller its client trusts.
func TestConfigPartyViewer(t *testing.T) {
	c := Config{Dir: t.TempDir()}
	ctl := party(t, "ctl", Controller)
	if err := c.SetTrust(Client, Trust{Card: ctl.Card, Store: "/srv/corbie"}); err != nil {
		t.Fatal(err)
	}
	p, err := c.Party(context.Background(), Client)
	if err != nil {
		t.Fatal(err)
	}
	if p.ID != nil || !p.Controller.Same(ctl.Card) || p.Store != "/srv/corbie" {
		t.Fatalf("the viewer's party is %+v", p)
	}
}

// A client that trusts no controller has no party.
func TestConfigPartyNoController(t *testing.T) {
	ctx := context.Background()
	c := Config{Dir: t.TempDir()}
	if _, err := c.Make(ctx, Client, "me"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Party(ctx, Client); !errors.Is(err, ErrTrustsNone) {
		t.Fatalf("a client that trusts no controller gave %v", err)
	}
}

// A client's party is with the controller it trusts, never one removed.
func TestConfigPartyRemovedController(t *testing.T) {
	ctx := context.Background()
	c := Config{Dir: t.TempDir()}
	old := party(t, "old", Controller)
	if err := c.SetTrust(Client, Trust{Card: old.Card, Store: "/srv/old", Removed: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Party(ctx, Client); !errors.Is(err, ErrTrustsNone) {
		t.Fatalf("a client that trusts only a removed controller gave %v", err)
	}
	ctl := party(t, "ctl", Controller)
	if err := c.SetTrust(Client, Trust{Card: ctl.Card, Store: "/srv/corbie"}); err != nil {
		t.Fatal(err)
	}
	p, err := c.Party(ctx, Client)
	if err != nil || !p.Controller.Same(ctl.Card) || p.Store != "/srv/corbie" {
		t.Fatalf("the client's party is %+v, %v", p, err)
	}
}

// A runner works with each controller it trusts, and has no one party.
func TestConfigPartyRunner(t *testing.T) {
	ctx := context.Background()
	c := Config{Dir: t.TempDir()}
	if _, err := c.Make(ctx, Runner, "run"); err != nil {
		t.Fatal(err)
	}
	if p, err := c.Party(ctx, Runner); err == nil {
		t.Fatalf("a runner was given the party %+v", p)
	}
}
