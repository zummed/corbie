package store

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// VersionName is the name of the value that holds the layout's version.
const VersionName = "version"

// Version is the layout this Corbie knows.
const Version = 2

// Open opens the store an address names, of the kind KindOf gives. A served
// directory is opened as the party p names; no other kind uses p.
func Open(address string, p Proof) (Store, error) {
	if address == "" {
		return nil, fmt.Errorf("store: no address given")
	}
	switch KindOf(address) {
	case MemoryAddress:
		return NewMemory().As(Party{Kind: Owner}), nil
	case BucketAddress:
		return openBucket(address)
	case ServedAddress:
		if p.none() {
			return nil, fmt.Errorf("store: a served directory is opened by a controller, a runner or a client, with its identity, and there is none here")
		}
		return openServed(address, p)
	}
	dir, err := DirectoryAt(address)
	if err != nil {
		return nil, err
	}
	return openDirectory(dir)
}

// AddressKind is the kind of store an address names.
type AddressKind int

const (
	// DirectoryAddress is a directory on this computer: a path, file://…
	// or ~/….
	DirectoryAddress AddressKind = iota
	// ServedAddress is a directory another computer serves: corbie://host:port.
	ServedAddress
	// BucketAddress is a bucket: s3://….
	BucketAddress
	// MemoryAddress is a new store in memory: memory:.
	MemoryAddress
)

// KindOf gives the kind of store an address names. "" counts as a directory,
// which Open refuses.
func KindOf(address string) AddressKind {
	switch {
	case address == "memory:":
		return MemoryAddress
	case strings.HasPrefix(address, "s3://"):
		return BucketAddress
	case strings.HasPrefix(address, ServedScheme):
		return ServedAddress
	}
	return DirectoryAddress
}

// DirectoryAt gives the directory a directory's address names: a path,
// file://… or ~/…, made absolute.
func DirectoryAt(address string) (string, error) {
	if KindOf(address) != DirectoryAddress {
		return "", fmt.Errorf("store: %q is not a directory", address)
	}
	dir := strings.TrimPrefix(address, "file://")
	if dir == "~" || strings.HasPrefix(dir, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, dir[1:])
	}
	return filepath.Abs(dir)
}

// SetUp writes the layout's version into a store that has none.
func SetUp(ctx context.Context, s Store) error {
	if _, err := s.Write(ctx, VersionName, strings.NewReader(strconv.Itoa(Version)+"\n"), OnlyIfNew); err != nil {
		return err
	}
	return Check(ctx, s)
}

// A store with a reason says why it gives no version, where "not a Corbie
// store" would mislead. A read the store refuses counts as "not there", so a
// directory this user may not read and a bucket this key may not read give
// no version either.
type withReason interface {
	// whyNoVersion gives why the store gives no version, or nil where it
	// knows no more than that.
	whyNoVersion() error
}

// Check refuses a store whose layout this Corbie does not know.
func Check(ctx context.Context, s Store) error {
	value, mark, err := s.Read(ctx, VersionName)
	if err != nil {
		return err
	}
	if mark == None {
		if m, ok := s.(withReason); ok {
			if err := m.whyNoVersion(); err != nil {
				return err
			}
		}
		return fmt.Errorf("store: this is not a Corbie store: it has no %s (corbie init sets one up)", VersionName)
	}
	v := strings.TrimSpace(string(value))
	if n, err := strconv.Atoi(v); err == nil && n > 0 && strconv.Itoa(n) == v && n < Version {
		return fmt.Errorf("store: the store's layout is version %s, set up by an older Corbie, and this Corbie does not know it (it knows %d and reads nothing older; corbie init sets up a new store in an empty directory or bucket)", v, Version)
	}
	if v != strconv.Itoa(Version) {
		return fmt.Errorf("store: the store's layout is version %q, which this Corbie does not know (it knows %d)", v, Version)
	}
	return nil
}
