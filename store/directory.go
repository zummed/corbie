package store

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

// A directory store keeps every value as one plain file at the path its name
// gives. It keeps no party out of anything.
//
// A value is written to a temporary file beside its name and put onto the
// name in one move: a link for only-if-new, a rename otherwise. A rename
// onto a name can hide that name from a listing going on at the same time,
// so a listing holds the directory's lock shared and a replace holds it alone.
// That lock is also what makes only-if-unchanged hold across processes.
type directory struct {
	root string
	*notices
}

const (
	tmpPrefix = ".tmp-"
	lockDir   = ".lock"

	// tmpMaxAge is how old a leftover temporary file must be, by this
	// machine's clock, before a listing removes it.
	tmpMaxAge = time.Hour

	// A write whose directory or temporary file is taken away under it is
	// tried again this many times, waiting a little longer each time.
	directoryTries = 200
	directoryPause = 50 * time.Microsecond
)

// tempWritten is told of each temporary file before it is moved, for a test
// to take it away.
var tempWritten = func(tmp string) {}

// directoryNotices holds, by directory, what the stores of this process opened on
// it share.
var directoryNotices sync.Map

// openDirectory opens the directory store at dir. Nothing is made until something
// is written.
func openDirectory(dir string) (Store, error) {
	root, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	made := &notices{}
	made.os = &watcher{root: root, wrote: made.wrote}
	n, _ := directoryNotices.LoadOrStore(root, made)
	return &directory{root: root, notices: n.(*notices)}, nil
}

// whyNoVersion says a directory that is not there is that, and a version
// this user may not read is that.
func (f *directory) whyNoVersion() error {
	if _, err := os.Stat(f.root); gone(err) {
		return fmt.Errorf("store: the directory %q is not there (corbie init sets a store up)", f.root)
	}
	file, err := openFile(f.path(VersionName))
	if errors.Is(err, fs.ErrPermission) {
		return fmt.Errorf("store: %w", err)
	}
	if err == nil {
		_ = file.Close()
	}
	return nil
}

func (f *directory) path(name string) string {
	return filepath.Join(f.root, filepath.FromSlash(name))
}

// gone says whether err is a file or a directory not being there.
func gone(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

func (f *directory) Read(ctx context.Context, name string) ([]byte, Mark, error) {
	if err := checkName(name); err != nil {
		return nil, None, err
	}
	if err := ctx.Err(); err != nil {
		return nil, None, err
	}
	value, err := readFile(f.path(name))
	switch {
	case err == nil:
		return value, markOf(value), nil
	case gone(err), errors.Is(err, fs.ErrPermission), errors.Is(err, syscall.EISDIR):
		return nil, None, nil
	}
	return nil, None, err
}

func (f *directory) ReadPart(ctx context.Context, name string, from, length int64) ([]byte, error) {
	if err := checkName(name); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	file, err := openFile(f.path(name))
	if err != nil {
		if gone(err) || errors.Is(err, fs.ErrPermission) || errors.Is(err, syscall.EISDIR) {
			return nil, nil
		}
		return nil, err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	// No more is set aside than the file holds from there on.
	part := make([]byte, max(min(length, info.Size()-from), 0))
	n, err := file.ReadAt(part, from)
	if errors.Is(err, syscall.EISDIR) {
		return nil, nil // a path with names under it holds no value
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return part[:n], nil
}

// changesAtOnce is how many changes one process makes to directories at
// once. Each change waits on the disk, and a process waiting on the disk
// holds a thread of the operating system for each change, so any more wait
// for a turn, which holds none.
const changesAtOnce = 16

var changing = make(chan struct{}, changesAtOnce)

// startChange waits for a turn to change a directory, and gives the func
// that ends it.
func startChange(ctx context.Context) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case changing <- struct{}{}:
		return func() { <-changing }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (f *directory) Write(ctx context.Context, name string, value io.Reader, how How) (bool, error) {
	if err := checkName(name); err != nil {
		return false, err
	}
	head, more, err := begin(value, piece)
	if err != nil {
		return false, err
	}
	var rest io.Reader
	if more {
		rest = value
	}
	path := f.path(name)
	var done bool
	// The temporary file can go before it is moved: a listing clears old
	// ones, and a write can wait a long time for the lock. A value held
	// whole is written again.
	for range 3 {
		var t turn
		if err = t.take(ctx); err != nil {
			return false, err
		}
		var tmp string
		tmp, err = writeTemp(filepath.Dir(path), func(w io.Writer) error {
			return fill(ctx, w, head, rest, &t)
		})
		if err == nil {
			tempWritten(tmp)
			done, err = f.place(ctx, tmp, path, how)
		}
		t.give()
		if !gone(err) || rest != nil {
			break
		}
	}
	if done {
		f.wrote(name)
	}
	return done, err
}

// turn is one write's turn to change a directory.
type turn struct{ end func() }

// take waits for the turn.
func (t *turn) take(ctx context.Context) (err error) {
	t.end, err = startChange(ctx)
	return err
}

// give gives the turn back, if it is held.
func (t *turn) give() {
	if t.end != nil {
		t.end()
		t.end = nil
	}
}

// fill writes head into w, then the rest of the value, which r gives, a
// piece at a time. It gives back its turn while it reads each piece: the
// value can come from another computer, which sends it as slowly as it
// likes. It holds the turn again when it returns without an error.
func fill(ctx context.Context, w io.Writer, head []byte, r io.Reader, t *turn) error {
	if _, err := w.Write(head); err != nil || r == nil {
		return err
	}
	buf := make([]byte, piece)
	for {
		t.give()
		n, rerr := readPiece(r, buf)
		if rerr != nil && !errors.Is(rerr, io.EOF) {
			return rerr
		}
		if err := t.take(ctx); err != nil {
			return err
		}
		if _, err := w.Write(buf[:n]); err != nil {
			return err
		}
		if rerr != nil {
			return nil
		}
	}
}

// readPiece fills buf from r, and gives how much it read and the error that
// stopped it. Only io.EOF is the value's end: io.ReadFull would give a value
// cut off, which a reader reports as io.ErrUnexpectedEOF, as one that ended.
func readPiece(r io.Reader, buf []byte) (n int, err error) {
	for n < len(buf) && err == nil {
		var read int
		read, err = r.Read(buf[n:])
		n += read
	}
	return n, err
}

// place puts the temporary file onto path in the way how says and leaves no
// temporary file behind. Only this final act answers "already there" or
// "changed".
func (f *directory) place(ctx context.Context, tmp, path string, how How) (bool, error) {
	defer func() { _ = remove(tmp) }()
	if how.kind == onlyIfNew {
		err := link(tmp, path)
		if errors.Is(err, fs.ErrExist) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		return true, f.onDisk(filepath.Dir(path))
	}
	if done, err := f.replace(ctx, tmp, path, how); !done {
		return false, err
	}
	return true, f.onDisk(filepath.Dir(path))
}

// replace renames the temporary file onto path, holding the directory's lock
// alone while it does and no longer.
func (f *directory) replace(ctx context.Context, tmp, path string, how How) (bool, error) {
	unlock, err := f.lock(ctx, true)
	if err != nil {
		return false, err
	}
	defer unlock()
	if how.kind == onlyIfUnchanged {
		if same, err := f.unchanged(path, how.mark); !same {
			return false, err
		}
	}
	err = rename(tmp, path)
	return err == nil, err
}

// dirSynced is told of each directory made safe on disk, for a test to see
// that it was.
var dirSynced = func(dir string) {}

// onDisk makes what was just done to the names in a directory safe on disk:
// a change that was answered is still there after the machine loses power.
// Every directory above it in the directory is made safe as well: one made for
// the name a moment before, by this party or another, is itself a name in
// the one above, and is not on disk until that one is. A directory that has
// gone since was emptied by someone else, who answers for it.
func (f *directory) onDisk(dir string) error {
	for ; ; dir = filepath.Dir(dir) {
		err := syncDir(dir)
		if gone(err) {
			return nil
		}
		if err != nil {
			return err
		}
		dirSynced(dir)
		if dir == f.root {
			return nil
		}
	}
}

// unchanged says whether the file at path still has the mark. The directory's
// lock is held.
func (f *directory) unchanged(path string, mark Mark) (bool, error) {
	value, err := readFile(path)
	if gone(err) {
		return false, nil
	}
	return err == nil && markOf(value) == mark, err
}

func (f *directory) Copy(ctx context.Context, from, to string) (bool, error) {
	if err := errors.Join(checkName(from), checkName(to)); err != nil {
		return false, err
	}
	end, err := startChange(ctx)
	if err != nil {
		return false, err
	}
	defer end()
	src, dst := f.path(from), f.path(to)
	for i := range directoryTries {
		if err = mkdirAll(filepath.Dir(dst)); err == nil {
			err = link(src, dst)
		}
		switch {
		case err == nil:
			f.wrote(to)
			return true, f.onDisk(filepath.Dir(dst))
		case errors.Is(err, fs.ErrExist):
			if _, serr := os.Lstat(dst); serr == nil {
				return false, nil
			}
		case gone(err):
			if _, serr := os.Lstat(src); gone(serr) {
				return false, notThere(from)
			}
		default:
			return false, err
		}
		time.Sleep(time.Duration(i) * directoryPause)
	}
	return false, fmt.Errorf("store: no link made at %s: %v", to, err) //nolint:errorlint // not wrapped: a gone directory must not read as a missing name
}

func (f *directory) Delete(ctx context.Context, name string, how How) (bool, error) {
	if err := checkName(name); err != nil {
		return false, err
	}
	end, err := startChange(ctx)
	if err != nil {
		return false, err
	}
	defer end()
	path := f.path(name)
	if how.kind == onlyIfUnchanged {
		unlock, err := f.lock(ctx, true)
		if err != nil {
			return false, err
		}
		defer unlock()
		if same, err := f.unchanged(path, how.mark); !same {
			return false, err
		}
	}
	err = remove(path)
	if err != nil && !gone(err) {
		return false, err
	}
	if err == nil {
		// Leave no empty directories behind, as far up as they go.
		dir := filepath.Dir(path)
		for ; dir != f.root && os.Remove(dir) == nil; dir = filepath.Dir(dir) {
		}
		f.wrote(name)
		return true, f.onDisk(dir)
	}
	return true, nil
}

// List reads each file it lists, after the listing and without its lock,
// for the mark a read gives. For the first names it reads the directories
// under the path one at a time, in order, and stops once it has enough: so
// a path whose first parts are times, as the wakes are, is read only as far
// as is needed. It gives fewer where a file goes between the walk and the
// read for its mark.
func (f *directory) List(ctx context.Context, under string, most int) ([]Listed, error) {
	var names []string
	var err error
	if first := wanted(most); first == 0 {
		names, err = f.names(ctx, under)
	} else {
		names, err = f.first(ctx, under, first)
	}
	if err != nil {
		return nil, err
	}
	return f.marked(ctx, names)
}

// marked gives each name with the mark a read of it gives. A name that is
// gone when it is read was deleted after it was listed, and is left out.
func (f *directory) marked(ctx context.Context, names []string) ([]Listed, error) {
	listed := make([]Listed, 0, len(names))
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		file, err := openFile(f.path(name))
		switch {
		case gone(err), errors.Is(err, fs.ErrPermission), errors.Is(err, syscall.EISDIR):
			continue
		case err != nil:
			return nil, err
		}
		mark, err := markFrom(file)
		_ = file.Close()
		if err != nil {
			return nil, err
		}
		listed = append(listed, Listed{name, mark})
	}
	return listed, nil
}

// names gives every name under the path, in order.
func (f *directory) names(ctx context.Context, under string) ([]string, error) {
	if err := checkUnder(under); err != nil {
		return nil, err
	}
	unlock, err := f.lock(ctx, false)
	if err != nil {
		return nil, err
	}
	defer unlock()
	return f.walk(under)
}

// walk gives every name under the path, in order. Its caller has the lock.
func (f *directory) walk(under string) ([]string, error) {
	var names []string
	top := f.path(under)
	err := filepath.WalkDir(top, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if gone(err) {
				return nil // deleted while the listing was going on
			}
			return err
		}
		base := d.Name()
		if path == top && !d.IsDir() {
			return nil // a name, not a path with names under it
		}
		if d.IsDir() {
			if path != top && strings.HasPrefix(base, ".") {
				return fs.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(base, tmpPrefix) {
			if info, err := d.Info(); err == nil && time.Since(info.ModTime()) > tmpMaxAge {
				_ = os.Remove(path)
			}
			return nil
		}
		rel, err := filepath.Rel(f.root, path)
		if err != nil {
			return err
		}
		names = append(names, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.Sort(names)
	return slices.Compact(names), nil
}

// first gives the first n names under the path, in order, under one lock.
func (f *directory) first(ctx context.Context, under string, n int) ([]string, error) {
	if err := checkUnder(under); err != nil {
		return nil, err
	}
	unlock, err := f.lock(ctx, false)
	if err != nil {
		return nil, err
	}
	defer unlock()
	entries, err := os.ReadDir(f.path(under))
	if err != nil && !gone(err) {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if len(names) >= n {
			break
		}
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		at := e.Name()
		if under != "" {
			at = under + "/" + at
		}
		if !e.IsDir() {
			names = append(names, at)
			continue
		}
		below, err := f.walk(at)
		if err != nil {
			return nil, err
		}
		names = append(names, below...)
	}
	slices.Sort(names)
	return names[:min(len(names), n)], nil
}

func (f *directory) Notice(under string) (<-chan struct{}, func()) {
	return f.notice(under)
}

// writeTemp fills a new temporary file in dir, safely on disk, and gives its
// path. The directory is made if missing. A delete removes each directory it
// leaves empty, so dir can go between being made and being used: that says
// nothing about the name being written, and is tried again.
func writeTemp(dir string, fill func(io.Writer) error) (string, error) {
	var file *os.File
	var err error
	for i := range directoryTries {
		if err = mkdirAll(dir); err == nil {
			if file, err = createTemp(dir); err == nil {
				break
			}
		}
		if !gone(err) && !errors.Is(err, fs.ErrExist) {
			return "", err
		}
		time.Sleep(time.Duration(i) * directoryPause)
	}
	if err != nil {
		// Not the error itself, which can read as the name being taken.
		return "", fmt.Errorf("store: no temporary file made in %s: %v", dir, err) //nolint:errorlint // not wrapped, as the comment says
	}
	err = fill(file)
	if err == nil {
		err = file.Sync()
	}
	if cerr := file.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(file.Name())
		return "", err
	}
	return file.Name(), nil
}

func notThere(name string) error {
	return fmt.Errorf("store: %w at %s", ErrNothing, name)
}
