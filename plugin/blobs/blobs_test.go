package blobs

import (
	"context"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/zummed/corbie/blob"
	"github.com/zummed/corbie/permission"
	"github.com/zummed/corbie/plugin"
)

// kept is a job's channel that holds one blob as the store would, and
// counts what is fetched of it.
type kept struct {
	contents string
	fetched  int
}

func (k *kept) ReadBlob(ref blob.Ref, from, length int64) ([]byte, error) {
	part := k.contents[from:min(from+length, int64(len(k.contents)))]
	k.fetched += len(part)
	return []byte(part), nil
}
func (*kept) Emit(string, any) error                               { return nil }
func (*kept) Variable(string) (string, bool, error)                { return "", false, nil }
func (*kept) WriteBlob(string, int64, io.Reader) (blob.Ref, error) { return blob.Ref{}, nil }
func (*kept) Define(string, map[string]string) (blob.Ref, error)   { return blob.Ref{}, nil }
func (*kept) Tree(string) (string, []string, error)                { return "", nil, nil }
func (*kept) TreeFile(string, string) ([]byte, error)              { return nil, nil }
func (*kept) ChangeTree(string, map[string][]byte, bool) ([]string, error) {
	return nil, nil
}

func newJob(channel plugin.Channel) *plugin.Job {
	return &plugin.Job{Context: context.Background(), Channel: channel,
		Perms: &permission.Set{Layers: []permission.Layer{{Name: "test"}}}}
}

// walk gives the items of contents of a type, from an item and no more
// than a count of them, each as text.
func walk(t *testing.T, typ, contents string, opt plugin.Options) ([]string, error) {
	t.Helper()
	module, _ := plugin.Find("blobs")
	job := newJob(nil)
	walked, err := module.Calls["items"].Scripted(job, "blobs", "items", plugin.NewBlob(typ, []byte(contents)), opt)
	if err != nil {
		return nil, err
	}
	var items []string
	for {
		step, err := walked.(*plugin.Object).Calls["next"].Do(job, nil, nil)
		if err != nil {
			return items, err
		}
		if step.(map[string]any)["done"] == true {
			return items, nil
		}
		items = append(items, fmt.Sprint(step.(map[string]any)["value"]))
	}
}

// What a blob's items are depends on its type: the lines of a text, the
// rows of a table, the entries of a list.
func TestItemsOfEachType(t *testing.T) {
	for _, c := range []struct{ typ, contents, want string }{
		{"text/plain", "one\r\ntwo\n\nfour", "one|two||four"},
		{"text/plain", "\xEF\xBB\xBFone\ntwo\n", "one|two"},
		{"text/plain", "", ""},
		{"text/csv", "name,n\na,1\n\"b, c\",2\n", "map[name:a n:1]|map[name:b, c n:2]"},
		{"text/csv", "name,n\n", ""},
		{"text/tab-separated-values", "name\tn\na\t1\n", "map[name:a n:1]"},
		// A type is its media type, whatever its case and parameters.
		{"Text/CSV; charset=utf-8", "name\n\"a\"\n", "map[name:a]"},
		{"application/json", `[1, "two", {"three": 3}, [4]]`, "1|two|map[three:3]|[4]"},
		{"application/json", `[]`, ""},
		{"application/json", `{"only": "one"}`, "map[only:one]"},
		{"application/jsonl", "{\"a\":1}\n\n{\"a\":2}\n", "map[a:1]|map[a:2]"},
		// A map's keys are in the order they were written.
		{"application/json", `[{"b": 1, "a": {"z": 2, "y": 3}}]`, "map[b:1 a:map[z:2 y:3]]"},
		{"application/jsonl", "{\"b\":1,\"a\":2}\n", "map[b:1 a:2]"},
	} {
		got, err := walk(t, c.typ, c.contents, nil)
		if err != nil || strings.Join(got, "|") != c.want {
			t.Fatalf("%s %q gave %q, %v; want %q", c.typ, c.contents, strings.Join(got, "|"), err, c.want)
		}
	}
	// A part of them, by where it starts and how many.
	if got, _ := walk(t, "text/plain", "a\nb\nc\nd\ne\n", plugin.Options{"from": 1.0, "count": 2.0}); strings.Join(got, "|") != "b|c" {
		t.Fatalf("two items from the second gave %q", got)
	}
	if got, _ := walk(t, "text/plain", "a\nb\n", plugin.Options{"from": 5.0}); len(got) != 0 {
		t.Fatalf("items from past the end gave %q", got)
	}
	// A type that is not text, a table or a list has none, and says so.
	if _, err := walk(t, "image/png", "\x89PNG", nil); err == nil || !strings.Contains(err.Error(), "has no items") {
		t.Fatalf("an image's items gave %v", err)
	}
	if _, err := walk(t, "application/json", `[1, 2`, nil); err == nil || !strings.Contains(err.Error(), "not JSON") {
		t.Fatalf("a list cut short gave %v", err)
	}
}

func Test_blob_table_row_of_wrong_length_fails(t *testing.T) {
	for _, table := range []string{"name,n\na,1\nb\n", "name,n\na,1\nb,2,3\n"} {
		got, err := walk(t, "text/csv", table, nil)
		if err == nil || !strings.Contains(err.Error(), "the table cannot be read") || len(got) != 1 {
			t.Fatalf("%q gave %q, %v", table, got, err)
		}
	}
}

// A large blob's items are walked while only a part of it is held: what
// was fetched follows how far the walk has got, and counting is one pass.
func TestItemsAreWalkedAPartAtATime(t *testing.T) {
	var table strings.Builder
	table.WriteString("n,word\n")
	for i := range 1_500_000 {
		fmt.Fprintf(&table, "%d,word-%d\n", i, i)
	}
	store := &kept{contents: table.String()}
	size := len(store.contents)
	job := newJob(store)
	module, _ := plugin.Find("blobs")
	large := plugin.StoredBlob(blob.Ref{Type: "text/csv", Size: int64(size)})

	walked, err := module.Calls["items"].Scripted(job, "blobs", "items", large, plugin.Options{"count": 3.0})
	if err != nil {
		t.Fatal(err)
	}
	for range 4 {
		if _, err := walked.(*plugin.Object).Calls["next"].Do(job, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	if store.fetched >= size/2 {
		t.Fatalf("three items of a blob of %d bytes were read by fetching %d", size, store.fetched)
	}
	store.fetched = 0
	n, err := module.Calls["count"].Scripted(job, "blobs", "count", large, nil)
	if err != nil || n != 1_500_000.0 || store.fetched != size {
		t.Fatalf("counting gave %v, %v, having fetched %d of %d bytes", n, err, store.fetched, size)
	}
}

// One item may be no larger than the part that is held while a blob is
// walked: a larger one fails the walk, saying so, and is not held.
func Test_blob_item_too_large_fails_the_walk(t *testing.T) {
	long := "first\n" + strings.Repeat("x", maxItem+(1<<20)) + "\nlast\n"
	got, err := walk(t, "text/plain", long, nil)
	if err == nil || !strings.Contains(err.Error(), "too large to be an item") || len(got) != 1 {
		t.Fatalf("a line of five megabytes gave %d items, %v", len(got), err)
	}
	got, err = walk(t, "application/json", `["first", "`+strings.Repeat("x", maxItem+(1<<20))+`"]`, nil)
	if err == nil || !strings.Contains(err.Error(), "too large to be an item") || len(got) != 1 {
		t.Fatalf("an entry of five megabytes gave %d items, %v", len(got), err)
	}
}

func TestMakeWritesDataThatIsNotTextAsJSON(t *testing.T) {
	job := newJob(&kept{})
	module, _ := plugin.Find("blobs")
	for _, c := range []struct {
		value      any
		data, kind string
	}{{"hi", "hi", "text/plain"}, {nil, "null", "application/json"}, {[]any{1.0}, "[1]", "application/json"}} {
		made, err := module.Calls["make"].Scripted(job, "blobs", "make", c.value, nil)
		if err != nil {
			t.Fatal(err)
		}
		b := made.(*plugin.Blob)
		if data, err := b.All(job); err != nil || string(data) != c.data || b.Type != c.kind {
			t.Errorf("blobs.make(%#v) is %s of type %s, %v", c.value, data, b.Type, err)
		}
	}
}

// A read is held whole only up to 64 MiB, and that size is of the part
// read; a part read as a blob may be any size.
func TestReadHoldsOnlyThePartRead(t *testing.T) {
	const size = 70_000_000
	store := &kept{contents: strings.Repeat("x", size)}
	job := newJob(store)
	job.Scratch = t.TempDir()
	t.Cleanup(job.End)
	module, _ := plugin.Find("blobs")
	large := plugin.StoredBlob(blob.Ref{Type: "text/plain", Size: size})
	read := func(opt plugin.Options) (any, error) {
		return module.Calls["read"].Scripted(job, "blobs", "read", large, opt)
	}
	if got, err := read(plugin.Options{"from": float64(size - 10)}); err != nil || got != "xxxxxxxxxx" {
		t.Errorf("the last ten bytes are %v, %v", got, err)
	}
	// Only the part read is fetched.
	if got, err := read(plugin.Options{"from": 5.0, "length": 10.0}); err != nil || got != "xxxxxxxxxx" || store.fetched != 20 {
		t.Errorf("ten bytes are %v, %v, and %d bytes were fetched for two reads of ten", got, err, store.fetched)
	}
	got, err := read(plugin.Options{"as": "blob", "from": 1.0, "length": float64(size - 1)})
	if err != nil || got.(*plugin.Blob).Size != size-1 {
		t.Errorf("all but the first byte, as a blob, is %v, %v", got, err)
	}
	if _, err := read(nil); err == nil || err.(*plugin.Error).Code != plugin.BadInput {
		t.Errorf("the whole blob, held whole, gave %v", err)
	}
	if _, err := read(plugin.Options{"from": -1.0}); err == nil {
		t.Error("a part from -1 was read")
	}
}

// blobs.make gives a blob another type and reads nothing of it, whatever
// its size.
func TestMakeGivesABlobAnotherTypeWithoutReadingIt(t *testing.T) {
	store := &kept{contents: "a\nb\n"}
	job := newJob(store)
	module, _ := plugin.Find("blobs")
	large := plugin.StoredBlob(blob.Ref{At: "x", Type: "application/octet-stream", Size: plugin.MaxWhole + 1, Key: "k"})
	made, err := module.Calls["make"].Scripted(job, "blobs", "make", large, plugin.Options{"type": "Text/Plain; charset=utf-8"})
	if err != nil {
		t.Fatal(err)
	}
	b := made.(*plugin.Blob)
	if b.Type != "text/plain" || b.Size != large.Size || b.Ref.At != "x" || b.Ref.Type != "text/plain" || store.fetched != 0 || large.Type != "application/octet-stream" {
		t.Fatalf("the blob is %+v with reference %+v, and %d bytes were fetched", b, b.Ref, store.fetched)
	}
}
