package gateway_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zummed/corbie/client"
	"github.com/zummed/corbie/client/gateway"
)

// built builds a gateway from its settings, and gives what it started and
// a caller for each token.
func built(t *testing.T, s gateway.Settings) (gateway.Started, func(token string) caller) {
	t.Helper()
	started, err := gateway.New(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(started.Handler)
	t.Cleanup(server.Close)
	return started, func(token string) caller { return caller{t: t, url: server.URL, token: token} }
}

// A gateway takes the tokens of its file: each line's token is answered as
// the line's client, for the line's principal, and the gateway says what the
// file gave each client. A line with a token alone names the client of a
// gateway that has one. A file with a token twice, a client the gateway
// does not have, a line with no client among several, or a short token, is
// refused, naming the line.
func Test_client_gateway_takes_the_tokens_of_its_file(t *testing.T) {
	s := newSeveral(t)
	viewer, editor := s.enrol("viewer"), s.enrol("editor")
	tokens := "# the viewer\nthe-viewers-token viewer\n#old editor\nalices-own-token-1 editor alice@example.com\n\nbobs-own-token-12\teditor   Bob  Smith\n"
	started, as := built(t, gateway.Settings{Clients: []*client.Client{viewer, editor}, Tokens: tokens})
	if want := []string{"gateway tokens for the client viewer: 1", "gateway tokens for the client editor: 2, for Bob Smith, alice@example.com"}; !slices.Equal(started.Said, want) {
		t.Errorf("the gateway says %q", started.Said)
	}
	if started.As != "gateway for the clients viewer, editor" || started.Token != "the-viewers-token" {
		t.Errorf("the gateway is %q, with the first token %q", started.As, started.Token)
	}
	for token, want := range map[string]string{
		"the-viewers-token":  `{"client":"viewer"}`,
		"alices-own-token-1": `{"client":"editor","principal":"alice@example.com"}`,
		"bobs-own-token-12":  `{"client":"editor","principal":"Bob Smith"}`,
	} {
		if status, _, text := as(token).do("GET", "/client", ""); status != 200 || strings.TrimSpace(text) != want {
			t.Errorf("the token %s was answered %d %s", token, status, text)
		}
	}
	for _, wrong := range []string{"", "alice", "viewer", "editor", "#", "#old"} {
		if status, _, text := as(wrong).do("GET", "/client", ""); status != 401 {
			t.Errorf("the token %q was answered %d %s", wrong, status, text)
		}
	}

	// A token alone, for a gateway of one client.
	started, as = built(t, gateway.Settings{Clients: []*client.Client{editor}, Tokens: "the-token-of-sixteen\n"})
	if status, _, text := as("the-token-of-sixteen").do("GET", "/client", ""); status != 200 || strings.TrimSpace(text) != `{"client":"editor"}` || started.As != "gateway for the client editor" {
		t.Errorf("a token alone was answered %d %s by %q", status, text, started.As)
	}

	// A file the gateway cannot act on.
	for text, want := range map[string]string{
		"the-first-token-1 viewer\nthe-second-token- editor\nthe-first-token-1 editor\n": "line 3 has the token of line 1: a token names one client",
		"the-first-token-1 viewer\nthe-second-token- nobody\n":                           "line 2 names the client nobody, and the gateway's clients are: viewer, editor",
		"the-first-token-1 viewer\nthe-second-token-\n":                                  "line 2 names no client, and the gateway has several: viewer, editor",
		"the-first-token-1 viewer\nshort editor\n":                                       "line 2: a token has at least 16 characters: a shorter one is guessed",
	} {
		_, err := gateway.New(context.Background(), gateway.Settings{Clients: []*client.Client{viewer, editor}, Tokens: text})
		if fault := new(gateway.TokensError); !errors.As(err, fault) || err.Error() != want {
			t.Errorf("the tokens %q gave %v", text, err)
		}
	}
}

// A gateway given no token makes one for each client, says it, and answers
// it as that client. On a serverless host it does not start with no token:
// each copy would make a token of its own.
func Test_client_gateway_makes_a_token_for_each_client(t *testing.T) {
	s := newSeveral(t)
	viewer, editor := s.enrol("viewer"), s.enrol("editor")
	started, as := built(t, gateway.Settings{Clients: []*client.Client{viewer, editor}})
	if len(started.Said) != 2 || started.As != "gateway for the clients viewer, editor" {
		t.Fatalf("the gateway %q says %q", started.As, started.Said)
	}
	for i, name := range []string{"viewer", "editor"} {
		said, ok := strings.CutPrefix(started.Said[i], "gateway token for the client "+name+" (callers send it as Authorization: Bearer …): ")
		if !ok || len(said) != 48 || i == 0 && said != started.Token {
			t.Fatalf("the gateway says %q, with the first token %q", started.Said[i], started.Token)
		}
		if status, _, text := as(said).do("GET", "/client", ""); status != 200 || strings.TrimSpace(text) != `{"client":"`+name+`"}` {
			t.Errorf("the token said for %s was answered %d %s", name, status, text)
		}
	}
	started, as = built(t, gateway.Settings{Clients: []*client.Client{editor}})
	token, ok := strings.CutPrefix(strings.Join(started.Said, "\n"), "gateway token (callers send it as Authorization: Bearer …): ")
	if status, _, text := as(token).do("GET", "/client", ""); !ok || status != 200 || started.As != "gateway for the client editor" {
		t.Errorf("the gateway %q says %q, and its token was answered %d %s", started.As, started.Said, status, text)
	}

	_, err := gateway.New(context.Background(), gateway.Settings{Clients: []*client.Client{editor}, Serverless: true})
	if err == nil || err.Error() != "a gateway on a serverless host takes the tokens of --token-file or of an OIDC issuer: with neither, each copy of the function would make a token of its own" {
		t.Errorf("a gateway on a serverless host with no token gave %v", err)
	}
	if _, err := gateway.New(context.Background(), gateway.Settings{Clients: []*client.Client{editor}, Tokens: "the-token-of-sixteen\n", Serverless: true}); err != nil {
		t.Errorf("a gateway on a serverless host with a token file gave %v", err)
	}
}

// A gateway given an OIDC issuer takes its tokens, says which issuer and
// audience, the order of its clients and the two claims, and makes no token
// of its own. An issuer it cannot read stops it.
func Test_client_gateway_takes_the_issuer_it_is_given(t *testing.T) {
	s := newSeveral(t)
	viewer, editor := s.enrol("viewer"), s.enrol("editor")
	i := newIssuer(t)
	settings := gateway.Settings{Clients: []*client.Client{viewer, editor}, Issuer: i.server.URL, Audience: "api://corbie", ClientClaim: "roles", PrincipalClaim: "preferred_username"}
	started, as := built(t, settings)
	if want := []string{
		"gateway takes the tokens of the OIDC issuer " + i.server.URL + " for the audience api://corbie",
		"gateway takes a token as the first of the clients viewer, editor that its claim roles names, for the principal in its claim preferred_username",
	}; !slices.Equal(started.Said, want) || started.Token != "" {
		t.Errorf("the gateway says %q, with the first token %q", started.Said, started.Token)
	}
	alice := i.token("RS256", "rsa-1", map[string]any{"iss": i.server.URL, "aud": "api://corbie", "exp": time.Now().Add(time.Hour).Unix(), "roles": []string{"editor"}, "preferred_username": "alice@example.com"})
	if status, _, text := as(alice).do("GET", "/client", ""); status != 200 || strings.TrimSpace(text) != `{"client":"editor","principal":"alice@example.com"}` {
		t.Errorf("the issuer's token was answered %d %s", status, text)
	}

	settings.Issuer += "/other"
	if _, err := gateway.New(context.Background(), settings); err == nil || !strings.Contains(err.Error(), "the OIDC issuer "+settings.Issuer+": ") {
		t.Errorf("an issuer that cannot be read gave %v", err)
	}
}

// A gateway that serves a location answers every request as a page of it,
// with no token, as its one client, and says so.
func Test_client_gateway_serves_with_no_token(t *testing.T) {
	s := newSeveral(t)
	c := caller{t: t, client: s.local.Client}
	at := c.place("statechart: page\ninitial: shown\nstates:\n  shown: { end: done, output: { body: \"hello ${input.path}\" } }\n", nil)
	started, as := built(t, gateway.Settings{Clients: []*client.Client{s.local.Client}, Serve: at})
	if want := "gateway serves the location " + at + " as the client " + s.local.Client.ID.Name + ", reading no token"; started.As != want || started.Said != nil || started.Token != "" {
		t.Errorf("the gateway %q says %q, with the first token %q", started.As, started.Said, started.Token)
	}
	if status, _, text := as("").do("GET", "/runs", ""); status != 200 || text != "hello /runs" {
		t.Errorf("/runs was answered %d %q", status, text)
	}
}
