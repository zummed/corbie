package client

import (
	"context"
	"encoding/base64"
	"fmt"
	"maps"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/zummed/corbie/blob"
	"github.com/zummed/corbie/machine"
	"github.com/zummed/corbie/run"
	"github.com/zummed/corbie/store"
)

// An Exported is a tree's files as the store holds them, each by its path,
// and the version they make.
type Exported struct {
	Version string
	Files   map[string][]byte
}

// An ExportedFile is one file of a tree as a gateway gives it: its text, or
// its bytes in base64 where they are no UTF-8 text.
type ExportedFile struct {
	Text   *string `json:"text,omitzero"`
	Base64 string  `json:"base64,omitzero"`
}

// Wire gives a tree's files as a gateway answers with them.
func (e *Exported) Wire() map[string]any {
	files := map[string]ExportedFile{}
	for name, contents := range e.Files {
		if utf8.Valid(contents) {
			text := string(contents)
			files[name] = ExportedFile{Text: &text}
		} else {
			files[name] = ExportedFile{Base64: base64.StdEncoding.EncodeToString(contents)}
		}
	}
	return map[string]any{"version": e.Version, "files": files}
}

// check refuses a tree that holds a file no directory is to be given, such
// as one under .git: an export writes each file by its path.
func (e *Exported) check(prefix string) error {
	for _, name := range slices.Sorted(maps.Keys(e.Files)) {
		if err := machine.TreePath(name); err != nil {
			return fmt.Errorf("the tree %s is not exported: %w", prefix, err)
		}
	}
	return nil
}

// Export gives the files of the tree at a prefix, which only the tree's
// client is given. A refusal is an error.
func (c *Client) Export(ctx context.Context, prefix string, life time.Duration) (*Exported, error) {
	out, err := c.adapter().export(ctx, prefix, life)
	if err != nil {
		return nil, err
	}
	return out, out.check(prefix)
}

// export asks the controller for a tree's files, then reads each from the
// store.
func (a storeAdapter) export(ctx context.Context, prefix string, life time.Duration) (*Exported, error) {
	c := a.c
	if err := c.identity(); err != nil {
		return nil, err
	}
	msg := &run.Message{Kind: run.KindSubmit, Submit: &run.Submit{Prefix: prefix, Export: true}}
	sent, err := c.sendNamed(ctx, c.sender.Next(c.Now()), life, msg)
	if err != nil {
		return nil, err
	}
	receipt, err := sent.Wait(ctx)
	if err != nil {
		return nil, err
	}
	if receipt.Tree == nil {
		return nil, fmt.Errorf("the controller's answer to the export of %s holds no tree", prefix)
	}
	out := &Exported{Version: receipt.Tree.Version, Files: map[string][]byte{}}
	paths := slices.Sorted(maps.Keys(receipt.Tree.Files))
	contents := make([][]byte, len(paths))
	err = store.Each(ctx, store.SideBySide, len(paths), func(i int) (err error) {
		ref := receipt.Tree.Files[paths[i]]
		contents[i], err = blob.ReadAll(ctx, c.Store, ref, ref.Size)
		return err
	})
	if err != nil {
		return nil, err
	}
	for i, name := range paths {
		out.Files[name] = contents[i]
	}
	return out, nil
}
