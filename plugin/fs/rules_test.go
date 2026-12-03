package fs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zummed/corbie/permission"
	"github.com/zummed/corbie/plugin"
)

func newJob(t *testing.T, allow, deny []string) *plugin.Job {
	t.Helper()
	job := &plugin.Job{Context: context.Background(), Scratch: t.TempDir(),
		Perms: &permission.Set{Layers: []permission.Layer{{Name: "test", Allow: allow, Deny: deny}}}}
	job.Perms.Scratch = job.Scratch
	t.Cleanup(job.End)
	return job
}

func do(job *plugin.Job, name string, first any, opt plugin.Options) (any, error) {
	module, _ := plugin.Find("fs")
	return module.Calls[name].Scripted(job, "fs", name, first, opt)
}

// tree makes files, each holding its own name, and gives a func that says
// which of them are still there.
func tree(t *testing.T, root string, files ...string) func() string {
	t.Helper()
	for _, file := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, file)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, file), []byte(file), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return func() string {
		var there []string
		for _, file := range files {
			if _, err := os.Lstat(filepath.Join(root, file)); err == nil {
				there = append(there, file)
			}
		}
		return strings.Join(there, " ")
	}
}

// An entry naming a link exactly allows removing and moving the link, and
// what it points to stays.
func Test_plugin_fs_link_allowed_by_its_own_path(t *testing.T) {
	scratch := t.TempDir()
	kept := tree(t, scratch, "file")
	at := func(name string) string { return filepath.Join(scratch, name) }
	if err := os.Symlink(at("file"), at("rel")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("file", at("lnk")); err != nil {
		t.Fatal(err)
	}
	job := newJob(t, []string{"fs.write:" + at("rel"), "fs.write:" + at("lnk"), "fs.write:" + at("lnk2")}, nil)
	if _, err := do(job, "remove", at("rel"), nil); err != nil {
		t.Fatalf("removing the link: %v", err)
	}
	if _, err := do(job, "move", at("lnk"), plugin.Options{"to": at("lnk2")}); err != nil {
		t.Fatalf("moving the link: %v", err)
	}
	if target, err := os.Readlink(at("lnk2")); err != nil || target != "file" {
		t.Fatalf("the moved link points to %q (%v)", target, err)
	}
	if kept() != "file" {
		t.Fatal("what the link points to was taken away")
	}
}

func Test_plugin_fs_remove_link_not_target(t *testing.T) {
	// Everything on the disk is allowed, so nothing but the plugin stands
	// between a link and what it points to.
	job := newJob(t, []string{"disk"}, nil)
	elsewhere := t.TempDir()
	kept := tree(t, elsewhere, "file.txt", "directory/inside.txt", "directory/deeper/more.txt")
	if err := os.Symlink(filepath.Join(elsewhere, "file.txt"), filepath.Join(job.Scratch, "to-file")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(elsewhere, "directory"), filepath.Join(job.Scratch, "to-directory")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(job.Scratch, "holds"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(elsewhere, "directory"), filepath.Join(job.Scratch, "holds", "a-link")); err != nil {
		t.Fatal(err)
	}
	for _, remove := range []struct {
		path string
		opt  plugin.Options
	}{
		{"to-file", nil},
		{"to-directory", nil},
		{filepath.Join(job.Scratch, "holds"), plugin.Options{"deep": true}},
	} {
		if _, err := do(job, "remove", remove.path, remove.opt); err != nil {
			t.Fatalf("removing %s: %v", remove.path, err)
		}
	}
	if err := os.Symlink(filepath.Join(elsewhere, "directory"), filepath.Join(job.Scratch, "deep-link")); err != nil {
		t.Fatal(err)
	}
	if _, err := do(job, "remove", "deep-link", plugin.Options{"deep": true}); err != nil {
		t.Fatalf("removing a link to a directory, and all inside it: %v", err)
	}
	if left, _ := os.ReadDir(job.Scratch); len(left) != 0 {
		t.Errorf("%d of the links are still there", len(left))
	}
	if got := kept(); got != "file.txt directory/inside.txt directory/deeper/more.txt" {
		t.Fatalf("after the links were removed, what they pointed to holds: %s", got)
	}
	// A directory on the way to the name is followed, as for any path: what
	// is removed is the name where its directory really is, and that is where
	// it is checked.
	narrow := newJob(t, []string{"fs.write:**"}, nil)
	if err := os.Symlink(filepath.Join(elsewhere, "directory"), filepath.Join(narrow.Scratch, "through")); err != nil {
		t.Fatal(err)
	}
	_, err := do(narrow, "remove", "through/inside.txt", nil)
	var refusal *permission.Refusal
	if !errors.As(err, &refusal) || !strings.HasSuffix(refusal.What, "/directory/inside.txt") {
		t.Fatalf("removing a file through a link to a directory the job may not write gave %v", err)
	}
}

func Test_plugin_fs_remove_checks_every_entry(t *testing.T) {
	files := []string{"tree/a.txt", "tree/sub/b.txt", "tree/sub/keep/c.txt", "tree/sub/keep/more/d.txt", "tree/z.txt"}
	// Writing is all the job is allowed: removing reads nothing.
	job := newJob(t, []string{"fs.write:**"}, []string{"fs.write:tree/sub/keep/**"})
	there := tree(t, job.Scratch, files...)
	_, err := do(job, "remove", "tree", plugin.Options{"deep": true})
	var refusal *permission.Refusal
	if !errors.As(err, &refusal) || refusal.What != "fs.write:tree/sub/keep" {
		t.Fatalf("removing a directory with a denied place inside it gave %v", err)
	}
	if got := there(); got != strings.Join(files, " ") {
		t.Fatalf("after a removal that was refused, the directory holds: %s", got)
	}
	// With nothing inside refused, all of it goes.
	free := newJob(t, []string{"fs.write:**"}, nil)
	there = tree(t, free.Scratch, files...)
	if _, err := do(free, "remove", "tree", plugin.Options{"deep": true}); err != nil || there() != "" {
		t.Fatalf("removing the directory gave %v, and left: %s", err, there())
	}
	if _, err := os.Lstat(filepath.Join(free.Scratch, "tree")); err == nil {
		t.Fatal("the directory itself is still there")
	}
	// And a directory that holds something is not removed by a call that does
	// not say all inside it.
	there = tree(t, free.Scratch, files...)
	if _, err := do(free, "remove", "tree", nil); err == nil || there() != strings.Join(files, " ") {
		t.Fatalf("removing a directory that is not empty, without saying deep, gave %v and left: %s", err, there())
	}
}

func TestMoveOfADirectoryChecksEveryEntry(t *testing.T) {
	files := []string{"tree/a.txt", "tree/sub/b.txt", "tree/sub/keep/c.txt", "tree/z.txt"}
	refusedAt := func(err error) string {
		var refusal *permission.Refusal
		errors.As(err, &refusal)
		if refusal == nil {
			return ""
		}
		return refusal.What
	}
	// A denied place inside the directory that is moved: moving the directory
	// would take it away from where it is.
	job := newJob(t, []string{"fs.write:**"}, []string{"fs.write:tree/sub/keep/**"})
	there := tree(t, job.Scratch, files...)
	_, err := do(job, "move", "tree", plugin.Options{"to": "moved"})
	if at := refusedAt(err); at != "fs.write:tree/sub/keep" {
		t.Fatalf("moving a directory with a denied place inside it gave %v", err)
	}
	if _, err := os.Lstat(filepath.Join(job.Scratch, "moved")); err == nil || there() != strings.Join(files, " ") {
		t.Fatalf("after a move that was refused, the directory holds: %s", there())
	}
	// A denied place inside where the directory would go: moving the directory
	// would write it.
	job = newJob(t, []string{"fs.write:**"}, []string{"fs.write:moved/sub/keep/c.txt"})
	there = tree(t, job.Scratch, files...)
	_, err = do(job, "move", "tree", plugin.Options{"to": "moved"})
	if at := refusedAt(err); at != "fs.write:moved/sub/keep/c.txt" {
		t.Fatalf("moving a directory onto a denied place gave %v", err)
	}
	if _, err := os.Lstat(filepath.Join(job.Scratch, "moved")); err == nil || there() != strings.Join(files, " ") {
		t.Fatalf("after a move that was refused, the directory holds: %s", there())
	}
	// With nothing refused, all of it moves, and a link inside is moved
	// as a link.
	free := newJob(t, []string{"fs.write:**"}, nil)
	there = tree(t, free.Scratch, files...)
	if err := os.Symlink(t.TempDir(), filepath.Join(free.Scratch, "tree", "a-link")); err != nil {
		t.Fatal(err)
	}
	if _, err := do(free, "move", "tree", plugin.Options{"to": "moved"}); err != nil || there() != "" {
		t.Fatalf("moving the directory gave %v, and left: %s", err, there())
	}
	for _, file := range files {
		if _, err := os.Lstat(filepath.Join(free.Scratch, "moved", strings.TrimPrefix(file, "tree/"))); err != nil {
			t.Fatalf("after the move, %s is not where it went: %v", file, err)
		}
	}
	if info, err := os.Lstat(filepath.Join(free.Scratch, "moved", "a-link")); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("a link inside the directory did not move as a link: %v", err)
	}
}

// What a job used in its scratch directory is noted as a permission is
// written for a place there, so the entries of one job allow the same in
// the next, whose directory has another name.
func TestUsedEntryForAScratchPathWorksInTheNextJob(t *testing.T) {
	first := newJob(t, []string{"all"}, nil)
	if err := os.Mkdir(filepath.Join(first.Scratch, "out"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := do(first, "write", "out/note.txt", plugin.Options{"text": "noted"}); err != nil {
		t.Fatal(err)
	}
	used := first.Perms.Used()
	if len(used) != 1 || used[0] != "fs.write:out/note.txt" {
		t.Fatalf("a write into the scratch directory is noted as %v", used)
	}
	next := newJob(t, used, nil)
	if err := os.Mkdir(filepath.Join(next.Scratch, "out"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := do(next, "write", "out/note.txt", plugin.Options{"text": "noted"}); err != nil {
		t.Fatalf("with the entries the first job used, the next was refused: %v", err)
	}
	// And a refusal there names the line the same way.
	_, err := do(next, "write", "out/other.txt", plugin.Options{"text": "noted"})
	var refusal *permission.Refusal
	if !errors.As(err, &refusal) || refusal.What != "fs.write:out/other.txt" || !strings.Contains(refusal.Fix, "add the line fs.write:out/other.txt to") {
		t.Fatalf("a write the job is not allowed, into its scratch directory, gave %v", err)
	}
}

// A listing gives every entry of the directory asked for but those a deny
// entry names, and goes only into the directories below that the job may
// read. An entry that is only not allowed is listed.
func Test_plugin_fs_list_leaves_out_what_is_denied(t *testing.T) {
	job := newJob(t, []string{"fs.read:tree", "fs.read:tree/sub"}, []string{"fs.read:tree/sub/keep/**", "fs.read:tree/z.txt"})
	tree(t, job.Scratch, "tree/a.txt", "tree/other/d.txt", "tree/sub/b.txt", "tree/sub/keep/c.txt", "tree/z.txt")
	if got := names(t, job, "tree", true); got != "a.txt other sub sub/b.txt" {
		t.Fatalf("the listing shows: %s", got)
	}
	// Each directory listed is noted as used.
	if used := strings.Join(job.Perms.Used(), " "); used != "fs.read:tree fs.read:tree/sub" {
		t.Fatalf("the listing is noted as having used %s", used)
	}
}

// With the entries a listing used, a job lists the same again.
func TestListWithWhatItUsedListsTheSame(t *testing.T) {
	for _, deep := range []bool{false, true} {
		first := newJob(t, []string{"all"}, nil)
		tree(t, first.Scratch, "tree/a.txt", "tree/sub/b.txt", "tree/sub/deeper/c.txt")
		listed := names(t, first, "tree", deep)
		next := newJob(t, first.Perms.Used(), nil)
		tree(t, next.Scratch, "tree/a.txt", "tree/sub/b.txt", "tree/sub/deeper/c.txt")
		if again := names(t, next, "tree", deep); again != listed {
			t.Fatalf("with deep %v, allowed %v, the listing %q became %q", deep, first.Perms.Used(), listed, again)
		}
	}
}

// names lists a directory and gives the entries' names.
func names(t *testing.T, job *plugin.Job, dir string, deep bool) string {
	t.Helper()
	listed, err := do(job, "list", dir, plugin.Options{"deep": deep})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range listed.([]any) {
		names = append(names, entry.(map[string]any)["name"].(string))
	}
	return strings.Join(names, " ")
}

func Test_plugin_fs_write_keeps_mode(t *testing.T) {
	job := newJob(t, []string{"disk"}, nil)
	mode := func(name string) os.FileMode {
		t.Helper()
		info, err := os.Stat(filepath.Join(job.Scratch, name))
		if err != nil {
			t.Fatal(err)
		}
		return info.Mode().Perm()
	}
	for name, was := range map[string]os.FileMode{"private": 0o600, "program": 0o750, "read-only-to-others": 0o640} {
		if err := os.WriteFile(filepath.Join(job.Scratch, name), []byte("as it was"), was); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(filepath.Join(job.Scratch, name), was); err != nil {
			t.Fatal(err)
		}
		for _, opt := range []plugin.Options{{"text": "written over"}, {"text": " and more", "append": true}, {"bytes": plugin.Bytes("bytes")}} {
			if _, err := do(job, "write", name, opt); err != nil {
				t.Fatal(err)
			}
			if got := mode(name); got != was {
				t.Fatalf("a file of mode %v, written over with %v, has mode %v", was, opt, got)
			}
		}
		if got, _ := os.ReadFile(filepath.Join(job.Scratch, name)); string(got) != "bytes" {
			t.Fatalf("the file holds %q", got)
		}
	}
	// A file that is new is given the mode the call says, or the usual one.
	if _, err := do(job, "write", "new", plugin.Options{"text": "x"}); err != nil || mode("new")&^0o644 != 0 || mode("new")&0o600 != 0o600 {
		t.Fatalf("a new file: %v, mode %v", err, mode("new"))
	}
	if _, err := do(job, "write", "new-private", plugin.Options{"text": "x", "mode": float64(0o600)}); err != nil || mode("new-private") != 0o600 {
		t.Fatalf("a new file made private: %v, mode %v", err, mode("new-private"))
	}
}

// Moving a link moves the link, as removing one removes it: what it points
// to stays where it is, and a link in the way is replaced, not followed.
func TestMoveMovesTheLinkAndNotItsTarget(t *testing.T) {
	job := newJob(t, []string{"disk"}, nil)
	elsewhere := t.TempDir()
	kept := tree(t, elsewhere, "file.txt", "other.txt")
	if err := os.Symlink(filepath.Join(elsewhere, "file.txt"), filepath.Join(job.Scratch, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(elsewhere, "other.txt"), filepath.Join(job.Scratch, "in-the-way")); err != nil {
		t.Fatal(err)
	}
	if _, err := do(job, "move", "link", plugin.Options{"to": "in-the-way"}); err != nil {
		t.Fatal(err)
	}
	if to, err := os.Readlink(filepath.Join(job.Scratch, "in-the-way")); err != nil || to != filepath.Join(elsewhere, "file.txt") {
		t.Fatalf("the moved link points to %q (%v)", to, err)
	}
	if _, err := os.Lstat(filepath.Join(job.Scratch, "link")); err == nil || kept() != "file.txt other.txt" {
		t.Fatalf("after the move the link is still there, or what it pointed to is not: %s", kept())
	}
	// A file is moved as before, and replaces a file at to.
	tree(t, job.Scratch, "a.txt", "b.txt")
	if _, err := do(job, "move", "a.txt", plugin.Options{"to": "b.txt"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(job.Scratch, "b.txt")); string(got) != "a.txt" {
		t.Fatalf("the moved file holds %q", got)
	}
}

// Only fs.mkdir makes a directory, and only where fs.write allows it:
// writing or moving into a directory that is not there fails, and makes
// nothing.
func TestOnlyMkdirMakesADirectory(t *testing.T) {
	job := newJob(t, []string{"fs.write:**"}, []string{"fs.write:locked"})
	tree(t, job.Scratch, "a.txt")
	var bad *plugin.Error
	for _, call := range []struct {
		name string
		path string
		opt  plugin.Options
	}{
		{"write", "out/x", plugin.Options{"text": "1"}},
		{"write", "locked/x", plugin.Options{"text": "1"}},
		{"move", "a.txt", plugin.Options{"to": "out/a.txt"}},
	} {
		_, err := do(job, call.name, call.path, call.opt)
		if !errors.As(err, &bad) || bad.Code != plugin.NotFound {
			t.Errorf("%s %s gave %v", call.name, call.path, err)
		}
		// A move's error names both paths: either may be the one at fault.
		if call.name == "move" && err.Error() != "a.txt or out/a.txt is not there" {
			t.Errorf("the move gave %q", err)
		}
	}
	for _, dir := range []string{"out", "locked"} {
		if _, err := os.Lstat(filepath.Join(job.Scratch, dir)); err == nil {
			t.Errorf("%s was made", dir)
		}
	}
	if _, err := do(job, "mkdir", "locked", nil); err == nil {
		t.Error("fs.mkdir made a directory a deny entry names")
	}
	if _, err := do(job, "mkdir", "out", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := do(job, "write", "out/x", plugin.Options{"text": "1"}); err != nil {
		t.Fatal(err)
	}
}

// A mode other than permission bits is refused, and no file is made.
func TestWriteRefusesAModeOutsideThePermissionBits(t *testing.T) {
	job := newJob(t, []string{"disk"}, nil)
	for _, mode := range []float64{-1, 0o4755, 0o1000} {
		var bad *plugin.Error
		_, err := do(job, "write", "f", plugin.Options{"text": "x", "mode": mode})
		if !errors.As(err, &bad) || bad.Code != plugin.BadInput {
			t.Errorf("mode %o gave %v", int(mode), err)
		}
	}
	if _, err := os.Lstat(filepath.Join(job.Scratch, "f")); err == nil {
		t.Error("a file was made")
	}
	if _, err := do(job, "write", "f", plugin.Options{"text": "x", "mode": float64(0o700)}); err != nil {
		t.Fatal(err)
	}
}

// A move with no to: says what it needs.
func TestMoveNeedsTo(t *testing.T) {
	job := newJob(t, []string{"disk"}, nil)
	tree(t, job.Scratch, "a.txt")
	for _, opt := range []plugin.Options{nil, {"to": ""}} {
		_, err := do(job, "move", "a.txt", opt)
		if err == nil || err.Error() != "fs.move needs to:, the path to move it to" {
			t.Errorf("%v gave %v", opt, err)
		}
	}
}
