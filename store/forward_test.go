package store

import (
	"context"
	"errors"
	"strconv"
	"testing"
)

// between is a store that writes one value under the name between the
// first read and the first write, as another copy would.
type between struct {
	Store
	value []byte
	reads int
	done  bool
}

func (b *between) Read(ctx context.Context, name string) ([]byte, Mark, error) {
	b.reads++
	return b.Store.Read(ctx, name)
}

func (b *between) Write(ctx context.Context, name string, value []byte, how How) (bool, error) {
	if !b.done && b.value != nil {
		b.done = true
		if _, err := b.Store.Write(ctx, name, b.value, Overwrite); err != nil {
			return false, err
		}
	}
	return b.Store.Write(ctx, name, value, how)
}

// asFarAs says whether the number there is n or more.
func asFarAs(n int) func(there []byte) (bool, error) {
	return func(there []byte) (bool, error) {
		at, err := strconv.Atoi(string(there))
		return at >= n, err
	}
}

func TestWriteForward(t *testing.T) {
	cases := []struct {
		name         string
		there, lands string // what is there first, and what lands between the read and the write
		wrote, made  bool
		after        string
		reads        int
	}{
		{name: "nothing there", wrote: true, made: true, after: "2", reads: 1},
		{name: "as far on", there: "2", after: "2", reads: 1},
		{name: "further on", there: "3", after: "3", reads: 1},
		{name: "behind", there: "1", wrote: true, after: "2", reads: 1},
		{name: "further on lands", there: "1", lands: "3", after: "3", reads: 2},
		{name: "behind lands", lands: "1", wrote: true, after: "2", reads: 2},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := &between{Store: NewMemory().As(Party{Kind: Owner})}
			if c.there != "" {
				if _, err := s.Store.Write(ctx, "n", []byte(c.there), Overwrite); err != nil {
					t.Fatal(err)
				}
			}
			if c.lands != "" {
				s.value = []byte(c.lands)
			}
			wrote, made, err := WriteForward(ctx, s, "n", []byte("2"), asFarAs(2))
			if err != nil {
				t.Fatal(err)
			}
			if wrote != c.wrote || made != c.made {
				t.Errorf("wrote %v, made %v; want %v, %v", wrote, made, c.wrote, c.made)
			}
			if s.reads != c.reads {
				t.Errorf("read %d times; want %d", s.reads, c.reads)
			}
			after, _, err := s.Store.Read(ctx, "n")
			if err != nil || string(after) != c.after {
				t.Errorf("after: %q, %v; want %q", after, err, c.after)
			}
		})
	}
}

func TestWriteForwardGivesTheTestsError(t *testing.T) {
	s := NewMemory().As(Party{Kind: Owner})
	if _, err := s.Write(ctx, "n", []byte("not a number"), Overwrite); err != nil {
		t.Fatal(err)
	}
	_, _, err := WriteForward(ctx, s, "n", []byte("2"), asFarAs(2))
	var num *strconv.NumError
	if !errors.As(err, &num) {
		t.Fatalf("err %v; want the test's", err)
	}
}
