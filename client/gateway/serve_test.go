package gateway_test

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zummed/corbie/client"
	"github.com/zummed/corbie/client/gateway"
)

const pages = `
flow: pages
stages:
  page: { job: { script: ./page.js, input: "${input}" } }
output: ${stages.page.output}
`

var pagesFiles = map[string]string{"./page.js": `
	const given = typeof input.body === "object" ? blobs.read(input.body, { as: "bytes" }).length : input.body
	switch (input.path) {
	case "/":       return { body: "<h1>" + input.method + " " + (input.query.name || "") + "</h1>" }
	case "/seen":   return { body: { headers: input.headers, query: input.query, body: given } }
	case "/moved":  return { status: 302, headers: { location: "/", "set-cookie": ["a=1", "b=2"] } }
	case "/logo":   return { body: blobs.make(new Uint8Array([137, 80, 78, 71, 255]), { type: "image/png" }) }
	case "/styled": return { headers: { "content-type": "text/css" }, body: "p{}" }
	case "/thrown": throw new Error("the secret reason")
	case "/list":   return [1]
	case "/extra":  return { body: "x", code: 200 }
	case "/status": return { status: 99 }
	case "/header": return { headers: { "content-length": "3", "set-cookie": "s=1", a: 1 } }
	}
	return { status: 404, body: "no page " + input.path }`}

// site serves the pages of a location, and gives what a request is
// answered with.
func site(t *testing.T, most int64) (ask func(method, path, body string, headers map[string]string) (*http.Response, string), c caller) {
	t.Helper()
	s := newSeveral(t)
	c = caller{t: t, client: s.local.Client}
	at := c.place(pages, pagesFiles)
	server := httptest.NewServer(&gateway.Site{Client: s.local.Client, At: at, Interval: 10 * time.Millisecond, MaxBody: most})
	t.Cleanup(server.Close)
	// A redirect is the answer, and is not followed.
	browser := &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return func(method, path, body string, headers map[string]string) (*http.Response, string) {
		t.Helper()
		req, err := http.NewRequest(method, server.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		// A value with a NUL in it is a header written once for each part.
		for name, value := range headers {
			for _, part := range strings.Split(value, "\x00") {
				req.Header.Add(name, part)
			}
		}
		resp, err := browser.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		data, _ := io.ReadAll(resp.Body)
		return resp, string(data)
	}, c
}

// askTwice sends a request with two Cookie headers and two of another name.
func askTwice(t *testing.T, ask func(method, path, body string, headers map[string]string) (*http.Response, string), path string) (*http.Response, string) {
	t.Helper()
	return ask("GET", path, "", map[string]string{"Cookie": "a=1\x00b=2", "X-Many": "1\x002"})
}

// A gateway that serves a location answers every request as a page of it:
// the request is the input of a run there, with no token asked, and the
// run's output is the response.
func Test_client_gateway_serves_a_location(t *testing.T) {
	ask, _ := site(t, 0)

	// A text is a page of HTML, by default with the status 200.
	resp, body := ask("GET", "/?name=ann&name=bob", "", nil)
	if resp.StatusCode != 200 || body != "<h1>GET ann</h1>" || resp.Header.Get("Content-Type") != "text/html; charset=utf-8" {
		t.Fatalf("a page was answered %d %q as %q", resp.StatusCode, body, resp.Header.Get("Content-Type"))
	}
	// No answer permits a page of another origin to read it: the machine's
	// headers say that.
	if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("a page was answered with Access-Control-Allow-Origin %q", got)
	}
	// The input holds the headers in lower case, a token among them, each
	// name of the query with its first value, and the body. Any other
	// value of the output's body is sent as JSON.
	resp, body = ask("POST", "/seen?a=1&a=2&b=", "name=ann", map[string]string{"Authorization": "Bearer the-token", "X-Two-Words": "yes", "Cookie": "session=7"})
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "application/json" {
		t.Fatalf("what a request gave was answered %d as %q: %s", resp.StatusCode, resp.Header.Get("Content-Type"), body)
	}
	for _, want := range []string{`"authorization":"Bearer the-token"`, `"x-two-words":"yes"`, `"cookie":"session=7"`, `"host":"127.0.0.1:`, `"query":{"a":"1","b":""}`, `"body":"name=ann"`} {
		if !strings.Contains(body, want) {
			t.Errorf("the input has no %s: %s", want, body)
		}
	}
	// Two Cookie headers are one text, joined as one header is written.
	if _, body = askTwice(t, ask, "/seen"); !strings.Contains(body, `"cookie":"a=1; b=2"`) || !strings.Contains(body, `"x-many":"1, 2"`) {
		t.Errorf("two Cookie headers were read as: %s", body)
	}
	// A body that is no text is a blob, which the script reads.
	if _, body = ask("POST", "/seen", "\xff\xfe\x00", nil); !strings.Contains(body, `"body":3`) {
		t.Errorf("a body of three bytes that are no text was read as: %s", body)
	}
	// The status and the headers are the output's; a header that is a list
	// is sent once for each text.
	resp, body = ask("GET", "/moved", "", nil)
	if resp.StatusCode != 302 || body != "" || resp.Header.Get("Location") != "/" || strings.Join(resp.Header.Values("Set-Cookie"), "|") != "a=1|b=2" {
		t.Fatalf("a redirect was answered %d %q with %v", resp.StatusCode, body, resp.Header)
	}
	// A blob is sent as its bytes, with its type.
	resp, body = ask("GET", "/logo", "", nil)
	if resp.StatusCode != 200 || !bytes.Equal([]byte(body), []byte{137, 80, 78, 71, 255}) || resp.Header.Get("Content-Type") != "image/png" || resp.Header.Get("Content-Length") != "5" {
		t.Fatalf("a blob was answered %d %q as %q", resp.StatusCode, body, resp.Header.Get("Content-Type"))
	}
	// The output's own content-type stands.
	if resp, _ = ask("GET", "/styled", "", nil); resp.Header.Get("Content-Type") != "text/css" {
		t.Errorf("a style sheet was answered as %q", resp.Header.Get("Content-Type"))
	}
	// A path no page has is the machine's to answer.
	if resp, body = ask("GET", "/nothing", "", nil); resp.StatusCode != 404 || body != "no page /nothing" {
		t.Errorf("a path with no page was answered %d %q", resp.StatusCode, body)
	}
	// A run that failed is answered 500, and its error is not sent.
	if resp, body = ask("GET", "/thrown", "", nil); resp.StatusCode != 500 || body != "" {
		t.Errorf("a failed run was answered %d %q", resp.StatusCode, body)
	}
	// An output that is no response is answered 500, saying what is wrong.
	for path, want := range map[string]string{"/list": "a mapping of status, headers and body", "/extra": "code", "/status": "200 to 599", "/header": "header a"} {
		if resp, body = ask("GET", path, "", nil); resp.StatusCode != 500 || !strings.Contains(body, want) {
			t.Errorf("%s was answered %d %q, not 500 with %q", path, resp.StatusCode, body, want)
		}
	}
	// That answer has none of the output's headers.
	if resp, body = ask("GET", "/header", "", nil); resp.Header.Get("Set-Cookie") != "" || !strings.HasSuffix(body, "a list of texts\n") {
		t.Errorf("an output with a faulty header was answered %q with the cookie %q", body, resp.Header.Get("Set-Cookie"))
	}
}

// A request with a body past the limit is refused, and starts no run. A
// location with no file is answered 503.
func Test_client_gateway_serve_refuses(t *testing.T) {
	ask, c := site(t, 8)
	if resp, body := ask("POST", "/", "nine byte", nil); resp.StatusCode != 413 || !strings.Contains(body, "8 bytes") {
		t.Fatalf("a body past the limit was answered %d %q", resp.StatusCode, body)
	}
	runs, err := c.client.List(t.Context(), client.Filter{Finished: true})
	if err != nil || len(runs) != 0 {
		t.Fatalf("after a refused request there are %d runs: %v", len(runs), err)
	}
	server := httptest.NewServer(&gateway.Site{Client: c.client, At: "/nowhere", Interval: 10 * time.Millisecond})
	defer server.Close()
	resp, err := http.Get(server.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	if err := resp.Body.Close(); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 503 {
		t.Fatalf("a location with no file was answered %d", resp.StatusCode)
	}
}

// A query cannot name a blob of another run. A start reads a mapping of
// $blob and run as a blob to carry over, so a request whose query has the
// name $blob is refused, and starts no run and copies no blob.
func Test_client_gateway_serve_query_names_no_blob(t *testing.T) {
	ask, c := site(t, 0)
	// An earlier run, whose input holds a blob at input/body.
	ask("POST", "/seen", "\xff\xfe\x00", nil)
	before, err := c.client.List(t.Context(), client.Filter{Finished: true})
	if err != nil || len(before) != 1 {
		t.Fatalf("after one request there are %d runs: %v", len(before), err)
	}
	for _, query := range []string{"$blob=input/body&run=" + before[0].ID, "%24blob=input/body&run=" + before[0].ID + "&type=x", "$blob=x"} {
		if resp, body := ask("GET", "/seen?"+query, "", nil); resp.StatusCode != 400 || !strings.Contains(body, "$blob") {
			t.Errorf("the query %s was answered %d %q", query, resp.StatusCode, body)
		}
	}
	after, err := c.client.List(t.Context(), client.Filter{Finished: true})
	if err != nil || len(after) != 1 {
		t.Fatalf("after the refused requests there are %d runs: %v", len(after), err)
	}
	// A query that names a run alone is two texts.
	if _, body := ask("GET", "/seen?run="+before[0].ID+"&blob=input/body", "", nil); !strings.Contains(body, `"blob":"input/body"`) {
		t.Errorf("a query with run and blob was read as: %s", body)
	}
}
