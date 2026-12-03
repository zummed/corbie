package identity

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/zummed/corbie/permission"
	"github.com/zummed/corbie/store"
)

// A Config is the directory that holds a machine's parties: a place each for a
// controller, a runner and a client.
//
//	<config>/controller/identity      the controller's keys
//	<config>/controller/store         the address of its store
//	<config>/runner/identity          the runner's keys
//	<config>/runner/trust/<name>      a controller the runner serves
//	<config>/client/identity          the client's keys
//	<config>/client/trust/<name>      the client's controller
//	<config>/member/identity          the keys of this computer as a member of a store
//
// In place of identity, a party's directory may hold identity-address: the
// address of the bucket that keeps its keys.
type Config struct {
	Dir string
}

// DefaultConfig is where a machine's parties live unless it is told
// otherwise.
func DefaultConfig() (Config, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return Config{}, err
	}
	return Config{Dir: filepath.Join(dir, "corbie")}, nil
}

func (c Config) identityPath(kind Kind) string {
	return filepath.Join(c.Dir, string(kind), "identity")
}

func (c Config) identityAddressPath(kind Kind) string {
	return filepath.Join(c.Dir, string(kind), "identity-address")
}

// Kept is the name an identity of the kind has in the bucket that
// keeps it.
func Kept(kind Kind) string { return string(kind) + "/identity" }

// IdentityAddress is the address of the bucket that keeps the identity of
// the kind, or nothing where the identity is a file in the config.
func (c Config) IdentityAddress(kind Kind) (string, error) {
	data, err := os.ReadFile(c.identityAddressPath(kind))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return strings.TrimSpace(string(data)), err
}

// SetIdentityAddress notes the bucket that keeps the identity of the kind.
// An identity stays where it was made: a config that holds the file, or
// records another address, is refused.
func (c Config) SetIdentityAddress(kind Kind, address string) error {
	if !strings.HasPrefix(address, "s3://") {
		return errors.New("an identity's address is a bucket's: s3://bucket/path?region=…")
	}
	recorded, err := c.IdentityAddress(kind)
	switch {
	case err != nil:
		return err
	case Exists(c.identityPath(kind)):
		return fmt.Errorf("this config holds the %s's identity as a file, and an identity stays where it was made", kind)
	case recorded == address:
		return nil
	case recorded != "":
		return fmt.Errorf("this config records another address for the %s's identity, and an identity stays where it was made", kind)
	}
	return writeWhole(c.identityAddressPath(kind), []byte(address+"\n"))
}

// Has says whether the config holds an identity of the kind, or the address
// of one.
func (c Config) Has(kind Kind) bool {
	return Exists(c.identityPath(kind)) || Exists(c.identityAddressPath(kind))
}

// bucket gives the bucket that keeps the identity of the kind, or nothing
// where the identity is a file in the config.
func (c Config) bucket(kind Kind) (store.Store, error) {
	address, err := c.IdentityAddress(kind)
	if err != nil || address == "" {
		return nil, err
	}
	if Exists(c.identityPath(kind)) {
		return nil, fmt.Errorf("this config holds the %s's identity as a file and the address of one in a bucket: remove one of the two", kind)
	}
	return store.Open(address)
}

// read reads the identity of the kind from the bucket that keeps it, and
// says whether one is there.
func read(ctx context.Context, s store.Store, kind Kind) (*Identity, bool, error) {
	data, mark, err := s.Read(ctx, Kept(kind))
	if err != nil || mark == store.None {
		return nil, false, err
	}
	id, err := decode(data, fmt.Errorf("the %s's identity in the bucket is damaged", kind))
	return id, true, err
}

// Load reads the identity of the kind.
func (c Config) Load(ctx context.Context, kind Kind) (*Identity, error) {
	s, err := c.bucket(kind)
	if err != nil {
		return nil, err
	}
	if s == nil {
		id, err := Load(c.identityPath(kind))
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("this computer has no %s yet (corbie init makes one)", kind)
		}
		return id, err
	}
	id, there, err := read(ctx, s, kind)
	if err == nil && !there {
		return nil, fmt.Errorf("the bucket the config records for the %s's identity holds none, or this access key may not read it", kind)
	}
	return id, err
}

// Make gives the identity of the kind, making it with the name if there is
// none. A name once chosen is never changed: an identity that exists is
// given as it is.
func (c Config) Make(ctx context.Context, kind Kind, name string) (*Identity, error) {
	s, err := c.bucket(kind)
	if err != nil {
		return nil, err
	}
	if s == nil {
		path := c.identityPath(kind)
		if Exists(path) {
			return Load(path)
		}
		id, err := New(name, kind)
		if err != nil {
			return nil, err
		}
		return id, id.Save(path)
	}
	id, there, err := read(ctx, s, kind)
	if err != nil || there {
		return id, err
	}
	if id, err = New(name, kind); err != nil {
		return nil, err
	}
	data, err := id.encode()
	if err != nil {
		return nil, err
	}
	// Only-if-new: of two that make it at once, one writes and the other
	// reads what the first wrote.
	written, err := s.Write(ctx, Kept(kind), data, store.OnlyIfNew)
	if err != nil || written {
		return id, err
	}
	return c.Load(ctx, kind)
}

// Keep saves an identity as the config's own of its kind.
func (c Config) Keep(id *Identity) error { return id.Save(c.identityPath(id.Kind)) }

// SetUp makes a controller, a runner and a client in the config, named
// after name, each trusting the others, on the store at an address, and
// sets the store up. identityAddress, where given, is the address
// --identity gives, of the bucket that keeps the identities. The runner
// gives the controller the ceiling.
func (c Config) SetUp(ctx context.Context, s store.Store, address, name, identityAddress string, ceiling permission.Layer) (ctl, runner, client *Identity, err error) {
	if err := store.SetUp(ctx, s); err != nil {
		return nil, nil, nil, err
	}
	// A controller this config has yet to make has signed nothing: trust
	// held in the store under its name is another controller's, and nothing
	// is made here under a name that is taken there.
	ctlName := name + "-controller"
	if !c.Has(Controller) {
		held, err := store.Names(s.First(ctx, store.TrustList(ctlName), 1))
		if err != nil {
			return nil, nil, nil, err
		}
		if len(held) > 0 {
			return nil, nil, nil, fmt.Errorf("the name %q is taken on that store: another controller holds trust there under it. Give this computer's controller, runner and client another name with --name", ctlName)
		}
	}
	if identityAddress != "" {
		for _, kind := range []Kind{Controller, Runner, Client} {
			if err := c.SetIdentityAddress(kind, identityAddress); err != nil {
				return nil, nil, nil, err
			}
		}
	}
	if ctl, err = c.Make(ctx, Controller, ctlName); err != nil {
		return nil, nil, nil, err
	}
	if runner, err = c.Make(ctx, Runner, name+"-runner"); err != nil {
		return nil, nil, nil, err
	}
	if client, err = c.Make(ctx, Client, name+"-client"); err != nil {
		return nil, nil, nil, err
	}
	if err := TrustOwn(ctx, s, ctl, runner.Card, client.Card, ceiling); err != nil {
		return nil, nil, nil, err
	}
	if err := c.SetControllerStore(address); err != nil {
		return nil, nil, nil, err
	}
	if err := c.SetTrust(Runner, Trust{Card: ctl.Card, Store: address, Ceiling: ceiling}); err != nil {
		return nil, nil, nil, err
	}
	if err := c.SetTrust(Client, Trust{Card: ctl.Card, Store: address}); err != nil {
		return nil, nil, nil, err
	}
	return ctl, runner, client, nil
}

// ControllerStore is the address of the controller's store.
func (c Config) ControllerStore() (string, error) {
	data, err := os.ReadFile(filepath.Join(c.Dir, string(Controller), "store"))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return strings.TrimSpace(string(data)), err
}

// SetControllerStore notes the address of the controller's store.
func (c Config) SetControllerStore(address string) error {
	return writeWhole(filepath.Join(c.Dir, string(Controller), "store"), []byte(address+"\n"))
}

// StoreListen is where the store's server on the controller's computer
// listens, as host:port, or nothing where the directory is not served.
func (c Config) StoreListen() (string, error) {
	data, err := os.ReadFile(filepath.Join(c.Dir, string(Controller), "listen"))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return strings.TrimSpace(string(data)), err
}

// SetStoreListen notes where the store's server listens, or with nothing
// given that the directory is not served.
func (c Config) SetStoreListen(at string) error {
	if at == "" {
		err := os.Remove(filepath.Join(c.Dir, string(Controller), "listen"))
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	return writeWhole(filepath.Join(c.Dir, string(Controller), "listen"), []byte(at+"\n"))
}

func (c Config) trustPath(kind Kind, name string) string {
	return filepath.Join(c.Dir, string(kind), "trust", name)
}

// Trust reads what the runner or the client of this config holds about a
// controller.
func (c Config) Trust(kind Kind, controller string) (*Trust, error) {
	if err := CheckName(controller); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(c.trustPath(kind, controller))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var t Trust
	if err := Decode(data, &t); err != nil || t.Card.Name != controller {
		return nil, fmt.Errorf("the trust this %s holds for %s is damaged", kind, controller)
	}
	return &t, nil
}

// SetTrust writes what the runner or the client holds about a controller.
func (c Config) SetTrust(kind Kind, t Trust) error {
	data, err := Encode(t)
	if err != nil {
		return err
	}
	return writeWhole(c.trustPath(kind, t.Card.Name), append(data, '\n'))
}

// TrustList reads every controller the runner or the client holds, removed
// ones included.
func (c Config) TrustList(kind Kind) ([]Trust, error) {
	entries, err := os.ReadDir(filepath.Join(c.Dir, string(kind), "trust"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	var all []Trust
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		t, err := c.Trust(kind, e.Name())
		if err != nil {
			return nil, err
		}
		if t != nil {
			all = append(all, *t)
		}
	}
	slices.SortFunc(all, func(a, b Trust) int { return strings.Compare(a.Card.Name, b.Card.Name) })
	return all, nil
}

// A Party is a party of a config as it opens a store: its identity, nil for
// a client with none, the controller it works with, and the address of that
// controller's store the config records.
type Party struct {
	ID         *Identity
	Controller Card
	Store      string
}

// ErrTrustsNone is the error of a config whose client trusts no controller.
var ErrTrustsNone = errors.New("this computer's client trusts no controller yet: corbie init sets one computer up, and corbie client trust takes a controller's card")

// Party gives the config's controller, or its client with the controller it
// trusts. A runner works with each controller it trusts, and is refused.
func (c Config) Party(ctx context.Context, kind Kind) (Party, error) {
	switch kind {
	case Controller:
		return c.controller(ctx)
	case Client:
		return c.client(ctx)
	}
	if kind == Runner {
		return Party{}, errors.New("a runner works with each controller it trusts: a config gives one controller to its controller and its client")
	}
	return Party{}, fmt.Errorf("a config gives no controller to a %q", kind)
}

// controller gives the config's controller at the store it records.
func (c Config) controller(ctx context.Context) (Party, error) {
	id, err := c.Load(ctx, Controller)
	if err != nil {
		return Party{}, err
	}
	address, err := c.ControllerStore()
	if err != nil {
		return Party{}, err
	}
	return Party{ID: id, Controller: id.Card, Store: address}, nil
}

// client gives the config's client with the controller it trusts, the last
// by name where it trusts several. With no identity it is a viewer.
func (c Config) client(ctx context.Context) (Party, error) {
	trusted, err := c.TrustList(Client)
	if err != nil {
		return Party{}, err
	}
	var p Party
	for _, t := range trusted {
		if t.Trusted() {
			p.Controller, p.Store = t.Card, t.Store
		}
	}
	if p.Controller.IsZero() {
		return Party{}, ErrTrustsNone
	}
	if c.Has(Client) {
		if p.ID, err = c.Load(ctx, Client); err != nil {
			return Party{}, err
		}
	}
	return p, nil
}
