package client

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/zummed/corbie/machine"
	"github.com/zummed/corbie/store"
)

// A Tree is a directory read to be submitted at a prefix: each of its *.yaml
// files that names its type is a machine at a location.
type Tree struct {
	Prefix string
	// Directory is the directory's absolute path, every link followed. A
	// machine reads it as run.context.
	Directory string
	// Force marks the submit of a directory that replaces a tree last
	// changed from no directory, whatever the directory lacks of it.
	Force    bool
	Machines []*Machine
	// NoType is each *.yaml file read that names no type, from the
	// directory. It is no machine.
	NoType []string
	// Tests is each test file of the directory, from the directory. A test
	// file is no machine.
	Tests []string
	// Files is every file of the directory, by its path from the directory,
	// but for .git and the config directory: the store keeps them as the
	// tree's files, and a gateway is sent them. A tree of one file holds the
	// files that were read.
	Files map[string][]byte
	// File is, for a tree of one file, that file's path from the directory.
	File string
}

// A Machine is one *.yaml file of a tree.
type Machine = machine.TreeFile

// ReadTree reads every *.yaml in dir and below it, but for each test file
// and those under a directory whose name starts with a dot, and each that
// names its type is a machine. A file with no type and a test file have no
// location, and a machine may still read one. at is the prefix, by default
// / and the directory's own name, and one that cannot be a prefix is an
// error. A file that cannot be read as a machine, or whose path gives no
// location, is given with its Problem.
func ReadTree(dir, at string) (*Tree, error) {
	// A walk does not follow a link at its start, and the directory may be
	// one.
	full, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if full, err = filepath.EvalSymlinks(full); err != nil {
		return nil, err
	}
	if at == "" {
		at = "/" + filepath.Base(full)
		if store.CheckLocation(at) != nil {
			return nil, fmt.Errorf("the directory's name gives the prefix %s, which cannot be one: a part holds no #, * or +; give --at", at)
		}
	}
	if err := store.CheckPrefix(at); err != nil {
		return nil, fmt.Errorf("--at %s: %w", at, err)
	}
	t := &Tree{Prefix: at, Directory: full, Files: map[string][]byte{}}
	// Which files are machines, and what each reads, is the same for a
	// directory and for a tree a job builds.
	var paths []string
	err = walkTree(full, func(rel string, _ fs.DirEntry) error {
		paths = append(paths, rel)
		return nil
	})
	if err != nil {
		return nil, err
	}
	t.Machines, t.NoType, t.Tests = machine.ReadTree(at, "", paths, loader(full, t.Files))
	if err := readAll(full, t.Files); err != nil {
		return nil, err
	}
	return t, nil
}

// DirectoryFiles reads every file in dir and below it, by its path from dir,
// but for .git and the config directory: what a submit of the directory
// sends as the tree's files.
func DirectoryFiles(dir string) (map[string][]byte, error) {
	files := map[string][]byte{}
	return files, readAll(dir, files)
}

// readAll reads every file in dir and below it into files, by its path from
// dir, but for .git and the config directory. A link is no file.
func readAll(dir string, files map[string][]byte) error {
	return walkTree(dir, func(rel string, d fs.DirEntry) error {
		if !d.Type().IsRegular() || files[rel] != nil {
			return nil
		}
		var err error
		files[rel], err = os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
		return err
	})
}

// walkTree calls each with every entry in dir and below it that is no
// directory, by its path from dir, but for .git and the config directory.
func walkTree(dir string, each func(rel string, d fs.DirEntry) error) error {
	return filepath.WalkDir(dir, func(name string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case !machine.TreeName(d.Name()) && d.IsDir():
			return filepath.SkipDir
		case !machine.TreeName(d.Name()), d.IsDir():
			return nil
		}
		rel, err := filepath.Rel(dir, name)
		if err != nil {
			return err
		}
		return each(filepath.ToSlash(rel), d)
	})
}

// ReadFile reads the file at rel in the context dir as a tree of its own,
// whose prefix at is the file's location. A script file is wrapped as Script
// wraps it, with job. A file that cannot be read as a machine is given with
// its Problem.
func ReadFile(dir, rel, at string, job ScriptJob) (*Tree, error) {
	if err := store.CheckPrefix(at); err != nil {
		return nil, fmt.Errorf("--at %s: %w", at, err)
	}
	m := &Machine{Path: rel, Location: at}
	t := &Tree{Prefix: at, Directory: dir, Machines: []*Machine{m}, Files: map[string][]byte{}, File: rel}
	if strings.HasSuffix(rel, ".js") {
		load := loader(dir, t.Files)
		// A script that cannot be read is no tree.
		if _, err := load(rel); err != nil {
			return nil, err
		}
		m.Draft, m.Problem = Script(rel, load, job)
		// To a gateway the tree is the flow the script is wrapped in, as a
		// file beside the script.
		t.File = strings.TrimSuffix(rel, ".js") + ".yaml"
		var err error
		if t.Files[t.File], err = scriptFlow(path.Base(rel), job); err != nil {
			return nil, err
		}
	} else {
		t.Machines, _, _ = machine.ReadTree(at, rel, nil, loader(dir, t.Files))
	}
	return t, nil
}

// ConfigName is the name of the config directory corbie up makes in the
// directory it submits. Nothing in it is a machine.
const ConfigName = machine.ConfigDir

// ContextOf gives the context of a file run from dir, and the file's path
// from there: dir, or the file's own directory for a file outside it.
func ContextOf(dir, file string) (context, rel string, err error) {
	rel, inside, err := Within(dir, file)
	if err != nil {
		return "", "", err
	}
	if inside {
		return dir, rel, nil
	}
	full, err := filepath.Abs(file)
	if err != nil {
		return "", "", err
	}
	return filepath.Dir(full), filepath.Base(full), nil
}

// Within gives a file's path from a directory, and says whether it is inside
// it. Their real paths are compared, since a directory can be reached by a link.
func Within(dir, name string) (string, bool, error) {
	full, err := filepath.Abs(name)
	if err != nil {
		return "", false, err
	}
	root, err := filepath.Abs(dir)
	if err != nil {
		return "", false, err
	}
	if root, err = filepath.EvalSymlinks(root); err != nil {
		return "", false, err
	}
	// A directory is followed. A file's own name stays as it is: a link is the
	// file, which its reader refuses or takes.
	real, base := full, ""
	if info, err := os.Stat(full); err != nil || !info.IsDir() {
		real, base = filepath.Dir(full), filepath.Base(full)
	}
	if real, err = filepath.EvalSymlinks(real); err != nil {
		return "", false, err
	}
	rel, err := filepath.Rel(root, filepath.Join(real, base))
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false, nil
	}
	return filepath.ToSlash(rel), true, nil
}

// inside says whether the file name in dir is inside it once every link to
// it is followed.
func inside(dir, name string) error {
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	real, err := filepath.EvalSymlinks(filepath.Join(dir, filepath.FromSlash(name)))
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(root, real)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("%s is outside the directory %s", name, dir)
	}
	return nil
}

// ReadMachine reads the machine at rel in the context dir. A path in it may
// name any file inside dir and none outside.
func ReadMachine(dir, rel string) (*machine.Draft, error) {
	return readMachine(dir, rel, nil, machine.ParseIn)
}

// readMachine reads a machine, and notes each file it reads in read, where
// it is given one.
func readMachine(dir, rel string, read map[string][]byte, parse func(string, []byte, func(string) ([]byte, error)) (*machine.Draft, error)) (*machine.Draft, error) {
	load := loader(dir, read)
	src, err := load(rel)
	if err != nil {
		return nil, err
	}
	return parse(rel, src, load)
}

// loader gives a file of the context dir by its path from it, and notes
// each file it gives in read, where it is given one. A path may name any
// file inside dir and none outside.
func loader(dir string, read map[string][]byte) func(string) ([]byte, error) {
	return func(name string) ([]byte, error) {
		if err := inside(dir, name); err != nil {
			return nil, err
		}
		src, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
		if err == nil && read != nil {
			read[path.Clean(filepath.ToSlash(name))] = src
		}
		return src, err
	}
}

// PrefixOf gives the prefix a file submitted alone is at by default: / and
// the file's name without its extension.
func PrefixOf(file string) string {
	return "/" + strings.TrimSuffix(strings.TrimSuffix(filepath.Base(file), ".js"), ".yaml")
}
