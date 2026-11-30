package client

import (
	"context"
	"encoding/base64"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/zummed/corbie/blob"
	"github.com/zummed/corbie/instance"
	"github.com/zummed/corbie/machine"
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
// client is given. directory is where they are to be written, which the
// tree then names as the directory that holds its files: none, where it is
// empty. A refusal is an error.
func (c *Client) Export(ctx context.Context, prefix, directory string, life, interval time.Duration) (*Exported, error) {
	if c.remote != nil {
		out, err := c.remote.export(ctx, prefix, directory)
		if err != nil {
			return nil, err
		}
		return out, out.check(prefix)
	}
	if err := c.identity(); err != nil {
		return nil, err
	}
	msg := &instance.Message{Kind: instance.KindSubmit, Submit: &instance.Submit{Prefix: prefix, Directory: directory, Export: true}}
	message := c.sender.Next(c.Now())
	if err := c.send(ctx, message, life, msg); err != nil {
		return nil, err
	}
	receipt, err := c.WaitReceipt(ctx, message, life, interval)
	if err != nil {
		return nil, err
	}
	if !receipt.Taken || receipt.Tree == nil {
		return nil, fmt.Errorf("refused: %s", receipt.Refused)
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
	return out, out.check(prefix)
}

// export asks a gateway for a tree's files.
func (r *remote) export(ctx context.Context, prefix, directory string) (*Exported, error) {
	var got struct {
		Version string                  `json:"version"`
		Files   map[string]ExportedFile `json:"files"`
	}
	query := url.Values{"at": {prefix}}
	if directory != "" {
		query.Set("directory", directory)
	}
	if err := r.get(ctx, "/trees?"+query.Encode(), &got); err != nil {
		return nil, err
	}
	out := &Exported{Version: got.Version, Files: map[string][]byte{}}
	for name, file := range got.Files {
		if file.Text != nil {
			out.Files[name] = []byte(*file.Text)
			continue
		}
		contents, err := base64.StdEncoding.DecodeString(file.Base64)
		if err != nil {
			return nil, fmt.Errorf("the file %s the gateway gave: %w", name, err)
		}
		out.Files[name] = contents
	}
	return out, nil
}
