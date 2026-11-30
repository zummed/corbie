package client

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/zummed/corbie/machine"
	"github.com/zummed/corbie/secret"
	"github.com/zummed/corbie/store"
)

// A Tree is a directory read to be submitted at a prefix: each of its *.yaml
// files that .corbieignore does not list is a machine at a location.
type Tree struct {
	Prefix string
	// Directory is the directory's absolute path, every link followed. A
	// machine reads it as run.context.
	Directory string
	Machines  []*Machine
	// Listed is each file and directory .corbieignore lists that the
	// directory holds, from the directory, a directory ending in /.
	Listed []string
	// Tests is each test file of the directory, from the directory. A test
	// file is no machine.
	Tests []string
	// Files is every file of the directory, by its path from the directory,
	// but for .git and the config directory: the store keeps them as the
	// tree's files, and a gateway is sent them. A tree of one file holds the
	// files that were read.
	Files map[string][]byte
	// From is the version the tree in the store must be at for a submit to
	// be taken: any, where it is empty.
	From string
	// File is, for a tree of one file, that file's path from the directory.
	File string
}

// A Machine is one *.yaml file of a tree.
type Machine struct {
	Path     string // from the directory, such as devices/boiler.yaml
	Location string // such as /home/devices/boiler
	Draft    *machine.Draft
	Problem  error // what stopped the file being read; Draft is nil
}

// ReadTree reads every *.yaml in dir and below it as a machine, but for .git,
// each test file and what the .corbieignore at the top of dir lists. A
// listed file and a test file have no location, and a machine may still read
// a listed file. at is the prefix, by default /
// and the directory's own name, and one that cannot be a prefix is an error,
// as is a line of .corbieignore that is no path in dir. A file that cannot be
// read as a machine, or whose path gives no location, is given with its
// Problem.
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
	if err := store.CheckLocation(at); err != nil || at == "/" {
		return nil, fmt.Errorf("--at %s: a prefix is / and the names of one or more directories, as /home, and is not / alone", at)
	}
	listed, err := readIgnore(full)
	if err != nil {
		return nil, err
	}
	t := &Tree{Prefix: at, Directory: full, Files: map[string][]byte{}}
	if src, err := os.ReadFile(filepath.Join(full, ignoreFile)); err == nil {
		t.Files[ignoreFile] = src
	}
	err = filepath.WalkDir(full, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(full, name)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		switch {
		case d.IsDir() && (d.Name() == ".git" || d.Name() == ConfigName):
			return filepath.SkipDir
		case listed[rel] && d.IsDir():
			t.Listed = append(t.Listed, rel+"/")
			return filepath.SkipDir
		case listed[rel]:
			t.Listed = append(t.Listed, rel)
			return nil
		case d.IsDir() || !strings.HasSuffix(d.Name(), ".yaml"):
			return nil
		case IsTest(d.Name()):
			t.Tests = append(t.Tests, rel)
			return nil
		}
		m := &Machine{Path: rel}
		m.Location = at + "/" + strings.TrimSuffix(m.Path, ".yaml")
		m.Draft, m.Problem = readMachine(full, m.Path, t.Files, func(file string, src []byte, load func(string) ([]byte, error)) (*machine.Draft, error) {
			return machine.ParseAt(file, src, load, func(file string) bool { return located(listed, file) })
		})
		t.Machines = append(t.Machines, m)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if err := readAll(full, t.Files); err != nil {
		return nil, err
	}
	// A location's name is one the store holds, and a location has nothing
	// below it: a file that breaks either is a problem, reported with the
	// rest, and both files of a pair are.
	placed := map[string]*Machine{}
	for _, m := range t.Machines {
		if err := store.CheckLocation(m.Location); err != nil {
			m.Draft, m.Problem = nil, err
			continue
		}
		placed[m.Location] = m
	}
	for _, m := range t.Machines {
		if placed[m.Location] != m {
			continue
		}
		for above := path.Dir(m.Location); above != at && above != "/"; above = path.Dir(above) {
			if a := placed[above]; a != nil {
				a.Draft, a.Problem = nil, fmt.Errorf("it is beside a directory of the same name, which holds the machine at %s: a location has nothing below it", m.Location)
				m.Draft, m.Problem = nil, fmt.Errorf("it is below the location of %s: a location has nothing below it", a.Path)
			}
		}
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
	return filepath.WalkDir(dir, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == ConfigName) {
			return filepath.SkipDir
		}
		rel, err := filepath.Rel(dir, name)
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		if rel = filepath.ToSlash(rel); files[rel] == nil {
			files[rel], err = os.ReadFile(name)
		}
		return err
	})
}

// ReadFile reads the file at rel in the context dir as a tree of its own,
// whose prefix at is the file's location. A script file is wrapped as Script
// wraps it, with job. A file that cannot be read as a machine is given with
// its Problem.
func ReadFile(dir, rel, at string, job ScriptJob) (*Tree, error) {
	if err := store.CheckLocation(at); err != nil || at == "/" {
		return nil, fmt.Errorf("--at %s: a prefix is / and the names of one or more directories, as /home, and is not / alone", at)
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
		m.Draft, m.Problem = readMachine(dir, rel, t.Files, func(file string, src []byte, load func(string) ([]byte, error)) (*machine.Draft, error) {
			return machine.ParseAt(file, src, load, nil)
		})
	}
	return t, nil
}

// ignoreFile is the file at the top of a tree's directory that lists what
// in it is no machine.
const ignoreFile = ".corbieignore"

// ConfigName is the name of the config directory corbie up makes in the
// directory it submits. Nothing in it is a machine.
const ConfigName = ".corbie"

// readIgnore reads the paths the .corbieignore at the top of a directory
// lists, each from the directory: one a line, and a directory for everything
// below it. A line starting with # and an empty line are passed over. A
// directory with none lists nothing.
func readIgnore(dir string) (map[string]bool, error) {
	src, err := os.ReadFile(filepath.Join(dir, ignoreFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	listed := map[string]bool{}
	for i, line := range strings.Split(string(src), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if path.IsAbs(line) || strings.HasPrefix(line, "!") || path.Clean(line) == "." || slices.Contains(strings.Split(line, "/"), "..") ||
			strings.ContainsFunc(line, func(r rune) bool { return strings.ContainsRune(`\*?[`, r) || unicode.IsControl(r) }) {
			return nil, fmt.Errorf("%s line %d: %q: a line is a path inside the directory, not the directory itself, with no .., no / or ! at its start, no \\, *, ? or [ and no control character", ignoreFile, i+1, line)
		}
		listed[path.Clean(line)] = true
	}
	return listed, nil
}

// located says whether a file of a tree's directory, by its path from it,
// is a machine at a location: a *.yaml file outside .git, no test file, that
// .corbieignore does not list, itself or by a directory above it.
func located(listed map[string]bool, file string) bool {
	if !strings.HasSuffix(file, ".yaml") || IsTest(file) {
		return false
	}
	for at := path.Clean(file); at != "."; at = path.Dir(at) {
		if listed[at] || path.Base(at) == ".git" || path.Base(at) == ConfigName {
			return false
		}
	}
	return true
}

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
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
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

// secretsOf gives the names of the secrets a draft's jobs and its child
// definitions name, in order.
func secretsOf(d *machine.Draft) []string {
	all := map[string]bool{}
	var add func(d *machine.Draft)
	add = func(d *machine.Draft) {
		allow := slices.Clone(d.Definition.Allow)
		for _, job := range machine.Jobs(d.Definition) {
			allow = append(allow, job.Job.Allow...)
		}
		for _, name := range secret.Named(allow) {
			all[name] = true
		}
		for _, child := range d.Children {
			add(child)
		}
	}
	add(d)
	return slices.Sorted(maps.Keys(all))
}
