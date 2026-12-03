package identity_test

import (
	"context"
	"slices"
	"testing"

	"github.com/zummed/corbie/identity"
	"github.com/zummed/corbie/permission"
	"github.com/zummed/corbie/store"
)

// A config set up on a directory store holds a controller, a runner and a
// client, each trusting the others: the runner with the ceiling, the client
// with the ceiling and at:/**.
func TestConfigSetUp(t *testing.T) {
	ctx := context.Background()
	address := t.TempDir()
	s, err := store.Open(address, store.Proof{})
	if err != nil {
		t.Fatal(err)
	}
	cfg := identity.Config{Dir: t.TempDir()}
	ceiling := permission.Layer{Allow: []string{"net:example.com"}}
	ctl, runner, cli, err := cfg.SetUp(ctx, s, address, "lab", "", ceiling)
	if err != nil {
		t.Fatal(err)
	}
	if ctl.Name != "lab-controller" || runner.Name != "lab-runner" || cli.Name != "lab-client" {
		t.Fatalf("made %s, %s and %s", ctl.Name, runner.Name, cli.Name)
	}

	held, err := identity.ReadTrust(ctx, s, ctl.Card, runner.Name)
	if err != nil || !held.Trusted() || !held.Card.Same(runner.Card) || len(held.Ceiling.Allow) != 0 {
		t.Fatalf("the controller holds for the runner %+v %v", held, err)
	}
	held, err = identity.ReadTrust(ctx, s, ctl.Card, cli.Name)
	if err != nil || !held.Trusted() || !held.Card.Same(cli.Card) {
		t.Fatalf("the controller holds for the client %+v %v", held, err)
	}
	if want := []string{"net:example.com", "at:/**"}; !slices.Equal(held.Ceiling.Allow, want) {
		t.Fatalf("the client's ceiling is %v, not %v", held.Ceiling.Allow, want)
	}

	for _, kind := range []identity.Kind{identity.Runner, identity.Client} {
		got, err := cfg.Trust(kind, ctl.Name)
		if err != nil || !got.Card.Same(ctl.Card) || got.Store != address {
			t.Fatalf("the %s holds for the controller %+v %v", kind, got, err)
		}
		want := ceiling.Allow
		if kind == identity.Client {
			want = nil
		}
		if !slices.Equal(got.Ceiling.Allow, want) {
			t.Fatalf("the %s gives the controller the ceiling %v, not %v", kind, got.Ceiling.Allow, want)
		}
	}
	if recorded, err := cfg.ControllerStore(); err != nil || recorded != address {
		t.Fatalf("the config records the store %q %v", recorded, err)
	}
}

// A second config set up on the same store under a name another controller
// holds trust under is refused, and nothing is made in it.
func TestConfigSetUpNameTaken(t *testing.T) {
	ctx := context.Background()
	address := t.TempDir()
	s, err := store.Open(address, store.Proof{})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := (identity.Config{Dir: t.TempDir()}).SetUp(ctx, s, address, "lab", "", permission.Layer{}); err != nil {
		t.Fatal(err)
	}
	second := identity.Config{Dir: t.TempDir()}
	if _, _, _, err := second.SetUp(ctx, s, address, "lab", "", permission.Layer{}); err == nil {
		t.Fatal("a name taken on the store was set up again")
	}
	for _, kind := range []identity.Kind{identity.Controller, identity.Runner, identity.Client} {
		if second.Has(kind) {
			t.Fatalf("the refused config holds a %s", kind)
		}
	}
	if recorded, err := second.ControllerStore(); err != nil || recorded != "" {
		t.Fatalf("the refused config records the store %q %v", recorded, err)
	}
}

// When the client's name is held with another key, the controller's trust
// of its own runner and client is refused, and neither is written.
func TestTrustOwnNameHeld(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(t.TempDir(), store.Proof{})
	if err != nil {
		t.Fatal(err)
	}
	newIdentity := func(kind identity.Kind, name string) *identity.Identity {
		id, err := identity.New(name, kind)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	ctl := newIdentity(identity.Controller, "lab-controller")
	runner, cli, other := newIdentity(identity.Runner, "lab-runner"), newIdentity(identity.Client, "lab-client"), newIdentity(identity.Client, "lab-client")
	if err := identity.WriteTrust(ctx, s, ctl, identity.Trust{Card: other.Card}); err != nil {
		t.Fatal(err)
	}
	if err := identity.TrustOwn(ctx, s, ctl, runner.Card, cli.Card, permission.Layer{}); err == nil {
		t.Fatal("a client's name held with another key was trusted again")
	}
	if held, err := identity.ReadTrust(ctx, s, ctl.Card, runner.Name); err != nil || held != nil {
		t.Fatalf("the runner's trust was written: %+v %v", held, err)
	}
	if held, err := identity.ReadTrust(ctx, s, ctl.Card, cli.Name); err != nil || !held.Card.Same(other.Card) {
		t.Fatalf("the client's name holds %+v %v", held, err)
	}
}
