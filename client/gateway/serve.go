package gateway

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/zummed/corbie/client"
	"github.com/zummed/corbie/run"
)

// A Site answers every request as a page of one location: it starts a run
// there with the request as its input, and sends the run's output as the
// response. It reads no token, and has no other route.
type Site struct {
	// Client is the client each run is started as.
	Client *client.Client
	// At is the location a run is started at.
	At string
	// Interval is how often a wait for a run to end looks again at a store
	// that cannot tell it when something was written. The Client's Interval
	// is how often a wait for the start's receipt looks again.
	Interval time.Duration
	// MaxBody is the most bytes of a request's body; zero is 16 MiB.
	MaxBody int64
}

// MaxBody is the most bytes of the body of a request for a page.
const MaxBody = 16 << 20

// page is the output of a run that answers a request.
type page struct {
	Status  int            `json:"status,omitzero"`
	Headers map[string]any `json:"headers,omitzero"`
	Body    any            `json:"body,omitzero"`
}

// said answers a request with a status and one line of text.
func said(w http.ResponseWriter, status int, text string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, text+"\n")
}

// ServeHTTP answers one request.
func (s *Site) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	input, status, err := s.request(r)
	if err != nil {
		said(w, status, err.Error())
		return
	}
	interval := s.Interval
	if interval == 0 {
		interval = time.Second
	}
	ctx := r.Context()
	sent, err := s.Client.Start(ctx, client.Start{At: s.At, Input: input})
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	id := sent.Run
	_, err = sent.Wait(ctx)
	switch {
	case ctx.Err() != nil || errors.Is(err, client.ErrNotTaken):
		w.WriteHeader(http.StatusGatewayTimeout)
		return
	case errors.Is(err, client.ErrRefused):
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	case err != nil:
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	shown, err := s.Client.Wait(ctx, id, interval)
	switch {
	case ctx.Err() != nil:
		w.WriteHeader(http.StatusGatewayTimeout)
	case err != nil || shown.Status != run.Done:
		// Why a run failed is in its record, and is not the caller's to
		// read.
		w.WriteHeader(http.StatusInternalServerError)
	default:
		s.respond(w, r, id, shown.Output)
	}
}

// request gives a request as a run's input, or the status it is refused
// with.
func (s *Site) request(r *http.Request) (map[string]any, int, error) {
	most := s.MaxBody
	if most == 0 {
		most = MaxBody
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, most+1))
	if err != nil {
		return nil, http.StatusBadRequest, errors.New("the request's body cannot be read")
	}
	if int64(len(body)) > most {
		return nil, http.StatusRequestEntityTooLarge, fmt.Errorf("the request's body is more than %d bytes", most)
	}
	// A start reads a mapping of $blob and run as a blob of another run of
	// the client's, and the query is the one mapping of the input whose
	// names the caller chooses.
	query := map[string]any{}
	for name, values := range r.URL.Query() {
		if name == "$blob" {
			return nil, http.StatusBadRequest, errors.New("the request's query has the name $blob, which no page takes")
		}
		query[name] = values[0]
	}
	// Go keeps the host apart from the other headers.
	headers := map[string]any{"host": r.Host}
	for name, values := range r.Header {
		headers[strings.ToLower(name)] = strings.Join(values, ", ")
	}
	// The values of Cookie alone are joined as one Cookie header is written.
	if cookies := r.Header.Values("Cookie"); len(cookies) > 0 {
		headers["cookie"] = strings.Join(cookies, "; ")
	}
	input := map[string]any{"method": r.Method, "path": r.URL.Path, "query": query, "headers": headers}
	switch {
	case len(body) == 0:
	case utf8.Valid(body):
		input["body"] = string(body)
	default:
		input["body"] = client.InputFile{Name: "body", Contents: bytes.NewReader(body)}
	}
	return input, 0, nil
}

// respond sends a run's output as the response. What is wrong with the
// output is the machine's mistake, and the response says it.
func (s *Site) respond(w http.ResponseWriter, r *http.Request, id string, output any) {
	const shape = "the output of a run that answers a request is a mapping of status, headers and body"
	if _, mapping := output.(map[string]any); !mapping {
		said(w, http.StatusInternalServerError, shape)
		return
	}
	var p page
	data, err := json.Marshal(output)
	if err == nil {
		err = json.Unmarshal(data, &p, json.RejectUnknownMembers(true))
	}
	if err != nil {
		said(w, http.StatusInternalServerError, shape+": "+err.Error())
		return
	}
	if p.Status == 0 {
		p.Status = http.StatusOK
	}
	if p.Status < 200 || p.Status > 599 {
		said(w, http.StatusInternalServerError, fmt.Sprintf("the output's status is %d, and a response's is 200 to 599", p.Status))
		return
	}
	// Everything is checked and read before a header of the output is
	// set: an answer that says what is wrong has none of them.
	headers := http.Header{}
	for _, name := range slices.Sorted(maps.Keys(p.Headers)) {
		values, err := headerValues(p.Headers[name])
		if err != nil {
			said(w, http.StatusInternalServerError, fmt.Sprintf("the output's header %s is a text, or a list of texts", name))
			return
		}
		for _, value := range values {
			headers.Add(name, value)
		}
	}
	// A blob of the output is shown as its path, which a value a script
	// wrote can look like: the run's files say whether there is one.
	files, err := s.Client.Files(r.Context(), id)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	var contents io.Reader = strings.NewReader("")
	kind := ""
	file, blob := files["body"]
	text, plain := p.Body.(string)
	switch {
	case p.Body == nil:
	case blob:
		if contents, _, err = s.Client.Fetch(r.Context(), id, "body"); err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		kind = file.Type
		headers.Set("Content-Length", fmt.Sprint(file.Size))
	case plain:
		contents, kind = strings.NewReader(text), "text/html; charset=utf-8"
	default:
		data, err := json.Marshal(p.Body, json.Deterministic(true))
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		contents, kind = bytes.NewReader(append(data, '\n')), "application/json"
	}
	if headers.Get("Content-Type") == "" && kind != "" {
		headers.Set("Content-Type", kind)
	}
	maps.Copy(w.Header(), headers)
	w.WriteHeader(p.Status)
	_, _ = io.Copy(w, contents)
}

// headerValues gives a header's values: a text, or each text of a list.
func headerValues(v any) ([]string, error) {
	if text, one := v.(string); one {
		return []string{text}, nil
	}
	list, many := v.([]any)
	if !many {
		return nil, errors.New("no text")
	}
	var values []string
	for _, item := range list {
		text, is := item.(string)
		if !is {
			return nil, errors.New("no text")
		}
		values = append(values, text)
	}
	return values, nil
}
