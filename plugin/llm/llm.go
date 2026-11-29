// Package llm is the plugin that calls a model. Its chat gives the
// conversation so far, the tools on offer and what is wanted, and gets back
// what the model said, the tools it asked for, why it stopped and how many
// tokens were used. Its decide gives a System One model text or data and
// named questions about it, and gets back the answers.
package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"io"
	"net"
	nethttp "net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/zummed/corbie/plugin"
)

// A Service is one way of reaching a model: an extension. One on the web
// speaks one service's way of talking; one that is a program starts it.
type Service struct {
	Name string
	// Address is where a service on the web usually lives. Program is,
	// for one that is a program, the program that is started.
	Address string
	Program string
	// Models are how the names of the models it is the usual service of
	// begin. It takes any name.
	Models []string
	// Efforts are the levels of effort it takes, and Accepts the kinds of
	// content it takes beside text.
	Efforts []string
	Accepts []Accept
	// Needs says, for a program, what a tool of the program's own could
	// use: a group of permissions. Corbie does not run such a tool, so it
	// is allowed only where that whole group is.
	Needs func(tool string) string
	// Shapes says the service has a way of its own to be given the shape
	// of answer wanted. One that has none is told it in the system text.
	Shapes bool
	// ToolChanges says the service has a way to be told, in a message of
	// the conversation, that a tool was added or removed, so that the
	// tools it was first sent stay as they were.
	ToolChanges bool
	// Chat holds a conversation: one call. Decide puts questions with fixed
	// answers to a System One model. A service has one or both.
	Chat   func(job *plugin.Job, c *Call) (*Reply, error)
	Decide func(job *plugin.Job, q *Questions) (*Answers, error)
}

// Accept is one type of content a service takes beside text, and the
// largest of it that it takes.
type Accept struct {
	Type string
	Most int64
}

// Call is one call to a model.
type Call struct {
	Model  string
	System string
	Said   []any // the conversation so far
	Tools  []any
	Effort string
	Room   int // the most a reply may hold
	// Address and Key are where a service on the web is and what opens it.
	Address string
	Key     any
	Limit   time.Duration
	// Own are the tools of its own that a program may use.
	Own []string
	// Shape is the shape of answer wanted, for a service that takes it
	// itself.
	Shape *plugin.Ordered
	// ToolChanges says tools added or removed since the first turn are
	// sent as messages of the conversation.
	ToolChanges bool
}

// Reply is what a model gave back.
type Reply struct {
	Text  string
	Calls []any // each { id, name, args }
	Stop  string
	Usage map[string]any
	Kept  any // parts the service wants back unchanged
}

// Questions is one call to a System One model: the text or data the
// questions are about, and the questions under their names.
type Questions struct {
	Model     string
	State     any
	Questions *plugin.Ordered
	Address   string
	Key       any
	Limit     time.Duration
}

// Answers is what a System One model gave back: an answer under each
// question's name, as the service wrote it.
type Answers struct {
	Model   string
	Answers map[string]any
	Usage   map[string]any
}

// Why a model stopped.
const (
	StopEnd    = "end"    // it finished
	StopTools  = "tools"  // it asked for tools
	StopLength = "length" // it ran out of room
)

// defaultRoom is the most a reply may hold where the definition gives no
// figure and the service must be told one.
const defaultRoom = 8192

var services = map[string]*Service{}

// Register adds a model service.
func Register(s *Service) { services[s.Name] = s }

// Find gives a service by its name.
func Find(name string) (*Service, bool) {
	s, ok := services[name]
	return s, ok
}

// Names are the services this Corbie holds.
func Names() []string {
	names := make([]string, 0, len(services))
	for name := range services {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Having gives the services that make a call: those with Chat, or those
// with Decide.
func Having(call func(*Service) bool) []string {
	var names []string
	for _, name := range Names() {
		if call(services[name]) {
			names = append(names, name)
		}
	}
	return names
}

// Of gives the service a model is usually of, from its name; none if no
// service claims it.
func Of(model string) string {
	for _, name := range Names() {
		for _, start := range services[name].Models {
			if strings.HasPrefix(model, start) {
				return name
			}
		}
	}
	return ""
}

// Takes says whether a service takes content of a type and size, and, if
// it does not, why.
func (s *Service) Takes(typ string, size int64) error {
	for _, a := range s.Accepts {
		if a.Type != typ {
			continue
		}
		if size > a.Most {
			return plugin.Errorf(plugin.BadInput, "content of type %q may be %d bytes for the service %q, and this is %d", typ, a.Most, s.Name, size)
		}
		return nil
	}
	return plugin.Errorf(plugin.BadInput, "the service %q does not take content of type %q", s.Name, typ)
}

func init() {
	plugin.Register(&plugin.Module{Name: "llm", Page: page, Calls: map[string]*plugin.Call{
		"chat":   {Options: []string{"service", "model", "address", "key", "system", "tools", "shape", "effort", "reply_tokens", "timeout", "own", "tool_changes"}, Do: chat},
		"decide": {Options: []string{"service", "model", "address", "key", "questions", "timeout"}, Do: decide},
		"takes": {Options: []string{"service"}, Do: func(job *plugin.Job, first any, opt plugin.Options) (any, error) {
			b, ok := first.(*plugin.Blob)
			name, err := opt.Text("service", "anthropic")
			svc, known := services[name]
			if err != nil || !ok || !known {
				return nil, plugin.Errorf(plugin.BadInput, "llm.takes takes a blob first, and service: a service this Corbie holds")
			}
			return svc.Takes(b.Type, b.Size) == nil, nil
		}},
	}})
}

func chat(job *plugin.Job, first any, opt plugin.Options) (any, error) {
	said, ok := first.([]any)
	if !ok {
		return nil, plugin.Errorf(plugin.BadInput, "llm.chat takes the conversation so far, a list, first")
	}
	model, err := opt.Text("model", "")
	if err != nil || model == "" {
		return nil, plugin.Errorf(plugin.BadInput, "llm.chat needs model:, the model's name")
	}
	// The service is the one given, or the one the model's name is of.
	chats := strings.Join(Having(func(s *Service) bool { return s.Chat != nil }), ", ")
	name, err := opt.Text("service", Of(model))
	if err != nil {
		return nil, err
	}
	if name == "" {
		return nil, plugin.Errorf(plugin.BadInput, "it is not clear which service the model %q is of: give service: one of %s", model, chats)
	}
	svc, ok := services[name]
	if !ok || svc.Chat == nil {
		return nil, plugin.Errorf(plugin.BadInput, "service: is one of %s, not %q", chats, name)
	}
	c := &Call{Said: ownKept(said, name), Key: opt["key"], Model: model}
	if c.System, err = opt.Text("system", ""); err != nil {
		return nil, err
	}
	if c.Tools, err = opt.List("tools"); err != nil {
		return nil, err
	}
	// A tool's arguments and the shape of answer are each a JSON Schema of
	// an object.
	for _, tool := range c.Tools {
		if field(field(tool, "args"), "type") != "object" {
			return nil, plugin.Errorf(plugin.BadInput, "llm.chat: the tool %q takes args: a JSON Schema with type: object", text(field(tool, "name")))
		}
	}
	// The shape of answer wanted is given to a service that has a way to
	// take it, and otherwise told to the model in the system text, which
	// every service takes.
	shape, err := opt.Map("shape")
	if err != nil {
		return nil, err
	}
	if shape.Len() > 0 && shape.Get("type") != "object" {
		return nil, plugin.Errorf(plugin.BadInput, "llm.chat takes shape: a JSON Schema with type: object")
	}
	switch {
	case shape.Len() > 0 && svc.Shapes:
		c.Shape = shape
	case shape.Len() > 0:
		c.System = strings.TrimSpace(c.System + "\n\n" + wanted(shape))
	}
	if c.Effort, err = opt.Text("effort", ""); err != nil {
		return nil, err
	}
	if c.Room, err = opt.Int("reply_tokens", 0); err != nil {
		return nil, err
	}
	if c.Address, err = opt.Text("address", svc.Address); err != nil {
		return nil, err
	}
	if c.Limit, err = opt.Duration("timeout", 3*time.Minute); err != nil {
		return nil, err
	}
	own, err := opt.List("own")
	if err != nil {
		return nil, err
	}
	for _, tool := range own {
		c.Own = append(c.Own, text(tool))
	}
	if c.ToolChanges, err = opt.Bool("tool_changes", false); err != nil {
		return nil, err
	}
	if c.ToolChanges && !svc.ToolChanges {
		return nil, plugin.Errorf(plugin.BadInput, "llm.chat: the service %q has no way to be sent a change of tools in a message, and takes no tool_changes:", name)
	}
	if err := check(svc, said); err != nil {
		return nil, err
	}
	r, err := svc.Chat(job, c)
	if err != nil {
		return nil, err
	}
	// A request for a tool whose arguments were cut off is never handed
	// back as a request; and a reply that holds requests for tools counts
	// as having stopped to ask for them, whatever the service says.
	switch {
	case r.Stop == StopLength:
		r.Calls = nil
	case len(r.Calls) > 0:
		r.Stop = StopTools
	}
	if r.Calls == nil {
		r.Calls = []any{}
	}
	// A call whose arguments are not an object is not one a tool can take.
	for _, made := range r.Calls {
		if _, ok := field(made, "args").(map[string]any); !ok {
			return nil, plugin.Errorf(plugin.Refused, "the model's call of %s has arguments that are not a JSON object: %s",
				text(field(made, "name")), clip(text(field(made, "args"))))
		}
	}
	out := map[string]any{"text": r.Text, "calls": r.Calls, "stop": r.Stop, "usage": r.Usage, "kept": nil}
	// What this turn was offered that the turn before was not, for the
	// script to keep with the reply: the conversation then says which
	// tools each turn had.
	if changed, known := offeredSince(said, c.Tools); known {
		out["offered"] = changed.value()
	}
	// What the service wants back unchanged is marked as that service's:
	// it is sent back to no other.
	if r.Kept != nil {
		out["kept"] = map[string]any{"service": name, "parts": r.Kept}
	}
	return out, nil
}

func decide(job *plugin.Job, first any, opt plugin.Options) (any, error) {
	if first == nil {
		return nil, plugin.Errorf(plugin.BadInput, "llm.decide takes the state first: the text or data the questions are about")
	}
	name, err := opt.Text("service", "systemone")
	if err != nil {
		return nil, err
	}
	svc, ok := services[name]
	if !ok || svc.Decide == nil {
		return nil, plugin.Errorf(plugin.BadInput, "service: is one of %s, not %q", strings.Join(Having(func(s *Service) bool { return s.Decide != nil }), ", "), name)
	}
	q := &Questions{State: first, Key: opt["key"]}
	if q.Model, err = opt.Text("model", ""); err != nil || q.Model == "" {
		return nil, plugin.Errorf(plugin.BadInput, "llm.decide needs model:, the model's name")
	}
	if q.Questions, err = opt.Map("questions"); err != nil {
		return nil, err
	}
	if q.Questions.Len() == 0 {
		return nil, plugin.Errorf(plugin.BadInput, "llm.decide needs questions:, each under its name with its type, instructions and criteria")
	}
	if q.Address, err = opt.Text("address", svc.Address); err != nil {
		return nil, err
	}
	if q.Limit, err = opt.Duration("timeout", 3*time.Minute); err != nil {
		return nil, err
	}
	a, err := svc.Decide(job, q)
	if err != nil {
		return nil, err
	}
	return map[string]any{"answers": a.Answers, "model": a.Model, "usage": a.Usage}, nil
}

// check refuses, before anything is sent, a conversation the plugin does
// not take: a part of another role, a handle where data is written, and
// files that are not blobs or that the service does not take.
func check(svc *Service, said []any) error {
	for _, part := range said {
		if role := field(part, "role"); role != "user" && role != "assistant" && role != "tool" {
			return plugin.Errorf(plugin.BadInput, `llm.chat: a part of the conversation has role "user", "assistant" or "tool", not %q`, text(role))
		}
		sent := []any{field(part, "content"), field(part, "calls")}
		for _, r := range list(field(part, "results")) {
			sent = append(sent, field(r, "result"))
		}
		if _, err := plugin.JSON(sent); err != nil {
			return err
		}
		for _, holder := range append([]any{part}, list(field(part, "results"))...) {
			given := field(holder, "files")
			if given != nil && fields(given) == nil {
				return plugin.Errorf(plugin.BadInput, "llm.chat: files maps a name to a blob")
			}
			for name, b := range fields(given) {
				if _, ok := b.(*plugin.Blob); !ok {
					return plugin.Errorf(plugin.BadInput, "llm.chat: files maps a name to a blob, and %q is not one", name)
				}
			}
			for _, file := range Files(holder) {
				if err := svc.Takes(file.Blob.Type, file.Blob.Size); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// wanted says what shape of answer is wanted, as the model is told it.
func wanted(shape *plugin.Ordered) string {
	schema, _ := json.Marshal(schema(shape), json.Deterministic(true))
	return "Give your final reply as JSON only, fitting this JSON Schema: " + string(schema)
}

// ownKept gives the conversation as one service is to see it: the parts it
// wanted back unchanged as they came, and those another service wanted
// dropped. A service turns away parts it did not write, and what such a
// reply said and asked for is in the conversation without them.
func ownKept(said []any, service string) []any {
	out := make([]any, len(said))
	for i, part := range said {
		out[i] = part
		kept := field(part, "kept")
		if kept == nil {
			continue
		}
		seen := map[string]any{}
		for name, value := range fields(part) {
			seen[name] = value
		}
		delete(seen, "kept")
		if field(kept, "service") == service {
			seen["kept"] = field(kept, "parts")
		}
		out[i] = seen
	}
	return out
}

// A File is content beside text that a part of the conversation carries:
// an image or a document, under the name the model knows it by.
type File struct {
	Name string
	Blob *plugin.Blob
}

// Files gives the files a part of the conversation, or one tool's result,
// carries, in the order of their names.
func Files(holder any) []File {
	given := fields(field(holder, "files"))
	names := make([]string, 0, len(given))
	for name := range given {
		names = append(names, name)
	}
	sort.Strings(names)
	var files []File
	for _, name := range names {
		if b, ok := given[name].(*plugin.Blob); ok {
			files = append(files, File{Name: name, Blob: b})
		}
	}
	return files
}

// Data gives a file's contents as base64, which is how every service
// takes them.
func (f File) Data(job *plugin.Job) (string, error) {
	data, err := f.Blob.All(job)
	return base64.StdEncoding.EncodeToString(data), err
}

// web is a model service on the web: where its calls go, and how what is
// sent and what comes back are written in its way of talking.
type web struct {
	path string
	// headers gives the request's headers, given the key, and more those
	// a call needs whether or not it has a key.
	headers func(key string) map[string]string
	more    func(c *Call) map[string]string
	// request builds what is sent, and reply reads the whole answer.
	request func(job *plugin.Job, c *Call) (map[string]any, error)
	reply   func(body map[string]any) (*Reply, error)
	// gather puts one event of the answer, as it arrives, into the whole
	// answer. It gives the text the event added, says whether the service
	// has said the answer is complete, and gives the service's own failure.
	gather func(whole, event map[string]any) (text string, complete bool, err error)
}

// send makes one request to a service on the web, and gives its answer to
// be read. The key is an ordinary secret, and goes only where it is bound
// to: a key bound to a host never goes over a plain connection. A call with
// no key sends none.
func (svc *web) send(ctx context.Context, job *plugin.Job, address string, key any, limit time.Duration, asked map[string]any, more map[string]string) (io.ReadCloser, error) {
	target, err := url.Parse(strings.TrimSuffix(address, "/") + svc.path)
	if err != nil || target.Host == "" || (target.Scheme != "http" && target.Scheme != "https") {
		return nil, plugin.Errorf(plugin.BadInput, "the model's address is not a web address")
	}
	if target.User != nil {
		return nil, plugin.Errorf(plugin.BadInput, "the model's address may not hold a user name or a password")
	}
	port := target.Port()
	if port == "" {
		port = "443"
		if target.Scheme == "http" {
			port = "80"
		}
	}
	revealed, err := job.RevealOver(key, net.JoinHostPort(target.Hostname(), port), target.Scheme == "https")
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(asked, json.Deterministic(true))
	if err != nil {
		return nil, plugin.Errorf(plugin.BadInput, "the request cannot be sent: %v", err)
	}
	client := &nethttp.Client{
		Transport: &nethttp.Transport{Proxy: nil, DisableKeepAlives: true,
			DialContext: func(ctx context.Context, network, address string) (net.Conn, error) { return job.Dial(ctx, address) }},
		// A call to a model service follows no redirect: an answer from
		// anywhere else is not the service's.
		CheckRedirect: func(*nethttp.Request, []*nethttp.Request) error { return nethttp.ErrUseLastResponse },
	}
	req, err := nethttp.NewRequestWithContext(ctx, "POST", target.String(), bytes.NewReader(body))
	if err != nil {
		return nil, plugin.Errorf(plugin.BadInput, "the request cannot be made")
	}
	req.Header.Set("Content-Type", "application/json")
	for name, value := range more {
		req.Header.Set(name, value)
	}
	if revealed != "" {
		for name, value := range svc.headers(revealed) {
			req.Header.Set(name, value)
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		if refusal := plugin.Refusal(err); refusal != nil {
			return nil, refusal
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, plugin.Errorf(plugin.TimedOut, "the model did not answer within %s", limit)
		}
		return nil, plugin.Errorf(plugin.Refused, "the model service could not be reached: %v", errors.Unwrap(err))
	}
	if resp.StatusCode != 200 {
		defer resp.Body.Close()
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return nil, plugin.Errorf(plugin.Refused, "the model service answered %d: %s", resp.StatusCode, clip(job.Mask(string(data))))
	}
	return resp.Body, nil
}

// chat makes one call to a service on the web.
func (svc *web) chat(job *plugin.Job, c *Call) (*Reply, error) {
	// Every answer is asked for as it is written, and read that way.
	asked, err := svc.request(job, c)
	if err != nil {
		return nil, err
	}
	asked["stream"] = true
	ctx, cancel := context.WithTimeout(job.Context, c.Limit)
	defer cancel()
	var more map[string]string
	if svc.more != nil {
		more = svc.more(c)
	}
	body, err := svc.send(ctx, job, c.Address, c.Key, c.Limit, asked, more)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	answer, err := arriving(job, svc, body)
	if errors.Is(err, context.DeadlineExceeded) {
		return nil, plugin.Errorf(plugin.TimedOut, "the model did not finish its answer within %s", c.Limit)
	}
	if err != nil {
		return nil, err
	}
	return svc.reply(answer)
}

// decide puts questions to a System One model on the web. Its answer comes
// whole, as one JSON value, and the answers in it go back as they came.
func (svc *web) decide(job *plugin.Job, q *Questions) (*Answers, error) {
	ctx, cancel := context.WithTimeout(job.Context, q.Limit)
	defer cancel()
	body, err := svc.send(ctx, job, q.Address, q.Key, q.Limit, map[string]any{"model": q.Model, "state": q.State, "questions": q.Questions}, nil)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	data, err := io.ReadAll(io.LimitReader(body, 64<<20))
	if errors.Is(err, context.DeadlineExceeded) {
		return nil, plugin.Errorf(plugin.TimedOut, "the model did not finish its answer within %s", q.Limit)
	}
	if err != nil {
		return nil, plugin.Errorf(plugin.Refused, "the model's answer could not be read: %v", err)
	}
	var answer map[string]any
	if err := json.Unmarshal(data, &answer); err != nil {
		return nil, plugin.Errorf(plugin.Refused, "the model service's answer is not JSON")
	}
	answers := fields(answer["answers"])
	if answers == nil {
		return nil, plugin.Errorf(plugin.Refused, "the model service's answer holds no answers")
	}
	usage := answer["usage"]
	return &Answers{Model: text(answer["model"]), Answers: answers,
		Usage: map[string]any{"input": number(field(usage, "input_tokens")), "output": number(field(usage, "output_tokens"))}}, nil
}

// arriving reads a service's answer as it arrives, a stream of events, and
// gives the whole of it. The text each event adds is emitted as it comes,
// so a watcher sees the reply being written. An answer that stops before
// the service has said it is complete is not an answer.
func arriving(job *plugin.Job, svc *web, body io.Reader) (map[string]any, error) {
	whole := map[string]any{}
	complete, events := false, 0
	said := job.Telling("text")
	defer said.End()
	in := bufio.NewReader(io.LimitReader(body, 64<<20))
	var data []string
	for {
		line, readErr := in.ReadString('\n')
		line = strings.TrimRight(line, "\r\n")
		if rest, ok := strings.CutPrefix(line, "data:"); ok {
			data = append(data, strings.TrimPrefix(rest, " "))
		}
		// An event ends at an empty line, or where the stream does.
		if (line == "" || readErr != nil) && len(data) > 0 {
			payload := strings.Join(data, "\n")
			data, events = nil, events+1
			if payload != "[DONE]" {
				var event map[string]any
				if err := json.Unmarshal([]byte(payload), &event); err != nil {
					return nil, plugin.Errorf(plugin.Refused, "the model service's answer is not JSON")
				}
				text, done, err := svc.gather(whole, event)
				if err != nil {
					return nil, err
				}
				said.Add(text)
				complete = complete || done
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			if errors.Is(readErr, context.DeadlineExceeded) {
				return nil, readErr
			}
			return nil, plugin.Errorf(plugin.Refused, "the model's answer could not be read: %v", readErr)
		}
	}
	if events == 0 {
		return nil, plugin.Errorf(plugin.Refused, "the model service's answer is not an event stream")
	}
	if !complete {
		return nil, plugin.Errorf(plugin.Refused, "the model's answer was cut short: the service stopped before it had finished")
	}
	return whole, nil
}

// refusal is a reply the model stopped because it would not give it.
func refusal() error {
	return plugin.Errorf(plugin.Refused, "the model refused to answer")
}

// failed is a failure the service reported in the middle of its answer.
func failed(said any) error {
	return plugin.Errorf(plugin.Refused, "the model service failed while answering: %s", clip(text(said)))
}

func clip(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	if len(text) > 400 {
		return text[:400] + "…"
	}
	return text
}

// Schema, Text and ResultText are for a service kept in a package of its
// own.
func Schema(args any) any                  { return schema(args) }
func Text(v any) string                    { return text(v) }
func ResultText(result any) (string, bool) { return resultText(result) }

// schema gives a shape as the services want it: as it is written, with
// each field marked format: blob that says nothing of itself described as
// the name the model was shown.
func schema(shape any) any {
	switch v := shape.(type) {
	case *plugin.Ordered:
		out := plugin.NewOrdered()
		for k, item := range v.All() {
			out.Set(k, schema(item))
		}
		if _, says := v.Values["description"]; v.Get("format") == "blob" && !says {
			out.Set("description", "the name of a blob, as it was shown: blob1, blob2, …")
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = schema(item)
		}
		return out
	}
	return shape
}

// text gives a part of the conversation as text for a service that takes
// only text there: data is written as JSON.
func text(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	if v == nil {
		return ""
	}
	data, _ := plugin.JSON(v)
	return string(data)
}

// field reads a field of a map: one a script gave, or one read from a
// service's answer.
func field(m any, name string) any {
	return fields(m)[name]
}

// fields gives the fields of a map a script gave or of one read from a
// service's answer, and nil for anything else.
func fields(v any) map[string]any {
	switch v := v.(type) {
	case *plugin.Ordered:
		if v != nil {
			return v.Values
		}
	case map[string]any:
		return v
	}
	return nil
}

func list(v any) []any {
	l, _ := v.([]any)
	return l
}

// resultText is what a tool's result reads as to the model.
func resultText(result any) (string, bool) {
	if e := field(result, "error"); e != nil {
		out := "error: " + text(e)
		if r := field(result, "result"); r != nil {
			out += "\noutput: " + text(r)
		}
		return out, true
	}
	return text(field(result, "result")), false
}

func number(v any) float64 {
	n, _ := v.(float64)
	return n
}

// argsOf gives a call's arguments, written as JSON text or as data. Text
// that is not JSON is given as it is, and none is no arguments.
func argsOf(raw any) any {
	if s, ok := raw.(string); ok {
		var v any
		if strings.TrimSpace(s) == "" {
			return map[string]any{}
		}
		if json.Unmarshal([]byte(s), &v) == nil {
			return v
		}
		return s
	}
	if raw == nil {
		return map[string]any{}
	}
	return raw
}

func argsText(args any) string {
	if args == nil {
		return "{}"
	}
	data, _ := plugin.JSON(args)
	return string(data)
}
