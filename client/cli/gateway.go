package cli

import (
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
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
func (e *Env) gateway() (func(), error) {
	var clients []*client.Client
	if len(e.clients) == 0 {
		c, err := e.Client()
		if err != nil {
			return nil, err
		}
		if c.ID == nil {
			return nil, fmt.Errorf("a gateway acts as this computer's client, and there is none (corbie client card makes one)")
		}
		clients = append(clients, c)
	}
	for _, dir := range e.clients {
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
	var names []string
	for _, c := range clients {
		names = append(names, c.ID.Name)
	}
	if e.serves {
		return e.pages(clients)
	}
	var callers map[string]*client.Client
	first := ""
	if e.tokenFile != "" {
		data, err := os.ReadFile(e.tokenFile)
		if err != nil {
			return nil, err
		}
		if callers, first, err = callersOf(string(data), clients); err != nil {
			return nil, fmt.Errorf("%s: %w", e.tokenFile, err)
		}
		// What the file gave, by client, so that a line read otherwise than
		// it was meant shows when the gateway starts.
		for _, c := range clients {
			var principals []string
			tokens := 0
			for _, named := range callers {
				if named.ID.Name != c.ID.Name {
					continue
				}
				tokens++
				if named.Principal != "" {
					principals = append(principals, named.Principal)
				}
			}
			slices.Sort(principals)
			line := fmt.Sprintf("gateway tokens for the client %s: %d", c.ID.Name, tokens)
			if len(principals) > 0 {
				line += ", for " + strings.Join(principals, ", ")
			}
			if len(callers) > 0 {
				e.Say("%s", line)
			}
		}
	}
	// The tokens of an OIDC issuer are taken where one is given.
	var issuer *gateway.Issuer
	if o := e.oidc; o.issuer != "" || o.audience != "" {
		if o.issuer == "" || o.audience == "" {
			return nil, fmt.Errorf("--oidc-issuer and --oidc-audience are given together: the issuer, and who its tokens must be for")
		}
		issuer = &gateway.Issuer{Address: o.issuer, Audience: o.audience, ClientClaim: o.client, PrincipalClaim: o.principal, Clients: clients}
		if err := issuer.Open(e.ctx); err != nil {
			return nil, err
		}
	}
	if len(callers) == 0 && issuer == nil && role.Serverless() {
		return nil, fmt.Errorf("a gateway on a serverless host takes the tokens of --token-file or of an OIDC issuer: with neither, each copy of the function would make a token of its own")
	}
	if len(callers) == 0 && issuer == nil {
		// With no token given, a new one for each client.
		callers = map[string]*client.Client{}
		for _, c := range clients {
			random := make([]byte, 24)
			rand.Read(random)
			token := hex.EncodeToString(random)
			callers[token] = c
			if first == "" {
				first = token
			}
			if len(clients) == 1 {
				e.Say("gateway token (callers send it as Authorization: Bearer …): %s", token)
			} else {
				e.Say("gateway token for the client %s (callers send it as Authorization: Bearer …): %s", c.ID.Name, token)
			}
		}
	}
	at, where, stop, err := e.answer(&gateway.Gateway{Callers: callers, Issuer: issuer})
	if err != nil {
		return nil, err
	}
	if at != "" {
		e.gatewayAt, e.gatewayToken = at, first
	}
	if issuer != nil {
		e.Say("gateway takes the tokens of the OIDC issuer %s for the audience %s", issuer.Address, issuer.Audience)
		e.Say("gateway takes a token as the first of the clients %s that its claim %s names, for the principal in its claim %s", strings.Join(names, ", "), issuer.ClientClaim, issuer.PrincipalClaim)
	}
	if len(names) == 1 {
		e.Say("gateway for the client %s, %s", names[0], where)
	} else {
		e.Say("gateway for the clients %s, %s", strings.Join(names, ", "), where)
	}
	return stop, nil
}

// answer has a handler answer the gateway's requests. It gives the address
// it listens at, the words for where it answers, and what stops it. On a
// serverless host the host calls the function once for each request, and
// nothing listens: there is no address.
func (e *Env) answer(handler http.Handler) (at, where string, stop func(), err error) {
	if role.Serverless() {
		e.answers = handler
		return "", "answering the requests to this function's URL", func() {}, nil
	}
	listener, err := net.Listen("tcp", e.listen)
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

// pages starts a gateway that answers every request as a page of one
// location: it starts a run there as its one client, and reads no token.
func (e *Env) pages(clients []*client.Client) (func(), error) {
	switch {
	case len(clients) > 1:
		return nil, Mistake("gateway --serve starts each run as one client, and --client is written %d times", len(clients))
	case e.tokenFile != "" || e.oidc.issuer != "" || e.oidc.audience != "":
		return nil, Mistake("gateway --serve reads no token, and takes no --token-file and no OIDC issuer")
	}
	if err := store.CheckLocation(e.site); err != nil {
		return nil, Mistake("gateway --serve names a location: %v", err)
	}
	_, where, stop, err := e.answer(&gateway.Site{Client: clients[0], At: e.site})
	if err != nil {
		return nil, err
	}
	e.Say("gateway serves the location %s as the client %s, reading no token, %s", e.site, clients[0].ID.Name, where)
	return stop, nil
}

// callersOf reads a gateway's token file: a line for each token, which
// holds the token, then the name of the client it names, then the principal it
// was given to. A line with a token alone names the gateway's one client. It
// gives each token's client, sending for the line's principal, and the first
// token.
func callersOf(text string, clients []*client.Client) (callers map[string]*client.Client, first string, err error) {
	var names []string
	for _, c := range clients {
		names = append(names, c.ID.Name)
	}
	callers, lines := map[string]*client.Client{}, map[string]int{}
	for i, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		token, name, principal := fields[0], "", ""
		if len(fields) > 1 {
			name, principal = fields[1], strings.Join(fields[2:], " ")
		}
		var named *client.Client
		for _, c := range clients {
			if c.ID.Name == name || name == "" && len(clients) == 1 {
				named = c
			}
		}
		switch {
		case client.CheckToken(token) != nil:
			return nil, "", fmt.Errorf("line %d: %w", i+1, client.CheckToken(token))
		case lines[token] > 0:
			return nil, "", fmt.Errorf("line %d has the token of line %d: a token names one client", i+1, lines[token])
		case named == nil && name == "":
			return nil, "", fmt.Errorf("line %d names no client, and the gateway has several: %s", i+1, strings.Join(names, ", "))
		case named == nil:
			return nil, "", fmt.Errorf("line %d names the client %s, and the gateway's clients are: %s", i+1, name, strings.Join(names, ", "))
		}
		as, err := named.As(principal)
		if err != nil {
			return nil, "", err
		}
		callers[token], lines[token] = as, i+1
		if first == "" {
			first = token
		}
	}
	return callers, first, nil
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
	if !store.IsDirectory(address) {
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
	// By default it listens where the config says.
	listen = cmp.Or(listen, saved)
	proof, err := ctl.Proof()
	if err != nil {
		return nil, err
	}
	dir, err := store.DirectoryAt(address)
	if err != nil {
		return nil, err
	}
	// The server alone reads and writes this computer's copy as it is.
	self, err := memberCard(e, cfg)
	if err != nil {
		return nil, err
	}
	member, err := store.OpenMember(dir, self.Name, store.MemberID(self.Card.SignKey()), strings.TrimPrefix(at, store.ServedScheme), proof)
	if err != nil {
		return nil, err
	}
	member.Failed = func(err error) { e.Say("store: %s", strings.TrimPrefix(e.clean(err.Error()), "store: ")) }
	member.Held = member.Failed
	directory := member.Directory()
	if !store.HasMembers(dir) {
		if err := store.Check(e.ctx, directory); err != nil {
			return nil, err
		}
	}
	listener, err := net.Listen("tcp", listen)
	if err != nil {
		return nil, err
	}
	who := func(ctx context.Context, name string) (store.Party, ed25519.PublicKey, error) {
		// A controller on another member is the controller.
		if name == ctl.Name {
			return store.Party{Kind: store.Controller, Name: name}, ctl.Card.SignKey(), nil
		}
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
	served := &store.Server{Directory: directory, Member: member, Who: who, Timeout: timeout,
		Failed: func(err error) { e.Say("store: %s", e.clean(err.Error())) }}
	server := served.HTTP()
	go func() {
		if err := server.Serve(store.ServedListener(listener, proof)); !errors.Is(err, http.ErrServerClosed) {
			e.Say("store: %s", e.clean(err.Error()))
		}
	}()
	stop := func() {
		// Every request in hand is answered before the server goes: one
		// cut off would leave its party not knowing whether it was done.
		served.Stop()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = server.Shutdown(ctx)
		_ = server.Close()
		member.Stop()
	}
	if err := member.Start(); err != nil {
		stop()
		return nil, err
	}
	e.Say("store of the controller %s, served at %s, listening on %s", ctl.Name, at, listener.Addr())
	if err := e.amongMembers(member, dir); err != nil {
		stop()
		return nil, err
	}
	return stop, nil
}

// amongMembers says what a store's server is set up to do in a directory
// with members, and waits for a majority of them: until then no role on
// this computer can read the store.
func (e *Env) amongMembers(member *store.Member, dir string) error {
	voters, joining, _, many := member.Members()
	if !many {
		return nil
	}
	switch {
	case len(voters) == 0:
		asked, _ := store.AddressesOf(dir)
		asked = slices.DeleteFunc(asked, func(address string) bool { return address == member.Address() })
		e.Say("store: joining the members at %s: this computer counts as a member once its copy is whole", strings.Join(asked, ", "))
	default:
		e.Say("store: %d members: %s", len(voters), strings.Join(voters, ", "))
	}
	if len(joining) > 0 {
		e.Say("store: joining: %s", strings.Join(joining, ", "))
	}
	if len(voters) == 2 {
		e.Say("store: with two members the store stops when either is off; three lose one and carry on")
	}
	for waited := 0; !member.Led(); waited++ {
		// What stopped the member is printed as it stops.
		if member.Err() != nil {
			return errors.New("the store's server has stopped")
		}
		if waited == 20 {
			e.Say("store: waiting for a majority of the members")
		}
		select {
		case <-e.ctx.Done():
			return e.ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	return nil
}
