package plugin

import (
	"context"
	"errors"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zummed/corbie/blob"
	"github.com/zummed/corbie/permission"
)

// A Job is what a plugin is given of the job its script runs in: the few
// ways out, which Corbie keeps. A plugin never opens anything by itself. It
// asks here for a way to connect, a path, a program or a variable; every
// layer of the job's permissions is checked, what was used is noted, and
// the thing is handed over or refused.
type Job struct {
	Context context.Context
	// Perms is every layer that applies to the job.
	Perms *permission.Set
	// Scratch is the job's own directory: a path with no leading slash is in
	// it.
	Scratch string
	// Wrapper is the exec wrapper: the runner's own command, put in front
	// of every program started.
	Wrapper []string
	// Path is where programs are looked for.
	SearchPath string
	// Secrets are the values of the secrets the job was sent, by name.
	Secrets map[string]string
	// Channel is the job's own channel, which every job has.
	Channel Channel
	// Noted, where it is set, is told each further form a secret's value
	// is about to leave in, before the value is handed over. The job's
	// runner searches what the job's process prints, which the process
	// cannot do for itself, and learns the forms this way.
	Noted func(form, names string)
	// Manual gives the pages of the manual the binary carries, in the
	// manual's order.
	Manual func() []ManualPage

	mu      sync.Mutex
	closers []func()
	masks   *Masks
}

// The Channel is a job's own way to its runner: what it emits, its blobs,
// the machines it defines, and the runner's variables it is allowed.
type Channel interface {
	Emit(name string, data any) error
	Variable(name string) (value string, set bool, err error)
	ReadBlob(ref blob.Ref, from, length int64) ([]byte, error)
	WriteBlob(typ string, size int64, contents io.Reader) (blob.Ref, error)
	Define(source string, files map[string]string) (blob.Ref, error)
	// BuildTree reads a tree with files written over its own, a nil file
	// removed. It gives what is wrong with each file that has a problem or,
	// with nothing wrong, the tree written out, as a blob the job made.
	BuildTree(tree Tree, files map[string][]byte) (problems []TreeProblem, built *blob.Ref, err error)
}

// A Tree is a tree's files as a job with command: export gives them: its
// prefix, its version, each file by its path and, for a tree of one file,
// that file's path.
type Tree struct {
	At      string
	Version string
	File    string
	Files   map[string]*Blob
}

// A TreeProblem is what is wrong with one file of a tree that is no
// machine.
type TreeProblem struct {
	Path string
	Text string
}

// OnEnd has something done when the job ends, however it ends.
func (j *Job) OnEnd(do func()) {
	j.mu.Lock()
	j.closers = append(j.closers, do)
	j.mu.Unlock()
}

// End does what was left for the job's end.
func (j *Job) End() {
	j.mu.Lock()
	closers := j.closers
	j.closers = nil
	j.mu.Unlock()
	for i := len(closers) - 1; i >= 0; i-- {
		closers[i]()
	}
}

// Dial opens a connection, plain, for a plugin to use or to encrypt. The
// destination is checked by the name asked for and again by the address
// the name resolves to, and only an address that was checked is connected
// to. A plugin that is handed further addresses dials each the same way.
//
// With secrets, the connection is one they may travel over: each must be
// bound to this destination, as it must be when its value is asked for.
func (j *Job) Dial(ctx context.Context, address string, with ...*Secret) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, Errorf(BadInput, "%q is not a host and a port", address)
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return nil, Errorf(BadInput, "%q is not a host and a port: a port is a number from 1 to 65535", address)
	}
	port = strconv.Itoa(n)
	if err := permission.CheckHost(host); err != nil {
		return nil, Errorf(BadInput, "%v", err)
	}
	host = permission.NormalHost(host)
	named := net.JoinHostPort(host, port)
	if ip := net.ParseIP(host); ip != nil {
		if r := j.Perms.Check(permission.Net, named); r != nil {
			return nil, r
		}
		if r := j.bound(with, permission.Net+":"+named); r != nil {
			return nil, r
		}
		return j.connect(ctx, named)
	}
	// A denied name is refused before it is looked up, and no name is
	// looked up for a connection no list could allow.
	if r := j.Perms.Denied(permission.Net, named); r != nil {
		return nil, r
	}
	if !j.Perms.Peek(permission.Net, named) && !j.Perms.AllowsAnAddress() {
		return nil, j.Perms.Check(permission.Net, named)
	}
	addrs, err := lookup(ctx, host)
	if err != nil {
		return nil, Errorf(NotFound, "the host name %q could not be looked up: %v", host, err)
	}
	var refusal *permission.Refusal
	var last error
	for _, addr := range addrs {
		at := net.JoinHostPort(addr, port)
		// An address a layer denies is never connected to, and a name that
		// passes only by one of its addresses is connected to at that one.
		if j.Perms.Denied(permission.Net, at) != nil || !j.Perms.Peek(permission.Net, named, at) {
			if refusal == nil {
				refusal = j.Perms.Check(permission.Net, named, at)
			}
			continue
		}
		if r := j.Perms.Check(permission.Net, named, at); r != nil {
			return nil, r
		}
		if r := j.bound(with, permission.Net+":"+named); r != nil {
			return nil, r
		}
		conn, err := j.connect(ctx, at)
		if err == nil {
			return conn, nil
		}
		last = err
	}
	if last != nil {
		return nil, last
	}
	if refusal == nil {
		refusal = j.Perms.Check(permission.Net, named)
	}
	return nil, refusal
}

// lookup gives the addresses a name has. A name is looked up once for a
// connection, and what is connected to is what that gave.
var lookup = func(ctx context.Context, host string) ([]string, error) {
	return (&net.Resolver{PreferGo: true}).LookupHost(ctx, host)
}

// dial opens a connection to an address that was checked.
var dial = func(ctx context.Context, address string) (net.Conn, error) {
	return (&net.Dialer{Timeout: 30 * time.Second}).DialContext(ctx, "tcp", address)
}

func (j *Job) connect(ctx context.Context, address string) (net.Conn, error) {
	conn, err := dial(ctx, address)
	if err != nil {
		var timeout net.Error
		if errors.As(err, &timeout) && timeout.Timeout() {
			return nil, Errorf(TimedOut, "connecting to %s timed out", address)
		}
		return nil, Errorf(Refused, "could not connect to %s: %v", address, err)
	}
	j.OnEnd(func() { _ = conn.Close() })
	return conn, nil
}

// bound checks that every secret in the handles may go to a destination,
// written as a permission is: "net:host:port", "exec:program" or
// "fs.write:/path". It is the one check of where a secret may go: a way
// out asked for with secrets makes it, and so does the asking for a value,
// so the two cannot disagree. A connection is a secret's destination by
// the host as it was asked for, and not by an address the name resolves
// to.
func (j *Job) bound(with []*Secret, destination string) *permission.Refusal {
	for _, s := range with {
		for _, name := range s.Names() {
			if r := j.Perms.Check(permission.Secret, name+"@"+destination); r != nil {
				return r
			}
		}
	}
	return nil
}

// inScratch gives a path with no leading slash as a place in the job's
// scratch directory. It is never taken from anywhere else: not from the root
// of the disk, and not from wherever the process happens to stand.
func (j *Job) inScratch(path string) (string, error) {
	if filepath.IsAbs(path) {
		return path, nil
	}
	if filepath.VolumeName(path) != "" || strings.HasPrefix(path, "/") || strings.HasPrefix(path, string(filepath.Separator)) {
		// On Windows, /srv is on whichever drive is current.
		return "", Errorf(BadInput, "%s names no place: a path on this computer starts with its drive, as C:/", path)
	}
	if j.Scratch == "" {
		return "", Errorf(BadInput, "the job has no scratch directory, so %s, with no leading /, names no place", path)
	}
	return filepath.Join(j.Scratch, path), nil
}

// Path gives a file's real location, to read or to write. The path is
// checked where it really points, after links are followed.
func (j *Job) Path(path string, write bool) (string, error) {
	if path == "" {
		return "", Errorf(BadInput, "the path is empty")
	}
	path, err := j.inScratch(path)
	if err != nil {
		return "", err
	}
	real, err := permission.RealPath(path)
	if err != nil {
		return "", Errorf(BadInput, "%v", err)
	}
	kind := permission.Read
	if write {
		kind = permission.Write
	}
	if r := j.Perms.Check(kind, filepath.ToSlash(real)); r != nil {
		return "", r
	}
	return real, nil
}

// Entry gives the real location of a name in its directory, for the name
// itself to be removed. The directory is taken where it really is, and the
// name is not followed if it is a link: removing a link removes the link
// and not what it points to. It is checked against fs.write.
func (j *Job) Entry(path string) (string, error) {
	if path == "" {
		return "", Errorf(BadInput, "the path is empty")
	}
	path, err := j.inScratch(path)
	if err != nil {
		return "", err
	}
	directory, err := permission.RealPath(filepath.Dir(path))
	if err != nil {
		return "", Errorf(BadInput, "%v", err)
	}
	real := filepath.Join(directory, filepath.Base(path))
	if r := j.Perms.Check(permission.Write, filepath.ToSlash(real)); r != nil {
		return "", r
	}
	return real, nil
}

// MayRead says whether the job may read what is at a path, given as it
// really is, and notes the read as used when it may.
func (j *Job) MayRead(real string) bool {
	return j.Perms.Check(permission.Read, filepath.ToSlash(real)) == nil
}

// DeniesRead says whether a deny entry of the job's names reading what is at
// a path, given as it really is, without noting anything as used.
func (j *Job) DeniesRead(real string) bool {
	return j.Perms.Denied(permission.Read, filepath.ToSlash(real)) != nil
}

// Whole checks that the job is allowed the whole of a group: "network",
// "disk" or "all". It is for something a plugin starts that does its own
// reaching, which Corbie cannot hold to a scope: it may be had only where
// everything it could use is allowed, and its use is noted.
func (j *Job) Whole(group string) error {
	if r := j.Perms.CheckGroup(group); r != nil {
		return r
	}
	return nil
}

// Refusal gives the refusal inside an error, or nil. What a way out
// refused can come back to a plugin inside the error of a library it
// wraps, and the plugin passes the refusal on as it is.
func Refusal(err error) error {
	var refusal *permission.Refusal
	if errors.As(err, &refusal) {
		return refusal
	}
	return nil
}

// Directory makes a fresh directory inside the job's scratch directory, for a
// plugin's own working files. It goes with the scratch directory when the job
// ends.
func (j *Job) Directory(pattern string) (string, error) {
	dir, err := os.MkdirTemp(j.Scratch, pattern)
	if err != nil {
		return "", fileError(err, "the job's scratch directory")
	}
	return dir, nil
}

// File makes a fresh file inside the job's scratch directory, holding the
// contents, for a plugin to hand a program. Only the runner's user can read
// it, and it goes with the scratch directory when the job ends.
func (j *Job) File(pattern string, contents []byte) (string, error) {
	file, err := os.CreateTemp(j.Scratch, pattern)
	if err != nil {
		return "", fileError(err, "the job's scratch directory")
	}
	_, err = file.Write(contents)
	if cerr := file.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", fileError(err, "the job's scratch directory")
	}
	return file.Name(), nil
}

// ProgramOptions are what a started program is given.
type ProgramOptions struct {
	// Args are the program's arguments, each text, a number, true or false,
	// or a handle to a secret.
	Args []any
	// Env are the program's variables.
	Env []Variable
	Dir string
	// Stdin is what the program reads. Input, a handle to a secret, is
	// given to it in Stdin's place.
	Stdin io.Reader
	Input *Secret
}

// A Variable is one variable a program is started with. Its value is text,
// a number, true or false, or a handle to a secret. NameOf, where it is
// set, gives the name from the value as the program is given it.
type Variable struct {
	Name   string
	Value  any
	NameOf func(value string) string
}

// forProgram gives a value that goes to a program as the text the program
// is given: a secret in it is revealed for that program alone. Null is
// refused, since a script that wrote it meant some value.
func (j *Job) forProgram(value any, place, destination string) (string, error) {
	if value == nil {
		return "", Errorf(BadInput, "%s is null: it is text, a number, true or false, or a handle to a secret", place)
	}
	value, err := TextOf(value, place)
	if err != nil {
		return "", err
	}
	return j.Reveal(value, destination)
}

// Program starts a program. The program the script named is checked before
// it is looked for, and it is what is noted as used; the exec wrapper, if
// there is one, goes in front.
func (j *Job) Program(ctx context.Context, name string, opt ProgramOptions) (*exec.Cmd, error) {
	if name == "" {
		return nil, Errorf(BadInput, "the program has no name")
	}
	name, err := j.named(name)
	if err != nil {
		return nil, err
	}
	path := filepath.FromSlash(name)
	// The program is checked before it is looked for.
	if r := j.Perms.Check(permission.Exec, name); r != nil {
		return nil, r
	}
	if !hasPath(name) {
		if path = j.find(name); path == "" {
			return nil, Errorf(NotFound, "the program %q was not found", name)
		}
	}
	// What goes to the program is revealed here, for this program, and
	// nowhere else.
	to := permission.Exec + ":" + name
	args := make([]string, len(opt.Args))
	for i, arg := range opt.Args {
		if args[i], err = j.forProgram(arg, "args item "+strconv.Itoa(i+1), to); err != nil {
			return nil, err
		}
	}
	variables := make([]string, len(opt.Env))
	for i, variable := range opt.Env {
		value, err := j.forProgram(variable.Value, "env "+variable.Name, to)
		if err != nil {
			return nil, err
		}
		name := variable.Name
		if variable.NameOf != nil {
			name = variable.NameOf(value)
		}
		if !variableName(name) {
			return nil, Errorf(BadInput, "%q is not a variable's name", name)
		}
		variables[i] = name + "=" + value
	}
	stdin := opt.Stdin
	if opt.Input != nil {
		text, err := j.Reveal(opt.Input, to)
		if err != nil {
			return nil, err
		}
		stdin = strings.NewReader(text)
	}
	argv := []string{path}
	env := append([]string{"PATH=" + j.SearchPath}, variables...)
	if len(j.Wrapper) > 0 {
		// The wrapper is the runner's own, and is started with nothing a
		// script chose: a variable can change what any program loads. The
		// program's variables are handed to it inside, by env.
		wrapper := j.Wrapper[0]
		if !hasPath(wrapper) {
			if wrapper = j.find(wrapper); wrapper == "" {
				return nil, Errorf(NotFound, "the runner's exec wrapper %q was not found", j.Wrapper[0])
			}
		}
		if len(variables) > 0 {
			// env takes anything holding = for a variable, and what
			// follows for the program.
			if strings.Contains(path, "=") {
				return nil, Errorf(BadInput, "this runner wraps programs, and behind its wrapper a program whose path holds = cannot be given variables")
			}
			argv = append(append([]string{"env"}, variables...), path)
		}
		argv = append(append([]string{wrapper}, j.Wrapper[1:]...), argv...)
		env = []string{"PATH=" + j.SearchPath, "CORBIE_SCRATCH=" + j.Scratch, "CORBIE_ALLOW=" + strings.Join(j.allowed(), "\n")}
	}
	argv = append(argv, args...)
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Env = env
	cmd.Dir = opt.Dir
	if cmd.Dir == "" {
		cmd.Dir = j.Scratch
	}
	cmd.Stdin = stdin
	return cmd, nil
}

// named gives a program as it is checked and noted. One named by its path
// is taken where the path really points, as every path is, and one with no
// leading slash is in the scratch directory, never from the root of the disk.
func (j *Job) named(program string) (string, error) {
	if !hasPath(program) {
		return program, nil
	}
	within, err := j.inScratch(program)
	if err != nil {
		return "", err
	}
	real, err := permission.RealPath(within)
	if err != nil {
		return "", Errorf(BadInput, "%v", err)
	}
	return filepath.ToSlash(real), nil
}

// hasPath says whether a program is named by its path, and not by its
// name alone.
func hasPath(program string) bool {
	return strings.ContainsAny(program, "/"+string(filepath.Separator))
}

// find gives the path of a program named with no path, looked for where
// the runner looks for programs, or nothing. On Windows a program is a
// file with .exe or .com, and Windows marks no file as one to run.
func (j *Job) find(name string) string {
	for _, dir := range filepath.SplitList(j.SearchPath) {
		for _, candidate := range permission.ProgramFiles(filepath.Join(dir, name)) {
			info, err := os.Stat(candidate)
			if err == nil && !info.IsDir() && (runtime.GOOS == "windows" || info.Mode()&0o111 != 0) {
				return candidate
			}
		}
	}
	return ""
}

// variableName says whether name can be the name of a variable: letters,
// digits and _, not starting with a digit.
func variableName(name string) bool {
	for i, c := range name {
		if c != '_' && (c < 'A' || c > 'Z') && (c < 'a' || c > 'z') && (i == 0 || c < '0' || c > '9') {
			return false
		}
	}
	return name != ""
}

// allowed lists what the job's own definition allows, for the exec wrapper
// to use if it wants.
func (j *Job) allowed() []string {
	if len(j.Perms.Layers) == 0 {
		return nil
	}
	return j.Perms.Layers[0].Allow
}

// Variable gives the value of one of the runner's variables.
func (j *Job) Variable(name string) (string, bool, error) {
	if name == "" {
		return "", false, Errorf(BadInput, "the variable has no name")
	}
	if r := j.Perms.Check(permission.Env, name); r != nil {
		return "", false, r
	}
	return j.Channel.Variable(name)
}

// Reveal gives the real text of a value that may hold secrets, for the
// program or the file it is going into: "exec:program" or
// "fs.write:/path". A plugin calls it only together with the way out the
// value is going into. Every secret in the value must be bound to that
// destination, and if one is not, nothing is given.
func (j *Job) Reveal(value any, destination string) (string, error) {
	return j.reveal(value, destination, false)
}

// RevealOver gives the real text of a value that may hold secrets, for the
// connection it is going into, to an address written host:port. encrypted
// is the plugin's word that the connection is encrypted at this moment,
// and that nothing it wraps can fall back to a plain one. Without the
// word, a secret goes only when its entry lets it go to the host over a
// connection that is not encrypted, or anywhere.
func (j *Job) RevealOver(value any, address string, encrypted bool) (string, error) {
	return j.reveal(value, permission.Net+":"+address, encrypted)
}

// RevealTo gives a value that is sent to a web address, as RevealOver does
// for the connection the address is reached over, which the Job says.
func (j *Job) RevealTo(value any, to *url.URL) (string, error) {
	address, encrypted := connection(to)
	return j.reveal(value, permission.Net+":"+address, encrypted)
}

func (j *Job) reveal(value any, destination string, encrypted bool) (string, error) {
	switch v := value.(type) {
	case nil:
		return "", nil
	case string:
		return v, nil
	case *Secret:
		kind, address, _ := strings.Cut(destination, ":")
		if kind == permission.Exec {
			// A program is named here as it is when it is started.
			program, err := j.named(address)
			if err != nil {
				return "", err
			}
			destination = kind + ":" + program
		}
		if kind == permission.Net && !encrypted {
			destination = permission.Unencrypted + ":" + address
		}
		if r := j.bound([]*Secret{v}, destination); r != nil {
			return "", r
		}
		return v.reveal(j.Secrets, j.Note)
	}
	return "", Errorf(BadInput, "this should be text or a secret, and is %s", KindOf(value))
}

// Sent says whether the job was sent a secret of a name.
func (j *Job) Sent(name string) bool {
	_, sent := j.Secrets[name]
	return sent
}

// Key gives a secret's value to be used as a key, to sign or to make a
// keyed hash. What comes out is ordinary data, so only a secret bound to
// anywhere may be used this way.
func (j *Job) Key(value any) ([]byte, error) {
	if b, ok := value.(Bytes); ok {
		return b, nil
	}
	text, err := j.reveal(value, "*", false)
	return []byte(text), err
}

