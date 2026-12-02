package machine

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"
	"unicode"

	"github.com/zummed/corbie/store"
)

// ConfigDir is the config directory corbie up makes in the directory it
// submits. Nothing in it is a machine.
const ConfigDir = ".corbie"

// A TreeFile is one *.yaml file of a tree.
type TreeFile struct {
	Path     string // from the directory, such as devices/boiler.yaml
	Location string // such as /home/devices/boiler
	Draft    *Draft
	Problem  error // what stopped the file being read; Draft is nil
}

// IsTestFile says whether a file is a test file, by its name: one that ends
// in .test.yaml. A test file is no machine, and has no location.
func IsTestFile(file string) bool { return strings.HasSuffix(file, ".test.yaml") }

// TreeName says whether a name on the way to a file may be in a tree: every
// name but .git and the config directory, in capitals or not, which a
// submit of a directory passes over. A file system that takes .GIT for .git
// would write such a file into the repository.
func TreeName(part string) bool {
	return !strings.EqualFold(part, ".git") && !strings.EqualFold(part, ConfigDir)
}

// portable says whether a name is the same file on every file system: one
// that does not end in . or a space, holds no : and no character that is
// not shown, and is no short name Windows makes, as GIT~1. Windows and macOS
// take such a name for another, which may be .git or the config directory.
func portable(part string) bool {
	short := strings.LastIndexByte(part, '~')
	return !strings.HasSuffix(part, ".") && !strings.HasSuffix(part, " ") &&
		!strings.ContainsFunc(part, func(r rune) bool { return r == ':' || !unicode.IsPrint(r) }) &&
		(short < 0 || strings.Trim(part[short+1:], "0123456789") != "" || part[short+1:] == "")
}

// TreePath checks the path of a file a tree holds, from the tree's
// directory: names joined by /, none of them empty, ., .., .git or the
// config directory in capitals or not, none that another file system takes
// for another name, and no \. It is the one rule for what a directory's
// submit sends, what a job builds, what the controller keeps and what an
// export writes.
func TreePath(name string) error {
	ok := fs.ValidPath(name) && name != "." && !strings.Contains(name, `\`)
	for _, part := range strings.Split(name, "/") {
		ok = ok && TreeName(part) && portable(part)
	}
	if !ok {
		return fmt.Errorf("%q is not the path of a file in a tree: a path is names joined by /, with no \\ or :, and no name that is empty, ., .., .git or %s in capitals or not, that ends in . or a space, or that ends in ~ and a number", name, ConfigDir)
	}
	return nil
}

// NoLocation says why a file of a tree's directory, by its path from it,
// has no location whatever it holds, as "is a test file", or gives "" for a
// file that may have one: a *.yaml file, no test file, under no directory
// whose name starts with a dot. Such a file is a machine when it names its
// type.
func NoLocation(file string) string {
	switch {
	case underDot(file):
		return "is under a directory whose name starts with ."
	case !strings.HasSuffix(file, ".yaml"):
		return "is no *.yaml file"
	case IsTestFile(file):
		return "is a test file"
	}
	return ""
}

// underDot says whether a file of a tree's directory, by its path from it,
// is under a directory whose name starts with a dot. No file there is a
// machine, and no test file there is run with the tree.
func underDot(file string) bool {
	for at := path.Dir(path.Clean(file)); at != "."; at = path.Dir(at) {
		if strings.HasPrefix(path.Base(at), ".") {
			return true
		}
	}
	return false
}

// Place checks the locations of a tree's machines at a prefix. A location's
// name is one the store holds, and a location has nothing below it: a file
// that breaks either is given a problem, and both files of a pair are.
func Place(at string, machines []*TreeFile) {
	placed := map[string]*TreeFile{}
	for _, m := range machines {
		if err := store.CheckLocation(m.Location); err != nil {
			m.Draft, m.Problem = nil, err
			continue
		}
		placed[m.Location] = m
	}
	for _, m := range machines {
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
}

// ReadTree reads the machines among a tree's files, given by their paths
// from the tree's directory, as a submit of the directory reads them. load
// gives a file by its path. A file that cannot be read as a machine, or
// whose path gives no location, is given with its Problem. noType is each
// *.yaml file that names no type, and so is no machine. tests is each test
// file that is run with the tree. only is, for a tree of one file, that
// file: its machine is at the prefix, and must name its type.
func ReadTree(at, only string, paths []string, load func(string) ([]byte, error)) (machines []*TreeFile, noType, tests []string) {
	if only != "" {
		m := &TreeFile{Path: only, Location: at}
		if src, err := load(only); err != nil {
			m.Problem = err
		} else {
			m.Draft, m.Problem = ParseAt(only, src, load, false)
		}
		return []*TreeFile{m}, nil, nil
	}
	// The files are read in the order a walk of the directory gives them:
	// by each name on the way, so that a directory's files follow it.
	paths = slices.SortedFunc(slices.Values(paths), func(a, b string) int {
		return slices.Compare(strings.Split(a, "/"), strings.Split(b, "/"))
	})
	for _, file := range paths {
		if IsTestFile(file) && !underDot(file) {
			tests = append(tests, file)
		}
		if NoLocation(file) != "" {
			continue
		}
		m := &TreeFile{Path: file, Location: at + "/" + strings.TrimSuffix(file, ".yaml")}
		if src, err := load(file); err != nil {
			m.Problem = err
		} else {
			m.Draft, m.Problem = ParseAt(file, src, load, true)
		}
		if errors.Is(m.Problem, errNoType) {
			noType = append(noType, file)
			continue
		}
		machines = append(machines, m)
	}
	Place(at, machines)
	return machines, noType, tests
}

// Allows gives every allow entry a draft writes: the definition's, each
// job's, and those of its child definitions.
func (d *Draft) Allows() []string {
	allow := slices.Clone(d.Definition.Allow)
	for _, job := range Jobs(d.Definition) {
		allow = append(allow, job.Job.Allow...)
	}
	for _, child := range d.Children {
		allow = append(allow, child.Allows()...)
	}
	return allow
}
