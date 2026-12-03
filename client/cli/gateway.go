package cli

import (
	"cmp"
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"time"

	"github.com/zummed/corbie/client"
	"github.com/zummed/corbie/client/gateway"
	"github.com/zummed/corbie/identity"
	"github.com/zummed/corbie/role"
	"github.com/zummed/corbie/store"
)

// gateway starts the gateway beside whatever other roles the process has,
// and gives what stops it. A gateway acts as the clients of the configs
// --client names, or with none named as the client of this config, and each
// of its tokens names one of them.
func (e *Env) gateway(set setting) (func(), error) {
	var clients []*client.Client
	if len(set.clients) == 0 {
		c, err := e.Client()
		if err != nil {
			return nil, err
		}
		if c.ID == nil {
			return nil, fmt.Errorf("a gateway acts as this computer's client, and there is none (corbie client card makes one)")
		}
		clients = append(clients, c)
	}
	for _, dir := range set.clients {
		// On a serverless host a client's config is copied to a place that
		// is this copy's alone, as a role's is.
		own, err := role.OwnConfig(dir)
		if err != nil {
			return nil, fmt.Errorf("--client %s: %w", dir, err)
		}
		c, err := e.clientOf(identity.Config{Dir: own})
		switch {
		case err != nil:
			return nil, fmt.Errorf("--client %s: %w", dir, err)
		case c.ID == nil:
			return nil, fmt.Errorf("--client %s: the config holds no client (corbie client card makes one)", dir)
		case slices.ContainsFunc(clients, func(o *client.Client) bool { return o.ID.Name == c.ID.Name }):
			return nil, fmt.Errorf("--client %s: the gateway has a client named %s already", dir, c.ID.Name)
		}
		clients = append(clients, c)
	}
	// How the flags are written.
	o := set.oidc
	if set.served {
		switch err := store.CheckLocation(set.serve); {
		case len(clients) > 1:
			return nil, Mistake("gateway --serve starts each run as one client, and --client is written %d times", len(clients))
		case set.tokenFile != "" || o.issuer != "" || o.audience != "":
			return nil, Mistake("gateway --serve reads no token, and takes no --token-file and no OIDC issuer")
		case err != nil:
			return nil, Mistake("gateway --serve names a location: %v", err)
		}
	}
	if (o.issuer == "") != (o.audience == "") {
		return nil, fmt.Errorf("--oidc-issuer and --oidc-audience are given together: the issuer, and who its tokens must be for")
	}
	settings := gateway.Settings{Clients: clients, TokenFile: set.tokenFile, Serve: set.serve, Serverless: role.Serverless()}
	if o.issuer != "" {
		settings.Issuer = &gateway.Issuer{Address: o.issuer, Audience: o.audience, ClientClaim: o.client, PrincipalClaim: o.principal}
	}
	started, err := gateway.New(e.ctx, settings)
	if err != nil {
		return nil, err
	}
	for _, line := range started.Lines {
		e.Say("%s", line)
	}
	at, where, stop, err := e.answer(set.listen, started.Handler)
	if err != nil {
		return nil, err
	}
	if at != "" && !set.served {
		e.gatewayAt, e.gatewayToken = at, started.Token
	}
	e.Say("%s, %s", started.Acting, where)
	return stop, nil
}

// answer has a handler answer the gateway's requests. It gives the address
// it listens at, the words for where it answers, and what stops it. On a
// serverless host the host calls the function once for each request, and
// nothing listens: there is no address.
func (e *Env) answer(listen string, handler http.Handler) (at, where string, stop func(), err error) {
	if role.Serverless() {
		e.answers = handler
		return "", "answering the requests to this function's URL", func() {}, nil
	}
	listener, err := net.Listen("tcp", listen)
	if err != nil {
		return "", "", nil, err
	}
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
			e.Say("gateway: %s", e.clean(err.Error()))
		}
	}()
	at = "http://" + listener.Addr().String()
	return at, "listening on " + at, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = server.Shutdown(ctx)
	}, nil
}

// serve starts serving the controller's directory to other computers, beside
// whatever other roles the process has, and gives what stops it. Each
// request comes by a connection its party made with its own key, and the
// party is found in the controller's own list of who it trusts, read afresh
// each time: a party that is removed is turned away from then on.
func (e *Env) serve(listen string, timeout time.Duration) (func(), error) {
	if role.Serverless() {
		return nil, fmt.Errorf("serving a directory needs a process that stays up, and this is a serverless host")
	}
	cfg, err := e.Config()
	if err != nil {
		return nil, err
	}
	if !cfg.Has(identity.Controller) {
		return nil, fmt.Errorf("a directory is served by the computer that holds its controller, and this config has none")
	}
	recorded, err := cfg.ControllerStore()
	if err != nil {
		return nil, err
	}
	address, err := e.address(recorded)
	if err != nil {
		return nil, err
	}
	if store.KindOf(address) != store.DirectoryAddress {
		return nil, fmt.Errorf("only a directory on this computer is served, and this controller's store is not one")
	}
	saved, err := cfg.StoreListen()
	if err != nil {
		return nil, err
	}
	if saved == "" {
		return nil, fmt.Errorf("this computer's store's server is not set up: corbie init store sets it up")
	}
	at, err := servedAt(saved)
	if err != nil {
		return nil, err
	}
	ctl, err := cfg.Load(e.ctx, identity.Controller)
	if err != nil {
		return nil, err
	}
	directory, err := store.Open(address, store.Proof{})
	if err != nil {
		return nil, err
	}
	if err := store.Check(e.ctx, directory); err != nil {
		return nil, err
	}
	// By default it listens where the config says.
	listen = cmp.Or(listen, saved)
	certificate, err := ctl.Certificate()
	if err != nil {
		return nil, err
	}
	listener, err := net.Listen("tcp", listen)
	if err != nil {
		return nil, err
	}
	who := func(ctx context.Context, name string) (store.Party, ed25519.PublicKey, error) {
		trust, err := identity.ReadTrust(ctx, directory, ctl.Card, name)
		if err != nil || !trust.Trusted() {
			return store.Party{}, nil, err
		}
		kind := store.Client
		if trust.Card.Kind == identity.Runner {
			kind = store.Runner
		}
		return store.Party{Kind: kind, Name: name, Controller: ctl.Name}, trust.Card.SignKey(), nil
	}
	served := &store.Server{Directory: directory, Who: who, Timeout: timeout,
		Failed: func(err error) { e.Say("store: %s", e.clean(err.Error())) }}
	server := served.HTTP()
	go func() {
		if err := server.Serve(store.ServedListener(listener, certificate)); !errors.Is(err, http.ErrServerClosed) {
			e.Say("store: %s", e.clean(err.Error()))
		}
	}()
	e.Say("store of the controller %s, served at %s, listening on %s", ctl.Name, at, listener.Addr())
	return func() {
		// Every request in hand is answered before the server goes: one
		// cut off would leave its party not knowing whether it was done.
		served.Stop()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = server.Shutdown(ctx)
		_ = server.Close()
	}, nil
}
