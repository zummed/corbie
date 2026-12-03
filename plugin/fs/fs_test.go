package fs

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/zummed/corbie/plugin"
	"github.com/zummed/corbie/plugin/plugintest"
)

func Test_blob_large_never_held_whole(t *testing.T) {
	const size = 90 << 20
	job := plugintest.Job(t, "disk")
	store := job.Channel.(*plugintest.Channel)
	large := store.Hold("application/octet-stream", make([]byte, size))
	module, _ := plugin.Find("fs")

	// A blob larger than is ever held whole goes into a file a part at a
	// time: in a bucket, a few requests, and never one for all of it.
	if _, err := module.Calls["write"].Scripted(job, "fs", "write", "in.bin", plugin.Options{"blob": large}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(job.Scratch, "in.bin"))
	if err != nil || info.Size() != size {
		t.Fatalf("the file is %v, %v", info, err)
	}
	if fetches, _, largest := store.Fetched(); largest > 8<<20 || fetches > 40 {
		t.Fatalf("ninety megabytes were fetched in %d parts, the largest of %d bytes", fetches, largest)
	}
	// Read whole, to be handed to the script, it is refused.
	if _, err := large.All(job); err == nil {
		t.Fatal("a blob too large to hold was read whole")
	}
	// And the file, as a blob, is read where it lies.
	made, err := module.Calls["read"].Scripted(job, "fs", "read", "in.bin", plugin.Options{"as": "blob"})
	if err != nil || made.(*plugin.Blob).Size != size {
		t.Fatalf("the file as a blob: %v, %v", made, err)
	}
}

func TestWriteJSONWritesJSON(t *testing.T) {
	job := plugintest.Job(t, "fs.write:**")
	module, _ := plugin.Find("fs")
	write := func(opt plugin.Options) (string, error) {
		_, err := module.Calls["write"].Scripted(job, "fs", "write", "a", opt)
		data, _ := os.ReadFile(filepath.Join(job.Scratch, "a"))
		return string(data), err
	}
	for value, want := range map[string]string{"hi": `"hi"`, "": `""`} {
		if got, err := write(plugin.Options{"json": value}); err != nil || got != want {
			t.Errorf("json: %q wrote %s, %v", value, got, err)
		}
	}
	if got, err := write(plugin.Options{"json": map[string]any{"a": 1.0}}); err != nil || got != `{"a":1}` {
		t.Errorf("json: a map wrote %s, %v", got, err)
	}
	if _, err := write(plugin.Options{"text": map[string]any{"a": 1.0}}); err == nil {
		t.Error("text: a map was written")
	}
}
