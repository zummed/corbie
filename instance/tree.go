package instance

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"slices"

	"github.com/zummed/corbie/blob"
	"github.com/zummed/corbie/machine"
	"github.com/zummed/corbie/secret"
	"github.com/zummed/corbie/store"
)

// WriteTree writes a tree out as the submit that records it at a prefix:
// each machine as a stored definition, and every file of the tree. write
// stores a blob, and at most atOnce are written side by side. A file among
// kept has its blob already, and is not written. A machine with a problem is
// named among the submit's problems, so that its location keeps what was
// recorded before; one whose path gives no location is left out.
func WriteTree(ctx context.Context, prefix string, machines []*machine.TreeFile, files map[string][]byte, kept map[string]blob.Ref, atOnce int, write func(typ string, contents []byte) (blob.Ref, error)) (*Submit, error) {
	submit := &Submit{Prefix: prefix, Files: map[string]SubmitFile{}}
	var good []*machine.TreeFile
	for _, m := range machines {
		switch {
		case m.Problem != nil && store.CheckLocation(m.Location) != nil:
			// A path that gives no location keeps nothing there.
		case m.Problem != nil:
			submit.Problems = append(submit.Problems, m.Location)
		default:
			good = append(good, m)
		}
	}
	refs := make([]blob.Ref, len(good))
	err := store.Each(ctx, atOnce, len(good), func(i int) (err error) {
		refs[i], err = good[i].Draft.Write(ctx, write)
		return err
	})
	if err != nil {
		return nil, err
	}
	for i, m := range good {
		secrets := slices.Compact(slices.Sorted(slices.Values(secret.Named(m.Draft.Allows()))))
		submit.Files[m.Location] = SubmitFile{Definition: refs[i], Hash: m.Draft.Hash(), Secrets: secrets, Values: m.Draft.Values()}
	}
	paths := slices.Sorted(maps.Keys(files))
	source := make([]SourceFile, len(paths))
	err = store.Each(ctx, atOnce, len(paths), func(i int) (err error) {
		contents := files[paths[i]]
		sum := sha256.Sum256(contents)
		source[i].Hash = hex.EncodeToString(sum[:])
		if ref, ok := kept[paths[i]]; ok {
			source[i].File = ref
			return nil
		}
		source[i].File, err = write(blob.TypeOf(paths[i]), contents)
		return err
	})
	if err != nil {
		return nil, err
	}
	if len(paths) > 0 {
		submit.Source = map[string]SourceFile{}
	}
	for i, name := range paths {
		submit.Source[name] = source[i]
	}
	return submit, nil
}
