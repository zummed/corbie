package client

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/zummed/corbie/machine"
	"github.com/zummed/corbie/run"
)

// Remote makes a client that sends everything to a gateway, as the client
// the token names. It holds no key and reads no store: each thing the
// package does is one request to the gateway, which does it.
func Remote(address, token string) *Client {
	c := &Client{Now: time.Now}
	c.gateway = &gatewayAdapter{c: c, address: strings.TrimSuffix(address, "/"), token: token}
	return c
}

// gatewayAdapter is the adapter of a client that sends each operation
// to a gateway.
type gatewayAdapter struct {
	c              *Client
	address, token string
}

// refused is a request the gateway refused, in the gateway's words. Is says
// which of the package's errors it is.
type refused struct {
	text string
	is   error
}

func (r *refused) Error() string { return r.text }
func (r *refused) Unwrap() error { return r.is }

// known are the package's errors a gateway's refusal may be, the narrower
// before the wider.
var known = []error{ErrNeverTaken, ErrOthers, ErrNoRun, ErrNoFile, ErrFilesTooLarge, ErrNoStep, ErrCalled, ErrNoRecord, ErrNotTaken, ErrStart}

// do sends one request and gives its answer, which the caller closes. A
// refusal is given as the error the package gives for it.
func (g *gatewayAdapter) do(ctx context.Context, method, path, kind string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, g.address+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+g.token)
	if kind != "" {
		req.Header.Set("Content-Type", kind)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("the gateway %s: %w", g.address, err)
	}
	if resp.StatusCode == http.StatusOK {
		return resp, nil
	}
	defer func() { _ = resp.Body.Close() }()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var said struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(data, &said) != nil || said.Error == "" {
		return nil, fmt.Errorf("the gateway %s answered %s", g.address, resp.Status)
	}
	out := &refused{text: said.Error}
	for _, err := range known {
		if strings.Contains(said.Error, err.Error()) {
			out.is = err
			break
		}
	}
	return nil, out
}

// get reads the JSON a route answers.
func (g *gatewayAdapter) get(ctx context.Context, path string, into any) error {
	resp, err := g.do(ctx, http.MethodGet, path, "", nil)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	return json.UnmarshalRead(resp.Body, into)
}

// post sends JSON to a route and reads the JSON it answers.
func (g *gatewayAdapter) post(ctx context.Context, path string, body, into any) error {
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	resp, err := g.do(ctx, http.MethodPost, path, "application/json", bytes.NewReader(data))
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	return json.UnmarshalRead(resp.Body, into)
}

// send posts a message that names a run, or none, to a route, which
// answers with its receipt.
func (g *gatewayAdapter) send(ctx context.Context, id, path string, body any) (Sent, error) {
	var receipt run.Receipt
	if err := g.post(ctx, path, body, &receipt); err != nil {
		return Sent{}, err
	}
	return Sent{Run: id, c: g.c, answer: &receipt}, nil
}

// receipt is the receipt the gateway answered the message with.
func (g *gatewayAdapter) receipt(_ context.Context, sent Sent) (*run.Receipt, error) {
	return sent.answer, nil
}

// notice tells of nothing: a client that sends to a gateway has no store,
// and looks again at its interval.
func (g *gatewayAdapter) notice() (<-chan struct{}, func()) { return nil, func() {} }

// who is the client and the principal the token names.
func (g *gatewayAdapter) who(ctx context.Context) (Who, error) {
	var who Who
	return who, g.get(ctx, "/client", &who)
}

func (g *gatewayAdapter) as(string) (*Client, error) {
	return nil, errors.New("a client that sends to a gateway names no principal: the gateway's token names it")
}

func (g *gatewayAdapter) newRun() (string, error) {
	return "", fmt.Errorf("%w: a gateway names the run it starts", ErrStart)
}

// lived gives a request's fields with the life a message is sent with,
// where it is given one.
func lived(fields map[string]any, life time.Duration) map[string]any {
	if life > 0 {
		fields["life"] = life.String()
	}
	return fields
}

// form writes an upload form: a part of JSON, and a part for each file.
func form(name string, value any, files map[string]io.Reader) (kind string, body *bytes.Buffer, err error) {
	body = &bytes.Buffer{}
	w := multipart.NewWriter(body)
	data, err := json.Marshal(value)
	if err != nil {
		return "", nil, err
	}
	if err := w.WriteField(name, string(data)); err != nil {
		return "", nil, err
	}
	for part, contents := range files {
		file, filename, _ := strings.Cut(part, "\x00")
		out, err := w.CreateFormFile(file, filename)
		if err != nil {
			return "", nil, err
		}
		if _, err := io.Copy(out, contents); err != nil {
			return "", nil, err
		}
	}
	return w.FormDataContentType(), body, w.Close()
}

// formFiles gives a value with null at the place of each file, and puts
// each file among the parts of the form, at its place. at is where v is in
// the input, and plain says whether each name on the way to it can be
// written in a place.
func formFiles(v any, at string, plain bool, files map[string]io.Reader) (any, error) {
	switch v := v.(type) {
	case InputFile:
		if !plain {
			return nil, fmt.Errorf("%w: the file at %q cannot be sent to a gateway: a name on the way to it is empty or holds \".\", \"[\" or \"]\"", ErrStart, at)
		}
		files["input:"+at+"\x00"+v.Name] = v.Contents
		return nil, nil
	case map[string]any:
		out := make(map[string]any, len(v))
		for name, inner := range v {
			var err error
			if out[name], err = formFiles(inner, placeIn(at, name), plain && name != "" && !strings.ContainsAny(name, ".[]"), files); err != nil {
				return nil, err
			}
		}
		return out, nil
	case []any:
		out := make([]any, len(v))
		for i, inner := range v {
			var err error
			if out[i], err = formFiles(inner, at+"["+strconv.Itoa(i)+"]", plain, files); err != nil {
				return nil, err
			}
		}
		return out, nil
	}
	return v, nil
}

func (g *gatewayAdapter) start(ctx context.Context, start Start) (Sent, error) {
	if start.Run != "" {
		return Sent{}, fmt.Errorf("%w: a gateway names the run it starts", ErrStart)
	}
	request := map[string]any{"at": start.At}
	files := map[string]io.Reader{}
	input := start.Input
	if named, ok := input.(map[string]any); ok {
		var err error
		if input, err = formFiles(named, "", true, files); err != nil {
			return Sent{}, err
		}
	}
	if input != nil {
		request["input"] = input
	}
	if len(start.Labels) > 0 {
		request["labels"] = start.Labels
	}
	if start.Allow != nil {
		if len(start.Allow.Allow) > 0 {
			request["allow"] = start.Allow.Allow
		}
		if len(start.Allow.Deny) > 0 {
			request["deny"] = start.Allow.Deny
		}
	}
	if start.Timeout > 0 {
		request["timeout"] = start.Timeout.String()
	}
	kind, body, err := form("start", lived(request, start.Life), files)
	if err != nil {
		// A file anywhere else in the input cannot be written as JSON.
		return Sent{}, err
	}
	resp, err := g.do(ctx, http.MethodPost, "/runs", kind, body)
	if err != nil {
		return Sent{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	// The gateway answers with the start's receipt and the run's name.
	var started RunReceipt
	if err := json.UnmarshalRead(resp.Body, &started); err != nil {
		return Sent{}, err
	}
	return Sent{Run: started.ID, c: g.c, answer: started.Receipt}, nil
}

func (g *gatewayAdapter) submit(ctx context.Context, tree *Tree, life time.Duration) (Sent, error) {
	if tree.Files == nil {
		return Sent{}, errors.New("a tree sent to a gateway is one ReadTree or ReadFile read: the gateway is sent the files")
	}
	request := map[string]any{"at": tree.Prefix, "directory": tree.Directory}
	if tree.File != "" {
		request["file"] = tree.File
	}
	if tree.Force {
		request["force"] = true
	}
	files := map[string]io.Reader{}
	for path, contents := range tree.Files {
		files["file:"+path+"\x00"+path] = bytes.NewReader(contents)
	}
	kind, body, err := form("submit", lived(request, life), files)
	if err != nil {
		return Sent{}, err
	}
	resp, err := g.do(ctx, http.MethodPost, "/trees", kind, body)
	if err != nil {
		return Sent{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	var answer struct {
		run.Receipt
		// The gateway's own reading of each file, which this client has made
		// too.
		Problems map[string]string `json:"problems"`
	}
	if err := json.UnmarshalRead(resp.Body, &answer); err != nil {
		return Sent{}, err
	}
	answer.Receipt.Problems = nil
	return Sent{c: g.c, answer: &answer.Receipt}, nil
}

func (g *gatewayAdapter) removeTree(ctx context.Context, prefix string, life time.Duration) (Sent, error) {
	return g.send(ctx, "", "/trees/remove", lived(map[string]any{"at": prefix}, life))
}

func (g *gatewayAdapter) cancel(ctx context.Context, id string, life time.Duration) (Sent, error) {
	return g.send(ctx, id, "/runs/"+id+"/cancel", lived(map[string]any{}, life))
}

func (g *gatewayAdapter) reply(ctx context.Context, id, ticket string, value any, life time.Duration) (Sent, error) {
	return g.send(ctx, id, "/runs/"+id+"/tickets", lived(map[string]any{"ticket": ticket, "value": value}, life))
}

func (g *gatewayAdapter) sendTo(ctx context.Context, to machine.Address, event string, data any, life time.Duration) (Sent, error) {
	body := map[string]any{"event": event}
	if data != nil {
		body["data"] = data
	}
	lived(body, life)
	if to.Run != "" {
		return g.send(ctx, to.Run, "/runs/"+to.Run+"/events", body)
	}
	body["to"] = to.At
	if to.Key != nil {
		body["to"] = to.At + "#" + *to.Key
	}
	return g.send(ctx, "", "/events", body)
}

func (g *gatewayAdapter) setting(ctx context.Context, life time.Duration, set run.Setting) (Sent, error) {
	body := lived(map[string]any{"act": set.Act}, life)
	for name, value := range map[string]string{"at": set.At, "name": set.Name, "value": set.Value} {
		if value != "" {
			body[name] = value
		}
	}
	return g.send(ctx, "", "/"+set.Of+"s", body)
}

// query writes a filter as a listing's parameters.
func (f Filter) query() url.Values {
	q := url.Values{}
	for name, value := range map[string]string{"status": f.Status, "parent": f.Parent, "at": f.Location, "under": f.Under, "key": f.Key} {
		if value != "" {
			q.Set(name, value)
		}
	}
	if f.Finished {
		q.Set("all", "")
	}
	if f.Newest > 0 {
		q.Set("newest", strconv.Itoa(f.Newest))
	}
	for _, l := range f.Labels {
		q.Add("label", l.String())
	}
	return q
}

// stream reads a route's stream and gives each event's name and data, until
// the stream ends or give says to stop.
func (g *gatewayAdapter) stream(ctx context.Context, path string, give func(name string, data []byte) (bool, error)) error {
	resp, err := g.do(ctx, http.MethodGet, path, "", nil)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	lines := bufio.NewReader(resp.Body)
	name := ""
	for {
		line, err := lines.ReadString('\n')
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("the gateway %s closed the stream without saying why", g.address)
		}
		line = strings.TrimRight(line, "\r\n")
		switch {
		case strings.HasPrefix(line, "event: "):
			name = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			data := []byte(strings.TrimPrefix(line, "data: "))
			if name == "error" {
				var said struct {
					Error string `json:"error"`
				}
				if err := json.Unmarshal(data, &said); err != nil {
					return fmt.Errorf("the gateway %s sent an error that cannot be read: %w", g.address, err)
				}
				return errors.New(said.Error)
			}
			if done, err := give(name, data); done || err != nil {
				return err
			}
		}
	}
}

func (g *gatewayAdapter) list(ctx context.Context, filter Filter) ([]*Run, error) {
	var runs []*Run
	return runs, g.get(ctx, "/runs?"+filter.query().Encode(), &runs)
}

// watch reads the gateway's stream, which looks at the listing itself.
func (g *gatewayAdapter) watch(ctx context.Context, filter Filter, _ time.Duration, tell func(Update)) error {
	q := filter.query()
	q.Set("watch", "")
	return g.stream(ctx, "/runs?"+q.Encode(), func(name string, data []byte) (bool, error) {
		var u Update
		if err := json.Unmarshal(data, &u); err != nil {
			return false, err
		}
		tell(u)
		return false, nil
	})
}

func (g *gatewayAdapter) show(ctx context.Context, id string) (*Run, error) {
	var got Run
	return &got, g.get(ctx, "/runs/"+id, &got)
}

// follow reads the gateway's stream, which follows the record itself.
func (g *gatewayAdapter) follow(ctx context.Context, id string, _ time.Duration, tell func(Entry)) (*Run, error) {
	var ended *Run
	err := g.stream(ctx, "/runs/"+id+"/record?watch", func(name string, data []byte) (bool, error) {
		if name == "end" {
			ended = &Run{}
			return true, json.Unmarshal(data, ended)
		}
		var entry Entry
		if err := json.Unmarshal(data, &entry); err != nil {
			return false, err
		}
		tell(entry)
		return false, nil
	})
	if ctx.Err() != nil {
		// A follow that is cut short gives the run as it stands.
		var shown Run
		return &shown, g.get(context.WithoutCancel(ctx), "/runs/"+id, &shown)
	}
	return ended, err
}

func (g *gatewayAdapter) record(ctx context.Context, id string, tell func(Entry)) (*Run, error) {
	var record struct {
		Entries []Entry `json:"entries"`
		Run     *Run    `json:"run"`
	}
	if err := g.get(ctx, "/runs/"+id+"/record", &record); err != nil {
		return nil, err
	}
	for _, entry := range record.Entries {
		tell(entry)
	}
	return record.Run, nil
}

func (g *gatewayAdapter) tickets(ctx context.Context, id string) (map[string]string, error) {
	tickets := map[string]string{}
	return tickets, g.get(ctx, "/runs/"+id+"/tickets", &tickets)
}

func (g *gatewayAdapter) files(ctx context.Context, id string) (map[string]File, error) {
	files := map[string]File{}
	return files, g.get(ctx, "/runs/"+id+"/files", &files)
}

// outputWithBytes gives the output with the bytes of its blobs, within the
// gateway's limit.
func (g *gatewayAdapter) outputWithBytes(ctx context.Context, id string, _ int64) (any, error) {
	var got Run
	err := g.get(ctx, "/runs/"+id+"?files", &got)
	return got.Output, err
}

func (g *gatewayAdapter) definition(ctx context.Context, id string) (*machine.Definition, error) {
	var def machine.Definition
	return &def, g.get(ctx, "/runs/"+id+"/definition", &def)
}

func (g *gatewayAdapter) step(ctx context.Context, id string, number int) (*Entry, error) {
	var entry Entry
	return &entry, g.get(ctx, "/runs/"+id+"/steps/"+strconv.Itoa(number), &entry)
}

// export asks a gateway for a tree's files.
func (g *gatewayAdapter) export(ctx context.Context, prefix string, _ time.Duration) (*Exported, error) {
	var got struct {
		Version string                  `json:"version"`
		Files   map[string]ExportedFile `json:"files"`
	}
	query := url.Values{"at": {prefix}}
	if err := g.get(ctx, "/trees?"+query.Encode(), &got); err != nil {
		return nil, err
	}
	out := &Exported{Version: got.Version, Files: map[string][]byte{}}
	for name, file := range got.Files {
		if file.Text != nil {
			out.Files[name] = []byte(*file.Text)
			continue
		}
		contents, err := base64.StdEncoding.DecodeString(file.Base64)
		if err != nil {
			return nil, fmt.Errorf("the file %s the gateway gave: %w", name, err)
		}
		out.Files[name] = contents
	}
	return out, nil
}

func (g *gatewayAdapter) fetch(ctx context.Context, id, path string) (io.Reader, File, error) {
	resp, err := g.do(ctx, http.MethodGet, "/runs/"+id+"/files/"+(&url.URL{Path: path}).EscapedPath(), "", nil)
	if err != nil {
		return nil, File{}, err
	}
	size, _ := strconv.ParseInt(resp.Header.Get("Content-Length"), 10, 64)
	return &whole{resp.Body}, File{Type: resp.Header.Get("Content-Type"), Size: size}, nil
}

// whole reads an answer's body, and closes it once it is read to its end
// or fails.
type whole struct{ body io.ReadCloser }

func (w *whole) Read(p []byte) (int, error) {
	n, err := w.body.Read(p)
	if err != nil {
		_ = w.body.Close()
	}
	return n, err
}

// reads is false: a client that sends to a gateway has no key to open a
// run's steps, and is given no state of a run.
func (g *gatewayAdapter) reads(context.Context, string) bool { return false }

func (g *gatewayAdapter) latest(context.Context, string, int) (*State, error) { return nil, nil }

func (g *gatewayAdapter) stateAt(context.Context, string, int) (*State, error) { return nil, nil }

// runAddress gives a run by its ID alone: the gateway finds where it is.
func (g *gatewayAdapter) runAddress(_ context.Context, id string) (machine.Address, error) {
	return machine.Address{Run: id}, nil
}
