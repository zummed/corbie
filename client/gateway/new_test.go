package gateway_test

import (
	"context"
	"errors"
	"io/fs"
	"net/http/httptest"
	"os"
	"path/filepath"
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

// tokenFile writes a token file, and gives its path.
func tokenFile(t *testing.T, text string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "tokens")
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

// A gateway takes the tokens of its file: each line's token is answered as
// the line's client, for the line's principal, and a line for each client
// gives what the file gave it. A line with a token alone names the client of
// a gateway that has one. A file with a token twice, a client the gateway
// does not have, a line with no client among several, or a short token, is
// refused, naming the file and the line.
func Test_client_gateway_takes_the_tokens_of_its_file(t *testing.T) {
	s := newSeveral(t)
	viewer, editor := s.enrol("viewer"), s.enrol("editor")
	tokens := "# the viewer\nthe-viewers-token viewer\n#old editor\nalices-own-token-1 editor alice@example.com\n\nbobs-own-token-12\teditor   Bob  Smith\n"
	started, as := built(t, gateway.Settings{Clients: []*client.Client{viewer, editor}, TokenFile: tokenFile(t, tokens)})
	if want := []string{"gateway tokens for the client viewer: 1", "gateway tokens for the client editor: 2, for Bob Smith, alice@example.com"}; !slices.Equal(started.Lines, want) {
		t.Errorf("the gateway says %q", started.Lines)
	}
	if started.Acting != "gateway for the clients viewer, editor" || started.Token != "the-viewers-token" {
		t.Errorf("the gateway is %q, with the first token %q", started.Acting, started.Token)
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
	started, as = built(t, gateway.Settings{Clients: []*client.Client{editor}, TokenFile: tokenFile(t, "the-token-of-sixteen\n")})
	if status, _, text := as("the-token-of-sixteen").do("GET", "/client", ""); status != 200 || strings.TrimSpace(text) != `{"client":"editor"}` || started.Acting != "gateway for the client editor" {
		t.Errorf("a token alone was answered %d %s by %q", status, text, started.Acting)
	}

	// A file the gateway cannot act on.
	for text, want := range map[string]string{
		"the-first-token-1 viewer\nthe-second-token- editor\nthe-first-token-1 editor\n": "line 3 has the token of line 1: a token names one client",
		"the-first-token-1 viewer\nthe-second-token- nobody\n":                           "line 2 names the client nobody, and the gateway's clients are: viewer, editor",
		"the-first-token-1 viewer\nthe-second-token-\n":                                  "line 2 names no client, and the gateway has several: viewer, editor",
		"the-first-token-1 viewer\nshort editor\n":                                       "line 2: a token has at least 16 characters: a shorter one is guessed",
	} {
		file := tokenFile(t, text)
		if _, err := gateway.New(context.Background(), gateway.Settings{Clients: []*client.Client{viewer, editor}, TokenFile: file}); err == nil || err.Error() != file+": "+want {
			t.Errorf("the tokens %q gave %v", text, err)
		}
	}
	missing := filepath.Join(t.TempDir(), "none")
	if _, err := gateway.New(context.Background(), gateway.Settings{Clients: []*client.Client{editor}, TokenFile: missing}); !errors.Is(err, fs.ErrNotExist) || err.Error() != "open "+missing+": no such file or directory" {
		t.Errorf("a token file that is not there gave %v", err)
	}
}

// A gateway given no token makes one for each client, gives a line that
// prints it, and answers it as that client. On a serverless host it does not
// start with no token: each copy would make a token of its own.
func Test_client_gateway_makes_a_token_for_each_client(t *testing.T) {
	s := newSeveral(t)
	viewer, editor := s.enrol("viewer"), s.enrol("editor")
	started, as := built(t, gateway.Settings{Clients: []*client.Client{viewer, editor}})
	if len(started.Lines) != 2 || started.Acting != "gateway for the clients viewer, editor" {
		t.Fatalf("the gateway %q says %q", started.Acting, started.Lines)
	}
	for i, name := range []string{"viewer", "editor"} {
		said, ok := strings.CutPrefix(started.Lines[i], "gateway token for the client "+name+" (callers send it as Authorization: Bearer …): ")
		if !ok || len(said) != 48 || i == 0 && said != started.Token {
			t.Fatalf("the gateway says %q, with the first token %q", started.Lines[i], started.Token)
		}
		if status, _, text := as(said).do("GET", "/client", ""); status != 200 || strings.TrimSpace(text) != `{"client":"`+name+`"}` {
			t.Errorf("the token said for %s was answered %d %s", name, status, text)
		}
	}
	started, as = built(t, gateway.Settings{Clients: []*client.Client{editor}})
	token, ok := strings.CutPrefix(strings.Join(started.Lines, "\n"), "gateway token (callers send it as Authorization: Bearer …): ")
	if status, _, text := as(token).do("GET", "/client", ""); !ok || status != 200 || started.Acting != "gateway for the client editor" {
		t.Errorf("the gateway %q says %q, and its token was answered %d %s", started.Acting, started.Lines, status, text)
	}

	_, err := gateway.New(context.Background(), gateway.Settings{Clients: []*client.Client{editor}, Serverless: true})
	if err == nil || err.Error() != "a gateway on a serverless host takes the tokens of --token-file or of an OIDC issuer: with neither, each copy of the function would make a token of its own" {
		t.Errorf("a gateway on a serverless host with no token gave %v", err)
	}
	if _, err := gateway.New(context.Background(), gateway.Settings{Clients: []*client.Client{editor}, TokenFile: tokenFile(t, "the-token-of-sixteen\n"), Serverless: true}); err != nil {
		t.Errorf("a gateway on a serverless host with a token file gave %v", err)
	}
}

// A gateway given an OIDC issuer takes its tokens, gives lines that name the
// issuer and audience, the order of its clients and the two claims, and
// makes no token of its own. An issuer it cannot read stops it.
func Test_client_gateway_takes_the_issuer_it_is_given(t *testing.T) {
	s := newSeveral(t)
	viewer, editor := s.enrol("viewer"), s.enrol("editor")
	i := newIssuer(t)
	issuing := func(address string) gateway.Settings {
		return gateway.Settings{Clients: []*client.Client{viewer, editor},
			Issuer: &gateway.Issuer{Address: address, Audience: "api://corbie", ClientClaim: "roles", PrincipalClaim: "preferred_username"}}
	}
	started, as := built(t, issuing(i.server.URL))
	if want := []string{
		"gateway takes the tokens of the OIDC issuer " + i.server.URL + " for the audience api://corbie",
		"gateway takes a token as the first of the clients viewer, editor that its claim roles names, for the principal in its claim preferred_username",
	}; !slices.Equal(started.Lines, want) || started.Token != "" {
		t.Errorf("the gateway says %q, with the first token %q", started.Lines, started.Token)
	}
	alice := i.token("RS256", "rsa-1", map[string]any{"iss": i.server.URL, "aud": "api://corbie", "exp": time.Now().Add(time.Hour).Unix(), "roles": []string{"editor"}, "preferred_username": "alice@example.com"})
	if status, _, text := as(alice).do("GET", "/client", ""); status != 200 || strings.TrimSpace(text) != `{"client":"editor","principal":"alice@example.com"}` {
		t.Errorf("the issuer's token was answered %d %s", status, text)
	}

	if _, err := gateway.New(context.Background(), issuing(i.server.URL+"/other")); err == nil || !strings.Contains(err.Error(), "the OIDC issuer "+i.server.URL+"/other: ") {
		t.Errorf("an issuer that cannot be read gave %v", err)
	}
}

// A gateway that serves a location answers every request as a page of it,
// with no token, as its one client, and its line names the location.
func Test_client_gateway_serves_with_no_token(t *testing.T) {
	s := newSeveral(t)
	c := caller{t: t, client: s.local.Client}
	at := c.place("statechart: page\ninitial: shown\nstates:\n  shown: { end: done, output: { body: \"hello ${input.path}\" } }\n", nil)
	started, as := built(t, gateway.Settings{Clients: []*client.Client{s.local.Client}, Serve: at})
	if want := "gateway serves the location " + at + " as the client " + s.local.Client.ID.Name + ", reading no token"; started.Acting != want || started.Lines != nil || started.Token != "" {
		t.Errorf("the gateway %q says %q, with the first token %q", started.Acting, started.Lines, started.Token)
	}
	if status, _, text := as("").do("GET", "/runs", ""); status != 200 || text != "hello /runs" {
		t.Errorf("/runs was answered %d %q", status, text)
	}
}
