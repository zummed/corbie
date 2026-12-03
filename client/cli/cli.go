// Package cli is Corbie's command line. Everything it does to a run it does
// through the client package, so one act gives one answer in one set of
// words however it is asked for.
package cli

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/zummed/corbie/client"
	"github.com/zummed/corbie/identity"
	"github.com/zummed/corbie/manual"
	"github.com/zummed/corbie/role"
	"github.com/zummed/corbie/store"
	"golang.org/x/term"
)

// A Command is one command of the binary, or of a program that corbie
// <name> runs. The commands, their help, the manual's pages about them and
// the names by which a model is allowed to run them all come from the one
// table of these.
type Command struct {
	Name    string // as it is typed: "run submit", "controller enrol"
	Usage   string // what follows the name
	Summary string // one line
	Help    string // the rest of its page
	// Stays says the command stays until a run ends, or until stopped.
	Stays bool
	// Beside says corbie start takes the command's name beside the roles,
	// and runs it as a process of this binary, as it runs a program.
	Beside bool
	// Run carries the command out with what followed its name.
	Run func(e *Env, args []string) error
}

// Version is which build of this binary this is: of Corbie, or of a
// program read with Program. A release build is given it; any other build
// reads it from the main module's build information.
var Version string

func version() string {
	if Version != "" {
		return Version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return strings.TrimPrefix(info.Main.Version, "v")
	}
	return "dev"
}

// corbieVersion is which Corbie this binary is built with: its version
// for Corbie itself, and the version of the module it depends on for a
// program.
func corbieVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok || info.Main.Path == "github.com/zummed/corbie" {
		return version()
	}
	for _, m := range info.Deps {
		if m.Path == "github.com/zummed/corbie" {
			if m.Replace != nil {
				m = m.Replace
			}
			if m.Version != "" && m.Version != "(devel)" {
				return strings.TrimPrefix(m.Version, "v")
			}
		}
	}
	return "dev"
}

// An Env is what a command is run with: where it reads and writes, and
// the flags every command takes. The command adds its own to Flags.
type Env struct {
	In    io.Reader
	Out   io.Writer // the command's result
	Err   io.Writer // everything said along the way
	Flags *flag.FlagSet
	ctx   context.Context
	cmd   *Command
	table table // the table the command was found in

	config string
	store  string
	json   bool
	// via is the address of the gateway a client's command is sent to.
	via string
	// asked holds every store's address the command went to.
	asked []string
	// terminal says that standard input is a terminal a person types at,
	// and lines reads it a line at a time.
	terminal bool
	lines    *bufio.Reader

	// For the gateway, and for the manual in a browser.
	listen    string
	tokenFile string
	// clients are the configs whose clients the gateway acts as, and oidc
	// the OIDC issuer whose tokens it takes, if its address is given.
	clients []string
	oidc    oidc
	// site is the location a gateway started with --serve answers every
	// request as a page of.
	site string
	// serves says that --serve was written, if empty.
	serves bool

	// gatewayAt and gatewayToken are the address and the first token of
	// the gateway this process runs, for the programs started beside it.
	gatewayAt, gatewayToken string
	// answers is the gateway, on a serverless host, where the host calls
	// it for each request and nothing listens.
	answers http.Handler
	// whole says that this process is a whole Corbie on a serverless host:
	// corbie up, with every role and a store of the copy's own.
	whole bool
}

// usage is a mistake in how a command was written.
type usage struct{ text string }

func (u usage) Error() string { return u.text }

// Mistake is a mistake in how a command was written. The command ends with
// status 2, and its usage line is printed after what is wrong.
func Mistake(format string, args ...any) error { return usage{fmt.Sprintf(format, args...)} }

// Context is ended when the command is stopped.
func (e *Env) Context() context.Context { return e.ctx }

// ended is a command that waited for a run that ended badly: the command
// fails, having printed the run.
var errRunFailed = errors.New("the run did not end well")

// Main runs the command line and gives its exit status: 0 for success, 2
// for a mistake in how the command was written, 1 for failure. more are
// the binary's commands beside Corbie's own, such as corbie ui.
func Main(args []string, in io.Reader, out, errOut io.Writer, more ...Command) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return Run(ctx, slices.Concat(Commands, more), args, in, isTerminal(in), out, errOut)
}

// isTerminal says whether standard input is a terminal a person types at.
func isTerminal(in io.Reader) bool {
	f, ok := in.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

// Program runs the command line of a program that corbie <name> runs,
// from the program's own table of commands, and gives its exit status as
// Main does. A command named "" is the one run when no other is named.
// The program is given corbie's manual and version beside its own
// commands, and its manual has its commands' pages among Corbie's. corbie
// mcp reads that manual to give a model the program's commands, and tells
// the model the page named after the program.
func Program(name string, commands []Command, args []string, in io.Reader, out, errOut io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	t := table{name: "corbie " + name, commands: append(slices.Clip(commands), forPrograms(name)...)}
	args = t.hoist(args)
	if cmd, rest := t.find(args); cmd != nil {
		return t.do(ctx, cmd, rest, in, isTerminal(in), out, errOut)
	}
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		_, _ = fmt.Fprint(out, t.groupHelp(""))
		return 0
	}
	_, _ = fmt.Fprintf(errOut, "%s: %q is not a command.\n\n%s", t.name, strings.Join(args, " "), t.groupHelp(""))
	return 2
}

// Run is Main under a context, with the binary's table of commands.
// terminal says that standard input is a terminal a person types at.
func Run(ctx context.Context, commands []Command, args []string, in io.Reader, terminal bool, out, errOut io.Writer) int {
	t := own(commands)
	args = t.hoist(args)
	cmd, rest := t.find(args)
	if cmd == nil {
		if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
			_, _ = fmt.Fprint(out, t.overview())
			return 0
		}
		// The first word of several commands, with nothing after it or with
		// a call for help, is answered with those commands.
		group := args
		if last := args[len(args)-1]; last == "--help" || last == "-h" {
			group = args[:len(args)-1]
		}
		if text := t.groupHelp(strings.Join(group, " ")); text != "" {
			_, _ = fmt.Fprint(out, text)
			return 0
		}
		// A word that begins commands runs no program: what follows it is
		// a mistake, answered with those commands.
		if t.taken(args[0]) {
			_, _ = fmt.Fprintf(errOut, "corbie: %q is not a command.\n\n%s", strings.Join(group, " "), t.groupHelp(args[0]))
			return 2
		}
		// A flag is no program's name.
		if strings.HasPrefix(args[0], "-") {
			_, _ = fmt.Fprintf(errOut, "corbie: %s is a flag, and no command follows it.\n\ncorbie --help lists the commands.\n", args[0])
			return 2
		}
		// A word that begins no command runs the program of that name on
		// PATH, with the rest of the line.
		if path, err := exec.LookPath("corbie-" + args[0]); err == nil {
			return runProgram(ctx, path, args[1:], nil, in, out, errOut)
		}
		_, _ = fmt.Fprintf(errOut, "corbie: %q is not a command, and no program corbie-%s is on PATH.\n\ncorbie --help lists the commands.\n", strings.Join(group, " "), args[0])
		return 2
	}
	return t.do(ctx, cmd, rest, in, terminal, out, errOut)
}

// runProgram runs a program on PATH with the arguments after its name,
// standard input, output and error, and an environment, this process's
// when it is nil, and gives the program's exit status, also when corbie
// was stopped and the program ended well. A program a signal ended gives
// 1.
func runProgram(ctx context.Context, path string, args, env []string, in io.Reader, out, errOut io.Writer) int {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr, cmd.Env = in, out, errOut, env
	interruptible(cmd)
	err := cmd.Run()
	switch {
	case cmd.ProcessState != nil && cmd.ProcessState.ExitCode() >= 0:
		return cmd.ProcessState.ExitCode()
	case cmd.ProcessState != nil:
		return 1
	}
	_, _ = fmt.Fprintf(errOut, "corbie: %v\n", err)
	return 1
}

// interruptible has a stopped corbie interrupt a program it started, and
// wait ten seconds for it to end before killing it.
func interruptible(cmd *exec.Cmd) {
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 10 * time.Second
}

// A program is one found on PATH under the name corbie-<name>, and the
// arguments corbie start starts it with.
type program struct {
	name, path string
	args       []string
}

// programs lists the names of the programs on PATH that corbie <name>
// runs: the names found in each directory of PATH in order, each one that
// exec.LookPath finds, as corbie <name> does. A directory that cannot be
// read is skipped, and so is a name that is a command's or begins
// commands.
func (t table) programs() []string {
	var found []string
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			name, ok := strings.CutPrefix(entry.Name(), "corbie-")
			if runtime.GOOS == "windows" {
				name = strings.TrimSuffix(name, ".exe")
			}
			if !ok || name == "" || slices.Contains(found, name) || t.taken(name) {
				continue
			}
			if _, err := exec.LookPath("corbie-" + name); err == nil {
				found = append(found, name)
			}
		}
	}
	return found
}

// taken says whether a word is help, a command's name or begins the names
// of commands: corbie <word> runs no program under it.
func (t table) taken(word string) bool {
	if word == "help" {
		return true
	}
	cmd, _ := t.find([]string{word})
	return cmd != nil || len(t.rows(word+" ")) > 0
}

// A table is the commands a command line is read against: corbie's own, or
// a program's, under the words they are typed after.
type table struct {
	name     string // "corbie", or "corbie <name>" for a program
	commands []Command
	ends     string  // the line that ends every command's help
	guests   []guest // the programs corbie mcp allows commands of
}

// own is corbie's own table, of the binary's commands.
func own(commands []Command) table {
	return table{name: "corbie", commands: commands, ends: everywhere}
}

// own says whether the table is corbie's own.
func (t table) own() bool { return t.name == "corbie" }

// pages are the manual's pages, with a program's commands among them:
// corbie's own are in the manual already. A guest's pages go after the
// last page of their group.
func (t table) pages() []manual.Page {
	pages := manual.Pages()
	if t.own() {
		for _, g := range t.guests {
			for _, page := range g.pages {
				at := len(pages)
				for i, p := range pages {
					if p.Group == page.Group {
						at = i + 1
					}
				}
				pages = slices.Insert(pages, at, page)
			}
		}
		return pages
	}
	for i := range t.commands {
		c := &t.commands[i]
		pages = append(pages, manual.Page{Name: t.named(c), Group: "Commands", Summary: c.Summary, Text: t.helpOf(c)})
	}
	return pages
}

// named is a command's whole name, as it is typed.
func (t table) named(c *Command) string { return strings.TrimSpace(t.name + " " + c.Name) }

// do runs a command that has been found, with what followed its name, and
// gives its exit status. A command's result goes to out, and everything
// said along the way to errOut.
func (t table) do(ctx context.Context, cmd *Command, rest []string, in io.Reader, terminal bool, out, errOut io.Writer) int {
	e := cmd.env(ctx, in, out, errOut)
	e.terminal = terminal
	e.table = t
	named := t.named(cmd)
	err := cmd.Run(e, rest)
	var u usage
	switch {
	case err == nil:
		return 0
	case errors.Is(err, flag.ErrHelp):
		_, _ = fmt.Fprint(out, t.helpOf(cmd))
		return 0
	case errors.Is(err, errRunFailed), errors.Is(err, context.Canceled):
		return 1
	case errors.As(err, &u):
		_, _ = fmt.Fprintf(errOut, "%s: %s\n\nusage: %s\n", named, u.text, strings.TrimSpace(named+" "+cmd.Usage))
		return 2
	}
	_, _ = fmt.Fprintf(errOut, "%s: %s\n", named, e.clean(err.Error()))
	return 1
}

// env gives what a command is run with: where it reads and writes, and the
// flags every command takes. The command adds its own.
func (cmd *Command) env(ctx context.Context, in io.Reader, out, errOut io.Writer) *Env {
	e := &Env{In: in, Out: out, Err: errOut, ctx: ctx, cmd: cmd}
	e.Flags = flag.NewFlagSet(cmd.Name, flag.ContinueOnError)
	e.Flags.SetOutput(io.Discard)
	e.Flags.StringVar(&e.config, "config", os.Getenv("CORBIE_CONFIG"), "")
	e.Flags.StringVar(&e.store, "store", "", "")
	e.Flags.StringVar(&e.via, "gateway", "", "")
	e.Flags.BoolVar(&e.json, "json", false, "")
	return e
}

// typedLine reads a line a person types at the terminal, without its end,
// and gives io.EOF once nothing more can be typed. A hidden line is not
// shown as it is typed. An interrupt ends the read at once, with the
// terminal as it was.
func (e *Env) typedLine(hidden bool) (string, error) {
	type line struct {
		text string
		err  error
	}
	read := make(chan line, 1)
	restore := func() {}
	if f, ok := e.In.(*os.File); ok && hidden {
		fd := int(f.Fd())
		state, err := term.GetState(fd)
		if err != nil {
			return "", err
		}
		restore = func() { _ = term.Restore(fd, state) }
		go func() {
			typed, err := term.ReadPassword(fd)
			read <- line{string(typed), err}
		}()
	} else {
		if e.lines == nil {
			e.lines = bufio.NewReader(e.In)
		}
		go func() {
			text, err := e.lines.ReadString('\n')
			if errors.Is(err, io.EOF) && text != "" {
				err = nil
			}
			read <- line{strings.TrimRight(text, "\r\n"), err}
		}()
	}
	var got line
	select {
	case got = <-read:
	case <-e.ctx.Done():
		got.err = e.ctx.Err()
		restore()
	}
	// The terminal shows the end of a line typed and shown, and of no other.
	if hidden || got.err != nil {
		_, _ = fmt.Fprintln(e.Err)
	}
	return got.text, got.err
}

// clean takes a store's address out of an error, wherever the address came
// from: it may hold a password.
func (e *Env) clean(text string) string {
	for _, address := range append([]string{e.store, os.Getenv("CORBIE_STORE")}, e.asked...) {
		if strings.Contains(address, "://") {
			text = strings.ReplaceAll(text, address, "the store")
		}
	}
	return text
}

// find reads the command line once: the longest name in the table that the
// arguments begin with, and what follows it.
func (t table) find(args []string) (*Command, []string) {
	var found *Command
	var rest []string
	for i := range t.commands {
		c := &t.commands[i]
		words := strings.Fields(c.Name)
		if len(args) < len(words) {
			continue
		}
		if strings.Join(args[:len(words)], " ") == c.Name && (found == nil || len(words) > len(strings.Fields(found.Name))) {
			found, rest = c, args[len(words):]
		}
	}
	return found, rest
}

// hoist moves the flags every command takes, --json, --config, --store and
// --gateway, from before a command's words to after them, where its flags
// are read. A line that names no command is left as it is written.
func (t table) hoist(args []string) []string {
	var words, flags []string
	for i := 0; i < len(args); i++ {
		name, _, valued := strings.Cut(strings.TrimPrefix(args[i], "--"), "=")
		switch {
		case !strings.HasPrefix(args[i], "-"):
			words = append(words, args[i])
			if cmd, _ := t.find(words); cmd != nil {
				return slices.Concat(words, flags, args[i+1:])
			}
		case args[i] == "--json", valued && (name == "config" || name == "store" || name == "gateway"):
			flags = append(flags, args[i])
		case (name == "config" || name == "store" || name == "gateway") && i+1 < len(args):
			flags = append(flags, args[i], args[i+1])
			i++
		default:
			return args
		}
	}
	return args
}

// Find gives the command a command line names, as the one reading of it.
func Find(commands []Command, args []string) (*Command, []string) { return own(commands).find(args) }

// Parse reads a command's flags, which may be written anywhere among its
// arguments, and gives the arguments that are not flags.
func (e *Env) Parse(args []string) ([]string, error) {
	var plain []string
	for len(args) > 0 {
		if err := e.Flags.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil, err
			}
			return nil, Mistake("%v", err)
		}
		args = e.Flags.Args()
		if len(args) > 0 {
			plain = append(plain, args[0])
			args = args[1:]
		}
	}
	// A gateway does what a client does, and nothing else of corbie's.
	if name := e.cmd.Name; e.via != "" && e.table.name == "corbie" &&
		!strings.HasPrefix(name, "run ") && !strings.HasPrefix(name, "client secret ") && !strings.HasPrefix(name, "client value ") && name != "client show" {
		return nil, Mistake("--gateway is for the commands a client sends: corbie run …, corbie client show, corbie client secret … and corbie client value …")
	}
	return plain, nil
}

// Say writes a line of what the command says along the way.
func (e *Env) Say(format string, args ...any) { _, _ = fmt.Fprintf(e.Err, format+"\n", args...) }

// Given says whether a flag was written on the command line. A flag that
// would have no effect on what was asked for is refused as a mistake, so
// that nobody believes a limit is in force that is not.
func (e *Env) Given(name string) bool {
	found := false
	e.Flags.Visit(func(f *flag.Flag) { found = found || f.Name == name })
	return found
}

// Print writes a command's result: as JSON if that was asked for, or as
// the text given.
func (e *Env) Print(v any, text func() string) error {
	if e.json {
		data, err := json.Marshal(v, json.Deterministic(true))
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(e.Out, string(data))
		return err
	}
	_, err := fmt.Fprint(e.Out, text())
	return err
}

// Config is the config the command uses: the one --config or
// CORBIE_CONFIG names, or else the .corbie of the current directory or the
// nearest directory above it, which corbie up makes, or else the one in the
// user's config directory.
func (e *Env) Config() (identity.Config, error) {
	if e.config != "" {
		return identity.Config{Dir: e.config}, nil
	}
	dir, err := os.Getwd()
	for err == nil {
		at := filepath.Join(dir, client.ConfigName)
		if info, err := os.Stat(at); err == nil && info.IsDir() {
			return identity.Config{Dir: at}, nil
		}
		if filepath.Dir(dir) == dir {
			break
		}
		dir = filepath.Dir(dir)
	}
	return identity.DefaultConfig()
}

// address is the store to use: the one named on the command line, in place
// of the one the environment names, and that in place of the one the
// config recorded.
func (e *Env) address(recorded string) (string, error) {
	for _, address := range []string{e.store, os.Getenv("CORBIE_STORE"), recorded} {
		if address != "" {
			e.asked = append(e.asked, address)
			return address, nil
		}
	}
	return "", fmt.Errorf("no store is known: name one with --store, or set this computer up with corbie init")
}

// moved saves the address a store's members now have in the trust a runner
// or a client holds for the controller, where the trust still has the
// address the store was opened at, and says so.
func (e *Env) moved(kind identity.Kind, controller, was, now string) {
	err := func() error {
		cfg, err := e.Config()
		if err != nil {
			return err
		}
		held, err := cfg.Trust(kind, controller)
		if err != nil || held == nil || held.Store != was {
			return err
		}
		held.Store = now
		return cfg.SetTrust(kind, *held)
	}()
	if err != nil {
		e.Say("the store's members are now at %s, and this could not be saved: %s", now, e.clean(err.Error()))
		return
	}
	e.Say("the store's members are now at %s", now)
}

// Address is the address of the store the command opened last, or "" when
// it has opened none.
func (e *Env) Address() string {
	if len(e.asked) == 0 {
		return ""
	}
	return e.asked[len(e.asked)-1]
}

// Open opens the store a party uses: the one --store names, or else the one
// CORBIE_STORE names, or else the party's. It refuses a store whose layout
// this Corbie does not know. A party with an identity opens a directory,
// on this computer or served by another, with that identity and its
// controller's card.
func (e *Env) Open(p identity.Party) (store.Store, error) {
	address, err := e.address(p.Store)
	if err != nil {
		return nil, err
	}
	if !e.whole {
		if err := role.StoreFits(address); err != nil {
			return nil, err
		}
	}
	var s store.Store
	switch {
	case store.IsDirectory(address) && p.ID != nil && p.Controller.SignKey() != nil:
		// A party on the computer that holds a directory uses it as it is
		// while it has one member, and through the members' servers once
		// it has more.
		var dir string
		var proof tls.Certificate
		if dir, err = store.DirectoryAt(address); err == nil {
			if proof, err = p.ID.Proof(); err == nil {
				s, err = store.OpenLocal(dir, e.member(), p.ID.Name, proof, p.Controller.SignKey())
			}
		}
	case !store.IsServed(address):
		s, err = store.Open(address)
	case p.ID == nil:
		return nil, fmt.Errorf("a directory another computer serves is read only by a runner or a client with an identity: corbie client card makes one, to be enrolled")
	case p.ID.Kind == identity.Controller:
		return nil, fmt.Errorf("a controller uses its directory directly, on the computer that serves it: its store is the directory, not %q", address)
	default:
		// The members' addresses, as a member names them, are saved where
		// the address came from this party's trust.
		var moved func(string)
		if address == p.Store {
			moved = func(now string) { e.moved(p.ID.Kind, p.Controller.Name, p.Store, now) }
		}
		var proof tls.Certificate
		if proof, err = p.ID.Proof(); err == nil {
			s, err = store.OpenServed(address, p.ID.Name, proof, p.Controller.SignKey(), moved)
		}
	}
	if err != nil {
		return nil, err
	}
	return s, store.Check(e.ctx, s)
}

// Client gives the client of this config: its identity, the controller it
// trusts and that controller's store. With no identity it is a viewer. With
// --gateway it is a client that sends to that gateway, and uses no config.
func (e *Env) Client() (*client.Client, error) {
	if e.via != "" {
		token := os.Getenv("CORBIE_GATEWAY_TOKEN")
		if token == "" {
			return nil, fmt.Errorf("--gateway sends the token in CORBIE_GATEWAY_TOKEN, which is not set")
		}
		return client.Remote(e.via, token), nil
	}
	cfg, err := e.Config()
	if err != nil {
		return nil, err
	}
	return e.clientOf(cfg)
}

// clientOf gives the client of a config.
func (e *Env) clientOf(cfg identity.Config) (*client.Client, error) {
	p, err := cfg.Party(e.ctx, identity.Client)
	if err != nil {
		return nil, err
	}
	s, err := e.Open(p)
	if err != nil {
		return nil, err
	}
	return client.New(p.ID, p.Controller, s), nil
}

// Controller gives the controller of this config and its store.
func (e *Env) Controller() (*identity.Identity, store.Store, error) {
	cfg, err := e.Config()
	if err != nil {
		return nil, nil, err
	}
	p, err := cfg.Party(e.ctx, identity.Controller)
	if err != nil {
		return nil, nil, err
	}
	s, err := e.Open(p)
	return p.ID, s, err
}

// columns is how wide the help of corbie and of a group of commands is.
const columns = 80

// A row is one line of the help of corbie or of a group of commands: a word
// and its text.
type row struct{ word, text string }

// rows gives a row for each word that follows the given words in the names
// of the commands, in the table's order. A command's last word has its
// summary, a word that begins several commands has the words that follow
// it, and a word that is a command and begins others has its summary, a
// semicolon and those words.
func (t table) rows(begins string) []row {
	var words []string
	summary := map[string]string{}
	next := map[string][]string{}
	for _, c := range t.commands {
		rest, ok := strings.CutPrefix(c.Name, begins)
		if !ok || rest == "" {
			continue
		}
		word, after, several := strings.Cut(rest, " ")
		if !slices.Contains(words, word) {
			words = append(words, word)
		}
		if !several {
			summary[word] = c.Summary
			continue
		}
		if following, _, _ := strings.Cut(after, " "); !slices.Contains(next[word], following) {
			next[word] = append(next[word], following)
		}
	}
	var listed []row
	for _, word := range words {
		text := summary[word]
		switch {
		case text == "":
			text = strings.Join(next[word], ", ")
		case len(next[word]) > 0:
			text += "; " + strings.Join(next[word], ", ")
		}
		listed = append(listed, row{word, text})
	}
	return listed
}

// width is how wide the first column of rows is: as wide as its widest
// word.
func width(listed []row) int {
	w := 0
	for _, r := range listed {
		w = max(w, len(r.word))
	}
	return w
}

// lines sets rows out in two columns, the first as wide as given, with a
// text too long for the columns going on below, under the text.
func lines(listed []row, w int) string {
	var b strings.Builder
	for _, r := range listed {
		fmt.Fprintf(&b, "  %-*s   %s\n", w, r.word, wrap(r.text, 2+w+3))
	}
	return b.String()
}

// wrap breaks text into lines that fit the columns when it begins at the
// column given, each line after the first indented to that column.
func wrap(text string, at int) string {
	var b strings.Builder
	line := 0
	for _, word := range strings.Fields(text) {
		switch {
		case line == 0:
		case at+line+1+len(word) > columns:
			b.WriteString("\n" + strings.Repeat(" ", at))
			line = 0
		default:
			b.WriteString(" ")
			line++
		}
		b.WriteString(word)
		line += len(word)
	}
	return b.String()
}

// groupHelp is what is printed for the first word, or words, of several
// commands: the words that follow, each with its text. "" is every word of
// the table. For words that begin no command it gives nothing.
func (t table) groupHelp(group string) string {
	begins, of := group+" ", strings.TrimSpace(t.name+" "+group)
	if group == "" {
		begins = ""
	}
	listed := t.rows(begins)
	if len(listed) == 0 {
		return ""
	}
	return fmt.Sprintf("The commands of %s:\n\n%s\n%s <command> --help prints a command's help.\n", of, lines(listed, width(listed)), of)
}

// overview is what corbie prints when asked for help with no command: the
// commands, then the names of the programs on PATH.
func (t table) overview() string {
	commands := t.rows("")
	var b strings.Builder
	b.WriteString("Corbie runs machines. A machine is a YAML definition of type flow, statechart,\nagent, decision or toolkit, and each of its jobs is a script, a machine, or a\nsend.\n\n")
	b.WriteString(lines(commands, width(commands)))
	if found := t.programs(); len(found) > 0 {
		b.WriteString("\n" + wrap("Programs on PATH, which corbie <name> runs: "+strings.Join(found, ", ")+".", 0) + "\n")
	}
	b.WriteString(`
Every command takes these flags.

  --json                 print the result as JSON
  --config <directory>   default $CORBIE_CONFIG, or .corbie in this directory or
                         the nearest above it, which corbie up makes, or
                         corbie in the user's config directory: ~/.config/corbie
                         on Linux
  --store <address>      default $CORBIE_STORE, or the store the config records

A command a client sends, which is corbie run …, corbie client show,
corbie client secret … and corbie client value …, takes this flag too.

  --gateway <address>    send the command to a gateway, with the token in
                         $CORBIE_GATEWAY_TOKEN, as the client the token names;
                         it uses no config and no store

corbie <name> --help prints the help of a command or a program, and
corbie run --help lists the commands of corbie run. corbie manual lists the
manual's pages.
`)
	return b.String()
}

// helpOf is a command's help, and its page in the manual: its usage line,
// its summary, its help, the line the table ends every help with, and the
// commands its name begins.
func (t table) helpOf(c *Command) string {
	text := fmt.Sprintf("%s\n\n%s\n", strings.TrimSpace(t.named(c)+" "+c.Usage), c.Summary)
	if c.Help != "" {
		text += "\n" + strings.Trim(c.Help, "\n") + "\n"
	}
	if t.ends != "" {
		text += "\n" + t.ends + "\n"
	}
	if group := t.groupHelp(c.Name); group != "" {
		text += "\n" + group
	}
	return text
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
