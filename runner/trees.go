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

// A job's process reads and writes out a tree a script builds, under the
// job's time and memory limits, so that what reading a tree costs falls on
// this job alone. The controller checks the tree when a job submits it.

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

// BuildTree reads a tree with files written over its own, as a submit of a
// directory reads it. It gives what is wrong with each file that is no
// machine or, with nothing wrong, the tree written out, as a blob.
func (c *channel) BuildTree(tree plugin.Tree, files map[string][]byte) ([]plugin.TreeProblem, *blob.Ref, error) {
	held := map[string]bool{}
	for name := range tree.Files {
		held[name] = true
	}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		switch top, _, _ := strings.Cut(name, "/"); {
		case !fs.ValidPath(name) || name == "." || strings.Contains(name, `\`) || top == ".git" || top == machine.ConfigDir:
			return nil, nil, plugin.Errorf(plugin.BadInput, "%q is not the path of a file in the tree %s", name, tree.At)
		case files[name] == nil && !held[name]:
			return nil, nil, plugin.Errorf(plugin.BadInput, "the tree %s holds no file %s to remove", tree.At, name)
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
			contents, err := c.whole(*tree.Files[name].Ref)
			if err != nil {
				return nil, err
			}
			read[name] = append([]byte{}, contents...)
		}
		return read[name], nil
	}
	machines, err := machine.ReadTree(tree.At, tree.File, slices.Collect(maps.Keys(held)), load)
	if err != nil {
		return nil, nil, plugin.Errorf(plugin.BadInput, "%v", err)
	}
	var problems []plugin.TreeProblem
	for _, m := range machines {
		if m.Problem != nil {
			problems = append(problems, plugin.TreeProblem{Path: m.Path, Text: strings.ReplaceAll(m.Problem.Error(), "\n", "; ")})
		}
	}
	if len(problems) > 0 {
		return problems, nil, nil
	}
	out := &instance.Submit{Prefix: tree.At, From: tree.Version, File: tree.File, Files: map[string]instance.SubmitFile{}, Source: map[string]instance.SourceFile{}}
	store := func(typ string, contents []byte) (blob.Ref, error) {
		return c.WriteBlob(typ, int64(len(contents)), bytes.NewReader(contents))
	}
	for _, m := range machines {
		ref, err := m.Draft.Write(context.Background(), store)
		if err != nil {
			return nil, nil, err
		}
		secrets := slices.Compact(slices.Sorted(slices.Values(secret.Named(m.Draft.Allows()))))
		out.Files[m.Location] = instance.SubmitFile{Definition: ref, Hash: m.Draft.Hash(), Secrets: secrets, Values: m.Draft.Values()}
	}
	for _, name := range slices.Sorted(maps.Keys(held)) {
		// A file the script did not change keeps its blob. Its hash is of
		// its contents, which are read here.
		var ref blob.Ref
		contents := files[name]
		if contents == nil {
			if contents, err = load(name); err != nil {
				return nil, nil, err
			}
			ref = *tree.Files[name].Ref
		} else if ref, err = store(blob.TypeOf(name), contents); err != nil {
			return nil, nil, err
		}
		sum := sha256.Sum256(contents)
		out.Source[name] = instance.SourceFile{File: ref, Hash: hex.EncodeToString(sum[:])}
	}
	data, err := json.Marshal(out, json.Deterministic(true))
	if err != nil {
		return nil, nil, err
	}
	built, err := store(blob.TypeOf("tree.json"), data)
	return nil, &built, err
}
