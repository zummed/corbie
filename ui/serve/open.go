package serve

import (
	"context"
	"errors"
	"fmt"

	"github.com/zummed/corbie/client"
	"github.com/zummed/corbie/client/cli"
	"github.com/zummed/corbie/identity"
	"github.com/zummed/corbie/store"
)

// parties is what the UI acts as: a lister of runs, which reads every
// run's status, and the client and the controller
// where it was started as them.
type parties struct {
	lister     *client.Client
	client     *client.Client
	controller *identity.Identity
	names      []string
	address    string
	store      store.Store
}

// open opens the parties named after the command from a config, as
// Corbie's command line opens the same parties for its own commands.
func open(ctx context.Context, e *cli.Env, cfg identity.Config, asClient, asController bool) (*parties, error) {
	p := &parties{}
	held, err := cfg.Party(ctx, identity.Client)
	trusts := err == nil
	if err != nil && !errors.Is(err, identity.ErrTrustsNone) {
		return nil, err
	}
	var at identity.Party
	if asController || (!trusts && cfg.Has(identity.Controller)) {
		if at, err = cfg.Party(ctx, identity.Controller); err != nil {
			return nil, err
		}
		if asController {
			p.controller = at.ID
		}
	}
	if asClient || (trusts && !asController) {
		if !trusts {
			return nil, identity.ErrTrustsNone
		}
		own := at.Controller
		if asController && (held.Controller.Name != own.Name || held.Controller.Fingerprint() != own.Fingerprint()) {
			return nil, fmt.Errorf("the config's client trusts the controller %s, not the config's own %s: name one of client and controller", held.Controller.Name, own.Name)
		}
		at = held
	}
	if at.Controller.Name == "" {
		return nil, fmt.Errorf("this config knows no controller: corbie client trust takes a controller's card, or corbie init sets one computer up")
	}
	var me *identity.Identity
	if asClient {
		if me = held.ID; me == nil {
			// The config holds no client's identity, and Load gives the error
			// that says so.
			_, err := cfg.Load(ctx, identity.Client)
			return nil, err
		}
	}
	card := at.Controller

	s, err := e.Open(identity.Party{ID: me, Controller: card, Store: at.Store})
	if err != nil {
		return nil, err
	}

	if me != nil {
		p.client = client.New(me, card, s)
		p.names = append(p.names, me.Name)
	}
	if p.controller != nil {
		p.names = append(p.names, p.controller.Name)
	}
	p.address, p.store = e.Address(), s
	// Every run's status is listed as a viewer lists it: the store lets
	// every party that reads heads read them all.
	p.lister = client.New(nil, card, s)
	if _, err := p.lister.List(ctx, client.Filter{}); err != nil {
		return nil, err
	}
	return p, nil
}
