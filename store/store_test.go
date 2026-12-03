package store

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"
)

var ctx = context.Background()

// kinds gives a fresh store of each kind that needs nothing outside the
// test. The bucket is a stand-in in this process, and its key is in the
// environment as a party's would be. The served directory is served in this
// process and opened as its owner.
func kinds(t *testing.T) map[string]Store {
	directory, err := Open(t.TempDir(), Proof{})
	if err != nil {
		t.Fatal(err)
	}
	memory, err := Open("memory:", Proof{})
	if err != nil {
		t.Fatal(err)
	}
	fake := newFakeS3(t)
	key := fake.newKey(Party{Kind: Owner})
	t.Setenv("AWS_ACCESS_KEY_ID", key.id)
	t.Setenv("AWS_SECRET_ACCESS_KEY", key.secret)
	t.Setenv("AWS_SESSION_TOKEN", "")
	inBucket, err := Open(fake.address(), Proof{})
	if err != nil {
		t.Fatal(err)
	}
	// Values from a few kilobytes on go in parts, as the largest do.
	inBucket.(*bucket).part = 64 << 10
	served := newServedDirectory(t).as(Party{Kind: Owner, Name: "owner"})
	return map[string]Store{"directory": directory, "memory": memory, "bucket": inBucket, "served": served}
}

func must[T any](t *testing.T) func(T, error) T {
	return func(v T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

func read(t *testing.T, s Store, name string) (string, Mark) {
	t.Helper()
	value, mark, err := s.Read(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	return string(value), mark
}

// TestNamedValues is the one set of checks every kind of store passes.
func TestNamedValues(t *testing.T) {
	for kind, s := range kinds(t) {
		t.Run(kind, func(t *testing.T) { checkNamedValues(t, s) })
	}
}

func checkNamedValues(t *testing.T, s Store) {
	ok := must[bool](t)

	// A name never written is not there.
	if _, mark := read(t, s, "a/never"); mark != None {
		t.Fatal("a name never written is there")
	}

	// Overwrite writes whatever is there.
	ok(s.Write(ctx, "a/x", strings.NewReader("one"), Overwrite))
	ok(s.Write(ctx, "a/x", strings.NewReader("two"), Overwrite))
	if v, _ := read(t, s, "a/x"); v != "two" {
		t.Fatalf("overwrite left %q", v)
	}

	// Only-if-new leaves what is there and says so.
	if !ok(s.Write(ctx, "a/new", strings.NewReader("first"), OnlyIfNew)) {
		t.Fatal("only-if-new on a free name did not write")
	}
	if ok(s.Write(ctx, "a/new", strings.NewReader("second"), OnlyIfNew)) {
		t.Fatal("only-if-new wrote over a value")
	}
	if v, _ := read(t, s, "a/new"); v != "first" {
		t.Fatalf("only-if-new left %q", v)
	}

	// Only-if-unchanged: of two writers that read one value, one writes.
	_, mark := read(t, s, "a/x")
	if !ok(s.Write(ctx, "a/x", strings.NewReader("three"), OnlyIfUnchanged(mark))) {
		t.Fatal("only-if-unchanged did not write an unchanged value")
	}
	if ok(s.Write(ctx, "a/x", strings.NewReader("four"), OnlyIfUnchanged(mark))) {
		t.Fatal("only-if-unchanged wrote over a changed value")
	}
	if v, _ := read(t, s, "a/x"); v != "three" {
		t.Fatalf("only-if-unchanged left %q", v)
	}
	// A writer whose value was deleted after it read is told "changed".
	_, mark = read(t, s, "a/x")
	ok(s.Delete(ctx, "a/x", Overwrite))
	if ok(s.Write(ctx, "a/x", strings.NewReader("five"), OnlyIfUnchanged(mark))) {
		t.Fatal("only-if-unchanged wrote a deleted value back")
	}

	// Deleting: outright, twice, and only-if-unchanged.
	if _, mark := read(t, s, "a/x"); mark != None {
		t.Fatal("a deleted name is there")
	}
	if !ok(s.Delete(ctx, "a/x", Overwrite)) {
		t.Fatal("deleting nothing is not done")
	}
	ok(s.Write(ctx, "a/y", strings.NewReader("old"), Overwrite))
	_, mark = read(t, s, "a/y")
	ok(s.Write(ctx, "a/y", strings.NewReader("newer"), Overwrite))
	if ok(s.Delete(ctx, "a/y", OnlyIfUnchanged(mark))) {
		t.Fatal("deleted a changed value only-if-unchanged")
	}
	if v, mark := read(t, s, "a/y"); v != "newer" {
		t.Fatalf("the newer value is %q", v)
	} else if !ok(s.Delete(ctx, "a/y", OnlyIfUnchanged(mark))) {
		t.Fatal("did not delete an unchanged value")
	}

	// Listing: every name under a path, in order, and nothing else.
	for _, name := range []string{"p/b", "q/a", "p/c/d", "p/a", "pp/a"} {
		ok(s.Write(ctx, name, strings.NewReader(name), OnlyIfNew))
	}
	names := must[[]string](t)(Names(s.List(ctx, "p", 0)))
	if want := []string{"p/a", "p/b", "p/c/d"}; !slices.Equal(names, want) {
		t.Fatalf("listing gave %v, want %v", names, want)
	}
	// Each name is listed with the mark a read of it gives, which an
	// only-if-unchanged write takes, and which is another once the value is
	// rewritten.
	listed := must[[]Listed](t)(s.List(ctx, "p", 0))
	for _, l := range listed {
		if _, mark := read(t, s, l.Name); l.Mark != mark {
			t.Fatalf("%s is listed with the mark %q and read with %q", l.Name, l.Mark, mark)
		}
	}
	if first := must[[]Listed](t)(s.List(ctx, "p", 1)); len(first) != 1 || first[0] != listed[0] {
		t.Fatalf("the first under p is %v, and the listing gave %v", first, listed[0])
	}
	if !ok(s.Write(ctx, "p/a", strings.NewReader("p/a again"), OnlyIfUnchanged(listed[0].Mark))) {
		t.Fatal("only-if-unchanged with the mark a listing gave did not write")
	}
	again := must[[]Listed](t)(s.List(ctx, "p", 0))
	if _, mark := read(t, s, "p/a"); again[0].Mark != mark || mark == listed[0].Mark || !slices.Equal(again[1:], listed[1:]) {
		t.Fatalf("with p/a rewritten the listing gave %v, and before %v", again, listed)
	}
	// The first names under a path, in order, and no more than asked for.
	for _, name := range []string{"w/20261010T120000.000Z/c/i/a", "w/20261010T110000.000Z/c/i/b", "w/20261010T110000.000Z/c/i/a", "w/20261011T090000.000Z/c/i/a"} {
		ok(s.Write(ctx, name, strings.NewReader("\n"), OnlyIfNew))
	}
	if got := must[[]string](t)(Names(s.List(ctx, "w", 2))); !slices.Equal(got, []string{"w/20261010T110000.000Z/c/i/a", "w/20261010T110000.000Z/c/i/b"}) {
		t.Fatalf("the first two names are %v", got)
	}
	if got := must[[]string](t)(Names(s.List(ctx, "w", 100))); len(got) != 4 || !slices.IsSorted(got) {
		t.Fatalf("the first hundred names are %v", got)
	}
	if got := must[[]string](t)(Names(s.List(ctx, "nothing/here", 5))); len(got) != 0 {
		t.Fatalf("the first names of an empty path are %v", got)
	}
	if names := must[[]string](t)(Names(s.List(ctx, "nothing/here", 0))); len(names) != 0 {
		t.Fatalf("listing an empty path gave %v", names)
	}

	// A value longer than a store writes at once, in each way of writing.
	big := bytes.Repeat([]byte("0123456789"), 30000)
	other := bytes.Repeat([]byte("9876543210"), 30000)
	if !ok(s.Write(ctx, "b/big", bytes.NewReader(big), OnlyIfNew)) {
		t.Fatal("a long value was not written only-if-new")
	}
	if ok(s.Write(ctx, "b/big", bytes.NewReader(other), OnlyIfNew)) {
		t.Fatal("a long value replaced one only-if-new")
	}
	_, mark = read(t, s, "b/big")
	if !ok(s.Write(ctx, "b/big", bytes.NewReader(other), OnlyIfUnchanged(mark))) {
		t.Fatal("a long value did not replace an unchanged one")
	}
	if ok(s.Write(ctx, "b/big", bytes.NewReader(big), OnlyIfUnchanged(mark))) {
		t.Fatal("a long value replaced a changed one")
	}
	if v, _ := read(t, s, "b/big"); v != string(other) {
		t.Fatal("only-if-unchanged left another long value")
	}
	ok(s.Write(ctx, "b/big", bytes.NewReader(big), Overwrite))
	if v, _ := read(t, s, "b/big"); v != string(big) {
		t.Fatal("an overwrite left another long value")
	}

	// A part of a value, and a copy.
	part := must[[]byte](t)(s.ReadPart(ctx, "b/big", 15, 10))
	if string(part) != "5678901234" {
		t.Fatalf("a part read %q", part)
	}
	if part := must[[]byte](t)(s.ReadPart(ctx, "b/big", 299995, 10)); string(part) != "56789" {
		t.Fatalf("a part at the end read %q", part)
	}
	for _, from := range []int64{300000, 600000} {
		if part := must[[]byte](t)(s.ReadPart(ctx, "b/big", from, 10)); len(part) != 0 {
			t.Fatalf("a part past the end read %q", part)
		}
	}
	if part := must[[]byte](t)(s.ReadPart(ctx, "b/none", 0, 10)); part != nil {
		t.Fatalf("a part of nothing read %q", part)
	}
	if !ok(s.Copy(ctx, "b/big", "c/copy")) || ok(s.Copy(ctx, "b/big", "c/copy")) {
		t.Fatal("a copy is made once, only-if-new")
	}
	ok(s.Delete(ctx, "b/big", Overwrite))
	if v, _ := read(t, s, "c/copy"); v != string(big) {
		t.Fatal("a copy did not outlive its original")
	}
	if _, err := s.Copy(ctx, "b/none", "c/other"); err == nil {
		t.Fatal("a copy of nothing was made")
	}
}

// Two writers race for one name only-if-new: exactly one writes.
func TestOnlyIfNewRace(t *testing.T) {
	for kind, s := range kinds(t) {
		t.Run(kind, func(t *testing.T) {
			var wg sync.WaitGroup
			wins := make(chan int, 20)
			for i := range 20 {
				wg.Go(func() {
					done, err := s.Write(ctx, "race/name", bytes.NewReader(fmt.Append(nil, i)), OnlyIfNew)
					if err != nil {
						t.Error(err)
					}
					if done {
						wins <- i
					}
				})
			}
			wg.Wait()
			close(wins)
			var won []int
			for i := range wins {
				won = append(won, i)
			}
			if len(won) != 1 {
				t.Fatalf("%d writers wrote", len(won))
			}
			if v, _ := read(t, s, "race/name"); v != fmt.Sprint(won[0]) {
				t.Fatalf("the name holds %q, the winner wrote %d", v, won[0])
			}
		})
	}
}

// Many writers add one to a number only-if-unchanged: none is lost.
func TestOnlyIfUnchangedRace(t *testing.T) {
	for kind, s := range kinds(t) {
		t.Run(kind, func(t *testing.T) {
			must[bool](t)(s.Write(ctx, "n/count", strings.NewReader("0"), OnlyIfNew))
			var wg sync.WaitGroup
			for range 8 {
				wg.Go(func() {
					for range 25 {
						for {
							value, mark, err := s.Read(ctx, "n/count")
							if err != nil {
								t.Error(err)
								return
							}
							var n int
							if _, err := fmt.Sscan(string(value), &n); err != nil {
								t.Error(err)
							}
							done, err := s.Write(ctx, "n/count", bytes.NewReader(fmt.Append(nil, n+1)), OnlyIfUnchanged(mark))
							if err != nil {
								t.Error(err)
								return
							}
							if done {
								break
							}
						}
					}
				})
			}
			wg.Wait()
			if v, _ := read(t, s, "n/count"); v != "200" {
				t.Fatalf("the count is %s, want 200", v)
			}
		})
	}
}

func Test_store_name_part_cannot_leave_its_place(t *testing.T) {
	for kind, s := range kinds(t) {
		t.Run(kind, func(t *testing.T) {
			for _, name := range []string{"", "a//b", "a/../b", "../x", "a/.", "/a", "a/", "a/.hidden", "a/b\nc"} {
				if _, err := s.Write(ctx, name, strings.NewReader("x"), Overwrite); !errors.Is(err, ErrName) {
					t.Errorf("write %q: %v", name, err)
				}
				if _, _, err := s.Read(ctx, name); !errors.Is(err, ErrName) {
					t.Errorf("read %q: %v", name, err)
				}
				if _, err := s.Delete(ctx, name, Overwrite); !errors.Is(err, ErrName) {
					t.Errorf("delete %q: %v", name, err)
				}
			}
			if _, err := Names(s.List(ctx, "a/../..", 0)); !errors.Is(err, ErrName) {
				t.Errorf("list: %v", err)
			}
		})
	}
	for _, part := range []string{"", ".", "..", "a/b", ".x", "a\nb", "a\tb", "a\x00b"} {
		if CheckPart(part) == nil {
			t.Errorf("part %q passed", part)
		}
	}
}

func TestNotice(t *testing.T) {
	for kind, s := range kinds(t) {
		t.Run(kind, func(t *testing.T) {
			in, stop := s.Notice("ctl/inbox")
			defer stop()
			other, stopOther := s.Notice("ctl/running")
			defer stopOther()
			// A served directory tells over the
			// wire: the asking has to reach the server before the write, and
			// the telling takes a moment. How long either takes is the
			// computer's own, so there a write is made again until one is
			// told of.
			var wait time.Duration
			writes := 1
			if kind == "served" {
				wait = 300 * time.Millisecond
				writes = 20
				time.Sleep(wait)
			}
			got := func(ch <-chan struct{}) bool {
				select {
				case <-ch:
					return true
				case <-time.After(wait):
				}
				select {
				case <-ch:
					return true
				default:
					return false
				}
			}
			told := false
			for i := 0; i < writes && !told; i++ {
				must[bool](t)(s.Write(ctx, fmt.Sprintf("ctl/inbox/c1/m%d", i), strings.NewReader("x"), OnlyIfNew))
				told = got(in)
			}
			if !told {
				t.Fatal("a write under the path gave no notice")
			}
			if got(other) {
				t.Fatal("a write elsewhere gave notice")
			}
		})
	}
}

func TestVersion(t *testing.T) {
	for kind, s := range kinds(t) {
		t.Run(kind, func(t *testing.T) {
			if err := Check(ctx, s); err == nil {
				t.Fatal("a store with no version passed")
			}
			if err := SetUp(ctx, s); err != nil {
				t.Fatal(err)
			}
			if err := SetUp(ctx, s); err != nil {
				t.Fatal("setting up twice:", err)
			}
			must[bool](t)(s.Write(ctx, VersionName, strings.NewReader("1\n"), Overwrite))
			if err := Check(ctx, s); err == nil || !strings.Contains(err.Error(), "does not know") || !strings.Contains(err.Error(), "older Corbie") {
				t.Fatalf("an older version: %v", err)
			}
			must[bool](t)(s.Write(ctx, VersionName, strings.NewReader("999\n"), Overwrite))
			if err := Check(ctx, s); err == nil || !strings.Contains(err.Error(), "does not know") {
				t.Fatalf("an unknown version: %v", err)
			}
		})
	}
}

// A long value is written as it is read, in each way of writing: a bucket
// and a served directory hold its first bytes before its last are read.
func TestLongValueIsWrittenAsItIsRead(t *testing.T) {
	const size = 48 << 20
	f := newFakeS3(t)
	bucket := f.open(owner)
	bucket.part = 1 << 20
	sd := newServedDirectory(t)
	arrived := map[string]func() int64{
		// The parts of an upload under way.
		"bucket": func() (n int64) {
			f.set(func() {
				for _, up := range f.uploads {
					for _, part := range up.parts {
						n += int64(len(part))
					}
				}
			})
			return n
		},
		// The temporary file the value goes into on the serving computer.
		"served": func() (n int64) {
			tmps, _ := filepath.Glob(filepath.Join(sd.directory.(*directory).root, "l", tmpPrefix+"*"))
			for _, tmp := range tmps {
				if info, err := os.Stat(tmp); err == nil {
					n += info.Size()
				}
			}
			return n
		},
	}
	for kind, s := range map[string]Store{"bucket": bucket, "served": sd.as(Party{Kind: Owner, Name: "owner"})} {
		t.Run(kind, func(t *testing.T) {
			for i, how := range []How{OnlyIfNew, OnlyIfUnchanged(None), Overwrite} {
				if how.kind == onlyIfUnchanged {
					how = OnlyIfUnchanged(must[[]Listed](t)(s.List(ctx, "l", 1))[0].Mark)
				}
				seen := int64(-1)
				value := &halfway{r: io.LimitReader(repeating('a'+byte(i)), size), at: size / 2,
					then: func() { seen = arrived[kind]() }}
				if done, err := s.Write(ctx, "l/long", value, how); !done || err != nil {
					t.Fatalf("%s: %v %v", how, done, err)
				}
				if seen <= 0 {
					t.Errorf("%s: half the value was read and none of it had arrived", how)
				}
				if end := must[[]byte](t)(s.ReadPart(ctx, "l/long", size-3, 10)); string(end) != strings.Repeat(string(rune('a'+i)), 3) {
					t.Errorf("%s: the value ends %q", how, end)
				}
			}
		})
	}
}

// A value cut off before its end is not written: the write fails, and the
// name holds what it held before.
func TestValueCutOffIsNotWritten(t *testing.T) {
	for kind, s := range kinds(t) {
		t.Run(kind, func(t *testing.T) {
			must[bool](t)(s.Write(ctx, "l/cut", strings.NewReader("before"), Overwrite))
			cut := io.MultiReader(io.LimitReader(repeating('a'), 2*piece+10), iotest.ErrReader(io.ErrUnexpectedEOF))
			if done, err := s.Write(ctx, "l/cut", cut, Overwrite); done || err == nil {
				t.Fatalf("a value cut off was written: %v, %v", done, err)
			}
			// A served directory's server ends the write after its party
			// has its answer: what it does is in its own test.
			if kind == "served" {
				return
			}
			if v, _, err := s.Read(ctx, "l/cut"); err != nil || string(v) != "before" {
				t.Errorf("after a value cut off the name holds %d bytes: %v", len(v), err)
			}
		})
	}
}

// repeating gives one byte without end.
type repeating byte

func (r repeating) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = byte(r)
	}
	return len(p), nil
}

// halfway reads r, and calls then once at bytes have been read.
type halfway struct {
	r     io.Reader
	given int64
	at    int64
	then  func()
}

func (h *halfway) Read(p []byte) (int, error) {
	n, err := h.r.Read(p)
	if h.given += int64(n); h.given >= h.at && h.then != nil {
		h.then()
		h.then = nil
	}
	return n, err
}
