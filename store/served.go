package store

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/textproto"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// ServedScheme begins the address of a directory that another computer serves:
// corbie://host:port.
const ServedScheme = "corbie://"

// served is a directory another computer serves, as one party sees it. Every
// connection to it is made with the party's own key, and only to the computer
// that proves it holds the controller's.
type served struct {
	party  string
	origin string
	client *http.Client
}

// errSilent is a server that was sent a request and then sent nothing for
// servedSilence.
var errSilent = errors.New("the server sent nothing after the request")

// errNotController is a computer that answers at a served directory's address
// and does not hold the key of the store's controller.
var errNotController = errors.New("store: the computer at this address does not hold the key of this store's controller")

// A request that got no answer is sent again, a little later each time,
// where sending it twice is the same as sending it once, and whatever it is
// where it was never sent at all. The tries go on for about as long as the
// serving computer's process takes to be stopped and started again, so that
// a restart there loses nothing that was in flight elsewhere.
var (
	servedPatience = 10 * time.Second
	servedPause    = 100 * time.Millisecond
	servedPauseMax = 2 * time.Second
	servedIdle     = 3 * time.Second
)

// servedSilence is how long a server may send nothing before a party takes
// it to be off and tries again: while the connection is made, while each
// end proves its key, and after a request is sent. A server that is on sends
// a response at each servedWord until it answers. A computer that loses
// power sends nothing, and the operating system waits minutes for it.
var servedSilence = 3 * time.Second

// Proof is what a party proves to a served directory: its name and
// certificate, and the key of the controller whose computer serves the
// directory, which that computer proves. Its zero value proves nothing.
type Proof struct {
	Party      string
	Cert       tls.Certificate
	Controller ed25519.PublicKey
}

// none says whether the proof lacks the certificate or the controller's key.
func (p Proof) none() bool { return len(p.Cert.Certificate) == 0 || len(p.Controller) == 0 }

// openServed opens the directory served at an address as the party p names.
func openServed(address string, p Proof) (Store, error) {
	host, err := servedHost(address)
	if err != nil {
		return nil, err
	}
	return &served{origin: "https://" + host, party: p.Party,
		client: &http.Client{Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				Certificates: []tls.Certificate{p.Cert},
				MinVersion:   tls.VersionTLS13,
				// The other end is known by its key and by nothing else: no
				// name, no date and no one's word for it.
				InsecureSkipVerify: true,
				VerifyConnection: func(c tls.ConnectionState) error {
					if !p.Controller.Equal(proven(&c)) {
						return errNotController
					}
					return nil
				},
			},
			DialContext:         (&net.Dialer{Timeout: servedSilence}).DialContext,
			TLSHandshakeTimeout: servedSilence,
			MaxIdleConnsPerHost: 64,
			// A connection that has sat unused is not used again: the
			// server may have been stopped and started since, and a write
			// that meets a closed connection cannot always be sent again.
			IdleConnTimeout: servedIdle,
			// How long a value that is read as it is sent waits for the
			// server to ask for it.
			ExpectContinueTimeout: servedPatience,
		}}}, nil
}

// servedHost gives the host:port a served directory's address,
// corbie://host:port, names.
func servedHost(address string) (string, error) {
	bad := errors.New("store: a served directory's address reads corbie://host:port")
	host, ok := strings.CutPrefix(address, ServedScheme)
	if !ok || strings.ContainsAny(host, "/?@#,") {
		return "", bad
	}
	name, port, err := net.SplitHostPort(host)
	if err != nil || name == "" || port == "" {
		return "", bad
	}
	// An address is a URL, where a % begins an escape.
	if _, zone, zoned := strings.Cut(name, "%"); zoned && !strings.HasPrefix(zone, "25") {
		return "", fmt.Errorf("store: in a served directory's address the %% before a network interface's name is written %%25: corbie://[fe80::1%%25eth0]:8372")
	}
	return host, nil
}

// A call is one thing asked of the served directory.
type call struct {
	method, route string
	query         url.Values
	body          func() io.Reader // the value from its start; none for a call with no value
	twice         bool             // sending it twice is the same as sending it once
	// read is set for a value that is read as it is sent, and says whether
	// any of it has been: such a value is not sent from its start again.
	read func() bool
}

// send sends a call until the server answers it, and then says what the
// answer was. A call the server may have acted on is sent again only where
// twice is the same as once; otherwise the caller is told the outcome is
// not known.
func (s *served) send(ctx context.Context, c call) (servedAnswer, error) {
	if err := ctx.Err(); err != nil {
		return servedAnswer{}, err
	}
	wait := servedPause
	for began := time.Now(); ; wait = min(wait*2, servedPauseMax) {
		a, mayHaveActed, err := s.once(ctx, c)
		if err == nil && a.status >= http.StatusInternalServerError {
			// The server's own word that it failed: asking again gets the
			// same, and it may have got part of the way.
			err, mayHaveActed = a.problem(), true
			if c.twice {
				return servedAnswer{}, err
			}
		}
		if err == nil {
			return a, a.problem()
		}
		if mayHaveActed && !c.twice {
			return servedAnswer{}, fmt.Errorf("%w: %w", ErrUnknown, err)
		}
		unreached := fmt.Errorf("%w: %w", ErrUnreachable, err)
		if c.read != nil && c.read() {
			return servedAnswer{}, unreached
		}
		if time.Since(began)+wait > servedPatience {
			return servedAnswer{}, unreached
		}
		select {
		case <-ctx.Done():
			return servedAnswer{}, unreached
		case <-time.After(wait):
		}
	}
}

// once sends a call one time, and gives the server's answer. Of a try that
// got none it says whether the server may have acted on the call all the
// same.
func (s *served) once(ctx context.Context, c call) (a servedAnswer, mayHaveActed bool, err error) {
	target := s.origin + c.route
	if len(c.query) > 0 {
		target += "?" + c.query.Encode()
	}
	var body io.Reader
	if c.body != nil {
		// Not the value's own reader, which the client would close.
		body = io.NopCloser(c.body())
	}
	// The try ends when the server sends nothing for servedSilence after
	// the request: no interim response, and none of the answer.
	ctx, end := context.WithCancelCause(ctx)
	defer end(nil)
	silence := time.AfterFunc(servedSilence, func() { end(errSilent) })
	silence.Stop() // it begins when the request is sent
	defer silence.Stop()
	heard := func() { silence.Reset(servedSilence) }
	// A request is sent once all of it is written: no server acts on part
	// of one.
	var sent atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		WroteHeaders:   heard,
		WroteRequest:   func(w httptrace.WroteRequestInfo) { sent.Store(w.Err == nil) },
		Got1xxResponse: func(int, textproto.MIMEHeader) error { heard(); return nil },
	})
	req, err := http.NewRequestWithContext(ctx, c.method, target, body)
	if err != nil {
		return a, false, withoutAddress(err)
	}
	req.Header.Set(headParty, s.party)
	if c.read != nil {
		// The server asks for the value once it has found who the party
		// is: until then none of it is read, and the request can be sent
		// again.
		req.Header.Set("Expect", "100-continue")
	}

	resp, err := s.client.Do(req)
	if err != nil {
		if errors.Is(context.Cause(ctx), errSilent) {
			err = errSilent
		}
		// The other connections kept to the server are as likely gone as
		// this one: the next try starts on a new one.
		s.client.CloseIdleConnections()
		// A request that never found the server, found another computer in
		// its place, or broke before all of it was written, was never sent.
		// A value the server did not ask for was not sent either, and the
		// server has nothing to act on.
		return a, sent.Load() && (c.read == nil || c.read()), withoutAddress(err)
	}
	defer func() { _ = resp.Body.Close() }()
	heard()
	said, err := io.ReadAll(hearing{resp.Body, heard})
	if err != nil {
		if errors.Is(context.Cause(ctx), errSilent) {
			err = errSilent
		}
		return a, true, err
	}
	return servedAnswer{status: resp.StatusCode, mark: Mark(resp.Header.Get(headMark)), done: resp.Header.Get(headDone), body: said}, false, nil
}

// hearing reads an answer, and notes each part of it that arrives.
type hearing struct {
	from  io.Reader
	heard func()
}

func (h hearing) Read(p []byte) (int, error) {
	n, err := h.from.Read(p)
	h.heard()
	return n, err
}

// problem is the error an answer stands for, if it stands for one.
func (a servedAnswer) problem() error {
	said := string(a.body)
	switch a.status {
	case http.StatusOK, http.StatusNotFound:
		return nil
	case http.StatusForbidden:
		return fmt.Errorf("%w%s", ErrRefused, said)
	case http.StatusUnauthorized:
		return fmt.Errorf("%w: %s", ErrRefused, said)
	case http.StatusGone:
		return fmt.Errorf("%w%s", ErrNothing, said)
	case http.StatusBadRequest:
		return fmt.Errorf("%w%s", ErrName, said)
	}
	return fmt.Errorf("store: %s", said)
}

func named(name string) url.Values { return url.Values{"name": {name}} }

func (s *served) Read(ctx context.Context, name string) ([]byte, Mark, error) {
	if err := checkName(name); err != nil {
		return nil, None, err
	}
	a, err := s.send(ctx, call{method: http.MethodGet, route: "/read", query: named(name), twice: true})
	if err != nil || a.status == http.StatusNotFound {
		return nil, None, err
	}
	return a.body, a.mark, nil
}

func (s *served) ReadPart(ctx context.Context, name string, from, length int64) ([]byte, error) {
	if err := checkName(name); err != nil {
		return nil, err
	}
	q := named(name)
	q.Set("from", strconv.FormatInt(from, 10))
	q.Set("length", strconv.FormatInt(length, 10))
	a, err := s.send(ctx, call{method: http.MethodGet, route: "/part", query: q, twice: true})
	if err != nil || len(a.body) == 0 {
		return nil, err
	}
	return a.body, nil
}

// in adds the way of writing to a call's query.
func in(q url.Values, how How) url.Values {
	q.Set("how", how.String())
	if how.kind == onlyIfUnchanged {
		q.Set("mark", string(how.mark))
	}
	return q
}

func (s *served) Write(ctx context.Context, name string, value []byte, how How) (bool, error) {
	if err := checkName(name); err != nil {
		return false, err
	}
	return s.change(ctx, call{method: http.MethodPost, route: "/write", query: in(named(name), how),
		body: func() io.Reader { return bytes.NewReader(value) }, twice: how.kind == overwrite})
}

// WriteFrom sends the value as it is read. It is written only-if-new, and
// is sent again only where none of it was read.
func (s *served) WriteFrom(ctx context.Context, name string, r io.Reader) (bool, error) {
	if err := checkName(name); err != nil {
		return false, err
	}
	value := &readOnce{from: r}
	return s.change(ctx, call{method: http.MethodPost, route: "/write", query: in(named(name), OnlyIfNew),
		body: func() io.Reader { return value }, read: value.begun.Load})
}

// readOnce is a value that is read as it is sent, and notes that it was.
type readOnce struct {
	from  io.Reader
	begun atomic.Bool
}

func (r *readOnce) Read(p []byte) (int, error) {
	r.begun.Store(true)
	return r.from.Read(p)
}

func (s *served) Copy(ctx context.Context, from, to string) (bool, error) {
	if err := errors.Join(checkName(from), checkName(to)); err != nil {
		return false, err
	}
	return s.change(ctx, call{method: http.MethodPost, route: "/copy", query: url.Values{"from": {from}, "to": {to}}})
}

func (s *served) Delete(ctx context.Context, name string, how How) (bool, error) {
	if err := checkName(name); err != nil {
		return false, err
	}
	return s.change(ctx, call{method: http.MethodPost, route: "/delete", query: in(named(name), how), twice: how.kind == overwrite})
}

// change sends a call that writes, copies or deletes, and says whether it
// did.
func (s *served) change(ctx context.Context, c call) (bool, error) {
	a, err := s.send(ctx, c)
	return err == nil && a.done == "true", err
}

func (s *served) List(ctx context.Context, under string) ([]Listed, error) {
	return s.list(ctx, under, url.Values{"under": {under}})
}

func (s *served) First(ctx context.Context, under string, n int) ([]Listed, error) {
	return s.list(ctx, under, url.Values{"under": {under}, "first": {strconv.Itoa(max(min(n, firstMost), 0))}})
}

func (s *served) list(ctx context.Context, under string, q url.Values) ([]Listed, error) {
	if err := checkUnder(under); err != nil {
		return nil, err
	}
	a, err := s.send(ctx, call{method: http.MethodGet, route: "/list", query: q, twice: true})
	if err != nil || len(a.body) == 0 {
		return nil, err
	}
	var listed []Listed
	for line := range strings.SplitSeq(string(a.body), "\n") {
		at := strings.LastIndex(line, "\t")
		if at < 0 {
			return nil, fmt.Errorf("store: the served directory listed %q with no mark", line)
		}
		listed = append(listed, Listed{line[:at], Mark(line[at+1:])})
	}
	return listed, nil
}

// Notice asks the server, again and again, to say when a name under the
// path is written: a party on another computer is told as one on the
// serving computer is, without looking at intervals.
func (s *served) Notice(under string) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	ctx, stop := context.WithCancel(context.Background())
	go func() {
		for ctx.Err() == nil {
			a, _, err := s.once(ctx, call{method: http.MethodGet, route: "/wait", query: url.Values{"under": {under}}})
			switch {
			case err != nil || a.status != http.StatusOK:
				// Out of reach or turned away: whoever waits still looks
				// at its own interval, and the asking goes on more slowly.
				select {
				case <-ctx.Done():
				case <-time.After(servedPauseMax):
				}
			case a.done == "true":
				select {
				case ch <- struct{}{}:
				default:
				}
			}
		}
	}()
	return ch, stop
}
