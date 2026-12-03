package store

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// A servedDirectory is a directory served in this process, with the parties it
// knows.
type servedDirectory struct {
	t          *testing.T
	directory  Store
	server     *Server
	address    string
	controller ed25519.PrivateKey
	parties    map[string]servedParty
	// between, when set, stands between the wire and the server.
	between func(http.Handler) http.Handler
}

type servedParty struct {
	Party
	key ed25519.PrivateKey
}

func certificateOf(t *testing.T, key ed25519.PrivateKey) tls.Certificate {
	t.Helper()
	certificate, err := Certificate(key)
	if err != nil {
		t.Fatal(err)
	}
	return certificate
}

func keyOf(key ed25519.PrivateKey) ed25519.PublicKey { return key.Public().(ed25519.PublicKey) }

func newServedDirectory(t *testing.T) *servedDirectory {
	t.Helper()
	directory, err := openDirectory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_, controller, _ := ed25519.GenerateKey(rand.Reader)
	f := &servedDirectory{t: t, directory: directory, controller: controller, parties: map[string]servedParty{}}
	f.server = &Server{Directory: directory,
		Who: func(_ context.Context, name string) (Party, ed25519.PublicKey, error) {
			p, ok := f.parties[name]
			if !ok {
				return Party{}, nil, nil
			}
			return p.Party, keyOf(p.key), nil
		}}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f.address = ServedScheme + l.Addr().String()
	f.listen(l)
	return f
}

// listen serves the directory to the connections a listener takes, as the
// machine that holds the directory does.
func (f *servedDirectory) listen(l net.Listener) {
	listening := f.server.HTTP()
	listening.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var h http.Handler = f.server
		if f.between != nil {
			h = f.between(h)
		}
		h.ServeHTTP(w, r)
	})
	f.t.Cleanup(func() { _ = listening.Close() })
	serving, listened := listening.Serve, ServedListener(l, certificateOf(f.t, f.controller))
	go func() { _ = serving(listened) }()
}

// as opens the served directory as a party, which the server then knows.
func (f *servedDirectory) as(p Party) Store {
	f.t.Helper()
	held, ok := f.parties[p.Name]
	if !ok {
		_, key, _ := ed25519.GenerateKey(rand.Reader)
		held = servedParty{p, key}
		f.parties[p.Name] = held
	}
	return f.opened(f.address, p.Name, held.key, keyOf(f.controller))
}

// opened opens a served directory at an address under a name, with a key of
// the party's and the key it takes to be the controller's.
func (f *servedDirectory) opened(address, name string, key ed25519.PrivateKey, controller ed25519.PublicKey) Store {
	f.t.Helper()
	s, err := Open(address, Proof{Party: name, Cert: certificateOf(f.t, key), Controller: controller})
	if err != nil {
		f.t.Fatal(err)
	}
	return s
}

func TestServedAddress(t *testing.T) {
	for _, bad := range []string{"corbie://desk", "corbie://desk:8372,laptop:8372", "corbie://desk:8372/main", "corbie://key@desk:8372", "corbie://desk:8372?region=x", "corbie://"} {
		if _, err := openServed(bad, Proof{}); err == nil {
			t.Errorf("%s was taken as a served directory's address", bad)
		}
	}
	// A % in an address begins an escape, as in any URL.
	if _, err := servedHost("corbie://[fe80::1%eth0]:8372"); err == nil || !strings.Contains(err.Error(), "%25") {
		t.Errorf("an address with a %% not written %%25 gave %v", err)
	}
	if host, err := servedHost("corbie://[fe80::1%25eth0]:8372"); err != nil || host != "[fe80::1%25eth0]:8372" {
		t.Errorf("an address with a network interface's name after %%25 gave %v %v", host, err)
	}
}

// A party on another computer is held to its row of the table by the server,
// as a bucket's policy holds it.
func Test_store_served_directory_holds_each_party_to_its_row(t *testing.T) {
	f := newServedDirectory(t)
	runner := f.as(Party{Kind: Runner, Name: "run", Controller: "ctl"})
	client := f.as(Party{Kind: Client, Name: "cli", Controller: "ctl"})
	other := f.as(Party{Kind: Client, Name: "other", Controller: "ctl"})
	put := func(name, value string) {
		t.Helper()
		if _, err := f.directory.Write(ctx, name, strings.NewReader(value), Overwrite); err != nil {
			t.Fatal(err)
		}
	}
	put("ctl/running/cli/i1", "head")
	put("ctl/records/cli/i1/steps/1", "step")
	put("run/inbox/ctl/job1", "job")
	put("ctl/locations/+/secrets/TOKEN", "sealed")

	// A client reads every head and record, which are sealed or public,
	// and no receipt but its own.
	put("ctl/receipts/cli/m1/receipt", "receipt")
	if v, _ := read(t, client, "ctl/running/cli/i1"); v != "head" {
		t.Errorf("a client read its own head as %q", v)
	}
	if v, _ := read(t, other, "ctl/running/cli/i1"); v != "head" {
		t.Errorf("a client read another client's head as %q", v)
	}
	if names, err := Names(other.List(ctx, "ctl/records/cli", 0)); err != nil || len(names) != 1 {
		t.Errorf("a client listed another client's records: %v %v", names, err)
	}
	if v, mark := read(t, other, "ctl/receipts/cli/m1/receipt"); v != "" || mark != None {
		t.Errorf("a client read another client's receipt: %q", v)
	}
	if v, _ := read(t, client, "ctl/locations/+/secrets/TOKEN"); v != "" {
		t.Errorf("a client read a secret: %q", v)
	}
	// A client sends a message, and can neither change nor remove it.
	if done, err := client.Write(ctx, "ctl/inbox/cli/m1", strings.NewReader("start"), OnlyIfNew); !done || err != nil {
		t.Fatalf("a client's message: %v %v", done, err)
	}
	if _, err := client.Write(ctx, "ctl/inbox/cli/m1", strings.NewReader("other"), Overwrite); !errors.Is(err, ErrRefused) {
		t.Errorf("a client replaced a message: %v", err)
	}
	if _, err := client.Delete(ctx, "ctl/inbox/cli/m1", Overwrite); !errors.Is(err, ErrRefused) {
		t.Errorf("a client removed a message: %v", err)
	}
	if _, err := client.Write(ctx, "ctl/inbox/other/m1", strings.NewReader("start"), OnlyIfNew); !errors.Is(err, ErrRefused) {
		t.Errorf("a client wrote as another: %v", err)
	}
	// A runner takes its jobs, marks them and removes them, and adds to a
	// record; it reads no step and replaces nothing there.
	if v, _ := read(t, runner, "run/inbox/ctl/job1"); v != "job" {
		t.Errorf("a runner read its job as %q", v)
	}
	if done, err := runner.Write(ctx, "run/taken/t/job1", strings.NewReader(""), OnlyIfNew); !done || err != nil {
		t.Errorf("a runner's mark: %v %v", done, err)
	}
	if done, err := runner.Delete(ctx, "run/inbox/ctl/job1", Overwrite); !done || err != nil {
		t.Errorf("a runner removing its job: %v %v", done, err)
	}
	if done, err := runner.Write(ctx, "ctl/records/cli/i1/emits/00000001/00000001", strings.NewReader("emit"), OnlyIfNew); !done || err != nil {
		t.Errorf("a runner's emit: %v %v", done, err)
	}
	if v, _ := read(t, runner, "ctl/records/cli/i1/steps/1"); v != "" {
		t.Errorf("a runner read a step: %q", v)
	}
	if _, err := runner.Write(ctx, "ctl/records/cli/i1/steps/2", strings.NewReader("step"), OnlyIfNew); !errors.Is(err, ErrRefused) {
		t.Errorf("a runner wrote a step: %v", err)
	}
	// "Any one part of a name" is held exactly: nothing goes in deeper
	// than the layout draws.
	if _, err := client.Write(ctx, "ctl/inbox/cli/deeper/m2", strings.NewReader("x"), OnlyIfNew); !errors.Is(err, ErrRefused) {
		t.Errorf("a client wrote a name deeper than the layout draws: %v", err)
	}
	// A name that is no party is turned away whatever it asks.
	_, unknown, _ := ed25519.GenerateKey(rand.Reader)
	stranger := f.opened(f.address, "stranger", unknown, keyOf(f.controller))
	if _, _, err := stranger.Read(ctx, VersionName); !errors.Is(err, ErrRefused) {
		t.Errorf("a name that is no party read the version: %v", err)
	}
	// A party's name with another's key is turned away too, a party's own
	// key among them.
	for who, key := range map[string]ed25519.PrivateKey{"a stranger": unknown, "another party": f.parties["other"].key} {
		if _, _, err := f.opened(f.address, "cli", key, keyOf(f.controller)).Read(ctx, "ctl/running/cli/i1"); !errors.Is(err, ErrRefused) {
			t.Errorf("%s was answered as cli: %v", who, err)
		}
	}
}

// A served directory's wire is between a party and the computer that holds its
// controller's key, and nobody else is asked or answered anything.
func Test_store_served_directory_speaks_only_to_its_parties(t *testing.T) {
	f := newServedDirectory(t)
	client := f.as(Party{Kind: Client, Name: "cli", Controller: "ctl"})
	if _, err := f.directory.Write(ctx, "ctl/running/cli/i1", strings.NewReader("head"), Overwrite); err != nil {
		t.Fatal(err)
	}
	var asked atomic.Int32
	var from []string // the connection each request came by
	f.between = func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			asked.Add(1)
			from = append(from, r.RemoteAddr)
			next.ServeHTTP(w, r)
		})
	}
	defer func(patience time.Duration) { servedPatience = patience }(servedPatience)
	servedPatience = 300 * time.Millisecond

	// A machine that does not hold the controller's key is asked nothing: a
	// write is known not to have been sent.
	_, another, _ := ed25519.GenerateKey(rand.Reader)
	misled := f.opened(f.address, "cli", f.parties["cli"].key, keyOf(another))
	if done, err := misled.Write(ctx, "ctl/inbox/cli/m1", strings.NewReader("start"), OnlyIfNew); done || !errors.Is(err, ErrUnreachable) {
		t.Errorf("a write to a machine that does not hold the controller's key: %v %v", done, err)
	}
	// A request that comes by no such connection is not the store's to
	// answer: one in the plain, and one from an end that proves no key.
	host := strings.TrimPrefix(f.address, ServedScheme)
	for how, ask := range map[string]func() (*http.Response, error){
		"in the plain": func() (*http.Response, error) { return http.Get("http://" + host + "/read?name=" + VersionName) },
		"with no key": func() (*http.Response, error) {
			keyless := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
			return keyless.Get("https://" + host + "/read?name=" + VersionName)
		},
	} {
		if resp, err := ask(); err == nil {
			if err := resp.Body.Close(); err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode == http.StatusOK {
				t.Errorf("a request %s was answered", how)
			}
		}
	}
	if n := asked.Load(); n != 0 {
		t.Fatalf("%d requests reached the store from ends that proved nothing", n)
	}

	// Whose key a name's is, is asked at every request: a party that is
	// removed is turned away on the connection it already has.
	if v, _ := read(t, client, "ctl/running/cli/i1"); v != "head" {
		t.Fatalf("a client read its head as %q", v)
	}
	delete(f.parties, "cli")
	if _, _, err := client.Read(ctx, "ctl/running/cli/i1"); !errors.Is(err, ErrRefused) {
		t.Errorf("a party that was removed was answered: %v", err)
	}
	if len(from) != 2 || from[0] != from[1] {
		t.Errorf("the two requests did not come by one connection: %v", from)
	}
}

// A party on another computer is told when a name it may read is written,
// and is told nothing of names it may not.
func Test_store_served_directory_tells_a_waiting_party(t *testing.T) {
	f := newServedDirectory(t)
	runner := f.as(Party{Kind: Runner, Name: "run", Controller: "ctl"})
	told, stop := runner.Notice("run/inbox")
	defer stop()
	other, stopOther := f.as(Party{Kind: Runner, Name: "run2", Controller: "ctl"}).Notice("run/inbox")
	defer stopOther()
	// A job is written each moment until the runner is told: the first may
	// be written before its asking has reached the server.
	for i, end := 0, time.After(5*time.Second); ; i++ {
		if _, err := f.directory.Write(ctx, fmt.Sprintf("run/inbox/ctl/job%d", i), strings.NewReader("job"), OnlyIfNew); err != nil {
			t.Fatal(err)
		}
		select {
		case <-told:
		case <-time.After(50 * time.Millisecond):
			continue
		case <-end:
			t.Fatal("a runner waiting on its inbox was not told of a job written there")
		}
		break
	}
	select {
	case <-other:
		t.Error("a runner was told of a write to another runner's inbox")
	case <-time.After(300 * time.Millisecond):
	}
}

// A request made while the serving machine's process is being stopped and
// started again waits for it, whatever kind of request it is: nothing was
// sent, so nothing can happen twice.
func Test_store_served_directory_tries_outlast_a_restart(t *testing.T) {
	f := newServedDirectory(t)
	client := f.as(Party{Kind: Client, Name: "cli", Controller: "ctl"})
	// The machine is away: nothing listens where it was.
	away, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if err := away.Close(); err != nil {
		t.Fatal(err)
	}
	held := f.parties["cli"]
	s := f.opened(ServedScheme+away.Addr().String(), "cli", held.key, keyOf(f.controller))
	// It comes back, at the same address, a moment later.
	go func() {
		time.Sleep(700 * time.Millisecond)
		l, err := net.Listen("tcp", away.Addr().String())
		if err != nil {
			t.Error(err)
			return
		}
		f.listen(l)
	}()
	if done, err := s.Write(ctx, "ctl/inbox/cli/m1", strings.NewReader("start"), OnlyIfNew); !done || err != nil {
		t.Fatalf("an only-if-new write made while the server was away: %v %v", done, err)
	}
	if v, _ := read(t, client, "ctl/receipts/cli/none"); v != "" {
		t.Fatal(v)
	}
	// A machine that stays away is reported as out of reach, in the end.
	defer func(patience time.Duration) { servedPatience = patience }(servedPatience)
	servedPatience = 300 * time.Millisecond
	never := f.opened(ServedScheme+"127.0.0.1:1", "cli", held.key, keyOf(f.controller))
	if _, _, err := never.Read(ctx, VersionName); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("a served directory that never answers: %v", err)
	}
}

// A request whose connection breaks before all of it is written was not
// sent: no server acts on half a request. A party's kept connection to a
// process that was stopped breaks so, and the write goes on a new one.
func Test_store_served_directory_half_sent_is_not_sent(t *testing.T) {
	f := newServedDirectory(t)
	s := f.as(Party{Kind: Client, Name: "cli", Controller: "ctl"})
	owner := f.as(Party{Kind: Owner, Name: "owner"})
	type cutter = func(w http.ResponseWriter, r *http.Request, next http.Handler)
	var cut atomic.Pointer[cutter]
	cutWith := func(c cutter) { cut.Store(&c) }
	var writes atomic.Int32
	f.between = func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/write" {
				next.ServeHTTP(w, r)
				return
			}
			writes.Add(1)
			if c := cut.Swap(nil); c != nil {
				(*c)(w, r, next)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
	hangUp := func(w http.ResponseWriter) {
		if conn, _, err := http.NewResponseController(w).Hijack(); err == nil {
			_ = conn.Close()
		}
	}
	value := bytes.Repeat([]byte("v"), 32<<20)

	// Closed with the value unread, the write is sent again.
	cutWith(func(w http.ResponseWriter, _ *http.Request, _ http.Handler) { hangUp(w) })
	if done, err := s.Write(ctx, "ctl/uploads/cli/a/big", bytes.NewReader(value), OnlyIfNew); !done || err != nil {
		t.Fatalf("an only-if-new write cut off as it was sent: %v %v", done, err)
	}
	if got, _, err := f.directory.Read(ctx, "ctl/uploads/cli/a/big"); err != nil || !bytes.Equal(got, value) {
		t.Fatalf("the value was written as %d bytes: %v", len(got), err)
	}

	// Closed with some of a long value read, the write cannot be sent again.
	writes.Store(0)
	cutWith(func(w http.ResponseWriter, r *http.Request, _ http.Handler) {
		_, _ = io.CopyN(io.Discard, r.Body, 1<<20)
		hangUp(w)
	})
	if done, err := owner.Write(ctx, "ctl/a", bytes.NewReader(value), Overwrite); done || !errors.Is(err, ErrUnreachable) {
		t.Errorf("an overwrite cut off with some of it read: %v %v", done, err)
	}
	// Its answer lost, a long overwrite is not known to be done.
	cutWith(func(w http.ResponseWriter, r *http.Request, next http.Handler) {
		next.ServeHTTP(unanswered{w.Header()}, r)
		hangUp(w)
	})
	if done, err := owner.Write(ctx, "ctl/a", bytes.NewReader(value), Overwrite); done || !errors.Is(err, ErrUnknown) {
		t.Errorf("an overwrite with its answer lost: %v %v", done, err)
	}
	if n := writes.Load(); n != 2 {
		t.Errorf("the two long overwrites were sent %d times", n)
	}
}

// unanswered takes an answer and sends none of it.
type unanswered struct{ h http.Header }

func (u unanswered) Header() http.Header         { return u.h }
func (u unanswered) Write(p []byte) (int, error) { return len(p), nil }
func (u unanswered) WriteHeader(int)             {}

// What goes wrong on the serving machine is told to that machine. The party
// is told only that something did, at once, and not as a store it cannot
// reach.
func Test_store_served_directory_failure_names_nothing_of_the_machine(t *testing.T) {
	f := newServedDirectory(t)
	client := f.as(Party{Kind: Client, Name: "cli", Controller: "ctl"})
	who := f.server.Who
	var told []error
	f.server.Failed = func(err error) { told = append(told, err) }
	f.server.Who = func(ctx context.Context, name string) (Party, ed25519.PublicKey, error) {
		return Party{}, nil, errors.New("open /srv/corbie/ctl/trust/cli: input/output error")
	}
	began := time.Now()
	_, _, err := client.Read(ctx, VersionName)
	if err == nil || errors.Is(err, ErrUnreachable) || strings.Contains(err.Error(), "/srv/corbie") {
		t.Errorf("a failure on the serving machine reached the party as: %v", err)
	}
	if time.Since(began) > 2*time.Second {
		t.Errorf("a read the server said it could not do was asked for again for %v", time.Since(began))
	}
	if len(told) != 1 || !strings.Contains(told[0].Error(), "/srv/corbie") {
		t.Errorf("the serving machine was told %v", told)
	}
	// A write that may have been part done is not known to have been, or
	// not.
	if _, err := client.Write(ctx, "ctl/inbox/cli/m1", strings.NewReader("x"), OnlyIfNew); !errors.Is(err, ErrUnknown) {
		t.Errorf("an only-if-new write the server failed at: %v", err)
	}
	f.server.Who = who

	if part, err := f.as(Party{Kind: Owner, Name: "owner"}).ReadPart(ctx, "ctl", 0, 10); err != nil || part != nil {
		t.Errorf("a part of a path that holds names: %q %v", part, err)
	}
}

// A server that is stopped answers those who wait at once, and keeps no
// connection open for more.
func Test_store_served_directory_stopping_answers_what_it_has_in_hand(t *testing.T) {
	f := newServedDirectory(t)
	var closing []string
	asked, answered := make(chan struct{}, 4), make(chan struct{}, 4)
	f.between = func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/wait" {
				asked <- struct{}{}
			}
			next.ServeHTTP(w, r)
			if r.URL.Path == "/wait" {
				closing = append(closing, w.Header().Get("Connection"))
				answered <- struct{}{}
			}
		})
	}
	_, stop := f.as(Party{Kind: Runner, Name: "run", Controller: "ctl"}).Notice("run/inbox")
	defer stop()
	select {
	case <-asked:
	case <-time.After(5 * time.Second):
		t.Fatal("a party waiting on its inbox did not ask the server")
	}
	f.server.Stop()
	select {
	case <-answered:
	case <-time.After(5 * time.Second):
		t.Fatal("a party waiting on a server that was stopped was left waiting")
	}
	if closing[0] != "close" {
		t.Errorf("a stopping server answered and kept the connection: %q", closing[0])
	}
}

// sending begins a write of a value only-if-new by a party, over a
// connection of the party's own, and gives what the value is written to
// and what the server answered once the value is closed.
func (f *servedDirectory) sending(party, name string) (io.WriteCloser, <-chan int) {
	f.t.Helper()
	wire := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{
		Certificates: []tls.Certificate{certificateOf(f.t, f.parties[party].key)}, InsecureSkipVerify: true}}}
	f.t.Cleanup(wire.CloseIdleConnections)
	value, to := io.Pipe()
	ended := make(chan struct{})
	// A value left unfinished is ended before the test's directory is
	// removed: Windows removes no file the server still has open.
	f.t.Cleanup(func() { _ = to.Close(); <-ended })
	req, err := http.NewRequest(http.MethodPost, "https://"+strings.TrimPrefix(f.address, ServedScheme)+"/write?how="+howNew+"&name="+name, value)
	if err != nil {
		f.t.Fatal(err)
	}
	req.Header.Set(headParty, party)
	answered := make(chan int, 1)
	go func() {
		defer close(ended)
		resp, err := wire.Do(req)
		if err != nil {
			answered <- 0
			return
		}
		_ = resp.Body.Close()
		answered <- resp.StatusCode
	}()
	return to, answered
}

// A party that sends a value slowly holds up nobody else's write: more
// values than a process changes at once are each begun and left unfinished,
// and the directory's own holder still writes.
func Test_store_served_directory_slow_value_holds_up_no_other_write(t *testing.T) {
	f := newServedDirectory(t)
	f.as(Party{Kind: Client, Name: "cli", Controller: "ctl"})
	var first io.WriteCloser
	var answered <-chan int
	for i := range changesAtOnce + 4 {
		to, done := f.sending("cli", "ctl/uploads/cli/a/"+strconv.Itoa(i))
		if _, err := to.Write([]byte("begun")); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first, answered = to, done
		}
	}
	within, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if done, err := f.directory.Write(within, "ctl/running/cli/i1", strings.NewReader("head"), Overwrite); !done || err != nil {
		t.Fatalf("with values half sent, the directory's holder could not write: %v, %v", done, err)
	}
	// A value that is then finished is written whole.
	if _, err := first.Write([]byte(" and ended")); err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if status := <-answered; status != http.StatusOK {
		t.Fatalf("a value sent slowly was answered %d", status)
	}
	if v, _, _ := f.directory.Read(ctx, "ctl/uploads/cli/a/0"); string(v) != "begun and ended" {
		t.Errorf("a value sent slowly was written as %q", v)
	}
}

// A value whose connection closes before its end is not written: the party
// says how long the value is, sends less, and ends what it sends.
func TestServedValueCutOffIsNotWritten(t *testing.T) {
	f := newServedDirectory(t)
	f.as(Party{Kind: Client, Name: "cli", Controller: "ctl"})
	conn, err := tls.Dial("tcp", strings.TrimPrefix(f.address, ServedScheme), &tls.Config{
		Certificates: []tls.Certificate{certificateOf(t, f.parties["cli"].key)}, InsecureSkipVerify: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	const name, sent = "ctl/uploads/cli/a/cut", 2*piece + 10
	head := fmt.Sprintf("POST /write?how=%s&name=%s HTTP/1.1\r\nHost: served\r\n%s: cli\r\nContent-Length: %d\r\n\r\n",
		howNew, name, headParty, 2*sent)
	if _, err := conn.Write(append([]byte(head), make([]byte, sent)...)); err != nil {
		t.Fatal(err)
	}
	if err := conn.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	// The server answers, or closes the connection, once its write ended.
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err == nil {
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			t.Error("a value cut off was answered as written")
		}
	}
	if v, mark, err := f.directory.Read(ctx, name); err != nil || mark != None {
		t.Fatalf("a value cut off left %d bytes under its name: %v", len(v), err)
	}
}

// A party that sends nothing for the server's timeout is cut off, in the
// middle of a value and between two requests, and one that goes on sending
// is not.
func Test_store_served_directory_cuts_off_a_silent_party(t *testing.T) {
	f := newServedDirectory(t)
	f.as(Party{Kind: Client, Name: "cli", Controller: "ctl"})
	f.server.Timeout = 300 * time.Millisecond
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f.address = ServedScheme + l.Addr().String()
	f.listen(l)

	// Silent in the middle of a value: answered that it was, and nothing
	// is written, not even a temporary file.
	silent, answered := f.sending("cli", "ctl/uploads/cli/a/silent")
	if _, err := silent.Write([]byte("begun")); err != nil {
		t.Fatal(err)
	}
	select {
	case status := <-answered:
		if status != http.StatusRequestTimeout && status != 0 {
			t.Errorf("a party that went silent was answered %d", status)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a party that went silent was not cut off")
	}
	if left, _ := f.directory.(*directory).names(ctx, ""); len(left) != 0 {
		t.Errorf("a value cut off left %v", left)
	}
	if left, _ := filepath.Glob(filepath.Join(f.directory.(*directory).root, "ctl/uploads/cli/a/*")); len(left) != 0 {
		t.Errorf("a value cut off left the files %v", left)
	}

	// Slow and never silent for so long: written, though the whole value
	// takes longer than the timeout.
	slow, answered := f.sending("cli", "ctl/uploads/cli/a/slow")
	for range 20 {
		if _, err := slow.Write([]byte("x")); err != nil {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := slow.Close(); err != nil {
		t.Fatal(err)
	}
	if status := <-answered; status != http.StatusOK {
		t.Errorf("a party that sent slowly was answered %d", status)
	}

	// Silent between two requests: the connection is closed.
	conn, err := tls.Dial("tcp", l.Addr().String(), &tls.Config{
		Certificates: []tls.Certificate{certificateOf(t, f.parties["cli"].key)}, InsecureSkipVerify: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := fmt.Fprintf(conn, "GET /read?name=%s HTTP/1.1\r\nHost: desk\r\n%s: cli\r\n\r\n", VersionName, headParty); err != nil {
		t.Fatal(err)
	}
	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(io.Discard, conn); err != nil {
		t.Errorf("a connection that sent nothing more was kept open: %v", err)
	}
}

// A part asked for beyond what a file holds costs the server the file's
// size, not what was asked.
func TestServedPartIsNoLargerThanTheFile(t *testing.T) {
	f := newServedDirectory(t)
	client := f.as(Party{Kind: Client, Name: "cli", Controller: "ctl"})
	if _, err := f.directory.Write(ctx, "ctl/running/cli/i1", strings.NewReader("head"), Overwrite); err != nil {
		t.Fatal(err)
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for range 8 {
		if part, err := client.ReadPart(ctx, "ctl/running/cli/i1", 1, servedPart); string(part) != "ead" || err != nil {
			t.Fatalf("a part was read as %q: %v", part, err)
		}
	}
	runtime.ReadMemStats(&after)
	if used := after.TotalAlloc - before.TotalAlloc; used > servedPart {
		t.Errorf("eight parts of a file of four bytes took %d MiB", used>>20)
	}
}

// A name that is no party and a party's name with another key are turned
// away in the same words.
func TestServedRefusalNamesNoParty(t *testing.T) {
	f := newServedDirectory(t)
	f.as(Party{Kind: Client, Name: "cli", Controller: "ctl"})
	_, unknown, _ := ed25519.GenerateKey(rand.Reader)
	said := func(name string) string {
		_, _, err := f.opened(f.address, name, unknown, keyOf(f.controller)).Read(ctx, VersionName)
		if !errors.Is(err, ErrRefused) {
			t.Fatalf("%s with a stranger's key: %v", name, err)
		}
		return strings.ReplaceAll(err.Error(), name, "<name>")
	}
	if a, b := said("cli"), said("stranger"); a != b {
		t.Errorf("a party's name was turned away with %q and a name that is none with %q", a, b)
	}
}

// closing is a listener that says when the server has closed a connection.
type closing struct {
	net.Listener
	closed chan struct{}
}

func (l closing) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	return closingConn{conn, l.closed}, err
}

type closingConn struct {
	net.Conn
	closed chan struct{}
}

func (c closingConn) Close() error {
	err := c.Conn.Close()
	select {
	case c.closed <- struct{}{}:
	default:
	}
	return err
}

// locked is a log that a test reads while the server writes it.
type locked struct {
	mu   sync.Mutex
	said bytes.Buffer
}

func (l *locked) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.said.Write(p)
}

// A connection that ends before it proves a key asked nothing of the store,
// and the server prints nothing of it: a computer that only looks whether
// the server is there makes one.
func TestServedAConnectionThatProvesNoKeyIsNotLogged(t *testing.T) {
	was, logged := log.Writer(), &locked{}
	log.SetOutput(logged)
	t.Cleanup(func() { log.SetOutput(was) })
	_, controller, _ := ed25519.GenerateKey(rand.Reader)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	listener := closing{l, make(chan struct{}, 1)}
	directory, err := openDirectory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	server := (&Server{Directory: directory}).HTTP()
	serving, listened := server.Serve, ServedListener(listener, certificateOf(t, controller))
	go func() { _ = serving(listened) }()
	t.Cleanup(func() { _ = server.Close() })
	conn, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-listener.closed:
	case <-time.After(10 * time.Second):
		t.Fatal("the server kept a connection that was closed")
	}
	logged.mu.Lock()
	defer logged.mu.Unlock()
	if logged.said.Len() > 0 {
		t.Fatalf("the server printed, of a connection that proved no key:\n%s", logged.said.String())
	}
}

// quiet has a party take a silent server to be off sooner, for a test.
func quiet(t *testing.T) {
	silence, word := servedSilence, servedWord
	servedSilence, servedWord = 300*time.Millisecond, 50*time.Millisecond
	t.Cleanup(func() { servedSilence, servedWord = silence, word })
}

// muteFirst is a listener that takes its first connection and sends nothing
// on it, until the test ends.
type muteFirst struct {
	net.Listener
	t     *testing.T
	muted bool
}

func (l *muteFirst) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil || l.muted {
		return conn, err
	}
	l.muted = true
	l.t.Cleanup(func() { _ = conn.Close() })
	return l.Listener.Accept()
}

// A server that sends nothing is taken to be off after a moment, and the
// party sends the request again to the same address: one that takes a
// connection and proves no key, and one that takes a request and sends no
// response. A request sent to it may have been done, so a change that is not
// the same twice is reported as not known. A server that takes long over a
// request says so meanwhile, and is waited for.
func Test_store_served_directory_a_silent_server_is_passed_over(t *testing.T) {
	quiet(t)
	f := newServedDirectory(t)
	client := f.as(Party{Kind: Client, Name: "cli", Controller: "ctl"})
	held := f.parties["cli"]
	if _, err := f.directory.Write(ctx, "ctl/receipts/cli/r1", strings.NewReader("receipt"), OnlyIfNew); err != nil {
		t.Fatal(err)
	}
	within := func(what string, began time.Time) {
		t.Helper()
		if took := time.Since(began); took > 3*time.Second {
			t.Fatalf("%s took %s", what, took)
		}
	}

	// It takes the first connection and sends nothing: no request was
	// sent, so any request is sent again.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f.listen(&muteFirst{Listener: l, t: t})
	s := f.opened(ServedScheme+l.Addr().String(), "cli", held.key, keyOf(f.controller))
	began := time.Now()
	if done, err := s.Write(ctx, "ctl/inbox/cli/m1", strings.NewReader("start"), OnlyIfNew); !done || err != nil {
		t.Fatalf("a write only-if-new past a connection that proves no key: %v %v", done, err)
	}
	within("a write past a connection that proves no key", began)

	// It takes the next request and sends no response.
	var stuck atomic.Bool
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	f.between = func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if stuck.CompareAndSwap(true, false) {
				<-release
				return
			}
			next.ServeHTTP(w, r)
		})
	}
	stuck.Store(true)
	began = time.Now()
	if v, _ := read(t, client, "ctl/receipts/cli/r1"); v != "receipt" {
		t.Fatalf("a read past a request that got no response: %q", v)
	}
	within("a read past a request that got no response", began)
	stuck.Store(true)
	if done, err := client.Write(ctx, "ctl/inbox/cli/m2", strings.NewReader("start"), OnlyIfNew); done || !errors.Is(err, ErrUnknown) {
		t.Fatalf("a write only-if-new that got no response: %v %v", done, err)
	}

	// The server takes three times as long as a silent server is given.
	who := f.server.Who
	f.server.Who = func(ctx context.Context, name string) (Party, ed25519.PublicKey, error) {
		time.Sleep(3 * servedSilence)
		return who(ctx, name)
	}
	if v, _ := read(t, client, "ctl/receipts/cli/r1"); v != "receipt" {
		t.Fatalf("a read the server took long over: %q", v)
	}
}
