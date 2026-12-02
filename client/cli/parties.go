package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/zummed/corbie/client"
	"github.com/zummed/corbie/identity"
	"github.com/zummed/corbie/permission"
	"github.com/zummed/corbie/run"
	"github.com/zummed/corbie/secret"
	"github.com/zummed/corbie/store"
	"golang.org/x/term"
)

// ceiling reads a ceiling as it is given on a command line. --ceiling sets
// its allow list, entries with commas between them; --allow and --deny each
// add one entry, and with no --ceiling they are added to the ceiling the
// party has. check is what each list is checked with: a client's ceiling
// takes at entries, and no other list does.
// none is what --ceiling and --tags are given to take away what was set.
const none = "none"

func ceiling(text string, allow, deny []string, has permission.Layer, check func([]string) error) (permission.Layer, error) {
	var set []string
	for _, entry := range strings.Split(text, ",") {
		if entry = strings.TrimSpace(entry); entry != "" && text != none {
			set = append(set, entry)
		}
	}
	for _, given := range []struct {
		flag    string
		entries []string
	}{{"--ceiling", set}, {"--allow", allow}, {"--deny", deny}} {
		if err := check(given.entries); err != nil {
			return permission.Layer{}, Mistake("%s: %v", given.flag, err)
		}
	}
	// With no --ceiling the ceiling on record stays, and --ceiling none
	// takes it away.
	layer := permission.Layer{Allow: set}
	if text == "" {
		layer = permission.Layer{Allow: has.Allow, Deny: has.Deny}
	}
	layer.Allow, layer.Deny = append(layer.Allow, allow...), append(layer.Deny, deny...)
	return layer, nil
}

// has gives the ceiling on record for a card: that of the same key under
// the same name, and nothing of what another key was given.
func has(old *identity.Trust, card identity.Card) permission.Layer {
	if old != nil && old.Card.Same(card) {
		return old.Ceiling
	}
	return permission.Layer{}
}

// prefixes reads the --at flags given for a runner: the prefixes of the
// runs whose jobs it is sent, or takes. With none given those on record
// stay, and "/" is every tree, which is kept as no prefix.
func prefixes(given []string, had []string) ([]string, error) {
	if len(given) == 0 {
		return had, nil
	}
	for _, at := range given {
		if err := store.CheckLocation(at); err != nil {
			return nil, Mistake("--at %q: a prefix is a location: it starts with /, as /netops/tools, and no part of it is empty, ., .. or +, or holds # or *", at)
		}
	}
	if slices.Contains(given, "/") {
		return nil, nil
	}
	return given, nil
}

// shownPrefixes gives a runner's prefixes as they are shown: "/" where
// none is kept.
func shownPrefixes(p []string) []string {
	if len(p) == 0 {
		return []string{"/"}
	}
	return p
}

func hostName() string {
	name, err := os.Hostname()
	if err != nil || identity.CheckName(name) != nil {
		return "corbie"
	}
	return name
}

// ownStore refuses, as a controller's store, the address other computers
// reach a served directory by: a controller uses its directory as it is.
func ownStore(address string) error {
	if store.IsServed(address) {
		return Mistake("a controller's store is its own directory, or a bucket: %q is how other computers reach a directory that a controller's computer serves", address)
	}
	return nil
}

// storeListen is where the store's server listens when store is named with
// no --listen and the config has none saved: every network interface, at
// this port.
const storeListen = ":8372"

// sharing reads the line of a command that sets the store's server up: the
// flags registered on e.Flags, wherever they are written, and store with
// its --listen after it. It says whether store is named, and where its server
// is to listen where --listen is written: nothing where it is written
// empty, which stops the directory being served.
func sharing(e *Env, args []string) (listen string, set setting, shared bool, err error) {
	mine, named, err := items(e, args)
	if err != nil {
		return "", set, false, err
	}
	if _, err := e.Parse(mine); err != nil {
		return "", set, false, err
	}
	for _, it := range named {
		if it.name != "store" {
			return "", set, false, Mistake("%q is not set up here: only the store's server is, as store [--listen host:port]", it.name)
		}
		if set, err = settings(it); err != nil {
			return "", set, false, err
		}
		shared, listen = true, set.listen
	}
	return listen, set, shared, nil
}

// initStore is corbie init store: it sets up the store's server alone, on a
// config whose controller it proves the key of, changes the store's members,
// or with no address stops the directory being served.
func initStore(e *Env, listen string, set setting, name string) error {
	for _, flag := range []string{"ceiling", "deny", "name", "identity"} {
		if e.Given(flag) && !(flag == "name" && set.card) {
			return Mistake("--%s sets up the controller, the runner and the client, and store sets up only the store's server: run corbie init and corbie init store as two commands", flag)
		}
	}
	if !e.Given("name") {
		name = ""
	}
	cfg, err := e.Config()
	if err != nil {
		return err
	}
	recorded, err := cfg.ControllerStore()
	if err != nil {
		return err
	}
	// With no --listen the address saved stays.
	saved, err := cfg.StoreListen()
	if err != nil {
		return err
	}
	if !set.listened {
		listen = cmp.Or(saved, storeListen)
	}
	address := cmp.Or(e.store, recorded)
	asked := []bool{set.card, set.admit != "", set.join != "", set.remove != "", set.alone}
	switch {
	case len(slices.DeleteFunc(asked, func(is bool) bool { return !is })) > 1:
		return Mistake("store: --card, --admit, --join, --remove and --alone are one at a time")
	case set.card:
		return storeCard(e, cfg, name)
	case set.join != "":
		return storeJoin(e, cfg, cmp.Or(address, filepath.Join(cfg.Dir, "store")), listen, set.join)
	}
	if !cfg.Has(identity.Controller) {
		return fmt.Errorf("this config has no controller, and the store's server proves the controller's key: corbie init sets the controller up first, and a store on a computer of its own is a bucket")
	}
	switch {
	case set.alone:
		return storeAlone(e, cfg, address)
	case set.remove != "":
		return storeRemove(e, cfg, address, set.remove)
	case set.admit != "":
		return storeAdmit(e, cfg, address, set.admit)
	}
	if err := servable(listen, address); err != nil {
		return err
	}
	self, err := memberCard(e, cfg)
	if err != nil {
		return err
	}
	var members []store.MemberAt
	if dir, err := store.DirectoryAt(address); err == nil {
		if members, err = store.MembersOf(dir); err != nil {
			return err
		}
	}
	if len(members) > 0 && listen == "" {
		return fmt.Errorf("this computer is the store's member %s, and a member is reached by the others: corbie init store --remove %s on another member removes it", self.Name, self.Name)
	}
	if err := cfg.SetStoreListen(listen); err != nil {
		return err
	}
	type row3 struct {
		Name    string `json:"name"`
		Address string `json:"address"`
		State   string `json:"state"`
	}
	done := struct {
		Served  string `json:"served,omitzero"`
		Name    string `json:"name,omitzero"`
		Members []row3 `json:"members,omitzero"`
	}{}
	moved := false
	if listen != "" {
		if done.Served, err = servedAt(listen); err != nil {
			return err
		}
		done.Name = self.Name
		if was, _ := servedAt(cmp.Or(saved, listen)); len(members) > 0 && was != done.Served {
			moved = true
		}
	}
	if len(members) > 0 {
		states, err := memberStates(e, cfg, members)
		if err != nil {
			return err
		}
		for i, member := range members {
			done.Members = append(done.Members, row3{member.Name, member.Address, states[i]})
		}
	}
	return e.Print(done, func() string {
		if done.Served == "" {
			return "This computer serves its store directory to no other computer.\n"
		}
		said := "Other computers reach the directory at " + done.Served + " while corbie start runs here.\n"
		if moved {
			said += "The other members are told this address when corbie start next runs here.\n"
		}
		if len(done.Members) > 0 {
			name, at := 0, 0
			for _, member := range done.Members {
				name, at = max(name, len(member.Name)), max(at, len(member.Address))
			}
			said += "The store's members:\n"
			for _, member := range done.Members {
				said += fmt.Sprintf("  %-*s   %-*s   %s\n", name, member.Name, at, member.Address, member.State)
			}
		}
		return said
	})
}

// memberCard gives this computer's own card among a store's members, made
// with the computer's host name where it has none yet.
func memberCard(e *Env, cfg identity.Config) (*identity.Identity, error) {
	return cfg.Make(e.ctx, identity.Member, hostName())
}

// given reads what a flag was given: the words themselves, or with - what
// standard input holds.
func (e *Env) given(words, what string) (string, error) {
	if words == "-" {
		data, err := io.ReadAll(e.In)
		if err != nil {
			return "", err
		}
		words = string(data)
	}
	if strings.TrimSpace(words) == "" {
		return "", Mistake("nothing was given: %s was expected (the step before in the pipe may have failed)", what)
	}
	return words, nil
}

// The states corbie init store prints of a member.
const (
	memberLeads   = "leads"
	memberFollows = "follows the leader"
	memberNoLead  = "knows of no leader"
	memberSilent  = "does not answer"
	memberJoining = "joining, and not yet counted"
)

// memberStates asks every member at once who leads the store, as the
// controller, and gives what each answered.
func memberStates(e *Env, cfg identity.Config, members []store.MemberAt) ([]string, error) {
	ctl, err := cfg.Load(e.ctx, identity.Controller)
	if err != nil {
		return nil, err
	}
	proof, err := ctl.Proof()
	if err != nil {
		return nil, err
	}
	states := make([]string, len(members))
	var wg sync.WaitGroup
	for i, member := range members {
		wg.Go(func() {
			leads, leader, err := store.Leader(e.ctx, member.Address, ctl.Name, proof, ctl.Card.SignKey())
			switch {
			case err != nil:
				states[i] = memberSilent
			case member.Joining:
				states[i] = memberJoining
			case leads:
				states[i] = memberLeads
			case leader != "":
				states[i] = memberFollows
			default:
				states[i] = memberNoLead
			}
		})
	}
	wg.Wait()
	return states, nil
}

// membersDirectory gives the directory of a store that has members.
func membersDirectory(address string) (string, error) {
	if address == "" || !store.IsDirectory(address) {
		return "", Mistake("a store has members where it is a directory on this computer, set up by corbie init")
	}
	dir, err := store.DirectoryAt(address)
	if err != nil {
		return "", err
	}
	if !store.HasMembers(dir) {
		return "", fmt.Errorf("the store in %s has one member: this computer", dir)
	}
	return dir, nil
}

// storeCard is corbie init store --card: it prints this computer's own card
// among a store's members, and makes it first where there is none.
func storeCard(e *Env, cfg identity.Config, name string) error {
	if name != "" {
		if err := identity.CheckName(name); err != nil {
			return Mistake("store: --name: %v", err)
		}
	}
	self, err := cfg.Make(e.ctx, identity.Member, cmp.Or(name, hostName()))
	if err != nil {
		return err
	}
	if name != "" && self.Name != name {
		return fmt.Errorf("this computer's card is named %s, and a card's name is not changed", self.Name)
	}
	e.Say("this computer's card is %s  (%s)", self.Name, self.Fingerprint())
	return e.Print(map[string]string{"card": self.Card.String()}, func() string { return self.Card.String() + "\n" })
}

// storeAdmit is corbie init store --admit: on a computer that serves the
// store, it seals the controller's identity to the card of a computer that
// is to become a member, and prints it with the members' address.
func storeAdmit(e *Env, cfg identity.Config, address, given string) error {
	text, err := e.given(given, "the card corbie init store --card printed")
	if err != nil {
		return err
	}
	card, err := identity.ParseCard(text)
	if err != nil {
		return err
	}
	if card.Kind != identity.Member {
		return fmt.Errorf("this is the card of a %s, and the card corbie init store --card prints is needed", card.Kind)
	}
	ctl, err := cfg.Load(e.ctx, identity.Controller)
	if err != nil {
		return err
	}
	listen, err := cfg.StoreListen()
	if err != nil {
		return err
	}
	if listen == "" {
		return fmt.Errorf("this computer's store's server is not set up, and a computer joins the members that serve the store: corbie init store sets it up")
	}
	at, err := servedAt(listen)
	if err != nil {
		return err
	}
	self, err := memberCard(e, cfg)
	if err != nil {
		return err
	}
	taken := card.Name == self.Name
	if dir, err := store.DirectoryAt(address); err == nil {
		if members, _ := store.MembersOf(dir); len(members) > 0 {
			addresses, _ := store.AddressesOf(dir)
			at = store.ServedScheme + strings.Join(addresses, ",")
			taken = taken || slices.ContainsFunc(members, func(m store.MemberAt) bool { return m.Name == card.Name })
		}
	}
	if taken {
		return fmt.Errorf("%s is a member of the store already: corbie init store --remove %s removes it, and a computer then joins under the name", card.Name, card.Name)
	}
	admitted, err := ctl.Admit(card, at, time.Now())
	if err != nil {
		return err
	}
	e.Say("admitted the member %s  (%s)", card.Name, card.Fingerprint())
	e.Say("this controller is %s  (%s)", ctl.Name, ctl.Fingerprint())
	return e.Print(map[string]string{"admitted": string(admitted)}, func() string { return string(admitted) })
}

// storeJoin is corbie init store --join: it sets this computer up to become
// a member of the store whose controller admitted its card. It saves the
// controller's identity, and corbie start then asks the members to take
// this computer, and copies their directory.
func storeJoin(e *Env, cfg identity.Config, address, listen, given string) error {
	if listen == "" {
		return Mistake("store: a member is reached by the others, and --listen \"\" serves the directory to no other computer")
	}
	if err := servable(listen, address); err != nil {
		return err
	}
	text, err := e.given(given, "what corbie init store --admit printed")
	if err != nil {
		return err
	}
	if !cfg.Has(identity.Member) {
		return fmt.Errorf("this computer has no card yet: corbie init store --card prints it, and corbie init store --admit on a member takes it")
	}
	self, err := cfg.Load(e.ctx, identity.Member)
	if err != nil {
		return err
	}
	ctl, members, err := self.Admitted([]byte(text))
	if err != nil {
		return err
	}
	asked, err := store.ServedHosts(members)
	if err != nil {
		return err
	}
	dir, err := store.DirectoryAt(address)
	if err != nil {
		return err
	}
	at, err := servedAt(listen)
	if err != nil {
		return err
	}
	own := strings.TrimPrefix(at, store.ServedScheme)
	switch {
	case slices.Contains(asked, own):
		return fmt.Errorf("%s is the address of a member already: give this computer its own with --listen", own)
	case store.HasMembers(dir):
		return fmt.Errorf("the directory %s is a member's copy already: corbie start has it take its place", dir)
	}
	// The members' directory takes the place of whatever this one holds.
	if entries, err := os.ReadDir(dir); err == nil && len(entries) > 0 {
		return fmt.Errorf("the directory %s is not empty, and a computer that joins copies the members' directory in place of its own: name an empty directory with --store", dir)
	}
	if cfg.Has(identity.Controller) {
		have, err := cfg.Load(e.ctx, identity.Controller)
		if err != nil {
			return err
		}
		if !have.Card.Same(ctl.Card) {
			return fmt.Errorf("this config holds the controller %s, and the store's controller is %s: a member holds its store's controller and no other, so join with a config that holds none", have.Name, ctl.Name)
		}
	} else if err := cfg.Keep(ctl); err != nil {
		return err
	}
	if err := errors.Join(cfg.SetControllerStore(dir), cfg.SetStoreListen(listen)); err != nil {
		return err
	}
	if err := store.SetJoining(dir, self.Name, own, asked); err != nil {
		return err
	}
	e.Say("this computer's card is %s  (%s)", self.Name, self.Fingerprint())
	e.Say("the store's controller is %s  (%s)", ctl.Name, ctl.Fingerprint())
	done := struct {
		Name   string   `json:"name"`
		Store  string   `json:"store"`
		Served string   `json:"served"`
		Joins  []string `json:"joins"`
	}{self.Name, dir, at, asked}
	return e.Print(done, func() string {
		return fmt.Sprintf("This computer joins the store's members as %s when corbie start runs here: it asks %s to take it, copies the directory into %s, and counts as a member once its copy is whole.\nOther computers reach it at %s.\n",
			self.Name, strings.Join(asked, ", "), dir, at)
	})
}

// storeRemove is corbie init store --remove: it asks the members to remove
// one of them, by its name, from another member.
func storeRemove(e *Env, cfg identity.Config, address, name string) error {
	dir, err := membersDirectory(address)
	if err != nil {
		return err
	}
	members, _ := store.MembersOf(dir)
	if !slices.ContainsFunc(members, func(m store.MemberAt) bool { return m.Name == name }) {
		var names []string
		for _, member := range members {
			names = append(names, member.Name)
		}
		return fmt.Errorf("%s is not a member of the store: its members are %s", name, strings.Join(names, ", "))
	}
	listen, err := cfg.StoreListen()
	if err != nil {
		return err
	}
	if listen == "" {
		return fmt.Errorf("this computer's store's server is not set up, and a member is removed from another member")
	}
	at, err := servedAt(listen)
	if err != nil {
		return err
	}
	ctl, err := cfg.Load(e.ctx, identity.Controller)
	if err != nil {
		return err
	}
	proof, err := ctl.Proof()
	if err != nil {
		return err
	}
	self, err := memberCard(e, cfg)
	if err != nil {
		return err
	}
	member, err := store.OpenMember(dir, self.Name, store.MemberID(self.Card.SignKey()), strings.TrimPrefix(at, store.ServedScheme), proof)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(e.ctx, time.Minute)
	defer cancel()
	if err := member.Remove(ctx, name); err != nil {
		return err
	}
	return e.Print(map[string]string{"removed": name}, func() string {
		return name + " is no longer a member of the store. Its copy is not used again: a computer joins with an empty directory.\n"
	})
}

// storeAlone is corbie init store --alone: this computer's copy becomes the
// whole store, with one member.
func storeAlone(e *Env, cfg identity.Config, address string) error {
	dir, err := membersDirectory(address)
	if err != nil {
		return err
	}
	// A computer that is joining has not the whole of the store yet, and
	// only one with a member's card joins.
	if cfg.Has(identity.Member) {
		self, err := cfg.Load(e.ctx, identity.Member)
		if err != nil {
			return err
		}
		members, err := store.MembersOf(dir)
		if err != nil {
			return err
		}
		for _, member := range members {
			if member.Name == self.Name && member.Joining {
				return fmt.Errorf("this computer is joining the store's members, and its copy in %s is not the whole store: run corbie init store --alone on a member", dir)
			}
		}
	}
	// A store's server that runs here goes on as a member, and writes its
	// log again.
	listen, err := cfg.StoreListen()
	if err != nil {
		return err
	}
	if host, port, err := net.SplitHostPort(listen); err == nil {
		if ip := net.ParseIP(host); ip != nil && ip.IsUnspecified() {
			host = ""
		}
		if conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, port), time.Second); err == nil {
			_ = conn.Close()
			return fmt.Errorf("the store's server is running on this computer, and listens on %s: stop corbie start here, run this again, and then start it", listen)
		}
	}
	if err := store.LeaveMembers(dir); err != nil {
		return err
	}
	return e.Print(map[string]string{"store": dir}, func() string {
		return "The copy in " + dir + " is now the whole store, with one member: this computer.\nIt may lack the last changes the store answered.\nNo other computer that was a member may serve its copy again: two stores would each answer.\n"
	})
}

// servable says whether a directory can be served where its server is to
// listen: at a port, and only a directory.
func servable(listen, address string) error {
	if listen == "" {
		return nil
	}
	host, port, err := net.SplitHostPort(listen)
	if n, perr := strconv.Atoi(port); err != nil || perr != nil || n < 1 || n > 65535 {
		return Mistake("store --listen takes host:port, or :port for every network interface: :8372")
	}
	if ip, err := netip.ParseAddr(host); err == nil && (ip.Zone() != "" || ip.Is6() && ip.IsLinkLocalUnicast()) {
		return Mistake("store --listen takes an address that every other computer connects to, and %s is an IPv6 link-local address: only a computer on the same link connects to it, and each writes it with the name of its own network interface", host)
	}
	if !store.IsDirectory(address) {
		return Mistake("store is for a store that is a directory on this computer: a bucket is reached by every computer already")
	}
	return nil
}

// member is the address of this computer's member, as host:port, or
// nothing where its directory is not served.
func (e *Env) member() string {
	cfg, err := e.Config()
	if err != nil {
		return ""
	}
	listen, _ := cfg.StoreListen()
	if listen == "" {
		return ""
	}
	at, _ := servedAt(listen)
	return strings.TrimPrefix(at, store.ServedScheme)
}

// servedAt is the address other computers are given for a store's server that
// listens where listen says: the same, with this computer's host name where
// listen names every network interface.
func servedAt(listen string) (string, error) {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return "", err
	}
	if ip := net.ParseIP(host); host == "" || ip != nil && ip.IsUnspecified() {
		if host, err = os.Hostname(); err != nil {
			return "", err
		}
	}
	return store.ServedScheme + net.JoinHostPort(host, port), nil
}

func cmdInit(e *Env, args []string) error {
	var ceilingText, name, keys string
	var deny list
	e.Flags.StringVar(&keys, "identity", "", "")
	e.Flags.StringVar(&ceilingText, "ceiling", "", "")
	e.Flags.Var(&deny, "deny", "")
	e.Flags.StringVar(&name, "name", hostName(), "")
	listen, set, shared, err := sharing(e, args)
	if err != nil {
		return err
	}
	if shared {
		return initStore(e, listen, set, name)
	}
	cfg, err := e.Config()
	if err != nil {
		return err
	}
	// A party keeps the name it was made with, so a name given is refused
	// where the config holds a party under another.
	if e.Given("name") {
		for _, kind := range []identity.Kind{identity.Controller, identity.Runner, identity.Client} {
			if !cfg.Has(kind) {
				continue
			}
			id, err := cfg.Load(e.ctx, kind)
			if err != nil {
				return err
			}
			if id.Name != name+"-"+string(kind) {
				return fmt.Errorf("this config holds %s, and a party keeps the name it was made with: leave out --name, or give another config with --config", id.Name)
			}
		}
	}
	// The store is the one named, or else the one the config records, so
	// that init run again keeps it, or else the one CORBIE_STORE names; a
	// config that records none has the directory store in it.
	if e.store == "" {
		if e.store, err = cfg.ControllerStore(); err != nil {
			return err
		}
	}
	if e.store == "" {
		e.store = os.Getenv("CORBIE_STORE")
	}
	if e.store == "" {
		e.store = filepath.Join(cfg.Dir, "store")
	}
	limit, err := ceiling(ceilingText, nil, deny, permission.Layer{}, permission.CheckRunnerCeiling)
	if err != nil {
		return err
	}
	if err := ownStore(e.store); err != nil {
		return err
	}
	address := e.store
	if store.IsDirectory(address) {
		if address, err = filepath.Abs(strings.TrimPrefix(address, "file://")); err != nil {
			return err
		}
	}
	ctl, runner, cli, err := e.setUp(cfg, address, name, keys, limit)
	if err != nil {
		return err
	}
	type party struct {
		Kind        string `json:"kind"`
		Name        string `json:"name"`
		Fingerprint string `json:"fingerprint"`
	}
	done := struct {
		Config  string   `json:"config"`
		Store   string   `json:"store"`
		Served  string   `json:"served,omitzero"`
		Ceiling []string `json:"ceiling"`
		Deny    []string `json:"deny,omitzero"`
		Parties []party  `json:"parties"`
	}{Config: cfg.Dir, Store: address, Ceiling: append([]string{}, limit.Allow...), Deny: limit.Deny}
	if listen, err := cfg.StoreListen(); err != nil {
		return err
	} else if listen != "" {
		if done.Served, err = servedAt(listen); err != nil {
			return err
		}
	}
	for _, id := range []*identity.Identity{ctl, runner, cli} {
		done.Parties = append(done.Parties, party{string(id.Kind), id.Name, id.Fingerprint()})
	}
	return e.Print(done, func() string {
		var b strings.Builder
		fmt.Fprintf(&b, "Set up in %s:\n", done.Config)
		for _, p := range done.Parties {
			fmt.Fprintf(&b, "  %-10s %s  (%s)\n", p.Kind, p.Name, p.Fingerprint)
		}
		fmt.Fprintf(&b, "The store is %s.\n", address)
		if store.IsDirectory(address) {
			b.WriteString("A directory keeps no one out: everyone on this computer who can read it can read and write all of it.\n")
		}
		if len(limit.Allow) == 0 {
			b.WriteString("The ceiling is empty: jobs on this computer may do nothing outside themselves.\nTo change that: corbie init --ceiling all   (or network, disk, exec, env, or single entries)\n")
		} else {
			fmt.Fprintf(&b, "The ceiling, which is the most jobs on this computer may do: %s\n", strings.Join(limit.Allow, ", "))
		}
		if len(limit.Deny) > 0 {
			fmt.Fprintf(&b, "Whatever the ceiling allows, it refuses: %s\n", strings.Join(limit.Deny, ", "))
		}
		if done.Served != "" {
			fmt.Fprintf(&b, "Other computers reach the directory at %s while corbie start runs here.\n", done.Served)
		}
		b.WriteString("Next: corbie start\n")
		return b.String()
	})
}

// setUp makes a controller, a runner and a client in a config, each
// trusting the others, on the store at an address, and sets the store up.
func (e *Env) setUp(cfg identity.Config, address, name, keys string, limit permission.Layer) (ctl, runner, cli *identity.Identity, err error) {
	s, err := store.Open(address)
	if err != nil {
		return nil, nil, nil, err
	}
	// In a directory with members, the controller of this config writes
	// through the members' servers, as every party on a member does.
	if dir, derr := store.DirectoryAt(address); derr == nil && store.HasMembers(dir) && cfg.Has(identity.Controller) {
		id, err := cfg.Load(e.ctx, identity.Controller)
		if err != nil {
			return nil, nil, nil, err
		}
		proof, err := id.Proof()
		if err != nil {
			return nil, nil, nil, err
		}
		if s, err = store.OpenLocal(dir, e.member(), id.Name, proof, id.Card.SignKey()); err != nil {
			return nil, nil, nil, err
		}
	}
	if err := store.SetUp(e.ctx, s); err != nil {
		return nil, nil, nil, err
	}
	// A controller this config has yet to make has signed nothing: trust
	// held in the store under its name is another controller's, and nothing
	// is made here under a name that is taken there.
	if !cfg.Has(identity.Controller) {
		held, err := store.Names(s.First(e.ctx, store.TrustList(name+"-controller"), 1))
		if err != nil {
			return nil, nil, nil, err
		}
		if len(held) > 0 {
			return nil, nil, nil, fmt.Errorf("the name %q is taken on that store: another controller holds trust there under it. Give this computer's controller, runner and client another name with --name", name+"-controller")
		}
	}
	if keys != "" {
		for _, kind := range []identity.Kind{identity.Controller, identity.Runner, identity.Client} {
			if err := cfg.SetIdentityAddress(kind, keys); err != nil {
				return nil, nil, nil, err
			}
		}
	}
	ctl, err = cfg.Make(e.ctx, identity.Controller, name+"-controller")
	if err != nil {
		return nil, nil, nil, err
	}
	runner, err = cfg.Make(e.ctx, identity.Runner, name+"-runner")
	if err != nil {
		return nil, nil, nil, err
	}
	cli, err = cfg.Make(e.ctx, identity.Client, name+"-client")
	if err != nil {
		return nil, nil, nil, err
	}
	// The controller trusts the runner and the client; they trust it. A
	// name stays tied to the key it was first trusted with, here as when a
	// party is enrolled, and both are looked at before either is written.
	// The client's ceiling holds at:/** beside the ceiling, so it may
	// submit a tree at any prefix.
	clientCeiling := limit
	clientCeiling.Allow = append(slices.Clone(limit.Allow), permission.At+":/**")
	trusted := []identity.Trust{{Card: runner.Card}, {Card: cli.Card, Ceiling: clientCeiling}}
	for _, t := range trusted {
		old, err := identity.ReadTrust(e.ctx, s, ctl.Card, t.Card.Name)
		if err != nil {
			return nil, nil, nil, err
		}
		if _, err := identity.Take(old, t.Card, "", false); err != nil {
			return nil, nil, nil, err
		}
	}
	if err := cfg.SetControllerStore(address); err != nil {
		return nil, nil, nil, err
	}
	for _, t := range trusted {
		if err := identity.WriteTrust(e.ctx, s, ctl, t); err != nil {
			return nil, nil, nil, err
		}
	}
	if err := cfg.SetTrust(identity.Runner, identity.Trust{Card: ctl.Card, Store: address, Ceiling: limit}); err != nil {
		return nil, nil, nil, err
	}
	if err := cfg.SetTrust(identity.Client, identity.Trust{Card: ctl.Card, Store: address}); err != nil {
		return nil, nil, nil, err
	}
	return ctl, runner, cli, nil
}

// card is `corbie runner card`, `corbie client card` and `corbie
// controller card`: it makes the party's identity if it has none, and
// prints its card. The card alone goes to standard output, which the next
// step of a pipe reads.
func cmdCard(kind identity.Kind) func(e *Env, args []string) error {
	return func(e *Env, args []string) error {
		var name, keys string
		e.Flags.StringVar(&name, "name", hostName()+"-"+string(kind), "")
		e.Flags.StringVar(&keys, "identity", "", "")
		if _, err := e.Parse(args); err != nil {
			return err
		}
		cfg, err := e.Config()
		if err != nil {
			return err
		}
		if keys != "" {
			if err := cfg.SetIdentityAddress(kind, keys); err != nil {
				return err
			}
		}
		if kind == identity.Controller {
			// A controller's identity is made together with the address
			// of its store.
			recorded, err := cfg.ControllerStore()
			if err != nil {
				return err
			}
			if e.store == "" && recorded == "" {
				return Mistake("the store's address is needed to make a controller: --store <address>")
			}
			if e.store != "" {
				if err := ownStore(e.store); err != nil {
					return err
				}
				s, err := store.Open(e.store)
				if err != nil {
					return err
				}
				if err := store.SetUp(e.ctx, s); err != nil {
					return err
				}
				if err := cfg.SetControllerStore(e.store); err != nil {
					return err
				}
			}

		}
		id, err := cfg.Make(e.ctx, kind, name)
		if err != nil {
			return err
		}
		e.Say("%s %s  (%s)", id.Kind, id.Name, id.Fingerprint())
		shown := map[string]string{"card": id.Card.String(), "kind": string(id.Kind), "name": id.Name, "fingerprint": id.Fingerprint()}
		return e.Print(shown, func() string { return id.Card.String() + "\n" })
	}
}

// read gives the one thing a step of a pipe was handed: its argument, or
// with "-" everything on standard input, read to the end.
func (e *Env) read(rest []string, what string) ([]string, error) {
	text := strings.Join(rest, " ")
	if len(rest) == 1 && rest[0] == "-" {
		data, err := io.ReadAll(e.In)
		if err != nil {
			return nil, err
		}
		text = string(data)
	}
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return nil, Mistake("nothing was given: %s was expected (the step before in the pipe may have failed)", what)
	}
	return fields, nil
}

func cmdEnrol(e *Env, args []string) error {
	var ceilingText, tags string
	var allow, deny, at list
	var replace bool
	e.Flags.StringVar(&ceilingText, "ceiling", "", "")
	e.Flags.Var(&allow, "allow", "")
	e.Flags.Var(&deny, "deny", "")
	e.Flags.StringVar(&tags, "tags", "", "")
	e.Flags.Var(&at, "at", "")
	e.Flags.BoolVar(&replace, "replace", false, "")
	rest, err := e.Parse(args)
	if err != nil {
		return err
	}
	given, err := e.read(rest, "a runner's or a client's card, or the name of a runner or a client already enrolled")
	if err != nil {
		return err
	}
	ctl, s, err := e.Controller()
	if err != nil {
		return err
	}
	var card identity.Card
	var old *identity.Trust
	if strings.HasPrefix(given[0], "corbie-card:") {
		if card, err = identity.ParseCard(given[0]); err != nil {
			return err
		}
		if card.Kind != identity.Runner && card.Kind != identity.Client {
			return fmt.Errorf("this is the card of a %s, and a runner's or a client's is needed", card.Kind)
		}
		if card.Name == ctl.Card.Name {
			return fmt.Errorf("%q is the controller's own name", card.Name)
		}
		if old, err = identity.ReadTrust(e.ctx, s, ctl.Card, card.Name); err != nil {
			return err
		}
	} else {
		// A party already enrolled is named, to set again what it was given.
		if old, err = identity.ReadTrust(e.ctx, s, ctl.Card, given[0]); err != nil {
			return err
		}
		if old == nil {
			return fmt.Errorf("no runner or client named %q is enrolled, and that is not a card", given[0])
		}
		card = old.Card
	}
	trust, err := identity.Take(old, card, "", replace)
	if err != nil {
		return err
	}
	check := permission.CheckRunnerCeiling
	if card.Kind == identity.Client {
		check = permission.CheckCeiling
	}
	if trust.Ceiling, err = ceiling(ceilingText, allow, deny, has(old, card), check); err != nil {
		return err
	}
	for _, tag := range strings.Split(tags, ",") {
		if tag = strings.TrimSpace(tag); tag != "" && tags != none {
			trust.Tags = append(trust.Tags, tag)
		}
	}
	// With no --tags the tags on record stay, and --tags none takes them
	// away.
	limited := ceilingText != "" || len(allow)+len(deny) > 0
	if tags == "" && old != nil && old.Card.Same(card) {
		trust.Tags = old.Tags
	}
	if card.Kind == identity.Runner && limited {
		return Mistake("a runner is given tags; its ceiling is the runner's own to set, with corbie runner trust")
	}
	if card.Kind == identity.Client && (tags != "" || len(at) > 0) {
		return Mistake("a client is given a ceiling, with at: entries for its prefixes; tags and --at are for runners")
	}
	// A runner keeps the prefixes on record, a replacement's included, by
	// default.
	if trust.Prefixes, err = prefixes(at, trust.Prefixes); err != nil {
		return err
	}
	// The card and the address are printed only after the trust is
	// written.
	if err := identity.WriteTrust(e.ctx, s, ctl, trust); err != nil {
		return err
	}
	cfg, _ := e.Config()
	recorded, _ := cfg.ControllerStore()
	address, err := e.address(recorded)
	if err != nil {
		return err
	}
	// A directory that is served is given by the address other computers reach
	// it at: the path means nothing anywhere else.
	if listen, _ := cfg.StoreListen(); listen != "" && address == recorded {
		if address, err = servedAt(listen); err != nil {
			return err
		}
		// With members, every member is given: a party reaches the store
		// while one of them is running.
		if dir, err := store.DirectoryAt(recorded); err == nil {
			if members, _ := store.AddressesOf(dir); len(members) > 0 {
				address = store.ServedScheme + strings.Join(members, ",")
			}
		}
	}
	e.Say("enrolled the %s %s  (%s)", card.Kind, card.Name, card.Fingerprint())
	if card.Kind == identity.Runner {
		e.Say("it is sent the jobs of runs at or under %s, with the tags: %s", strings.Join(shownPrefixes(trust.Prefixes), ", "), cmp.Or(strings.Join(trust.Tags, ","), none))
	}
	e.Say("this controller is %s  (%s)", ctl.Name, ctl.Fingerprint())
	return e.Print(map[string]string{"card": ctl.Card.String(), "store": address}, func() string {
		return ctl.Card.String() + "\n" + address + "\n"
	})
}

// trust is `corbie runner trust` and `corbie client trust`: it takes what a
// controller's enrol printed, its card and the address of its store.
func cmdTrust(kind identity.Kind) func(e *Env, args []string) error {
	return func(e *Env, args []string) error {
		var ceilingText string
		var allow, deny, at list
		var replace bool
		if kind == identity.Runner {
			// A runner gives a ceiling and prefixes; a client gives neither.
			e.Flags.StringVar(&ceilingText, "ceiling", "", "")
			e.Flags.Var(&allow, "allow", "")
			e.Flags.Var(&deny, "deny", "")
			e.Flags.Var(&at, "at", "")
		}
		e.Flags.BoolVar(&replace, "replace", false, "")
		rest, err := e.Parse(args)
		if err != nil {
			return err
		}
		// The input is read to its end before the config is looked at: the
		// commands of a pipe start together.
		given, err := e.read(rest, "what corbie controller enrol printed: the controller's card and the address of its store")
		if err != nil {
			return err
		}
		cfg, err := e.Config()
		if err != nil {
			return err
		}
		var card identity.Card
		var old *identity.Trust
		address := ""
		if strings.HasPrefix(given[0], "corbie-card:") {
			if card, err = identity.ParseCard(given[0]); err != nil {
				return err
			}
			if len(given) > 1 {
				address = given[1]
			}
			if old, err = cfg.Trust(kind, card.Name); err != nil {
				return err
			}
		} else {
			if old, err = cfg.Trust(kind, given[0]); err != nil || old == nil {
				return fmt.Errorf("no controller named %q is trusted here, and that is not a card", given[0])
			}
			card = old.Card
		}
		trust, err := identity.Take(old, card, identity.Controller, replace)
		if err != nil {
			return err
		}
		if kind == identity.Client {
			// A client has one controller.
			all, err := cfg.TrustList(kind)
			if err != nil {
				return err
			}
			for _, other := range all {
				if other.Trusted() && other.Card.Name != card.Name {
					return fmt.Errorf("this client already has the controller %q; remove it first (corbie client remove %s)", other.Card.Name, other.Card.Name)
				}
			}
		}
		if trust.Ceiling, err = ceiling(ceilingText, allow, deny, has(old, card), permission.CheckRunnerCeiling); err != nil {
			return err
		}
		if trust.Prefixes, err = prefixes(at, trust.Prefixes); err != nil {
			return err
		}
		trust.Store = address
		if address == "" && old != nil {
			trust.Store = old.Store
		}
		if trust.Store == "" {
			return Mistake("the address of the controller's store is needed after its card")
		}
		if err := cfg.SetTrust(kind, trust); err != nil {
			return err
		}
		e.Say("this %s now trusts the controller %s  (%s)", kind, card.Name, card.Fingerprint())
		if kind == identity.Runner {
			e.Say("it takes the jobs of runs at or under %s", strings.Join(shownPrefixes(trust.Prefixes), ", "))
		}
		return nil
	}
}

// remove is `corbie runner remove` and `corbie client remove`. The
// controller stays on record with its key, marked as removed.
func cmdUntrust(kind identity.Kind) func(e *Env, args []string) error {
	return func(e *Env, args []string) error {
		rest, err := e.Parse(args)
		if err != nil {
			return err
		}
		if len(rest) != 1 {
			return Mistake("name the controller to remove")
		}
		cfg, err := e.Config()
		if err != nil {
			return err
		}
		trust, err := cfg.Trust(kind, rest[0])
		if err != nil {
			return err
		}
		if trust == nil {
			return fmt.Errorf("no controller named %q is trusted here", rest[0])
		}
		trust.Removed = true
		return cfg.SetTrust(kind, *trust)
	}
}

func cmdRemove(e *Env, args []string) error {
	rest, err := e.Parse(args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return Mistake("name the runner or the client to remove")
	}
	ctl, s, err := e.Controller()
	if err != nil {
		return err
	}
	trust, err := identity.ReadTrust(e.ctx, s, ctl.Card, rest[0])
	if err != nil {
		return err
	}
	if trust == nil {
		return fmt.Errorf("no runner or client named %q is enrolled", rest[0])
	}
	// Its name stays on record with its key, marked as removed.
	trust.Removed = true
	return identity.WriteTrust(e.ctx, s, ctl, *trust)
}

func cmdParties(e *Env, args []string) error {
	if _, err := e.Parse(args); err != nil {
		return err
	}
	ctl, s, err := e.Controller()
	if err != nil {
		return err
	}
	all, err := identity.ListTrust(e.ctx, s, ctl.Card)
	if err != nil {
		return err
	}
	type row struct {
		Name        string   `json:"name"`
		Kind        string   `json:"kind"`
		Fingerprint string   `json:"fingerprint"`
		Ceiling     []string `json:"ceiling,omitzero"`
		Deny        []string `json:"deny,omitzero"`
		Tags        []string `json:"tags,omitzero"`
		At          []string `json:"at,omitzero"`
		Removed     bool     `json:"removed,omitzero"`
	}
	rows := []row{}
	for _, t := range all {
		var at []string
		if t.Card.Kind == identity.Runner {
			at = shownPrefixes(t.Prefixes)
		}
		rows = append(rows, row{t.Card.Name, string(t.Card.Kind), t.Card.Fingerprint(), t.Ceiling.Allow, t.Ceiling.Deny, t.Tags, at, t.Removed})
	}
	return e.Print(rows, func() string {
		var b strings.Builder
		for _, r := range rows {
			fmt.Fprintf(&b, "%-8s %s  (%s)", r.Kind, r.Name, r.Fingerprint)
			if len(r.Ceiling) > 0 {
				fmt.Fprintf(&b, "  ceiling: %s", strings.Join(r.Ceiling, ","))
			}
			if len(r.Deny) > 0 {
				fmt.Fprintf(&b, "  deny: %s", strings.Join(r.Deny, ","))
			}
			if len(r.Tags) > 0 {
				fmt.Fprintf(&b, "  tags: %s", strings.Join(r.Tags, ","))
			}
			if len(r.At) > 0 {
				fmt.Fprintf(&b, "  at: %s", strings.Join(r.At, ","))
			}
			if r.Removed {
				b.WriteString("  removed")
			}
			b.WriteString("\n")
		}
		return b.String()
	})
}

func cmdSecretSet(e *Env, args []string) error {
	at := atFlag(e)
	name, value, err := secretSet(e, args)
	if err != nil {
		return err
	}
	if err := checkAt(*at); err != nil {
		return err
	}
	ctl, s, err := e.Controller()
	if err != nil {
		return err
	}
	given, err := value()
	if err != nil {
		return err
	}
	return secret.Set(e.ctx, s, ctl, *at, name, given)
}

// secretSet reads a set of a secret: its name, and how its value is read, from the one source the command names.
func secretSet(e *Env, args []string) (name string, value func() (string, error), err error) {
	var fromEnv bool
	e.Flags.BoolVar(&fromEnv, "env", false, "")
	rest, err := e.Parse(args)
	if err != nil {
		return "", nil, err
	}
	if len(rest) == 0 {
		return "", nil, Mistake("name the secret")
	}
	name = rest[0]
	if err := checkSecretName(name); err != nil {
		return "", nil, err
	}
	fromStdin := len(rest) == 2 && rest[1] == "-"
	if len(rest) != 1 && !fromStdin {
		return "", nil, Mistake("name the secret, and nothing else: a secret's value is never given on the command line")
	}
	if fromEnv && fromStdin {
		return "", nil, Mistake("--env and - each give the value: give one")
	}
	return name, func() (string, error) {
		switch {
		case fromEnv:
			return secretFromEnv(name)
		case fromStdin:
			data, err := io.ReadAll(e.In)
			value := strings.TrimRight(string(data), "\r\n")
			if err == nil && value == "" {
				err = Mistake("standard input gave no value for the secret %q", name)
			}
			return value, err
		}
		return secretTyped(e, name, "--env reads it from the environment variable, and - from standard input")
	}, nil
}

// atFlag is the flag --at: the location a secret or a value is set at, by
// default "/".
func atFlag(e *Env) *string {
	return e.Flags.String("at", "/", "")
}

// checkAt refuses a location a secret or a value cannot be set at.
func checkAt(at string) error {
	if err := store.CheckLocation(at); err != nil {
		return Mistake("--at %q: a location starts with /, as /home/devices/boiler, and no part of it is empty, ., .. or +, or holds # or *", at)
	}
	return nil
}

// checkSecretName refuses a name a secret cannot have, and a value written
// in place of a name. A value is never given on the command line, where
// every user of the computer can read it, and is never repeated.
func checkSecretName(name string) error {
	if strings.Contains(name, "=") {
		return Mistake("a secret's value is never given on the command line: give the secret's name alone")
	}
	if err := permission.CheckSecretName(name); err != nil {
		return Mistake("%v", err)
	}
	return nil
}

// secretFromEnv reads a secret's value from the environment variable of its
// name.
func secretFromEnv(name string) (string, error) {
	value, ok := os.LookupEnv(name)
	switch {
	case !ok:
		return "", Mistake("the environment variable %q is not set", name)
	case value == "":
		return "", Mistake("the environment variable %q is empty", name)
	}
	return value, nil
}

// secretTyped asks for a secret's value at the terminal, and does not show
// what is typed. Without a terminal it is a mistake, which says what reads
// the value otherwise.
func secretTyped(e *Env, name, otherwise string) (string, error) {
	in, ok := e.In.(*os.File)
	if !ok || !term.IsTerminal(int(in.Fd())) {
		return "", Mistake("the secret %q is typed at a terminal, and there is none: %s", name, otherwise)
	}
	fd := int(in.Fd())
	state, err := term.GetState(fd)
	if err != nil {
		return "", err
	}
	type line struct {
		typed []byte
		err   error
	}
	read := make(chan line, 1)
	_, _ = fmt.Fprintf(e.Err, "%s: ", name)
	go func() {
		typed, err := term.ReadPassword(fd)
		read <- line{typed, err}
	}()
	// An interrupt ends the command at once, with the terminal as it was.
	var got line
	select {
	case got = <-read:
	case <-e.ctx.Done():
		got.err = e.ctx.Err()
		_ = term.Restore(fd, state)
	}
	_, _ = fmt.Fprintln(e.Err)
	switch {
	case got.err != nil:
		return "", got.err
	case len(got.typed) == 0:
		return "", Mistake("nothing was typed for the secret %q", name)
	}
	return string(got.typed), nil
}

func cmdSecretRemove(e *Env, args []string) error {
	at := atFlag(e)
	rest, err := e.Parse(args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return Mistake("name the secret to remove")
	}
	if err := checkAt(*at); err != nil {
		return err
	}
	ctl, s, err := e.Controller()
	if err != nil {
		return err
	}
	return secret.Remove(e.ctx, s, ctl, *at, rest[0])
}

func cmdSecretList(e *Env, args []string) error {
	if _, err := e.Parse(args); err != nil {
		return err
	}
	ctl, s, err := e.Controller()
	if err != nil {
		return err
	}
	entries, err := secret.List(e.ctx, s, ctl.Name)
	if err != nil {
		return err
	}
	return e.printSecrets(entries)
}

// printSecrets prints secrets' names and where each is set.
func (e *Env) printSecrets(entries []secret.Entry) error {
	type listed struct {
		Name string `json:"name"`
		At   string `json:"at"`
	}
	printed, rows := []listed{}, [][]string{}
	for _, entry := range entries {
		printed = append(printed, listed{entry.Name, entry.At})
		rows = append(rows, []string{entry.Name, entry.At})
	}
	return e.Print(printed, func() string { return aligned(rows) })
}

func cmdValueSet(e *Env, args []string) error {
	at := atFlag(e)
	rest, err := e.Parse(args)
	if err != nil {
		return err
	}
	if len(rest) != 2 {
		return Mistake("name the value, then give it")
	}
	if err := secret.CheckValueName(rest[0]); err != nil {
		return Mistake("%v", err)
	}
	if err := checkAt(*at); err != nil {
		return err
	}
	ctl, s, err := e.Controller()
	if err != nil {
		return err
	}
	return secret.SetValue(e.ctx, s, ctl, *at, rest[0], rest[1])
}

func cmdValueRemove(e *Env, args []string) error {
	at := atFlag(e)
	rest, err := e.Parse(args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return Mistake("name the value to remove")
	}
	if err := checkAt(*at); err != nil {
		return err
	}
	ctl, s, err := e.Controller()
	if err != nil {
		return err
	}
	return secret.RemoveValue(e.ctx, s, ctl, *at, rest[0])
}

func cmdValueList(e *Env, args []string) error {
	if _, err := e.Parse(args); err != nil {
		return err
	}
	ctl, s, err := e.Controller()
	if err != nil {
		return err
	}
	entries, err := secret.ListValues(e.ctx, s, ctl)
	if err != nil {
		return err
	}
	return e.printValues(entries)
}

// shown is text as a line of output gives it: as it is, or in quotes with
// its control characters escaped, so that it stays in its line.
func shown(text string) string {
	if strings.ContainsFunc(text, unicode.IsControl) {
		return strconv.Quote(text)
	}
	return text
}

// printValues prints values, where each is set and what it is.
func (e *Env) printValues(entries []secret.Entry) error {
	type listed struct {
		Name  string `json:"name"`
		At    string `json:"at"`
		Value string `json:"value"`
	}
	printed, rows := []listed{}, [][]string{}
	for _, entry := range entries {
		printed = append(printed, listed{entry.Name, entry.At, entry.Value})
		rows = append(rows, []string{entry.Name, entry.At, shown(entry.Value)})
	}
	return e.Print(printed, func() string { return aligned(rows) })
}

// clientAt is the flag --at of a client's set or remove: the location,
// which has no default, since / is not a client's.
func clientAt(e *Env) *string {
	return e.Flags.String("at", "", "")
}

// needAt refuses a client's set or remove that names no location.
func needAt(e *Env, at string) error {
	if !e.Given("at") {
		return Mistake("--at names the location: a client sets nothing at / by default")
	}
	return checkAt(at)
}

func cmdClientSecretSet(e *Env, args []string) error {
	at := clientAt(e)
	name, value, err := secretSet(e, args)
	if err != nil {
		return err
	}
	if err := needAt(e, *at); err != nil {
		return err
	}
	c, err := e.Client()
	if err != nil {
		return err
	}
	given, err := value()
	if err != nil {
		return err
	}
	return e.setting(c, func() (string, error) { return c.SetSecret(e.ctx, *at, name, given, 0) })
}

func cmdClientSecretRemove(e *Env, args []string) error {
	at := clientAt(e)
	rest, err := e.Parse(args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return Mistake("name the secret to remove")
	}
	if err := needAt(e, *at); err != nil {
		return err
	}
	c, err := e.Client()
	if err != nil {
		return err
	}
	return e.setting(c, func() (string, error) { return c.RemoveSecret(e.ctx, *at, rest[0], 0) })
}

func cmdClientValueSet(e *Env, args []string) error {
	at := clientAt(e)
	rest, err := e.Parse(args)
	if err != nil {
		return err
	}
	if len(rest) != 2 {
		return Mistake("name the value, then give it")
	}
	if err := secret.CheckValueName(rest[0]); err != nil {
		return Mistake("%v", err)
	}
	if err := needAt(e, *at); err != nil {
		return err
	}
	c, err := e.Client()
	if err != nil {
		return err
	}
	return e.setting(c, func() (string, error) { return c.SetValue(e.ctx, *at, rest[0], rest[1], 0) })
}

func cmdClientValueRemove(e *Env, args []string) error {
	at := clientAt(e)
	rest, err := e.Parse(args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return Mistake("name the value to remove")
	}
	if err := needAt(e, *at); err != nil {
		return err
	}
	c, err := e.Client()
	if err != nil {
		return err
	}
	return e.setting(c, func() (string, error) { return c.RemoveValue(e.ctx, *at, rest[0], 0) })
}

// cmdClientShow prints which client the command is sent as: this config's,
// or through a gateway the one the token names, with its principal.
func cmdClientShow(e *Env, args []string) error {
	rest, err := e.Parse(args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return Mistake("client show takes no argument")
	}
	c, err := e.Client()
	if err != nil {
		return err
	}
	who, err := c.Who(e.ctx)
	if err != nil {
		return err
	}
	return e.Print(who, func() string {
		text := "client     " + who.Client + "\n"
		if who.Principal != "" {
			text += fmt.Sprintf("principal  %q\n", who.Principal)
		}
		return text
	})
}

func cmdClientSecretList(e *Env, args []string) error {
	return e.clientList(args, false)
}

func cmdClientValueList(e *Env, args []string) error {
	return e.clientList(args, true)
}

// setting sends a client's set or remove and prints the answer: taken, or
// refused with the reason. It fails when the answer is refused.
func (e *Env) setting(c *client.Client, send func() (string, error)) error {
	receipt, err := e.sendSetting(c, send)
	if err != nil {
		return err
	}
	return e.Print(receipt, func() string { return "taken\n" })
}

// sendSetting sends a client's set, remove or list and gives the receipt
// of one that was taken. One refused is printed, and the command fails.
func (e *Env) sendSetting(c *client.Client, send func() (string, error)) (*run.Receipt, error) {
	message, err := send()
	if err != nil {
		return nil, err
	}
	receipt, err := e.receipt(c, message, 0)
	if err != nil {
		return nil, err
	}
	if !receipt.Taken {
		if err := e.Print(receipt, func() string { return "refused: " + receipt.Refused + "\n" }); err != nil {
			return nil, err
		}
		return nil, errRunFailed
	}
	return receipt, nil
}

// clientList prints the secrets or the values set where this client may
// set them, as the controller's owner's list prints them.
func (e *Env) clientList(args []string, values bool) error {
	if _, err := e.Parse(args); err != nil {
		return err
	}
	c, err := e.Client()
	if err != nil {
		return err
	}
	list := c.ListSecrets
	if values {
		list = c.ListValues
	}
	receipt, err := e.sendSetting(c, func() (string, error) { return list(e.ctx, 0) })
	if err != nil {
		return err
	}
	entries := make([]secret.Entry, len(receipt.Listed))
	for i, l := range receipt.Listed {
		entries[i] = secret.Entry{Name: l.Name, At: l.At, Value: l.Value}
	}
	if values {
		return e.printValues(entries)
	}
	return e.printSecrets(entries)
}

// cmdControllerCancel cancels any run, in any client's tree, with
// the controller's own key.
func cmdControllerCancel(e *Env, args []string) error {
	rest, err := e.Parse(args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return Mistake("name one run by its ID")
	}
	if err := store.CheckRun(rest[0]); err != nil {
		return Mistake("%v", err)
	}
	ctl, s, err := e.Controller()
	if err != nil {
		return err
	}
	// A run has a head from its first step until it is past keeping.
	head, _, err := run.ReadHead(e.ctx, s, ctl.Card, rest[0])
	if err != nil {
		return err
	}
	if head == nil {
		return client.ErrNoRun
	}
	if head.HasEnded() {
		return fmt.Errorf("the run has ended (it is %s)", head.Status)
	}
	var sender store.Sender
	now := time.Now()
	name := store.Message(ctl.Name, ctl.Name, "owner-"+sender.Next(now))
	data, err := ctl.Write(name, now, now.Add(24*time.Hour), &run.Message{Kind: run.KindCancel, Run: rest[0]}, ctl.Card)
	if err != nil {
		return err
	}
	if _, err := s.Write(e.ctx, name, data, store.OnlyIfNew); err != nil {
		return err
	}
	e.Say("the cancel is in the controller's inbox; the controller acts on it when it next reads its inbox")
	return nil
}

// cmdControllerTreeRemove removes any client's tree, with the controller's
// own key.
func cmdControllerTreeRemove(e *Env, args []string) error {
	rest, err := e.Parse(args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return Mistake("name the prefix of one tree, as /home")
	}
	if err := store.CheckPrefix(rest[0]); err != nil {
		return Mistake("%v", err)
	}
	ctl, s, err := e.Controller()
	if err != nil {
		return err
	}
	_, mark, err := s.Read(e.ctx, store.Tree(ctl.Name, rest[0]))
	if err != nil {
		return err
	}
	if mark == store.None {
		return fmt.Errorf("no tree is recorded at %s", rest[0])
	}
	var sender store.Sender
	now := time.Now()
	name := store.Message(ctl.Name, ctl.Name, "owner-"+sender.Next(now))
	msg := &run.Message{Kind: run.KindSubmit, Submit: &run.Submit{Prefix: rest[0], Remove: true}}
	data, err := ctl.Write(name, now, now.Add(24*time.Hour), msg, ctl.Card)
	if err != nil {
		return err
	}
	if _, err := s.Write(e.ctx, name, data, store.OnlyIfNew); err != nil {
		return err
	}
	e.Say("the removal is in the controller's inbox; the controller acts on it when it next reads its inbox")
	return nil
}

// cmdPolicy prints the policy that limits one party's key to a bucket to
// what that party may read and write.
func cmdPolicy(e *Env, args []string) error {
	var viewer bool
	e.Flags.BoolVar(&viewer, "viewer", false, "")
	rest, err := e.Parse(args)
	if err != nil {
		return err
	}
	cfg, err := e.Config()
	if err != nil {
		return err
	}
	ctl, err := cfg.Load(e.ctx, identity.Controller)
	if err != nil {
		return err
	}
	recorded, _ := cfg.ControllerStore()
	address, err := e.address(recorded)
	if err != nil {
		return err
	}
	if store.IsDirectory(address) {
		return fmt.Errorf("the store is a directory, which keeps no one out of anything: a policy is for a bucket")
	}
	party := store.Party{Kind: store.Viewer, Controller: ctl.Name}
	// kind is which of this config's parties the policy is for, where it is
	// one of them: a party whose identity a bucket keeps reads it there.
	var kind identity.Kind
	switch {
	case viewer && len(rest) == 0:
	case !viewer && len(rest) == 1 && rest[0] == ctl.Name:
		party, kind = store.Party{Kind: store.Controller, Name: ctl.Name}, identity.Controller
	case !viewer && len(rest) == 1:
		s, err := e.Open(recorded, ctl, ctl.Card)
		if err != nil {
			return err
		}
		trust, err := identity.ReadTrust(e.ctx, s, ctl.Card, rest[0])
		if err != nil {
			return err
		}
		if trust == nil {
			return fmt.Errorf("no runner or client named %q is enrolled", rest[0])
		}
		party.Name, party.Kind = trust.Card.Name, store.Client
		if trust.Card.Kind == identity.Runner {
			party.Kind = store.Runner
		}
		if cfg.Has(trust.Card.Kind) {
			here, err := cfg.Load(e.ctx, trust.Card.Kind)
			if err != nil {
				return err
			}
			if here.Card.Same(trust.Card) {
				kind = trust.Card.Kind
			}
		}
	default:
		return Mistake("name the controller, a runner or a client, or give --viewer for one who may only see the status of runs")
	}
	var kept string
	if kind != "" {
		if kept, err = cfg.IdentityAddress(kind); err != nil {
			return err
		}
	}
	policy, err := store.PolicyFor(address, party, kept, identity.Kept(kind))
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(e.Out, policy)
	return err
}

// aligned prints rows of text in columns two spaces apart, the last of
// each row as it is.
func aligned(rows [][]string) string {
	var widths []int
	for _, row := range rows {
		for i, cell := range row[:len(row)-1] {
			if i == len(widths) {
				widths = append(widths, 0)
			}
			widths[i] = max(widths[i], len(cell))
		}
	}
	var b strings.Builder
	for _, row := range rows {
		for i, cell := range row[:len(row)-1] {
			fmt.Fprintf(&b, "%-*s  ", widths[i], cell)
		}
		b.WriteString(row[len(row)-1] + "\n")
	}
	return b.String()
}
