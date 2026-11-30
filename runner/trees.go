package runner

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/zummed/corbie/blob"
	"github.com/zummed/corbie/instance"
	"github.com/zummed/corbie/machine"
	"github.com/zummed/corbie/plugin"
	"github.com/zummed/corbie/secret"
)

// A job is sent the files of each tree it names. Its process reads them
// here, and reads and writes out a tree the script changes, under the job's
// time and memory limits, so that what reading a tree costs falls on this
// job alone. The controller records the tree when it takes the job's
// result, and checks it again then.

// whole reads all of a blob.
func (c *channel) whole(ref blob.Ref) ([]byte, error) {
	out := make([]byte, 0, ref.Size)
	for int64(len(out)) < ref.Size {
		part, err := c.ReadBlob(ref, int64(len(out)), min(ref.Size-int64(len(out)), maxPiece/2))
		if err != nil {
			return nil, err
		}
		if len(part) == 0 {
			return nil, plugin.Errorf(plugin.Failed, "a file of the tree ended early")
		}
		out = append(out, part...)
	}
	return out, nil
}

// tree gives what the job was sent of a tree it names.
func (c *channel) tree(prefix string) (*instance.TreeIndex, error) {
	if index := c.trees[prefix]; index != nil {
		return index, nil
	}
	ref, named := c.job.Trees[prefix]
	if !named {
		return nil, plugin.Errorf(plugin.BadInput, "the job does not name the tree %s: add it to the job's trees:, and at:%s to its allow:", prefix, prefix)
	}
	data, err := c.whole(ref)
	if err != nil {
		return nil, err
	}
	index := &instance.TreeIndex{}
	if err := json.Unmarshal(data, index); err != nil {
		return nil, plugin.Errorf(plugin.Failed, "what the job was sent of the tree %s cannot be read: %v", prefix, err)
	}
	if c.trees == nil {
		c.trees = map[string]*instance.TreeIndex{}
	}
	c.trees[prefix] = index
	return index, nil
}

func (c *channel) Tree(prefix string) (string, []string, error) {
	index, err := c.tree(prefix)
	if err != nil {
		return "", nil, err
	}
	return index.Version, slices.Sorted(maps.Keys(index.Files)), nil
}

func (c *channel) TreeFile(prefix, name string) ([]byte, error) {
	index, err := c.tree(prefix)
	if err != nil {
		return nil, err
	}
	file, has := index.Files[name]
	if !has {
		return nil, plugin.Errorf(plugin.NotFound, "the tree %s holds no file %s", prefix, name)
	}
	return c.whole(file.File)
}

// ChangeTree reads the tree at a prefix with files over its own, as a
// submit of a directory reads it, and gives what is wrong with each file
// that is no machine. With submit, a tree with nothing wrong is written out
// and goes with the job's result.
func (c *channel) ChangeTree(prefix string, files map[string][]byte, submit bool) ([]string, error) {
	index, err := c.tree(prefix)
	if err != nil {
		return nil, err
	}
	if _, twice := c.submits[prefix]; twice && submit {
		return nil, plugin.Errorf(plugin.BadInput, "the job has submitted the tree %s already: a job submits a tree once", prefix)
	}
	held := map[string]bool{}
	for name := range index.Files {
		held[name] = true
	}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		switch top, _, _ := strings.Cut(name, "/"); {
		case !fs.ValidPath(name) || name == "." || strings.Contains(name, `\`) || top == ".git" || top == machine.ConfigDir:
			return nil, plugin.Errorf(plugin.BadInput, "%q is not the path of a file in the tree %s", name, prefix)
		case files[name] == nil && !held[name]:
			return nil, plugin.Errorf(plugin.BadInput, "the tree %s holds no file %s to remove", prefix, name)
		case files[name] == nil:
			delete(held, name)
		default:
			held[name] = true
		}
	}
	read := map[string][]byte{}
	load := func(name string) ([]byte, error) {
		name = path.Clean(name)
		if contents := files[name]; contents != nil {
			return contents, nil
		}
		if !held[name] {
			return nil, fmt.Errorf("%s: the tree holds no such file", name)
		}
		if read[name] == nil {
			contents, err := c.whole(index.Files[name].File)
			if err != nil {
				return nil, err
			}
			read[name] = append([]byte{}, contents...)
		}
		return read[name], nil
	}
	machines, err := machine.ReadTree(prefix, index.File, slices.Collect(maps.Keys(held)), load)
	if err != nil {
		return nil, plugin.Errorf(plugin.BadInput, "%v", err)
	}
	var problems []string
	for _, m := range machines {
		if m.Problem != nil {
			problems = append(problems, m.Path+": "+strings.ReplaceAll(m.Problem.Error(), "\n", "; "))
		}
	}
	if !submit {
		return problems, nil
	}
	if len(problems) > 0 {
		return nil, plugin.Errorf(plugin.BadInput, "the tree %s has a file that is no machine, and nothing is submitted: %s", prefix, strings.Join(problems, "; "))
	}
	out := &instance.Submit{Prefix: prefix, From: index.Version, File: index.File, Files: map[string]instance.SubmitFile{}, Source: map[string]instance.SourceFile{}}
	store := func(typ string, contents []byte) (blob.Ref, error) {
		return c.WriteBlob(typ, int64(len(contents)), bytes.NewReader(contents))
	}
	for _, m := range machines {
		ref, err := m.Draft.Write(context.Background(), store)
		if err != nil {
			return nil, err
		}
		secrets := slices.Compact(slices.Sorted(slices.Values(secret.Named(m.Draft.Allows()))))
		out.Files[m.Location] = instance.SubmitFile{Definition: ref, Hash: m.Draft.Hash(), Secrets: secrets, Values: m.Draft.Values()}
	}
	for name := range held {
		contents := files[name]
		if contents == nil {
			out.Source[name] = index.Files[name]
			continue
		}
		ref, err := store(blob.TypeOf(name), contents)
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(contents)
		out.Source[name] = instance.SourceFile{File: ref, Hash: hex.EncodeToString(sum[:])}
	}
	if c.submits == nil {
		c.submits = map[string]*instance.Submit{}
	}
	c.submits[prefix] = out
	return nil, nil
}

// submitted gives the trees the script submitted, in the order of their
// prefixes.
func (c *channel) submitted() []*instance.Submit {
	var out []*instance.Submit
	for _, prefix := range slices.Sorted(maps.Keys(c.submits)) {
		out = append(out, c.submits[prefix])
	}
	return out
}
