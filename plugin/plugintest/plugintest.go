// Package plugintest makes what a plugin is given, for the plugin's tests:
// a job, and a job's channel held in memory.
package plugintest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"testing"

	"github.com/zummed/corbie/blob"
	"github.com/zummed/corbie/permission"
	"github.com/zummed/corbie/plugin"
)

// Job gives a job whose one layer allows the entries given. It has its own
// scratch directory, finds programs in /usr/bin and /bin, has a Channel,
// and ends with the test.
func Job(t testing.TB, allow ...string) *plugin.Job {
	t.Helper()
	job := &plugin.Job{
		Context:    context.Background(),
		Scratch:    t.TempDir(),
		SearchPath: "/usr/bin:/bin",
		Perms:      &permission.Set{Layers: []permission.Layer{{Name: "test", Allow: allow}}},
		Channel:    &Channel{},
	}
	job.Perms.Scratch = job.Scratch
	t.Cleanup(job.End)
	return job
}

// Channel is a job's channel held in memory. It keeps what was emitted and
// the blobs written to it, and gives the variables it was given. It
// defines no machine and builds no tree.
type Channel struct {
	Variables map[string]string
	// EmitFails, where it is set, is what each emit gives.
	EmitFails error

	mu      sync.Mutex
	emitted []Emitted
	blobs   map[string][]byte
	fetches int
	fetched int64
	largest int64
}

// Emitted is one emit: a name and its data.
type Emitted struct {
	Name string
	Data any
}

// Hold keeps contents as a blob of a type, as the store would.
func (c *Channel) Hold(typ string, contents []byte) *plugin.Blob {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.blobs == nil {
		c.blobs = map[string][]byte{}
	}
	at := fmt.Sprintf("blob-%d", len(c.blobs))
	c.blobs[at] = contents
	return plugin.StoredBlob(blob.Ref{At: at, Type: typ, Size: int64(len(contents))})
}

// Emitted gives what was emitted, in order.
func (c *Channel) Emitted() []Emitted {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]Emitted(nil), c.emitted...)
}

// Fetched gives how many reads of a blob were made, the bytes they gave,
// and the most one read gave.
func (c *Channel) Fetched() (fetches int, bytes, largest int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.fetches, c.fetched, c.largest
}

func (c *Channel) Emit(name string, data any) error {
	if c.EmitFails != nil {
		return c.EmitFails
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.emitted = append(c.emitted, Emitted{name, data})
	return nil
}

func (c *Channel) Variable(name string) (string, bool, error) {
	value, set := c.Variables[name]
	return value, set, nil
}

func (c *Channel) ReadBlob(ref blob.Ref, from, length int64) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	contents, held := c.blobs[ref.At]
	if !held {
		return nil, fmt.Errorf("the channel holds no blob %q", ref.At)
	}
	part := contents[min(from, int64(len(contents))):min(from+length, int64(len(contents)))]
	c.fetches++
	c.fetched += int64(len(part))
	c.largest = max(c.largest, int64(len(part)))
	return append([]byte(nil), part...), nil
}

func (c *Channel) WriteBlob(typ string, size int64, contents io.Reader) (blob.Ref, error) {
	data, err := io.ReadAll(contents)
	if err != nil {
		return blob.Ref{}, err
	}
	return *c.Hold(typ, data).Ref, nil
}

func (c *Channel) Define(string, map[string]string) (blob.Ref, error) {
	return blob.Ref{}, errors.New("a test's channel defines no machine")
}

func (c *Channel) BuildTree(plugin.Tree, map[string][]byte) ([]plugin.TreeProblem, *blob.Ref, error) {
	return nil, nil, errors.New("a test's channel builds no tree")
}
