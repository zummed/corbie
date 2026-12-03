package store

import (
	"bytes"
	"context"
	"io"
	"slices"
	"strings"
	"sync"
)

// Memory is a store held in memory, for `corbie test` and Corbie's own
// tests. Each party opens it with As and is held to its row of the table,
// as a bucket would hold it.
type Memory struct {
	mu     sync.Mutex
	values map[string][]byte
	notices

	// Note, when set, is told of everything done to the store. What a party
	// was refused was not done, and is not told.
	Note func(Noted)
}

// A Noted is one thing a party did to a memory store.
type Noted struct {
	Party  Party
	Access Access
	Name   string
	How    How
	Value  []byte // what was written, or read
	Done   bool   // false for "not there", "already there" or "changed"
}

// NewMemory makes an empty memory store.
func NewMemory() *Memory {
	return &Memory{values: map[string][]byte{}}
}

// As opens the store as a party, held to its row of the table.
func (m *Memory) As(p Party) Store { return held{memoryAs{m, p}, p} }

// memoryAs is the memory store as one party uses it: what is done is noted
// as that party's. It holds the party to nothing, which is As's to do.
type memoryAs struct {
	m *Memory
	p Party
}

func (m *Memory) note(n Noted) {
	if m.Note != nil {
		m.Note(n)
	}
}

func (s memoryAs) Read(ctx context.Context, name string) ([]byte, Mark, error) {
	if err := ctx.Err(); err != nil {
		return nil, None, err
	}
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	value, ok := s.m.values[name]
	s.m.note(Noted{Party: s.p, Access: AccessRead, Name: name, Value: value, Done: ok})
	if !ok {
		return nil, None, nil
	}
	return slices.Clone(value), markOf(value), nil
}

func (s memoryAs) ReadPart(ctx context.Context, name string, from, length int64) ([]byte, error) {
	value, mark, err := s.Read(ctx, name)
	if err != nil || mark == None || from >= int64(len(value)) {
		return nil, err
	}
	return value[from:min(from+length, int64(len(value)))], nil
}

func (s memoryAs) Write(ctx context.Context, name string, r io.Reader, how How) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	value, err := io.ReadAll(r)
	if err != nil {
		return false, err
	}
	access := accessOf(how, false)
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	old, there := s.m.values[name]
	done := true
	switch how.kind {
	case onlyIfNew:
		done = !there
	case onlyIfUnchanged:
		done = there && markOf(old) == how.mark
	}
	if done {
		s.m.values[name] = slices.Clone(value)
		s.m.wrote(name)
	}
	s.m.note(Noted{Party: s.p, Access: access, Name: name, How: how, Value: value, Done: done})
	return done, nil
}

func (s memoryAs) Copy(ctx context.Context, from, to string) (bool, error) {
	value, mark, err := s.Read(ctx, from)
	if err != nil {
		return false, err
	}
	if mark == None {
		return false, notThere(from)
	}
	return s.Write(ctx, to, bytes.NewReader(value), OnlyIfNew)
}

func (s memoryAs) Delete(ctx context.Context, name string, how How) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	old, there := s.m.values[name]
	done := true
	if how.kind == onlyIfUnchanged {
		done = there && markOf(old) == how.mark
	}
	if done && there {
		delete(s.m.values, name)
		s.m.wrote(name)
	}
	s.m.note(Noted{Party: s.p, Access: AccessDelete, Name: name, How: how, Done: done})
	return done, nil
}

func (s memoryAs) List(ctx context.Context, under string, most int) ([]Listed, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	var listed []Listed
	for name, value := range s.m.values {
		if within(name, under) {
			listed = append(listed, Listed{name, markOf(value)})
		}
	}
	slices.SortFunc(listed, func(a, b Listed) int { return strings.Compare(a.Name, b.Name) })
	s.m.note(Noted{Party: s.p, Access: AccessList, Name: under, Done: true})
	if first := wanted(most); first > 0 {
		listed = listed[:min(len(listed), first)]
	}
	return listed, nil
}

func (s memoryAs) Notice(under string) (<-chan struct{}, func()) {
	return s.m.notice(under)
}
