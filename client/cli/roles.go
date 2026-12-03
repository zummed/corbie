package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/zummed/corbie/client"
	"github.com/zummed/corbie/controller"
	"github.com/zummed/corbie/identity"
	"github.com/zummed/corbie/machine"
	"github.com/zummed/corbie/manual"
	"github.com/zummed/corbie/pack"
	"github.com/zummed/corbie/plugin"
	"github.com/zummed/corbie/role"
	"github.com/zummed/corbie/runner"
	"github.com/zummed/corbie/store"
)

// held names the roles a config holds, which corbie start runs when it is
// named none: its controller, its runner, and the store's server when the
// config records where it listens.
func held(cfg identity.Config) ([]string, error) {
	var names []string
	if !cfg.Has(identity.Controller) && !cfg.Has(identity.Runner) {
		return nil, fmt.Errorf("the config %s holds no controller and no runner: corbie init sets this computer up", cfg.Dir)
	}
	if cfg.Has(identity.Controller) {
		names = append(names, string(identity.Controller))
	}
	// The runner is run whether or not its card is made yet.
	names = append(names, string(identity.Runner))
	listen, err := cfg.StoreListen()
	if err != nil {
		return nil, err
	}
	if listen != "" && cfg.Has(identity.Controller) {
		names = append(names, "store")
	}
	return names, nil
}

// An item is one name on corbie start's line, with the words written after
// it up to the next name.
type item struct {
	name  string
	words []string
}

// roles are the names of the roles corbie start runs.
var roles = []string{"controller", "runner", "gateway", "store"}

// items reads a line of names once: the command's own flags, wherever they
// are written, and each name with the words after it, up to the next name.
// A name is a role, or a program corbie-<name> on PATH. The command's own
// flags are those registered on e.Flags, and the call for help.
func items(e *Env, args []string) (own []string, named []item, err error) {
	for i := 0; i < len(args); i++ {
		word := args[i]
		if strings.HasPrefix(word, "-") {
			written, _, valued := strings.Cut(strings.TrimLeft(word, "-"), "=")
			if f := e.Flags.Lookup(written); f != nil || written == "help" || written == "h" {
				own = append(own, word)
				if f != nil && !boolean(f) && !valued && i+1 < len(args) {
					i++
					own = append(own, args[i])
				}
				continue
			}
		} else if name(e.table, word) {
			named = append(named, item{name: word})
			continue
		}
		if len(named) == 0 {
			return nil, nil, Mistake("%s is written before any name: write it after the role or program it is for", word)
		}
		named[len(named)-1].words = append(named[len(named)-1].words, word)
	}
	return own, named, nil
}

// boolean says whether a flag takes no value.
func boolean(f *flag.Flag) bool {
	b, ok := f.Value.(interface{ IsBoolFlag() bool })
	return ok && b.IsBoolFlag()
}

// name says whether a word on corbie start's line is a name: a role's, or a
// program's.
func name(t table, word string) bool {
	if slices.Contains(roles, word) {
		return true
	}
	_, _, err := programOf(t, word)
	return err == nil
}

// programOf finds the program corbie start runs under a name: this binary
// with the name as its first word, for a command of the table that runs
// beside the roles, or else corbie-<name> on PATH.
func programOf(t table, word string) (path string, args []string, err error) {
	if cmd, rest := t.find([]string{word}); cmd != nil && len(rest) == 0 && cmd.Beside {
		path, err = os.Executable()
		return path, []string{word}, err
	}
	path, err = exec.LookPath("corbie-" + word)
	return path, nil, err
}

// oidc is the OIDC issuer whose tokens a gateway takes: its address, who its
// tokens must be for, and the claims that name the client and the principal.
type oidc struct{ issuer, audience, client, principal string }

// A setting is what a role is given by the flags written after it.
type setting struct {
	interval          time.Duration
	jobs              int
	wrapper           string
	listen, tokenFile string
	serve             string   // gateway --serve: the location every request is a page of
	served            bool     // --serve was written, if empty
	clients           []string // each --client, in the order written
	oidc              oidc
	listened          bool // --listen was written, if empty
	timeout           time.Duration
	join, remove      string // corbie init store --join and --remove
	alone             bool   // corbie init store --alone
	card              bool   // corbie init store --card
	admit             string // corbie init store --admit
}

// roleFlags gives the flags written after a role, which set what the role
// is given.
func roleFlags(role string, set *setting, every *string) *flag.FlagSet {
	flags := flag.NewFlagSet(role, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	switch role {
	case "controller":
		flags.StringVar(every, "interval", "2s", "")
	case "runner":
		flags.StringVar(every, "interval", "2s", "")
		flags.IntVar(&set.jobs, "jobs", 4, "")
		flags.StringVar(&set.wrapper, "exec-wrapper", "", "")
	case "gateway":
		flags.StringVar(&set.listen, "listen", "127.0.0.1:8371", "")
		flags.StringVar(&set.tokenFile, "token-file", "", "")
		flags.StringVar(&set.serve, "serve", "", "")
		flags.Func("client", "", func(dir string) error {
			set.clients = append(set.clients, dir)
			return nil
		})
		flags.StringVar(&set.oidc.issuer, "oidc-issuer", "", "")
		flags.StringVar(&set.oidc.audience, "oidc-audience", "", "")
		flags.StringVar(&set.oidc.client, "oidc-client-claim", "roles", "")
		flags.StringVar(&set.oidc.principal, "oidc-principal-claim", "sub", "")
	case "store":
		flags.StringVar(&set.listen, "listen", "", "")
		flags.DurationVar(&set.timeout, "timeout", time.Minute, "")
		flags.StringVar(&set.join, "join", "", "")
		flags.StringVar(&set.remove, "remove", "", "")
		flags.BoolVar(&set.alone, "alone", false, "")
		flags.BoolVar(&set.card, "card", false, "")
		flags.StringVar(&set.admit, "admit", "", "")
	}
	return flags
}

// owners names the roles a flag is written after, as a mistake says them:
// "the runner", "the controller or the runner", or nothing for none.
func owners(name string) string {
	var of []string
	for _, r := range roles {
		if roleFlags(r, &setting{}, new(string)).Lookup(name) != nil {
			of = append(of, "the "+r)
		}
	}
	return strings.Join(of, " or ")
}

// settings reads the flags written after a role, which are its own.
func settings(it item) (setting, error) {
	var set setting
	var every string
	flags := roleFlags(it.name, &set, &every)
	for _, word := range it.words {
		written, _, _ := strings.Cut(strings.TrimLeft(word, "-"), "=")
		if of := owners(written); strings.HasPrefix(word, "-") && flags.Lookup(written) == nil && of != "" {
			return set, Mistake("--%s is for %s, not the %s", written, of, it.name)
		}
	}
	if err := flags.Parse(it.words); errors.Is(err, flag.ErrHelp) {
		return set, err
	} else if err != nil {
		return set, Mistake("%s: %v", it.name, err)
	}
	flags.Visit(func(f *flag.Flag) { set.listened = set.listened || f.Name == "listen" })
	flags.Visit(func(f *flag.Flag) { set.served = set.served || f.Name == "serve" })
	if flags.NArg() > 0 {
		return set, Mistake("%q is neither a role nor a program corbie-%s on PATH, and %s takes only flags", flags.Arg(0), flags.Arg(0), it.name)
	}
	if it.name == "store" && set.timeout <= 0 {
		return set, Mistake("store: --timeout is a length of time, such as 60s")
	}
	if every != "" {
		var err error
		if set.interval, err = time.ParseDuration(every); err != nil || set.interval <= 0 {
			return set, Mistake("%s: --interval is a length of time, such as 2s", it.name)
		}
	}
	return set, nil
}

func cmdStart(e *Env, args []string) error {
	mine, named, err := items(e, args)
	if err != nil {
		return err
	}
	if _, err := e.Parse(mine); err != nil {
		return err
	}
	cfg, err := e.Config()
	if err != nil {
		return err
	}
	if len(named) == 0 {
		held, err := held(cfg)
		if err != nil {
			return err
		}
		for _, name := range held {
			named = append(named, item{name: name})
		}
	}
	return e.start(cfg, named, nil)
}

// start runs the roles and programs named, on a config, until it is
// stopped. before, when given, is done once every role is running and before
// any program is started, and its failure stops everything.
func (e *Env) start(cfg identity.Config, named []item, before func() error) error {
	var err error
	// Every mistake on the line, and a program on a serverless host, is
	// found before anything starts.
	sets, found := make([]setting, len(named)), make([]program, len(named))
	for i, it := range named {
		if slices.ContainsFunc(named[:i], func(o item) bool { return o.name == it.name }) {
			return Mistake("%q is named twice", it.name)
		}
		if slices.Contains(roles, it.name) {
			if sets[i], err = settings(it); err != nil {
				return err
			}
			if it.name == "gateway" && role.Serverless() && len(named) > 1 && !e.whole {
				return fmt.Errorf("on a serverless host a gateway is a function of its own: the host calls it for each request, and a controller or a runner when it has work")
			}
			continue
		}
		path, first, err := programOf(e.table, it.name)
		if err != nil {
			return Mistake("%q is not a role, and no program corbie-%s is on PATH: the roles are controller, runner, gateway and store", it.name, it.name)
		}
		if role.Serverless() {
			return fmt.Errorf("a program needs a process that stays up, and this is a serverless host")
		}
		found[i] = program{name: it.name, path: path, args: append(first, it.words...)}
	}
	// On a serverless host the roles use a copy of the config that is
	// theirs alone.
	// The config of corbie up there is the copy's own already.
	if !e.whole {
		own, err := role.OwnConfig(cfg.Dir)
		if err != nil {
			return err
		}
		if own != cfg.Dir {
			defer func() { _ = os.RemoveAll(own) }()
		}
		cfg.Dir, e.config = own, own
	}
	var running []role.Role
	var programs []program
	// The store's server starts first: in a directory with members, the
	// other roles read the store through the members' servers.
	for i, it := range named {
		if it.name != "store" {
			continue
		}
		if sets[i].join != "" || sets[i].remove != "" || sets[i].alone || sets[i].card || sets[i].admit != "" {
			return Mistake("store: --card, --admit, --join, --remove and --alone change the store's members, with corbie init store")
		}
		stop, err := e.serve(sets[i].listen, sets[i].timeout)
		if err != nil {
			return err
		}
		defer stop()
	}
	for i, it := range named {
		name, set := it.name, sets[i]
		switch name {
		case "controller":
			id, s, err := e.Controller()
			if err != nil {
				return err
			}
			notice, stop := s.Notice(store.Inbox(id.Name))
			defer stop()
			ctl := controller.New(id, s, client.Reads())
			pass := e.warned(name, set.interval, ctl.Pass, map[string]store.Store{"": s})
			running = append(running, role.Role{Name: name, Pass: pass, Interval: set.interval, Notice: notice})
			e.Say("controller %s  (%s)", id.Name, id.Fingerprint())
		case "runner":
			// A runner whose card is made after the start is started at the
			// first pass that finds the card.
			woken := make(chan struct{}, 1)
			var pass role.Pass
			stores := map[string]store.Store{}
			begin := func() error {
				id, err := cfg.Load(e.ctx, identity.Runner)
				if err != nil {
					return err
				}
				// Each controller has its own store and its own ceiling, read
				// afresh from the config at every pass.
				started := false // a controller trusted after the start is printed
				trusted := func() ([]runner.Served, error) {
					held, err := cfg.TrustList(identity.Runner)
					if err != nil {
						return nil, err
					}
					var serves []runner.Served
					for _, t := range held {
						if !t.Trusted() {
							continue
						}
						s, opened := stores[t.Store]
						if !opened {
							// The address the members now have, saved in the
							// trust, is the store opened at the one before.
							for at, was := range stores {
								if store.ServedAddress(was) == t.Store {
									delete(stores, at)
									stores[t.Store], s, opened = was, was, true
								}
							}
						}
						if !opened {
							if s, err = e.Open(identity.Party{ID: id, Controller: t.Card, Store: t.Store}); err != nil {
								return nil, fmt.Errorf("the store of the controller %q: %w", t.Card.Name, err)
							}
							stores[t.Store] = s
							if started {
								e.Say("runner %s  serving the controller %s", id.Name, t.Card.Name)
							}
							notice, _ := s.Notice(store.Inbox(id.Name))
							go func() {
								for range notice {
									select {
									case woken <- struct{}{}:
									default:
									}
								}
							}()
						}
						serves = append(serves, runner.Served{Controller: t.Card, Ceiling: t.Ceiling, Prefixes: t.Prefixes, Store: s})
					}
					return serves, nil
				}
				serves, err := trusted()
				if err != nil {
					return err
				}
				started = true
				r := runner.New(id, serves...)
				r.Trusted = trusted
				r.Jobs = set.jobs
				r.Wrapper = strings.Fields(set.wrapper)
				pass = r.Pass
				e.Say("runner %s  (%s), serving %d controller(s), %d jobs at once", id.Name, id.Fingerprint(), len(serves), set.jobs)
				if len(serves) == 0 {
					e.Say("runner %s  trusts no controller yet, and takes jobs once it trusts one: corbie runner trust takes a controller's card", id.Name)
				}
				return nil
			}
			if !cfg.Has(identity.Runner) {
				e.Say("runner  this computer has no runner yet, and one starts once corbie runner card has made its card")
			} else if err := begin(); err != nil {
				return err
			}
			running = append(running, role.Role{Name: name, Interval: set.interval, Notice: woken, Pass: e.warned(name, set.interval, func(ctx context.Context) (time.Time, error) {
				if pass == nil {
					if !cfg.Has(identity.Runner) {
						return time.Time{}, nil
					}
					if err := begin(); err != nil {
						return time.Time{}, err
					}
				}
				return pass(ctx)
			}, stores)})
		case "gateway":
			e.listen, e.tokenFile, e.clients = set.listen, set.tokenFile, set.clients
			e.oidc, e.site, e.serves = set.oidc, set.serve, set.served
			gateway, err := e.gateway()
			if err != nil {
				return err
			}
			defer gateway()
		case "store":
		default:
			programs = append(programs, found[i])
		}
	}
	report := func(name string, err error) { e.Say("%s: %s", name, e.clean(err.Error())) }
	if role.Serverless() && e.answers != nil && !e.whole {
		// The host calls for each request: nothing listens.
		return role.Answer(e.ctx, func(err error) { report("gateway", err) }, e.answers)
	}
	if role.Serverless() && !e.whole {
		// The host calls for each pass: there is no loop.
		return role.Serve(e.ctx, report, running...)
	}
	// The roles run until this is stopped. A program is started once every
	// role named is set up, and is waited for before this returns. When one
	// stops, everything stops; when this is stopped, each program is
	// interrupted.
	var started sync.WaitGroup
	defer started.Wait()
	ctx, stop := context.WithCancel(e.ctx)
	defer stop()
	started.Go(func() { role.Run(ctx, time.Now, report, running...) })
	if before != nil {
		if err := before(); err != nil {
			return err
		}
	}
	if e.whole && e.answers != nil {
		// The host calls for each request of the gateway, and the roles
		// run beside it for as long as the host lets the process run.
		return role.Answer(ctx, func(err error) { report("gateway", err) }, e.answers)
	}
	stopped := make(chan error, len(programs))
	for _, p := range programs {
		cmd := exec.CommandContext(ctx, p.path, p.args...)
		cmd.Stdout, cmd.Stderr = e.Out, e.Err
		cmd.Env = e.programEnv()
		interruptible(cmd)
		if err := cmd.Start(); err != nil {
			return err
		}
		started.Go(func() {
			err := cmd.Wait()
			if ctx.Err() != nil {
				return
			}
			why := ""
			if err != nil {
				why = fmt.Sprintf(" (%v)", err)
			}
			stopped <- fmt.Errorf("the program %s stopped%s", p.name, why)
			stop()
		})
	}
	// A gateway or a served directory alone has no passes to make, and stays
	// up all the same.
	<-ctx.Done()
	select {
	case err := <-stopped:
		return err
	default:
		return nil
	}
}

// warned gives a role's pass that warns of each of the role's stores the
// operating system does not report the writes to: before the first pass,
// and after any pass by whose end the system has refused. It warns of a
// store once. The pass may add to stores.
func (e *Env) warned(name string, interval time.Duration, pass role.Pass, stores map[string]store.Store) role.Pass {
	said := map[store.Store]bool{}
	look := func() {
		for _, s := range stores {
			if !said[s] {
				said[s] = e.unreported(name, s, interval)
			}
		}
	}
	return func(ctx context.Context) (time.Time, error) {
		look()
		next, err := pass(ctx)
		look()
		return next, err
	}
}

// unreported warns that the operating system does not report what other
// processes write into a role's store, and says why. It says whether it
// warned.
func (e *Env) unreported(name string, s store.Store, interval time.Duration) bool {
	err := store.Unreported(s)
	if err == nil {
		return false
	}
	limits := ""
	if runtime.GOOS == "linux" && (errors.Is(err, syscall.EMFILE) || errors.Is(err, syscall.ENOSPC)) {
		limits = " On Linux the limits are fs.inotify.max_user_instances and fs.inotify.max_user_watches."
	}
	e.Say("%s: warning: the operating system does not report writes to the store's directory (%s). A message another process writes is taken at the next poll, every %s.%s", name, e.clean(err.Error()), interval, limits)
	return true
}

// programEnv is the environment a program corbie starts is given: this
// process's, with the config and the store the command line named, the
// config of corbie up, and the address and the first token of the gateway
// this process runs.
func (e *Env) programEnv() []string {
	env := os.Environ()
	if e.Given("config") || e.cmd.Name == "up" {
		env = append(env, "CORBIE_CONFIG="+e.config)
	}
	if e.Given("store") {
		env = append(env, "CORBIE_STORE="+e.store)
	}
	if e.gatewayAt != "" {
		env = append(env, "CORBIE_GATEWAY="+e.gatewayAt, "CORBIE_GATEWAY_TOKEN="+e.gatewayToken)
	}
	return env
}

func cmdManual(e *Env, args []string) error {
	rest, err := e.Parse(args)
	if err != nil {
		return err
	}
	pages, err := withPacks(e.table.pages())
	if err != nil {
		return err
	}
	if len(rest) == 0 {
		return e.Print(pages, func() string {
			var b strings.Builder
			fmt.Fprintf(&b, "The pages of the manual. Print one with: %s manual <page>\n\n", e.table.name)
			group := ""
			for _, page := range pages {
				if page.Group != group {
					group = page.Group
					fmt.Fprintf(&b, "%s\n", group)
				}
				line := page.Summary
				if len(page.Needs) > 0 {
					// The kinds of permission a plugin's calls ask for.
					line += "  (needs " + strings.Join(page.Needs, ", ") + ")"
				}
				fmt.Fprintf(&b, "  %-22s %s\n", page.Name, line)
			}
			return b.String()
		})
	}
	name := strings.Join(rest, " ")
	at := manual.Named(pages, name)
	if at < 0 {
		return Mistake("%q is not a page of the manual; %s manual lists them", name, e.table.name)
	}
	page := pages[at]
	return e.Print(page, func() string { return strings.TrimRight(page.Text, "\n") + "\n" })
}

// withPacks gives the pages of the manual with, first, the pages of each
// pack the project in this directory has added, in a group named for the
// pack. A pack's page whose name the manual has is left out.
func withPacks(pages []manual.Page) ([]manual.Page, error) {
	found, err := pack.Pages(".")
	if err != nil {
		return nil, err
	}
	var packs []manual.Page
	for _, p := range found {
		if manual.Named(pages, p.Name) < 0 && manual.Named(packs, p.Name) < 0 {
			packs = append(packs, manual.Of(p.Name, p.Pack, p.Text))
		}
	}
	return append(packs, pages...), nil
}

func cmdManualWeb(e *Env, args []string) error {
	e.Flags.StringVar(&e.listen, "listen", "127.0.0.1:7403", "")
	rest, err := e.Parse(args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return Mistake("manual web serves every page, and takes no page's name")
	}
	listener, err := net.Listen("tcp", e.listen)
	if err != nil {
		return err
	}
	server := &http.Server{Handler: manual.Site(), ReadHeaderTimeout: 10 * time.Second}
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	e.Say("the manual is at http://%s until this is stopped", listener.Addr())
	select {
	case err := <-served:
		return err
	case <-e.ctx.Done():
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = server.Shutdown(ctx)
	return nil
}

func cmdVersion(e *Env, args []string) error {
	if _, err := e.Parse(args); err != nil {
		return err
	}
	holds := map[string]any{"version": version(), "machines": machine.Types(), "plugins": plugin.Names()}
	return e.Print(holds, func() string {
		return fmt.Sprintf("corbie %s\nmachine types: %s\nplugins and libraries: %s\n", version(),
			strings.Join(machine.Types(), ", "), strings.Join(plugin.Names(), ", "))
	})
}

func init() {
	manual.Add(func() []manual.Page { return Pages(Commands) })
}

// Pages are the manual's pages of commands, each the command's help. The
// binary adds the pages of its commands beside Corbie's own, such as
// corbie ui's, to the manual with these.
func Pages(commands []Command) []manual.Page {
	var pages []manual.Page
	t := own(commands)
	for i := range commands {
		c := &commands[i]
		pages = append(pages, manual.Page{Name: "corbie " + c.Name, Group: "Commands", Summary: c.Summary, Text: t.helpOf(c)})
	}
	return pages
}
