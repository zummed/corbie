package store

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// This file is the whole layout: every name Corbie writes is made here.
//
// A run's name is "<client>/<id>": the client that owns its root's
// tree, then an id that begins with the time it was named. So anything that names
// a run says where its head and its record are and how old it is.

const (
	// stamp is the one form a time has in a name: fixed width, UTC, so that
	// names sort by time.
	stamp      = "20060102T150405.000Z"
	stampMicro = "20060102T150405.000000Z"
)

// Stamp writes a time as it appears in names.
func Stamp(t time.Time) string { return t.UTC().Format(stamp) }

// ParseStamp reads a time Stamp wrote.
func ParseStamp(text string) (time.Time, error) { return time.Parse(stamp, text) }

// partsOf gives the n parts of a name under a path: ok false for a name
// under another path, with another number of parts, or with an empty part.
func partsOf(under, name string, n int) ([]string, bool) {
	rest, ok := strings.CutPrefix(name, under+"/")
	parts := strings.Split(rest, "/")
	if !ok || len(parts) != n || slices.Contains(parts, "") {
		return nil, false
	}
	return parts, true
}

func Inbox(party string) string                    { return party + "/inbox" }
func Message(party, sender, message string) string { return party + "/inbox/" + sender + "/" + message }
func Receipts(ctl, sender string) string           { return receipts(ctl) + "/" + sender }
func Running(ctl string) string                    { return ctl + "/running" }
func Finished(ctl string) string                   { return ctl + "/finished" }
func RunningHead(ctl, run string) string           { return ctl + "/running/" + run }
func FinishedHead(ctl, run string) string          { return ctl + "/finished/" + run }
func Records(ctl string) string                    { return ctl + "/records" }
func Record(ctl, run string) string                { return ctl + "/records/" + run }
func Steps(ctl, run string) string                 { return ctl + "/records/" + run + "/steps" }
func Emits(ctl, run string) string                 { return ctl + "/records/" + run + "/emits" }
func Carried(ctl, run string) string               { return ctl + "/records/" + run + "/carried" }
func Tried(ctl, run string) string                 { return ctl + "/records/" + run + "/tried" }
func Blobs(ctl, run string) string                 { return ctl + "/records/" + run + "/blobs" }
func Blob(ctl, run, name string) string            { return ctl + "/records/" + run + "/blobs/" + name }
func Wakes(ctl string) string                      { return ctl + "/wakes" }
func TrustList(ctl string) string                  { return ctl + "/trust" }
func Trust(ctl, party string) string               { return ctl + "/trust/" + party }
func TakenList(runner string) string               { return runner + "/taken" }

// MessageOf reads the sender and the message out of the name of a message
// in a party's inbox.
func MessageOf(party, name string) (sender, message string, ok bool) {
	parts, ok := partsOf(Inbox(party), name, 2)
	if !ok {
		return "", "", false
	}
	return parts[0], parts[1], true
}

// MessageTime reads the time a message's name begins with, as Next and
// JobSubmit write it.
func MessageTime(message string) (time.Time, bool) {
	if len(message) < len(stampMicro) {
		return time.Time{}, false
	}
	sent, err := time.Parse(stampMicro, message[:len(stampMicro)])
	return sent, err == nil
}

// Uploads is where the files every client sends with its messages are.
func Uploads(ctl string) string { return ctl + "/uploads" }

// Uploaded is where the files a client sends with one message are.
func Uploaded(ctl, client, message string) string {
	return Uploads(ctl) + "/" + client + "/" + message
}

// Upload is the name of a file a client sends with a message.
func Upload(ctl, client, message, name string) string {
	return Uploaded(ctl, client, message) + "/" + name
}

// UploadOf reads the message out of an upload's name.
func UploadOf(ctl, name string) (message string, ok bool) {
	parts, ok := partsOf(Uploads(ctl), name, 3)
	if !ok {
		return "", false
	}
	return parts[1], true
}

// receipts is where every sender's receipts are.
func receipts(ctl string) string { return ctl + "/receipts" }

// Receipt is the name of the controller's answer to a client's message: in
// a directory of the message's own name.
func Receipt(ctl, sender, message string) string {
	return Receipts(ctl, sender) + "/" + message + "/receipt"
}

// Result is the name of what became of the run a client called in a tree
// it does not own, beside the call's receipt.
func Result(ctl, sender, message string) string {
	return Receipts(ctl, sender) + "/" + message + "/result"
}

// ReceiptBlobs is where the blobs a call's result names are.
func ReceiptBlobs(ctl, sender, message string) string {
	return Receipts(ctl, sender) + "/" + message + "/blobs"
}

// ReceiptBlob is the name of a blob a call's result names.
func ReceiptBlob(ctl, sender, message, name string) string {
	return ReceiptBlobs(ctl, sender, message) + "/" + name
}

// IsReceiptBlob says whether a name is that of a receipt's blob.
func IsReceiptBlob(ctl, name string) bool {
	parts, ok := partsOf(receipts(ctl), name, 4)
	return ok && name == ReceiptBlob(ctl, parts[0], parts[1], parts[3])
}

// ReceiptMessage reads the message out of the name of a receipt, a result
// or a receipt's blob.
func ReceiptMessage(ctl, name string) (message string, ok bool) {
	for _, n := range []int{3, 4} {
		if parts, ok := partsOf(receipts(ctl), name, n); ok {
			return parts[1], true
		}
	}
	return "", false
}

// Locations is where everything set at a location is kept.
func Locations(ctl string) string { return ctl + "/locations" }

// LocationDir is where the entries of one location are: under "+" after
// its path, and "+" is never a part of a location, so no location's entries
// are a path above another's. The entries of "/" are under locations/+.
func LocationDir(ctl, location string) string {
	if location == "/" {
		return ctl + "/locations/+"
	}
	parts := strings.Split(strings.TrimPrefix(location, "/"), "/")
	for i, part := range parts {
		parts[i] = stored(part)
	}
	return ctl + "/locations/" + strings.Join(parts, "/") + "/+"
}

// stored is a part of a location as it is kept in the store: one that
// starts with a dot, as .work does, after a "#", so that a directory does
// not hide it. No part of a location holds "#", so no other part is kept
// starting with one.
func stored(part string) string {
	if strings.HasPrefix(part, ".") {
		return "#" + part
	}
	return part
}

// Tree is the name of the entry of a tree submitted at a prefix.
func Tree(ctl, prefix string) string            { return LocationDir(ctl, prefix) + "/tree" }
func LocationFile(ctl, location string) string  { return LocationDir(ctl, location) + "/file" }
func LocationBlobs(ctl, location string) string { return LocationDir(ctl, location) + "/blobs" }
func LocationBlob(ctl, location, name string) string {
	return LocationBlobs(ctl, location) + "/" + name
}

// Source is where a tree's files are kept, at its prefix, and SourceBlob the
// name of one of them.
func Source(ctl, prefix string) string           { return LocationDir(ctl, prefix) + "/source" }
func SourceBlob(ctl, prefix, name string) string { return Source(ctl, prefix) + "/" + name }

func Keys(ctl, location string) string   { return LocationDir(ctl, location) + "/keys" }
func Secrets(ctl, at string) string      { return LocationDir(ctl, at) + "/secrets" }
func Secret(ctl, at, name string) string { return Secrets(ctl, at) + "/" + name }
func Values(ctl, at string) string       { return LocationDir(ctl, at) + "/values" }
func Value(ctl, at, name string) string  { return Values(ctl, at) + "/" + name }

// Key is the name of a key's file among a location's. A key is any text, so
// the name holds its hash and never the key itself. A singleton's is the
// empty key.
func Key(ctl, location, key string) string {
	return Keys(ctl, location) + "/" + keyHash(key)
}

func keyHash(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// ParseLocation reads the location out of the name of one of its entries,
// and what follows the location's "+".
func ParseLocation(ctl, name string) (location, entry string, ok bool) {
	rest, ok := strings.CutPrefix(name, Locations(ctl)+"/")
	if !ok {
		return "", "", false
	}
	parts := strings.Split(rest, "/")
	at := slices.Index(parts, "+")
	if at < 0 || at == len(parts)-1 {
		return "", "", false
	}
	for i, part := range parts[:at] {
		parts[i] = strings.TrimPrefix(part, "#")
	}
	return "/" + strings.Join(parts[:at], "/"), strings.Join(parts[at+1:], "/"), true
}

// CheckLocation says whether a text can be a location: "/", or "/" then
// parts as CheckLocationParts has them, none holding "*", which makes a
// pattern.
func CheckLocation(location string) error {
	switch {
	case location == "/":
		return nil
	case !strings.HasPrefix(location, "/"):
		return fmt.Errorf("%w: the location %q does not start with /", ErrName, location)
	}
	if err := CheckLocationParts(location); err != nil {
		return fmt.Errorf("%w: the location %q: %w", ErrName, location, err)
	}
	if strings.Contains(location, "*") {
		return fmt.Errorf("%w: the location %q: a location holds no *", ErrName, location)
	}
	return nil
}

// CheckPrefix says whether a text can be a tree's prefix: a location, and
// not "/", where the secrets and values every tree uses are set.
func CheckPrefix(prefix string) error {
	if err := CheckLocation(prefix); err != nil {
		return err
	}
	if prefix == "/" {
		return errors.New("/ is never a tree: a prefix is / and the names of one or more directories, as /home")
	}
	return nil
}

// CheckLocationParts says whether every part of a location or a pattern of
// locations, as a definition writes it, is one a location can have. The
// text after a leading "/" is split on "/". A part is not empty, ".", ".."
// or "+", and holds no "#", which separates a key from its location, no
// backslash and no control character.
func CheckLocationParts(written string) error {
	for part := range strings.SplitSeq(strings.TrimPrefix(written, "/"), "/") {
		if part == "." || part == ".." || part == "+" || strings.Contains(part, "#") || CheckPart(stored(part)) != nil {
			return fmt.Errorf("the part %q: a part is not empty, ., .. or +, and holds no #, backslash or control character", part)
		}
	}
	return nil
}

// Above gives a location and each path above it, nearest first, ending
// with "/".
func Above(location string) []string {
	above := []string{location}
	for len(location) > 1 {
		location = location[:max(strings.LastIndexByte(location, '/'), 1)]
		above = append(above, location)
	}
	return above
}

// Taken is the name of the mark a runner leaves for a job it has taken. The
// name carries the job's due time, so the marks whose time has passed are
// found by listing alone.
func Taken(runner string, due time.Time, job string) string {
	return runner + "/taken/" + Stamp(due) + "/" + job
}

// TakenOf gives the job a mark is for, and the job's due time.
func TakenOf(name string) (job string, due time.Time, ok bool) {
	parts := strings.Split(name, "/")
	if len(parts) < 4 || parts[len(parts)-3] != "taken" {
		return "", time.Time{}, false
	}
	due, err := ParseStamp(parts[len(parts)-2])
	return parts[len(parts)-1], due, err == nil
}

// Step is the name of a step entry. Numbers are written so that names sort
// in number order.
func Step(ctl, run string, number int) string {
	return fmt.Sprintf("%s/records/%s/steps/%08d", ctl, run, number)
}

// Emit is the name of an emit entry of a job: under the job's number in
// the run, never its name, since every client lists every record.
func Emit(ctl, run string, job, number int) string {
	return fmt.Sprintf("%s/records/%s/emits/%08d/%08d", ctl, run, job, number)
}

// EmitOf reads the job's number and the entry's number out of the name of
// an emit entry of a run.
func EmitOf(ctl, run, name string) (job, number int, ok bool) {
	rest, ok := strings.CutPrefix(name, Emits(ctl, run)+"/")
	parts := strings.Split(rest, "/")
	if !ok || len(parts) != 2 {
		return 0, 0, false
	}
	job, jobErr := strconv.Atoi(parts[0])
	number, numberErr := strconv.Atoi(parts[1])
	return job, number, jobErr == nil && numberErr == nil && job > 0 && number > 0
}

// Number reads the number at the end of a step's or an emit's name.
func Number(name string) int {
	var n int
	_, _ = fmt.Sscanf(name[strings.LastIndexByte(name, '/')+1:], "%d", &n)
	return n
}

// Wake is the name of a wake: wakes list soonest first.
func Wake(ctl string, at time.Time, run, what string) string {
	return ctl + "/wakes/" + Stamp(at) + "/" + run + "/" + what
}

// House is the name the controller's own wake is under, where an
// run's name would be: the wake for its hourly housekeeping.
func House(ctl string) string { return ctl + "/house" }

// ParseWake reads a wake's name.
func ParseWake(ctl, name string) (at time.Time, run, what string, ok bool) {
	parts := strings.Split(strings.TrimPrefix(name, ctl+"/wakes/"), "/")
	if len(parts) != 4 {
		return at, "", "", false
	}
	at, err := ParseStamp(parts[0])
	return at, parts[1] + "/" + parts[2], parts[3], err == nil
}

// NewRun makes the name of a new root run for a client.
func NewRun(client string, now time.Time) string {
	random := make([]byte, 5)
	rand.Read(random)
	return client + "/" + Stamp(now) + "-" + hex.EncodeToString(random)
}

// ChildRun makes the name of a run below another. It follows
// from what asked for it, so that asking twice names one child.
func ChildRun(parent string, at time.Time, job string) string {
	sum := sha256.Sum256([]byte(parent + "\x00" + job))
	return RunClient(parent) + "/" + Stamp(at) + "-" + hex.EncodeToString(sum[:5])
}

// RootRun makes the name of a root run that the controller starts
// for a client, as a submit starts a singleton. It follows from what asked
// for it, so that asking twice names one run.
func RootRun(client string, at time.Time, from string) string {
	sum := sha256.Sum256([]byte(client + "\x00" + from))
	return client + "/" + Stamp(at) + "-" + hex.EncodeToString(sum[:5])
}

// CheckRun says whether name has the form of a run's name.
func CheckRun(name string) error {
	client, id, ok := strings.Cut(name, "/")
	if !ok || CheckPart(client) != nil || CheckPart(id) != nil {
		return fmt.Errorf("%q is not the name of a run", name)
	}
	if _, err := RunTime(name); err != nil {
		return fmt.Errorf("%q is not the name of a run", name)
	}
	return nil
}

// RunClient is the client that owns the tree of the run's root.
func RunClient(run string) string {
	client, _, _ := strings.Cut(run, "/")
	return client
}

// RunTime is the time the run was named.
func RunTime(run string) (time.Time, error) {
	_, id, _ := strings.Cut(run, "/")
	if len(id) < len(stamp) {
		return time.Time{}, fmt.Errorf("%q carries no time", run)
	}
	return ParseStamp(id[:len(stamp)])
}

// RunOf reads the run out of a head's or a record entry's name.
func RunOf(ctl, name string) string {
	for _, under := range []string{Running(ctl), Finished(ctl), Records(ctl)} {
		if rest, ok := strings.CutPrefix(name, under+"/"); ok {
			parts := strings.SplitN(rest, "/", 3)
			if len(parts) >= 2 {
				return parts[0] + "/" + parts[1]
			}
		}
	}
	return ""
}

// flat writes a run's name as one part of a name.
func flat(run string) string { return strings.Replace(run, "/", ".", 1) }

// JobMessage is the name a job has in its runner's inbox and among its
// marks: fixed by its run and its name.
func JobMessage(run, job string) string { return flat(run) + "." + job }

// LinkMessage is the name of a message the controller sends itself for one
// run on behalf of another: fixed by the step that asked for it, and
// sorting in the order that run's steps asked.
func LinkMessage(from string, step, index int, what string) string {
	return fmt.Sprintf("%s.%08d.%04d.%s", flat(from), step, index, what)
}

// A Sender names one sender's messages so that they sort in the order they
// were sent, also when two are sent in the same instant or the clock steps
// back.
type Sender struct {
	mu   sync.Mutex
	last time.Time
}

// JobSubmit names the message that carries a command a job asked for:
// the time the step was taken, as a client's message is named, so that the
// submits of one tree sort in the order they were made, and then the step
// that asked.
func JobSubmit(at time.Time, run string, step, index int) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%d\x00%d", run, step, index)))
	return at.UTC().Truncate(time.Microsecond).Format(stampMicro) + "-job" + hex.EncodeToString(sum[:8])
}

// Next gives the name of the next message.
func (s *Sender) Next(now time.Time) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	now = now.UTC().Truncate(time.Microsecond)
	if !now.After(s.last) {
		now = s.last.Add(time.Microsecond)
	}
	s.last = now
	random := make([]byte, 3)
	rand.Read(random)
	return now.Format(stampMicro) + "-" + hex.EncodeToString(random)
}
