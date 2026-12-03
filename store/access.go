package store

import (
	"context"
	"fmt"
	"io"
	"strings"
)

// Kind is what a party is to the store.
type Kind int

const (
	// Nobody may read the layout's version and nothing else.
	Nobody Kind = iota
	Controller
	Runner
	Client
	// Viewer is a party given heads only.
	Viewer
	// Owner is whoever runs the store: no rule holds them.
	Owner
)

// A Party is one row of the table of who may read and write what.
// Controller is the controller whose area a runner, a client or a viewer
// works in.
type Party struct {
	Kind       Kind
	Name       string
	Controller string
}

// Access is one thing a party may do to a name: read, list, add, rewrite or
// delete.
type Access int

const (
	AccessRead Access = 1 << iota
	AccessList
	AccessAdd     // write only-if-new
	AccessRewrite // overwrite or write only-if-unchanged
	AccessDelete

	accessAll = AccessRead | AccessList | AccessAdd | AccessRewrite | AccessDelete
)

func (a Access) String() string {
	switch a {
	case AccessRead:
		return "read"
	case AccessList:
		return "list"
	case AccessAdd:
		return "add"
	case AccessRewrite:
		return "rewrite"
	case AccessDelete:
		return "delete"
	}
	return "access"
}

// A grant allows some kinds of access to the names a pattern matches. In a
// pattern "*" is any one part and a final "**" is any parts at all.
type grant struct {
	access  Access
	pattern string
}

// anyRun is any run's name in a pattern: a run's name is <client>/<id>.
const anyRun = "*/*"

// grants is the party's row of the table, as patterns: the layout's names
// with "*" and "**" in place of the parts a pattern leaves open. It is the
// one source for what the memory store enforces and what a bucket's policy
// says.
func (p Party) grants() []grant {
	c, n := p.Controller, p.Name
	version := grant{AccessRead, VersionName}
	switch p.Kind {
	case Owner:
		return []grant{{accessAll, "**"}}
	case Controller:
		return []grant{
			{AccessRead | AccessAdd, VersionName},
			{accessAll, n + "/**"},
			{AccessAdd, Message("*", n, "*")},
		}
	case Runner:
		return []grant{
			version,
			{AccessAdd, Message(c, n, "*")},
			{AccessAdd, Emits(c, anyRun) + "/**"},
			{AccessAdd | AccessRead, Blob(c, anyRun, "*")},
			{accessAll, Inbox(n) + "/**"},
			{accessAll, TakenList(n) + "/**"},
		}
	case Client:
		return []grant{
			version,
			{AccessAdd, Message(c, n, "*")},
			{AccessAdd, Upload(c, n, "*", "*")},
			{AccessAdd, Blob(c, n+"/*", "*")},
			{AccessRead | AccessList, Receipts(c, n) + "/**"},
			{AccessRead | AccessList, Running(c) + "/**"},
			{AccessRead | AccessList, Finished(c) + "/**"},
			{AccessRead | AccessList, Records(c) + "/**"},
		}
	case Viewer:
		return []grant{
			version,
			{AccessRead | AccessList, Running(c) + "/**"},
			{AccessRead | AccessList, Finished(c) + "/**"},
		}
	}
	return []grant{version}
}

// Allows says whether the party has the access to name. For AccessList, name is
// the path listed.
func (p Party) Allows(access Access, name string) bool {
	parts := strings.Split(name, "/")
	for _, g := range p.grants() {
		if g.access&access == 0 {
			continue
		}
		pattern := strings.Split(g.pattern, "/")
		if access == AccessList {
			if coversPath(pattern, parts) {
				return true
			}
		} else if matches(pattern, parts) {
			return true
		}
	}
	return false
}

// matches says whether the parts of a name fit a pattern.
func matches(pattern, parts []string) bool {
	for i, p := range pattern {
		if p == "**" {
			return true
		}
		if i >= len(parts) || (p != "*" && p != parts[i]) {
			return false
		}
	}
	return len(parts) == len(pattern)
}

// coversPath says whether every name under a path fits a pattern.
func coversPath(pattern, path []string) bool {
	for i, p := range pattern {
		if p == "**" {
			return true
		}
		if i >= len(path) || (p != "*" && p != path[i]) {
			return false
		}
	}
	return false
}

// check gives ErrRefused unless the party has the access to name.
func (p Party) check(access Access, name string) error {
	if p.Allows(access, name) {
		return nil
	}
	return fmt.Errorf("%w to %s %s", ErrRefused, access, name)
}

// accessOf is the access a write or delete in the way how needs.
func accessOf(how How, deleting bool) Access {
	switch {
	case deleting:
		return AccessDelete
	case how.kind == onlyIfNew:
		return AccessAdd
	}
	return AccessRewrite
}

// held is a store opened as a party: every call is held to that party's row
// of the table before the store sees it. It is the one place the table is
// enforced by Corbie itself: for a memory store, and for a directory served to
// other computers.
type held struct {
	s Store
	p Party
}

func (h held) Read(ctx context.Context, name string) ([]byte, Mark, error) {
	if err := checkName(name); err != nil {
		return nil, None, err
	}
	// A name the party may not read holds nothing, as far as it can tell.
	if !h.p.Allows(AccessRead, name) {
		return nil, None, nil
	}
	return h.s.Read(ctx, name)
}

func (h held) ReadPart(ctx context.Context, name string, from, length int64) ([]byte, error) {
	if err := checkName(name); err != nil {
		return nil, err
	}
	if !h.p.Allows(AccessRead, name) {
		return nil, nil
	}
	return h.s.ReadPart(ctx, name, from, length)
}

func (h held) Write(ctx context.Context, name string, value io.Reader, how How) (bool, error) {
	if err := h.may(accessOf(how, false), name); err != nil {
		return false, err
	}
	return h.s.Write(ctx, name, value, how)
}

func (h held) Copy(ctx context.Context, from, to string) (bool, error) {
	if err := checkName(from); err != nil {
		return false, err
	}
	if err := h.may(AccessAdd, to); err != nil {
		return false, err
	}
	if !h.p.Allows(AccessRead, from) {
		return false, notThere(from)
	}
	return h.s.Copy(ctx, from, to)
}

func (h held) Delete(ctx context.Context, name string, how How) (bool, error) {
	if err := h.may(AccessDelete, name); err != nil {
		return false, err
	}
	return h.s.Delete(ctx, name, how)
}

func (h held) List(ctx context.Context, under string, most int) ([]Listed, error) {
	if err := checkUnder(under); err != nil {
		return nil, err
	}
	if err := h.p.check(AccessList, under); err != nil {
		return nil, err
	}
	return h.s.List(ctx, under, most)
}

// may says whether the party has the access to name, a name no store takes
// being said to be that first.
func (h held) may(access Access, name string) error {
	if err := checkName(name); err != nil {
		return err
	}
	return h.p.check(access, name)
}

// picking is a store that says a name was written only where a caller
// picks the name.
type picking interface {
	noticeIf(under string, picks func(name string) bool) (<-chan struct{}, func())
}

// Notice says that something the party may read was written under a path,
// and not what: a party learns no name by it, and nothing of a name it may
// not read. The memory store picks no names and says so for every name:
// its parties are in one process, and one that waits there is woken by a
// name it may list and not read.
func (h held) Notice(under string) (<-chan struct{}, func()) {
	if s, ok := h.s.(picking); ok {
		return s.noticeIf(under, func(name string) bool { return h.p.Allows(AccessRead, name) })
	}
	return h.s.Notice(under)
}
