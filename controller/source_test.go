package controller_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/zummed/corbie/blob"
	"github.com/zummed/corbie/client"
	"github.com/zummed/corbie/identity"
	"github.com/zummed/corbie/instance"
	"github.com/zummed/corbie/permission"
	"github.com/zummed/corbie/store"
)

// withFiles gives a tree the files of its directory.
func withFiles(tree *client.Tree, files map[string]string) *client.Tree {
	tree.Files = map[string][]byte{}
	for name, contents := range files {
		tree.Files[name] = []byte(contents)
	}
	return tree
}

// export sends an export of a tree as a client, and gives its receipt and
// the files the receipt names.
func (w *world) export(c *client.Client, id *identity.Identity, prefix, directory string) (*instance.Receipt, map[string]string) {
	w.t.Helper()
	w.exports++
	name := "20261010T130000.000000Z-" + strings.Repeat("0", 5) + string(rune('0'+w.exports))
	msg := &instance.Message{Kind: instance.KindSubmit, Submit: &instance.Submit{Prefix: prefix, Directory: directory, Export: true}}
	at := store.Message("ctl", id.Name, name)
	data, err := id.Write(at, w.clock(), w.clock().Add(time.Minute), msg, w.ctl.Card)
	if err != nil {
		w.t.Fatal(err)
	}
	if _, err := c.Store.Write(ctx, at, data, store.OnlyIfNew); err != nil {
		w.t.Fatal(err)
	}
	w.settle()
	r, err := c.Receipt(ctx, name)
	if err != nil || r == nil {
		w.t.Fatalf("the export has no receipt: %v", err)
	}
	files := map[string]string{}
	if r.Tree != nil {
		for name, ref := range r.Tree.Files {
			contents, err := blob.ReadAll(ctx, c.Store, ref, ref.Size)
			if err != nil {
				w.t.Fatalf("the file %s of the export: %v", name, err)
			}
			files[name] = string(contents)
		}
	}
	return r, files
}

// A submit keeps every file of the directory at the tree's prefix, and an
// export gives them back with the tree's version. A file whose contents the
// tree holds keeps its blob, a file gone from the directory goes, and a
// removal of the tree leaves none.
func Test_ctl_submit_keeps_the_trees_files(t *testing.T) {
	w := newWorld(t)
	machines := map[string]string{"/x/m": waiting}
	first := map[string]string{"m.yaml": "# why\n" + waiting, "notes/README": "the house\n", "empty": ""}
	r := w.submitTree(w.client, withFiles(w.tree("/x", "/srv/x", machines, nil), first))
	if !r.Taken || len(r.Tree.Version) != 64 {
		t.Fatalf("the submit gave %+v", r)
	}
	held := w.list(store.Source("ctl", "/x"))
	if len(held) != 3 {
		t.Fatalf("the tree keeps %v", held)
	}
	got, files := w.export(w.client, w.c1, "/x", "")
	if !got.Taken || got.Tree.Version != r.Tree.Version || len(files) != 3 || files["m.yaml"] != first["m.yaml"] || files["notes/README"] != "the house\n" || files["empty"] != "" {
		t.Fatalf("the export gave %+v with %v", got, files)
	}
	// The same files are the same version, and each keeps its blob.
	again := w.submitTree(w.client, withFiles(w.tree("/x", "/srv/x", machines, nil), first))
	if again.Tree.Version != r.Tree.Version || strings.Join(w.list(store.Source("ctl", "/x")), " ") != strings.Join(held, " ") {
		t.Fatalf("the same files gave the version %s and %v", again.Tree.Version, w.list(store.Source("ctl", "/x")))
	}
	// A changed file and a file gone make another version, and the file
	// gone is no longer kept.
	second := map[string]string{"m.yaml": first["m.yaml"], "notes/README": "the whole house\n"}
	changed := w.submitTree(w.client, withFiles(w.tree("/x", "/srv/x", machines, nil), second))
	now := w.list(store.Source("ctl", "/x"))
	if changed.Tree.Version == r.Tree.Version || len(now) != 2 {
		t.Fatalf("the changed files gave the version %s and %v", changed.Tree.Version, now)
	}
	if _, files := w.export(w.client, w.c1, "/x", ""); len(files) != 2 || files["notes/README"] != "the whole house\n" {
		t.Fatalf("the export after a change gave %v", files)
	}
	// The uploads are gone, and the files stay.
	if left := w.list(store.Uploads("ctl", "c1")); len(left) != 0 {
		t.Fatalf("the submits left the uploads %v", left)
	}
	message, err := w.client.RemoveTree(ctx, "/x", 0)
	if err != nil {
		t.Fatal(err)
	}
	w.settle()
	if r := w.receipt(message); r == nil || !r.Taken {
		t.Fatalf("the removal gave %+v", r)
	}
	if left := w.list(store.Source("ctl", "/x")); len(left) != 0 {
		t.Fatalf("the removal left %v", left)
	}
}

// After a submit from no directory, as a gateway's caller makes, a submit
// from a directory is refused when the directory lacks a file of the tree or
// differs in one, unless it is forced. A directory that holds the tree's
// files as the tree has them is taken, and a taken submit ends the check.
func Test_ctl_directory_submit_is_checked_against_a_loose_tree(t *testing.T) {
	w := newWorld(t)
	machines := map[string]string{"/x/m": waiting}
	tree := func(dir string, files map[string]string) *client.Tree {
		return withFiles(w.tree("/x", dir, machines, nil), files)
	}
	notes := func(text string) map[string]string { return map[string]string{"notes": text} }
	if r := w.submitTree(w.client, tree("/srv/x", notes("from the directory"))); !r.Taken {
		t.Fatalf("the first submit gave %+v", r)
	}
	if r := w.submitTree(w.client, tree("", map[string]string{"notes": "from a job", "added": "by the job"})); !r.Taken {
		t.Fatalf("the submit from no directory gave %+v", r)
	}
	r := w.submitTree(w.client, tree("/srv/x", notes("from the directory again")))
	if r.Taken || !strings.Contains(r.Refused, "/srv/x lacks 1 of its files and differs in 1") ||
		!strings.Contains(r.Refused, "corbie run diff /x /srv/x") || !strings.Contains(r.Refused, "corbie run submit --force") {
		t.Fatalf("the submit from the directory gave %+v", r)
	}
	if _, files := w.export(w.client, w.c1, "/x", "/srv/x"); files["notes"] != "from a job" || files["added"] != "by the job" {
		t.Fatalf("the tree holds %v", files)
	}
	// An export records nothing: the same submit is refused after it.
	if r := w.submitTree(w.client, tree("/srv/x", notes("still refused"))); r.Taken {
		t.Fatalf("after an export the submit gave %+v", r)
	}
	// A directory with every file of the tree as the tree has it, and a
	// file of its own, is taken, and the next submit is not checked.
	if r := w.submitTree(w.client, tree("/srv/x", map[string]string{"notes": "from a job", "added": "by the job", "more": "mine"})); !r.Taken {
		t.Fatalf("the directory that holds the tree's files gave %+v", r)
	}
	if r := w.submitTree(w.client, tree("/srv/x", notes("merged"))); !r.Taken {
		t.Fatalf("the next submit from the directory gave %+v", r)
	}
	// A forced submit replaces the tree, whatever the directory lacks.
	if r := w.submitTree(w.client, tree("", map[string]string{"notes": "from a job", "added": "again"})); !r.Taken {
		t.Fatalf("the second submit from no directory gave %+v", r)
	}
	forced := tree("/srv/x", notes("mine"))
	forced.Force = true
	if r := w.submitTree(w.client, forced); !r.Taken {
		t.Fatalf("the forced submit gave %+v", r)
	}
	if _, files := w.export(w.client, w.c1, "/x", ""); len(files) != 1 || files["notes"] != "mine" {
		t.Fatalf("after the forced submit the tree holds %v", files)
	}
	// A tree that keeps no files, as one a program built, refuses nothing.
	if r := w.submitTree(w.client, w.tree("/y", "", map[string]string{"/y/m": waiting}, nil)); !r.Taken {
		t.Fatalf("a tree with no files gave %+v", r)
	}
	if r := w.submitTree(w.client, w.tree("/y", "/srv/y", map[string]string{"/y/m": waiting}, nil)); !r.Taken {
		t.Fatalf("a directory after a tree with no files gave %+v", r)
	}
}

// Only the tree's client is given its files, and an export changes nothing
// of the tree's machines or runs.
func Test_ctl_export_is_only_for_the_trees_client(t *testing.T) {
	w := newWorld(t)
	c2 := w.party("c2", identity.Client)
	w.enrol(c2, permission.Layer{Allow: []string{"all"}}, nil)
	run := w.submitTree(w.client, withFiles(w.tree("/x", "/srv/x", map[string]string{"/x/m": waiting}, nil), map[string]string{"secret-notes": "ours"})).Tree.Locations[0].Run
	r, files := w.export(w.clientOf(c2), c2, "/x", "/srv/theirs")
	if r.Taken || !strings.Contains(r.Refused, "the tree /x belongs to the client c1") || len(files) != 0 {
		t.Fatalf("another client's export gave %+v with %v", r, files)
	}
	if left := w.list(store.Receipts("ctl", "c2")); len(left) != 1 {
		t.Fatalf("another client's export left %v", left)
	}
	if r, _ := w.export(w.client, w.c1, "/nowhere", ""); r.Taken || !strings.Contains(r.Refused, "no tree is recorded at /nowhere") {
		t.Fatalf("an export of no tree gave %+v", r)
	}
	// The refused export named a directory, and the tree's is as it was.
	if r := w.submitTree(w.client, withFiles(w.tree("/x", "/srv/x", map[string]string{"/x/m": waiting}, nil), map[string]string{"secret-notes": "ours"})); !r.Taken || r.Tree.Before != "" {
		t.Fatalf("the submit after the exports gave %+v", r.Tree)
	}
	if run != "" && w.at("/x/m")[run] == "" {
		t.Fatalf("the runs at /x/m are %v", w.at("/x/m"))
	}
}

// The controller keeps as a tree's files only what is among the submit's own
// uploads, each under a path inside the tree. A file named elsewhere could
// be another client's, and an export would hand it over.
func Test_ctl_submit_keeps_only_files_among_its_uploads(t *testing.T) {
	w := newWorld(t)
	run := w.submit(waiting, nil, nil)
	w.settle()
	elsewhere := w.latest(run).State.Definition
	send := func(name string, source map[string]instance.SourceFile) *instance.Receipt {
		t.Helper()
		msg := &instance.Message{Kind: instance.KindSubmit, Submit: &instance.Submit{Prefix: "/o", Source: source}}
		at := store.Message("ctl", "c1", name)
		data, err := w.c1.Write(at, w.clock(), w.clock().Add(time.Minute), msg, w.ctl.Card)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.client.Store.Write(ctx, at, data, store.OnlyIfNew); err != nil {
			t.Fatal(err)
		}
		w.settle()
		return w.receipt(name)
	}
	name := "20261010T120000.000000Z-000001"
	if r := send(name, map[string]instance.SourceFile{"notes": {File: elsewhere, Hash: "h"}}); r == nil || r.Taken || !strings.Contains(r.Refused, "the file notes is not among the submit's uploads") {
		t.Fatalf("a file in a record gave %+v", r)
	}
	for i, bad := range []string{"../notes", "/notes", "a//b", ".", `a\b`, ".git/config", "sub/.git/config", "sub/.corbie/config", ".GIT/config", "sub/.Corbie/x",
		".git./config", ".git /config", "GIT~1/config", ".git::$INDEX_ALLOCATION/config", ".g\u200cit/config"} {
		name := fmt.Sprintf("20261010T120000.000000Z-0001%02d", i)
		ref, err := blob.Write(ctx, w.client.Store, store.Upload("ctl", "c1", name, blob.NewName()), "text/plain", blob.NewKey(), strings.NewReader("x"))
		if err != nil {
			t.Fatal(err)
		}
		if r := send(name, map[string]instance.SourceFile{bad: {File: ref, Hash: "h"}}); r == nil || r.Taken || !strings.Contains(r.Refused, "is not the path of a file in a tree") {
			t.Fatalf("the path %q gave %+v", bad, r)
		}
	}
	if w.has(store.Tree("ctl", "/o")) || len(w.list(store.Source("ctl", "/o"))) != 0 {
		t.Fatalf("the refused submits left %v", w.list(store.Locations("ctl")))
	}
}
