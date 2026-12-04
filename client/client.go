// Package client starts runs and reads what happened to them. The command
// line, the gateway and an application written in Go all use it, so there
// is one behaviour and one set of words for all of them.
package client

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"time"

	"github.com/zummed/corbie/blob"
	"github.com/zummed/corbie/identity"
	"github.com/zummed/corbie/machine"
	"github.com/zummed/corbie/permission"
	"github.com/zummed/corbie/run"
	"github.com/zummed/corbie/store"
)

// A Client is one party's way into a controller's store. With no identity
// it is a viewer: it can list the heads the store lets it read and nothing
// more. New makes one that reads and writes the store, and Remote one that
// sends to a gateway.
type Client struct {
	ID         *identity.Identity
	Controller identity.Card
	Store      store.Store
	// Now is the client's clock.
	Now func() time.Time
	// Principal is the principal the client sends its messages for, if it says:
	// the controller writes it into the cause of what each message does.
	Principal string
	// Interval is how long a wait looks again when the store reports no
	// write; a second if zero.
	Interval time.Duration

	// as is, for the controller's reading of runs for a job, the client
	// whose runs are read: the Client then holds the controller's key.
	as string

	sender store.Sender
	// gateway is the gateway adapter of a client Remote made.
	gateway *gatewayAdapter
}

// An adapter is how a Client acts. The store adapter reads and writes the
// controller's store with the client's key; the gateway adapter sends each
// operation to a gateway, which does it. A Client checks what both would check,
// and then calls its adapter.
type adapter interface {
	who(ctx context.Context) (Who, error)
	as(principal string) (*Client, error)
	newRun() (string, error)

	// Each message sent is given as a Sent, and receipt reads its answer.
	start(ctx context.Context, start Start) (Sent, error)
	submit(ctx context.Context, tree *Tree, life time.Duration) (Sent, error)
	removeTree(ctx context.Context, prefix string, life time.Duration) (Sent, error)
	cancel(ctx context.Context, id string, life time.Duration) (Sent, error)
	sendTo(ctx context.Context, to machine.Address, event string, data any, life time.Duration) (Sent, error)
	reply(ctx context.Context, id, ticket string, value any, life time.Duration) (Sent, error)
	setting(ctx context.Context, life time.Duration, set run.Setting) (Sent, error)
	export(ctx context.Context, prefix string, life time.Duration) (*Exported, error)
	receipt(ctx context.Context, sent Sent) (*run.Receipt, error)
	// notice tells when something is written under the controller's
	// directory.
	notice() (<-chan struct{}, func())

	runAddress(ctx context.Context, id string) (machine.Address, error)
	list(ctx context.Context, filter Filter) ([]*Run, error)
	watch(ctx context.Context, filter Filter, interval time.Duration, tell func(Update)) error
	show(ctx context.Context, id string) (*Run, error)
	follow(ctx context.Context, id string, interval time.Duration, tell func(Entry)) (*Run, error)
	record(ctx context.Context, id string, tell func(Entry)) (*Run, error)
	tickets(ctx context.Context, id string) (map[string]string, error)
	fetch(ctx context.Context, id, path string) (io.Reader, File, error)
	files(ctx context.Context, id string) (map[string]File, error)
	outputWithBytes(ctx context.Context, id string, most int64) (any, error)
	definition(ctx context.Context, id string) (*machine.Definition, error)
	step(ctx context.Context, id string, number int) (*Entry, error)
	reads(ctx context.Context, id string) bool
	latest(ctx context.Context, id string, from int) (*State, error)
	stateAt(ctx context.Context, id string, number int) (*State, error)
}

// adapter gives the client's adapter: the gateway adapter of a client Remote
// made, and the store adapter otherwise.
func (c *Client) adapter() adapter {
	if c.gateway != nil {
		return c.gateway
	}
	return storeAdapter{c}
}

// storeAdapter is the adapter of a client that reads and writes the
// controller's store itself, with its own key.
type storeAdapter struct{ c *Client }

// New makes a client of a controller's store.
func New(id *identity.Identity, controller identity.Card, s store.Store) *Client {
	return &Client{ID: id, Controller: controller, Store: s, Now: time.Now}
}

// Who is which client a Client is, and the principal it sends its messages
// for.
type Who struct {
	Client    string `json:"client"`
	Principal string `json:"principal,omitzero"`
}

// Who says which client this is. Through a gateway it is the client and the
// principal the token names.
func (c *Client) Who(ctx context.Context) (Who, error) { return c.adapter().who(ctx) }

func (a storeAdapter) who(context.Context) (Who, error) {
	if err := a.c.identity(); err != nil {
		return Who{}, err
	}
	return Who{Client: a.c.ID.Name, Principal: a.c.Principal}, nil
}

// As gives the same client sending its messages for a principal. A client
// that sends to a gateway is refused: the gateway's token names its
// principal.
func (c *Client) As(principal string) (*Client, error) { return c.adapter().as(principal) }

func (a storeAdapter) as(principal string) (*Client, error) {
	c := a.c
	return &Client{ID: c.ID, Controller: c.Controller, Store: c.Store, Now: c.Now, Principal: principal, Interval: c.Interval, as: c.as}, nil
}

func (c *Client) ctl() string { return c.Controller.Name }

func (a storeAdapter) notice() (<-chan struct{}, func()) { return a.c.Store.Notice(a.c.ctl()) }

func (c *Client) identity() error {
	if c.ID == nil {
		return fmt.Errorf("this needs a client's identity, and there is none here (corbie init, or corbie client card, makes one)")
	}
	return nil
}

// A Start is what a start of a location carries.
type Start struct {
	// At is the location the run is started at: the run's machine is the
	// file recorded there.
	At string
	// Run is the run's name, if it was chosen beforehand with NewRun.
	Run string
	// Input is the run's input. An InputFile may stand in place of any
	// value in a map[string]any or a []any of it: the file is put into the
	// run's record, and stands in the input as a blob. A blob of another of
	// this client's runs is carried over by writing it as it was shown, with
	// the run it was shown for added: { "$blob": <its path>, "run": <that
	// run's ID> }, with or without the type and size it was shown with. The
	// blob is copied into the new run's record, and the copy stands in the
	// input.
	Input any
	// Labels are the run's labels, each a name and its value, which may be
	// empty. A name is 1 to 256 characters, with no whitespace and no "=".
	Labels map[string]string
	// Allow narrows what the run, and everything below it, may do.
	Allow *permission.Layer
	// Timeout is how long the run may take.
	Timeout time.Duration
	// Life is how long the start is good for; a few minutes if it says
	// nothing.
	Life time.Duration
}

// ErrRefused is a message the controller refused.
var ErrRefused = errors.New("refused")

// ErrStart is a start that cannot be sent as it was given.
var ErrStart = errors.New("the start cannot be sent")

// An InputFile is a file given as input: the name it has as a file, from
// which the blob's type follows, and its contents.
type InputFile struct {
	Name     string
	Contents io.Reader
}

// MarshalJSON refuses a file that Start cannot find in the input: one
// that is not an InputFile in a map[string]any or a []any.
func (f InputFile) MarshalJSON() ([]byte, error) {
	return nil, fmt.Errorf("%w: the file %q is not an InputFile in a map[string]any or a []any of the input", ErrStart, f.Name)
}

// NewRun chooses the name of a run before it is started, so that an
// application can note it before anything is sent.
func (c *Client) NewRun() (string, error) { return c.adapter().newRun() }

func (a storeAdapter) newRun() (string, error) {
	if err := a.c.identity(); err != nil {
		return "", err
	}
	return store.NewRun(a.c.ID.Name, a.c.Now()), nil
}

// Start starts a run of a location. The files of the input, and then the
// input itself, are written into the run's record first, and then the start
// is sent. The Sent's Run is the run's name.
func (c *Client) Start(ctx context.Context, start Start) (Sent, error) {
	for name := range start.Labels {
		if err := checkLabel(name); err != nil {
			return Sent{}, fmt.Errorf("%w: the label %q: %w", ErrStart, name, err)
		}
	}
	if start.Allow != nil {
		if err := start.Allow.Check(); err != nil {
			return Sent{}, fmt.Errorf("%w: the list the run is started with: %w", ErrStart, err)
		}
	}
	return c.adapter().start(ctx, start)
}

// start writes a start's input into the run's record, then sends the start.
func (a storeAdapter) start(ctx context.Context, start Start) (Sent, error) {
	c := a.c
	if err := c.identity(); err != nil {
		return Sent{}, err
	}
	if err := store.CheckLocation(start.At); err != nil {
		return Sent{}, fmt.Errorf("%w: a start names a location: %w", ErrStart, err)
	}
	id := start.Run
	if id == "" {
		id = store.NewRun(c.ID.Name, c.Now())
	}
	if err := store.CheckRun(id); err != nil || store.RunClient(id) != c.ID.Name {
		return Sent{}, fmt.Errorf("%w: %q is not a name this client can give a run", ErrStart, id)
	}
	if file, whole := start.Input.(InputFile); whole {
		return Sent{}, fmt.Errorf("%w: the file %q is the whole input; a file goes in a map[string]any or a []any of it", ErrStart, file.Name)
	}
	// Everything is looked over before anything is written: the input is
	// made plain data, with each file left where it stands.
	keep := func(file InputFile) (any, error) { return file, nil }
	input, err := c.resolve(ctx, start.Input, keep)
	if err != nil {
		return Sent{}, err
	}
	// Every upload is made side by side, under one bound: a copy of each
	// blob carried over from another run (every blob lives in the record of
	// one run), and a blob for each file of the input. made is what
	// stands at each blob's name in the input once they are done.
	s := store.Bounded(c.Store, store.SideBySide)
	var uploads []func() error
	made := map[string]*blob.Ref{}
	for _, carried := range blob.Refs(input) {
		if made[carried.At] == nil {
			copied := new(blob.Ref)
			made[carried.At] = copied
			uploads = append(uploads, func() (err error) {
				*copied, err = blob.CopyWhole(ctx, s, carried, c.ctl(), store.Blobs(c.ctl(), id))
				return err
			})
		}
	}
	// A file is named as its blob at once, and the blob is written with
	// the rest. A file given at more than one place is one blob at each of
	// them: one reader is read once. A reader that cannot be compared is a
	// value of its own wherever it is given. A blob carried over is a value
	// here, so nothing is looked up again.
	readers := map[io.Reader]blob.Ref{}
	write := func(file InputFile) (any, error) {
		shared := reflect.ValueOf(file.Contents).Comparable()
		if named, given := readers[file.Contents]; shared && given {
			return named.Value(), nil
		}
		named := blob.Ref{At: store.Blob(c.ctl(), id, blob.NewName()), Type: blob.TypeOf(file.Name), Key: blob.NewKey()}
		if shared {
			readers[file.Contents] = named
		}
		given := new(blob.Ref)
		made[named.At] = given
		uploads = append(uploads, func() (err error) {
			*given, err = blob.Write(ctx, s, named.At, named.Type, named.Key, file.Contents)
			return err
		})
		return named.Value(), nil
	}
	if input, err = c.resolve(ctx, input, write); err != nil {
		return Sent{}, err
	}
	if err := store.Each(ctx, store.SideBySide, len(uploads), func(i int) error { return uploads[i]() }); err != nil {
		return Sent{}, err
	}
	if input, err = blob.Walk(input, func(_ string, at blob.Ref) (any, error) { return made[at.At].Value(), nil }); err != nil {
		return Sent{}, err
	}
	// The input is written into the run's record last, null when there is
	// none, and the start names it: the controller reads the input from
	// there. A run whose record holds nothing was never sent.
	data, err := json.Marshal(input, json.Deterministic(true))
	if err != nil {
		return Sent{}, err
	}
	written, err := blob.Write(ctx, c.Store, store.Blob(c.ctl(), id, blob.NewName()), blob.TypeOf("input.json"), blob.NewKey(), bytes.NewReader(data))
	if err != nil {
		return Sent{}, err
	}
	seed := make([]byte, 32)
	rand.Read(seed)
	msg := &run.Message{Kind: run.KindStart, Run: id, Start: &run.Start{
		Location: start.At, InputBlob: written, Labels: start.Labels, Allow: start.Allow,
		Timeout: machine.Duration(start.Timeout), Seed: seed}}
	if err := c.send(ctx, startMessage(id), start.Life, msg); err != nil {
		return Sent{}, err
	}
	return Sent{Run: id, c: c, message: startMessage(id), life: start.Life}, nil
}

// Submit records a tree at its prefix. Each machine of the tree is written
// among the message's uploads, a bounded number at a time, and then the
// submit is sent. A file with a problem is sent as one, and its location
// keeps what was recorded before.
func (c *Client) Submit(ctx context.Context, tree *Tree, life time.Duration) (Sent, error) {
	return c.adapter().submit(ctx, tree, life)
}

func (a storeAdapter) submit(ctx context.Context, tree *Tree, life time.Duration) (Sent, error) {
	c := a.c
	if err := c.identity(); err != nil {
		return Sent{}, err
	}
	name := c.sender.Next(c.Now())
	// Every machine and every file of the directory goes with the submit,
	// among its uploads: the store keeps the files as the tree's.
	s := store.Bounded(c.Store, store.SideBySide)
	submit, err := run.WriteTree(ctx, tree.Prefix, tree.Machines, tree.Files, nil, store.SideBySide, func(typ string, contents []byte) (blob.Ref, error) {
		return blob.Write(ctx, s, store.Upload(c.ctl(), c.ID.Name, name, blob.NewName()), typ, blob.NewKey(), bytes.NewReader(contents))
	})
	if err != nil {
		return Sent{}, err
	}
	submit.Directory, submit.File, submit.Force = tree.Directory, tree.File, tree.Force
	return c.sendNamed(ctx, name, life, &run.Message{Kind: run.KindSubmit, Submit: submit})
}

// RemoveTree removes the tree at a prefix: the controller cancels every run
// at its locations, removes the locations and the secrets and values set at
// or under the prefix, and then the tree.
func (c *Client) RemoveTree(ctx context.Context, prefix string, life time.Duration) (Sent, error) {
	return c.adapter().removeTree(ctx, prefix, life)
}

func (a storeAdapter) removeTree(ctx context.Context, prefix string, life time.Duration) (Sent, error) {
	c := a.c
	if err := c.identity(); err != nil {
		return Sent{}, err
	}
	return c.sendNamed(ctx, c.sender.Next(c.Now()), life, &run.Message{Kind: run.KindSubmit, Submit: &run.Submit{Prefix: prefix, Remove: true}})
}

// resolve gives a value as plain data, in which each file is what file
// gives for it, and each blob that names the run it was shown for is the
// reference to that blob, found as Fetch finds it.
func (c *Client) resolve(ctx context.Context, v any, file func(InputFile) (any, error)) (any, error) {
	switch v := v.(type) {
	case InputFile:
		return file(v)
	case nil, string, float64, bool:
		return v, nil
	case map[string]any:
		out := make(map[string]any, len(v))
		for name, inner := range v {
			resolved, err := c.resolve(ctx, inner, file)
			if err != nil {
				return nil, err
			}
			out[name] = resolved
		}
		if id, path, ok := shownFor(out); ok {
			ref, err := c.find(ctx, id, path)
			if err != nil {
				return nil, fmt.Errorf("the blob at %q of the run %q: %w", path, id, err)
			}
			return ref.Value(), nil
		}
		return out, nil
	case []any:
		out := make([]any, len(v))
		for i, inner := range v {
			resolved, err := c.resolve(ctx, inner, file)
			if err != nil {
				return nil, err
			}
			out[i] = resolved
		}
		return out, nil
	}
	data, err := plain(v)
	if err != nil {
		return nil, err
	}
	return c.resolve(ctx, data, file)
}

// shownFor says whether a value is a blob as it is shown with the run it
// was shown for added, and gives the run and the blob's path in it.
func shownFor(v map[string]any) (id, path string, ok bool) {
	path, isPath := v["$blob"].(string)
	id, isRun := v["run"].(string)
	if !isPath || !isRun {
		return "", "", false
	}
	for name, value := range v {
		switch name {
		case "$blob", "run":
		case "type":
			if _, text := value.(string); !text {
				return "", "", false
			}
		case "size":
			if _, number := value.(float64); !number {
				return "", "", false
			}
		default:
			return "", "", false
		}
	}
	return id, path, true
}

// startMessage is the name of the message that starts a run: it follows
// from the run's name, so the answer to a start can be found by one who
// knows only the run.
func startMessage(name string) string {
	_, id, _ := strings.Cut(name, "/")
	return id
}

// Cancel asks for a run to be cancelled. Like a start, a cancel, an event
// and an answer are each good for the life given, or for a few minutes if
// it is zero.
func (c *Client) Cancel(ctx context.Context, id string, life time.Duration) (Sent, error) {
	return c.adapter().cancel(ctx, id, life)
}

func (a storeAdapter) cancel(ctx context.Context, id string, life time.Duration) (Sent, error) {
	c := a.c
	if err := c.identity(); err != nil {
		return Sent{}, err
	}
	// A call's run is in the tree of the client called: only that client
	// cancels it.
	if c.mine(id) && store.CheckRun(id) == nil {
		receipt, err := c.receipt(ctx, startMessage(id))
		if err != nil {
			return Sent{}, err
		}
		if receipt != nil && receipt.Run != "" && receipt.Run != id {
			return Sent{}, fmt.Errorf("%w: it started %s, in a tree of the client %s, and only that client cancels it", ErrCalled, receipt.Run, store.RunClient(receipt.Run))
		}
	}
	return c.sendNext(ctx, life, &run.Message{Kind: run.KindCancel, Run: id})
}

// Send sends a named event to a run by its address. The controller takes it
// as it takes a run's send, and its receipt names the run that took it.
func (c *Client) Send(ctx context.Context, to machine.Address, event string, data any, life time.Duration) (Sent, error) {
	return c.adapter().sendTo(ctx, to, event, data, life)
}

func (a storeAdapter) sendTo(ctx context.Context, to machine.Address, event string, data any, life time.Duration) (Sent, error) {
	c := a.c
	if err := c.identity(); err != nil {
		return Sent{}, err
	}
	own := to.At == "" && to.Run != "" && c.mine(to.Run)
	switch {
	case own:
		if err := store.CheckRun(to.Run); err != nil {
			return Sent{}, err
		}
	case to.Check() != nil:
		return Sent{}, to.Check()
	case to.Client != "" || !strings.HasPrefix(to.At, "/"):
		return Sent{}, fmt.Errorf("an address a client sends to names a location in full, from /")
	}
	sent, err := c.sendNamed(ctx, c.sender.Next(c.Now()), life, &run.Message{Kind: run.KindSend, To: &to, Event: &machine.Event{Name: event, Data: data}})
	if err != nil {
		return Sent{}, err
	}
	sent.Run = to.Run
	return sent, nil
}

// locationOf reads a location from /, or a location and a key as
// /location#key, as an address, and checks it.
func locationOf(text string) (machine.Address, error) {
	at, key, keyed := strings.Cut(text, "#")
	to := machine.Address{At: at}
	if keyed {
		to.Key = &key
	}
	return to, to.Check()
}

// Address reads the address of a run as a client writes it: a location from
// /, a location and a key as /location#key, or a run's ID, which is at the
// location its head names. A run of the client's own is named by its ID
// alone until it has a head.
func (c *Client) Address(ctx context.Context, text string) (machine.Address, error) {
	if strings.HasPrefix(text, "/") {
		return locationOf(text)
	}
	if err := store.CheckRun(text); err != nil {
		return machine.Address{}, fmt.Errorf("%q is neither a location, which starts with /, nor a run's ID", text)
	}
	return c.adapter().runAddress(ctx, text)
}

// runAddress gives a run's address from its head.
func (a storeAdapter) runAddress(ctx context.Context, id string) (machine.Address, error) {
	head, _, err := run.ReadHead(ctx, a.c.Store, a.c.Controller, id)
	if err != nil {
		return machine.Address{}, err
	}
	if head != nil {
		return machine.Address{At: head.Location, Run: id}, nil
	}
	// A run of this client's that has no head yet is sent to by its ID
	// alone: the controller finds it.
	if a.c.mine(id) {
		return machine.Address{Run: id}, nil
	}
	return machine.Address{}, fmt.Errorf("%w: the run is in a tree of the client %s, and a send to one of its runs names its location", ErrOthers, store.RunClient(id))
}

// Reply answers a ticket of a run. The ticket is the authority: any client
// that holds it may answer.
func (c *Client) Reply(ctx context.Context, id, ticket string, value any, life time.Duration) (Sent, error) {
	return c.adapter().reply(ctx, id, ticket, value, life)
}

func (a storeAdapter) reply(ctx context.Context, id, ticket string, value any, life time.Duration) (Sent, error) {
	return a.c.sendNext(ctx, life, &run.Message{Kind: run.KindAnswer, Run: id,
		Answer: &run.Answer{Ticket: ticket, Value: value}})
}

// SetSecret sends the controller a secret to set at a location, at or under
// a prefix where this client could submit a tree. The receipt never holds
// the value.
func (c *Client) SetSecret(ctx context.Context, at, name, value string, life time.Duration) (Sent, error) {
	return c.setting(ctx, life, run.Setting{Of: run.OfSecret, Op: run.OpSet, At: at, Name: name, Value: value})
}

// RemoveSecret asks the controller to remove a secret set at a location.
func (c *Client) RemoveSecret(ctx context.Context, at, name string, life time.Duration) (Sent, error) {
	return c.setting(ctx, life, run.Setting{Of: run.OfSecret, Op: run.OpRemove, At: at, Name: name})
}

// ListSecrets asks the controller for the names of the secrets set where
// this client may set them, and where each is set. The receipt lists them.
func (c *Client) ListSecrets(ctx context.Context, life time.Duration) (Sent, error) {
	return c.setting(ctx, life, run.Setting{Of: run.OfSecret, Op: run.OpList})
}

// SetValue sends the controller a value to set at a location, as
// SetSecret does a secret.
func (c *Client) SetValue(ctx context.Context, at, name, value string, life time.Duration) (Sent, error) {
	return c.setting(ctx, life, run.Setting{Of: run.OfValue, Op: run.OpSet, At: at, Name: name, Value: value})
}

// RemoveValue asks the controller to remove a value set at a location.
func (c *Client) RemoveValue(ctx context.Context, at, name string, life time.Duration) (Sent, error) {
	return c.setting(ctx, life, run.Setting{Of: run.OfValue, Op: run.OpRemove, At: at, Name: name})
}

// ListValues asks the controller for the values set where this client may
// set them, and where each is set. The receipt lists them.
func (c *Client) ListValues(ctx context.Context, life time.Duration) (Sent, error) {
	return c.setting(ctx, life, run.Setting{Of: run.OfValue, Op: run.OpList})
}

func (c *Client) setting(ctx context.Context, life time.Duration, set run.Setting) (Sent, error) {
	return c.adapter().setting(ctx, life, set)
}

func (a storeAdapter) setting(ctx context.Context, life time.Duration, set run.Setting) (Sent, error) {
	c := a.c
	if err := c.identity(); err != nil {
		return Sent{}, err
	}
	return c.sendNamed(ctx, c.sender.Next(c.Now()), life, &run.Message{Kind: run.KindSet, Set: &set})
}

// sendNext sends a message that names a run, under the client's next name.
func (c *Client) sendNext(ctx context.Context, life time.Duration, msg *run.Message) (Sent, error) {
	if err := c.identity(); err != nil {
		return Sent{}, err
	}
	if err := store.CheckRun(msg.Run); err != nil {
		return Sent{}, err
	}
	sent, err := c.sendNamed(ctx, c.sender.Next(c.Now()), life, msg)
	if err != nil {
		return Sent{}, err
	}
	sent.Run = msg.Run
	return sent, nil
}

// sendNamed sends a message under a name, and gives it as a Sent.
func (c *Client) sendNamed(ctx context.Context, name string, life time.Duration, msg *run.Message) (Sent, error) {
	if err := c.send(ctx, name, life, msg); err != nil {
		return Sent{}, err
	}
	return Sent{c: c, message: name, life: life}, nil
}

// good is how long a message is good for: the life it was given, or a few
// minutes if it was given none.
func good(life time.Duration) time.Duration {
	if life <= 0 {
		return run.MessageLife
	}
	return life
}

// Taking is how long after it is sent a controller may still take a
// message: its life and the allowance for clocks, by a controller's clock
// that may be the allowance behind this client's.
func Taking(life time.Duration) time.Duration {
	return good(life) + 2*identity.ClockAllowance
}

// send writes one message into the controller's inbox, signed by this
// client and sealed to the controller.
func (c *Client) send(ctx context.Context, name string, life time.Duration, msg *run.Message) error {
	now := c.Now()
	at := store.Message(c.ctl(), c.ID.Name, name)
	msg.Principal = c.Principal
	data, err := msg.Seal(c.ID, at, now, now.Add(good(life)), c.Controller)
	if err != nil {
		return err
	}
	_, err = c.Store.Write(ctx, at, bytes.NewReader(data), store.OnlyIfNew)
	return err
}

// receipt reads the controller's answer to a message this client sent. It
// gives nil while there is none.
func (c *Client) receipt(ctx context.Context, message string) (*run.Receipt, error) {
	if err := c.identity(); err != nil {
		return nil, err
	}
	at := store.Receipt(c.ctl(), c.name(), message)
	data, mark, err := c.Store.Read(ctx, at)
	if err != nil || mark == store.None {
		return nil, err
	}
	var receipt run.Receipt
	if _, err := identity.Read(data, at, c.Controller, c.ID, &receipt); err != nil {
		return nil, fmt.Errorf("the answer to %s: %w", message, err)
	}
	return &receipt, nil
}

// ErrNotTaken is a message that stopped being good before a controller
// answered it.
var ErrNotTaken = errors.New("the message was not taken up: it is no longer good and no answer has come (is a controller running?)")

// A Sent is a message this client sent, which the controller answers with
// a receipt.
type Sent struct {
	// Run is the run the message names, where it names one: a start's new
	// run, a cancel's, a reply's or a send's.
	Run string

	c       *Client
	message string
	// life is the life the message was sent with.
	life time.Duration
	// answer is the receipt a gateway answered the message with.
	answer *run.Receipt
}

// RunReceipt is the receipt of a message that names a run, with the run's
// ID: a start's, and a cancel's.
type RunReceipt struct {
	*run.Receipt
	ID string `json:"id"`
}

// Refused is a message the controller refused, with its receipt.
type Refused struct {
	Receipt *run.Receipt
}

func (r *Refused) Error() string { return r.Receipt.Text() }
func (r *Refused) Unwrap() error { return ErrRefused }

// Receipt reads the controller's answer to the message now. It gives nil
// while there is none.
func (s Sent) Receipt(ctx context.Context) (*run.Receipt, error) {
	return s.c.adapter().receipt(ctx, s)
}

func (a storeAdapter) receipt(ctx context.Context, sent Sent) (*run.Receipt, error) {
	return a.c.receipt(ctx, sent.message)
}

// Wait is WaitReceipt, and gives a *Refused for the receipt of a message the
// controller refused.
func (s Sent) Wait(ctx context.Context) (*run.Receipt, error) {
	receipt, err := s.WaitReceipt(ctx)
	if err == nil && !receipt.Taken {
		return nil, &Refused{Receipt: receipt}
	}
	return receipt, err
}

// WaitReceipt stays until the controller has answered the message, and gives
// the receipt, taken or refused. Once no controller may take the message
// and no receipt has come, it gives ErrNotTaken. It looks again when the
// store reports a write, and otherwise at the client's Interval.
func (s Sent) WaitReceipt(ctx context.Context) (*run.Receipt, error) {
	interval := s.c.Interval
	if interval <= 0 {
		interval = time.Second
	}
	notice, stop := s.c.adapter().notice()
	defer stop()
	until := s.c.Now().Add(Taking(s.life))
	for {
		receipt, err := s.Receipt(ctx)
		switch {
		case err != nil:
			return nil, err
		case receipt != nil:
			return receipt, nil
		}
		left := until.Sub(s.c.Now())
		if left <= 0 {
			return nil, ErrNotTaken
		}
		if !pause(ctx, min(interval, left), notice) {
			return nil, ctx.Err()
		}
	}
}
