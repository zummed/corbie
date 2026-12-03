// Package store is the one place Corbie keeps anything: values with names,
// three ways of writing one, and the directory, bucket and memory stores.
package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"unicode"
)

// A Store holds named values. Every call concerns one name and nothing is
// held between calls.
//
// "Not there", "already there" and "changed" are answers, never errors: a
// read gives the mark None, and a write or delete gives false. An error
// means the store could not be reached or refused the call.
type Store interface {
	// Read gives the value under name and the mark to write it back
	// only-if-unchanged. A name that holds nothing, or that this party may
	// not read, gives the mark None.
	Read(ctx context.Context, name string) ([]byte, Mark, error)

	// ReadPart gives up to length bytes of the value under name starting at
	// from: fewer where the value ends first, none where it is not there.
	ReadPart(ctx context.Context, name string, from, length int64) ([]byte, error)

	// Write reads a value and writes it in the way how says, and says
	// whether it did. The value is under its name only once all of it is
	// in. A bucket, a directory and a served directory write a long value
	// as it is read, and never hold it whole.
	Write(ctx context.Context, name string, value io.Reader, how How) (bool, error)

	// Copy puts the value under from under to as well, only-if-new, without
	// its bytes passing through the caller.
	Copy(ctx context.Context, from, to string) (bool, error)

	// Delete removes the value under name: whatever is there (Overwrite) or
	// only-if-unchanged. Deleting a name that holds nothing is done.
	Delete(ctx context.Context, name string, how How) (bool, error)

	// List gives the names under the path, in the order names sort, each
	// with the mark a read of it gives: every name where most is 0, and
	// otherwise the first most of them, no more than a thousand. The first
	// names cost one look, however many names there are: the due wakes are
	// read this way, soonest first.
	List(ctx context.Context, under string, most int) ([]Listed, error)

	// Notice gives a channel that is sent to when this process writes or
	// deletes a name under the path, and a func that ends it. A directory
	// sends to it as well when another process on the computer writes or
	// deletes a message in an inbox or a running head under the path.
	Notice(under string) (<-chan struct{}, func())
}

// listMost is the most names a listing of the first names gives.
const listMost = 1000

// wanted gives how many names a listing gives for most: 0 for every name,
// otherwise no more than listMost.
func wanted(most int) int {
	if most <= 0 {
		return 0
	}
	return min(most, listMost)
}

// piece is how much of a value a directory or a served directory reads at a
// time. A value that ends within its first piece is held whole, and can be
// written again; a longer one is written as it is read, once.
const piece = 256 << 10

// begin reads up to size bytes of the value r gives. It gives them, and
// says whether the value may go on past them, in what r gives next.
func begin(r io.Reader, size int64) ([]byte, bool, error) {
	head, err := io.ReadAll(io.LimitReader(r, size))
	return head, int64(len(head)) == size, err
}

// A Mark is what a read saw of a value, for a later only-if-unchanged.
type Mark string

// None is the mark of a name that holds nothing.
const None Mark = ""

// A Listed is one name a listing gives, with the mark a read of it gives:
// a value that has not changed since it was read is listed with the mark
// it was read with.
type Listed struct {
	Name string
	Mark Mark
}

// Names gives the names of a listing, in its order, for a caller that
// needs no marks: names, err := Names(s.List(ctx, under, 0)).
func Names(listed []Listed, err error) ([]string, error) {
	var names []string
	for _, l := range listed {
		names = append(names, l.Name)
	}
	return names, err
}

// How is one of the three ways of writing.
type How struct {
	kind int
	mark Mark
}

const (
	overwrite = iota
	onlyIfNew
	onlyIfUnchanged
)

var (
	// Overwrite writes, or deletes, whatever is there.
	Overwrite = How{kind: overwrite}
	// OnlyIfNew writes only if nothing has the name yet.
	OnlyIfNew = How{kind: onlyIfNew}
)

// OnlyIfUnchanged writes, or deletes, only if the value is still the one
// that was read with mark.
func OnlyIfUnchanged(mark Mark) How { return How{kind: onlyIfUnchanged, mark: mark} }

func (h How) String() string {
	return [...]string{"overwrite", "only-if-new", "only-if-unchanged"}[h.kind]
}

// WriteForward writes value under name only forward: only-if-new where
// nothing is there, and only-if-unchanged where keep gives false for the
// value there. Where keep gives true, the value there stays as it is. Where
// another value is written between the read and the write, it reads again
// and asks keep again. It says whether nothing was there and it wrote value.
func WriteForward(ctx context.Context, s Store, name string, value []byte, keep func(there []byte) (bool, error)) (bool, error) {
	for {
		there, mark, err := s.Read(ctx, name)
		if err != nil {
			return false, err
		}
		how := OnlyIfNew
		if mark != None {
			if kept, err := keep(there); err != nil || kept {
				return false, err
			}
			how = OnlyIfUnchanged(mark)
		}
		if wrote, err := s.Write(ctx, name, bytes.NewReader(value), how); err != nil || wrote {
			return wrote && mark == None, err
		}
	}
}

var (
	// ErrUnreachable is a call the store did not answer.
	ErrUnreachable = errors.New("could not reach the store")
	// ErrRefused is a write, delete or listing the store would not allow.
	ErrRefused = errors.New("the store refused")
	// ErrUnknown is a conditional write whose answer was lost: it may or
	// may not have been written.
	ErrUnknown = errors.New("the store's answer was lost")
	// ErrName is a name no store takes.
	ErrName = errors.New("not a name a store can hold")
	// ErrNothing is a copy of a name that holds nothing.
	ErrNothing = errors.New("nothing is there to copy")
)

// CheckPart says whether part can be one part of a name: not empty, not
// starting with a dot, and holding no slash.
func CheckPart(part string) error {
	if part == "" || part[0] == '.' || strings.ContainsAny(part, "/\\") || strings.ContainsFunc(part, unicode.IsControl) {
		return fmt.Errorf("%w: part %q", ErrName, part)
	}
	return nil
}

// checkName says whether name is made of good parts.
func checkName(name string) error {
	for part := range strings.SplitSeq(name, "/") {
		if err := CheckPart(part); err != nil {
			return fmt.Errorf("%w in %q", err, name)
		}
	}
	return nil
}

// checkUnder is checkName for a path to list, which may be the whole store.
func checkUnder(under string) error {
	if under == "" {
		return nil
	}
	return checkName(under)
}

// markOf is the mark of a value in the stores that have no marks of their
// own: a value read again unchanged has the same mark.
func markOf(value []byte) Mark {
	mark, _ := markFrom(bytes.NewReader(value))
	return mark
}

// markFrom gives the mark of the value r gives, without holding all of it.
func markFrom(r io.Reader) (Mark, error) {
	h := sha256.New()
	if _, err := io.Copy(h, r); err != nil {
		return None, err
	}
	return Mark(hex.EncodeToString(h.Sum(nil)[:12])), nil
}

// within says whether name is under the path.
func within(name, under string) bool {
	return under == "" || strings.HasPrefix(name, under+"/")
}

// notices tells the parts of one process that share a store what was
// written.
type notices struct {
	mu   sync.Mutex
	subs map[chan struct{}]func(name string) bool

	// os, where the store has one, has what other processes write under a
	// path reported as well.
	os *watcher
}

func (n *notices) notice(under string) (<-chan struct{}, func()) {
	return n.noticeIf(under, func(name string) bool { return true })
}

// noticeIf gives a channel that is sent to when a name under the path that
// the func picks out is written or deleted, and a func that ends it.
func (n *notices) noticeIf(under string, picks func(name string) bool) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	n.mu.Lock()
	if n.subs == nil {
		n.subs = map[chan struct{}]func(string) bool{}
	}
	n.subs[ch] = func(name string) bool { return within(name, under) && picks(name) }
	n.mu.Unlock()
	unwatch := func() {}
	if n.os != nil {
		unwatch = n.os.watch(under)
	}
	return ch, func() {
		unwatch()
		n.mu.Lock()
		delete(n.subs, ch)
		n.mu.Unlock()
	}
}

func (n *notices) wrote(name string) {
	n.mu.Lock()
	for ch, picks := range n.subs {
		if picks(name) {
			select {
			case ch <- struct{}{}:
			default:
			}
		}
	}
	n.mu.Unlock()
}
