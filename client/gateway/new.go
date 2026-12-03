package gateway

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/zummed/corbie/client"
)

// Settings are what a gateway is built from.
type Settings struct {
	// Clients are the clients the gateway acts as.
	Clients []*client.Client
	// Tokens is the text of the token file, "" for none.
	Tokens string
	// Issuer is the address of the OIDC issuer whose tokens the gateway
	// takes, "" for none. The other three are as an Issuer's.
	Issuer, Audience, ClientClaim, PrincipalClaim string
	// Serve is the location every request is a page of, "" for none.
	Serve string
	// Serverless says that the host calls the gateway for each request.
	Serverless bool
}

// Started is a gateway built from its settings.
type Started struct {
	// Handler answers the gateway's requests.
	Handler http.Handler
	// Said are the lines the gateway says when it starts, and As what it
	// acts as.
	Said []string
	As   string
	// Token is the first of its tokens, for the programs started beside it.
	Token string
}

// A TokensError is what is wrong with the text of a gateway's tokens.
type TokensError struct{ Err error }

func (e TokensError) Error() string { return e.Err.Error() }
func (e TokensError) Unwrap() error { return e.Err }

// New builds a gateway from its settings. With Serve it answers every
// request as a page of that location, as its one client, and reads no
// token. Otherwise it takes the tokens of the file and of the issuer, and
// with neither makes a token for each client.
func New(ctx context.Context, s Settings) (Started, error) {
	var names []string
	for _, c := range s.Clients {
		names = append(names, c.ID.Name)
	}
	if s.Serve != "" {
		as := fmt.Sprintf("gateway serves the location %s as the client %s, reading no token", s.Serve, names[0])
		return Started{Handler: &Site{Client: s.Clients[0], At: s.Serve}, As: as}, nil
	}
	started := Started{As: "gateway for the client " + names[0]}
	if len(names) > 1 {
		started.As = "gateway for the clients " + strings.Join(names, ", ")
	}
	callers, first, err := callersOf(s.Tokens, s.Clients)
	if err != nil {
		return Started{}, TokensError{err}
	}
	if len(callers) > 0 {
		started.Said = tokensOf(callers, s.Clients)
	}
	var issuer *Issuer
	if s.Issuer != "" {
		issuer = &Issuer{Address: s.Issuer, Audience: s.Audience, ClientClaim: s.ClientClaim, PrincipalClaim: s.PrincipalClaim, Clients: s.Clients}
		if err := issuer.Open(ctx); err != nil {
			return Started{}, err
		}
		started.Said = append(started.Said,
			fmt.Sprintf("gateway takes the tokens of the OIDC issuer %s for the audience %s", issuer.Address, issuer.Audience),
			fmt.Sprintf("gateway takes a token as the first of the clients %s that its claim %s names, for the principal in its claim %s", strings.Join(names, ", "), issuer.ClientClaim, issuer.PrincipalClaim))
	}
	if len(callers) == 0 && issuer == nil {
		if s.Serverless {
			return Started{}, errors.New("a gateway on a serverless host takes the tokens of --token-file or of an OIDC issuer: with neither, each copy of the function would make a token of its own")
		}
		var said []string
		callers, first, said = made(s.Clients)
		started.Said = append(started.Said, said...)
	}
	started.Handler, started.Token = &Gateway{Callers: callers, Issuer: issuer}, first
	return started, nil
}

// tokensOf says what a token file gave each client, so that a line read
// otherwise than it was meant shows when the gateway starts.
func tokensOf(callers map[string]*client.Client, clients []*client.Client) []string {
	var said []string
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
		said = append(said, line)
	}
	return said
}

// made makes a new token for each client, and gives the first and the line
// that prints each.
func made(clients []*client.Client) (callers map[string]*client.Client, first string, said []string) {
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
			said = append(said, "gateway token (callers send it as Authorization: Bearer …): "+token)
		} else {
			said = append(said, fmt.Sprintf("gateway token for the client %s (callers send it as Authorization: Bearer …): %s", c.ID.Name, token))
		}
	}
	return callers, first, said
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
