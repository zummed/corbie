// Package secret keeps secrets and values at a location, encrypted in the
// store, and reads those a run may use. A script's handle to a secret, and
// what keeps its value out of what comes back, are in plugin.
package secret

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/zummed/corbie/identity"
	"github.com/zummed/corbie/permission"
	"github.com/zummed/corbie/store"
)

// A secret, and a value, is kept in the store at a location, sealed so that
// only the controller can read it. A run uses those set at its location or
// above, and the one set nearest its location wins.

// An Entry is a secret or a value and the location it is set at. A
// secret's Value is never given.
type Entry struct {
	Name, At, Value string
}

// Set keeps a secret at a location, in place of any kept there before
// under the name.
func Set(ctx context.Context, s store.Store, ctl *identity.Identity, at, name, value string) error {
	return keep(ctx, s, ctl, Secret, at, name, value)
}

// SetValue keeps a value at a location, in place of any kept there before
// under the name.
func SetValue(ctx context.Context, s store.Store, ctl *identity.Identity, at, name, value string) error {
	return keep(ctx, s, ctl, Value, at, name, value)
}

// What is kept at a location: a secret or a value.
const (
	Secret = "secret"
	Value  = "value"
)

func keep(ctx context.Context, s store.Store, ctl *identity.Identity, kind, at, name, value string) error {
	if err := refuse(ctx, s, ctl, kind, at, name, false); err != nil {
		return err
	}
	path := entry(ctl.Name, kind, at, name)
	data, err := ctl.Write(path, time.Now(), time.Time{}, value, ctl.Card)
	if err != nil {
		return err
	}
	_, err = s.Write(ctx, path, bytes.NewReader(data), store.Overwrite)
	return err
}

// Refusal says why a secret or a value cannot be set at a location under
// a name, or removed from it, if it cannot: the name or the location is not
// one it can have, or a remove's name is not set there. On a file system
// that ignores case, /Work and /work are one directory: it refuses where
// what is kept there was set at a location of another case.
func Refusal(ctx context.Context, s store.Store, ctl *identity.Identity, kind, at, name string, remove bool) (string, error) {
	refused, err := check(ctx, s, ctl, kind, at, name, remove)
	if err != nil || refused == nil {
		return "", err
	}
	return refused.Error(), nil
}

// refuse gives Refusal's refusal as an error.
func refuse(ctx context.Context, s store.Store, ctl *identity.Identity, kind, at, name string, remove bool) error {
	refused, err := check(ctx, s, ctl, kind, at, name, remove)
	if err != nil {
		return err
	}
	return refused
}

func check(ctx context.Context, s store.Store, ctl *identity.Identity, kind, at, name string, remove bool) (refused, err error) {
	if err := checkName(kind, name); err != nil {
		return err, nil
	}
	if err := store.CheckLocation(at); err != nil {
		return err, nil
	}
	path := entry(ctl.Name, kind, at, name)
	data, mark, err := s.Read(ctx, path)
	switch {
	case err != nil:
		return nil, err
	case mark == store.None && remove:
		return fmt.Errorf("the %s %s is not set at %s", kind, name, at), nil
	case mark == store.None:
		return nil, nil
	}
	return otherCase(ctl.Name, Setting{Kind: kind, Name: name, At: at, File: path}, data), nil
}

// otherCase refuses a secret or a value whose file holds one set at a
// location of another case: on a file system that ignores case, /Work and
// /work are one directory.
func otherCase(ctl string, set Setting, data []byte) error {
	if v, err := identity.Parse(data); err == nil && data != nil && v.At != set.File && strings.EqualFold(v.At, set.File) {
		other, _, _ := store.ParseLocation(ctl, v.At)
		return fmt.Errorf("the %s %s is set at %s, which this store keeps in the same file as %s because its file system ignores case", set.Kind, set.Name, other, set.At)
	}
	return nil
}

// A Setting is a secret or a value set at a location, and its name in the
// store.
type Setting struct {
	Kind, Name, At, File string
}

// Parse reads the name in the store of a secret or a value set at a
// location. Any other name is none.
func Parse(ctl, file string) (Setting, bool) {
	at, entry, ok := store.ParseLocation(ctl, file)
	for kind, dir := range map[string]string{Secret: "secrets/", Value: "values/"} {
		if name, is := strings.CutPrefix(entry, dir); ok && is && !strings.Contains(name, "/") {
			return Setting{Kind: kind, Name: name, At: at, File: file}, true
		}
	}
	return Setting{}, false
}

// Under gives the secrets and values set at a prefix or under it, and why
// a removal of them is refused where it is, as a remove of that one is: one
// of them was set at a location of another case. limit is how many are read
// side by side.
func Under(ctx context.Context, s store.Store, ctl, prefix string, limit int) (set []Setting, refused, err error) {
	under, err := store.Names(s.List(ctx, strings.TrimSuffix(store.LocationDir(ctl, prefix), "/+"), 0))
	if err != nil {
		return nil, nil, err
	}
	for _, file := range under {
		if one, ok := Parse(ctl, file); ok {
			set = append(set, one)
		}
	}
	others := make([]error, len(set))
	err = store.Each(ctx, limit, len(set), func(i int) error {
		data, _, err := s.Read(ctx, set[i].File)
		if err == nil {
			others[i] = otherCase(ctl, set[i], data)
		}
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	for _, other := range others {
		if other != nil {
			return nil, other, nil
		}
	}
	return set, nil, nil
}

// RemoveAll deletes secrets and values by their names in the store, limit
// of them side by side.
func RemoveAll(ctx context.Context, s store.Store, files []string, limit int) error {
	return store.Each(ctx, limit, len(files), func(i int) error {
		_, err := s.Delete(ctx, files[i], store.Overwrite)
		return err
	})
}

// entry is where a secret or a value set at a location is kept.
func entry(ctl, kind, at, name string) string {
	if kind == Value {
		return store.Value(ctl, at, name)
	}
	return store.Secret(ctl, at, name)
}

func checkName(kind, name string) error {
	if kind == Value {
		return CheckValueName(name)
	}
	return permission.CheckSecretName(name)
}

// Get reads the secret a run at a location uses: the one set nearest it,
// at it or above. It says whether one is set.
func Get(ctx context.Context, s store.Store, ctl *identity.Identity, location, name string) (value string, set bool, err error) {
	if permission.CheckSecretName(name) != nil || store.CheckLocation(location) != nil {
		return "", false, nil
	}
	for _, at := range store.Above(location) {
		value, set, err := open(ctx, s, ctl, store.Secret(ctl.Name, at, name))
		if err != nil {
			return "", false, fmt.Errorf("the secret %q set at %s: %w", name, at, err)
		}
		if set {
			return value, true, nil
		}
	}
	return "", false, nil
}

// Values reads the values a run at a location uses: for each name, the one
// set nearest it, at it or above.
func Values(ctx context.Context, s store.Store, ctl *identity.Identity, location string) (map[string]string, error) {
	if err := store.CheckLocation(location); err != nil {
		return nil, err
	}
	values := map[string]string{}
	above := store.Above(location)
	for i := len(above) - 1; i >= 0; i-- {
		listed, err := store.Names(s.List(ctx, store.Values(ctl.Name, above[i]), 0))
		if err != nil {
			return nil, err
		}
		for _, name := range listed {
			value, set, err := open(ctx, s, ctl, name)
			if err != nil {
				return nil, fmt.Errorf("the value %q set at %s: %w", base(name), above[i], err)
			}
			if set {
				values[base(name)] = value
			}
		}
	}
	return values, nil
}

// Missing gives the secrets and the values, of those named, that are not
// set at a location or above, each as "secret NAME" or "value NAME".
func Missing(ctx context.Context, s store.Store, ctl *identity.Identity, location string, secrets, values []string) ([]string, error) {
	var missing []string
	for _, name := range secrets {
		if _, set, err := Get(ctx, s, ctl, location, name); err != nil {
			return nil, err
		} else if !set {
			missing = append(missing, "secret "+name)
		}
	}
	set, err := Values(ctx, s, ctl, location)
	if err != nil {
		return nil, err
	}
	for _, name := range values {
		if _, ok := set[name]; !ok {
			missing = append(missing, "value "+name)
		}
	}
	return missing, nil
}

// open reads a secret or a value kept under a name, and says whether one
// is there.
func open(ctx context.Context, s store.Store, ctl *identity.Identity, name string) (value string, set bool, err error) {
	data, mark, err := s.Read(ctx, name)
	if err != nil || mark == store.None {
		return "", false, err
	}
	if _, err := identity.Read(data, name, ctl.Card, ctl, &value); err != nil {
		return "", false, err
	}
	return value, true, nil
}

// Remove removes a secret set at a location. One set above it is then the
// one used.
func Remove(ctx context.Context, s store.Store, ctl *identity.Identity, at, name string) error {
	return remove(ctx, s, ctl, Secret, at, name)
}

// RemoveValue removes a value set at a location. One set above it is then
// the one used.
func RemoveValue(ctx context.Context, s store.Store, ctl *identity.Identity, at, name string) error {
	return remove(ctx, s, ctl, Value, at, name)
}

func remove(ctx context.Context, s store.Store, ctl *identity.Identity, kind, at, name string) error {
	if err := refuse(ctx, s, ctl, kind, at, name, true); err != nil {
		return err
	}
	_, err := s.Delete(ctx, entry(ctl.Name, kind, at, name), store.Overwrite)
	return err
}

// List gives the names of the secrets set at every location, and where
// each is set. There is no index of them: it lists every location's
// entries, files, blobs and keys among them, and a directory store reads
// every file it lists.
func List(ctx context.Context, s store.Store, ctl string) ([]Entry, error) {
	return list(ctx, s, ctl, Secret)
}

// ListValues gives the values set at every location, and where each is
// set.
func ListValues(ctx context.Context, s store.Store, ctl *identity.Identity) ([]Entry, error) {
	entries, err := list(ctx, s, ctl.Name, Value)
	if err != nil {
		return nil, err
	}
	for i, e := range entries {
		name := store.Value(ctl.Name, e.At, e.Name)
		if entries[i].Value, _, err = open(ctx, s, ctl, name); err != nil {
			return nil, fmt.Errorf("the value %q set at %s: %w", e.Name, e.At, err)
		}
	}
	return entries, nil
}

func list(ctx context.Context, s store.Store, ctl, kind string) ([]Entry, error) {
	names, err := store.Names(s.List(ctx, store.Locations(ctl), 0))
	if err != nil {
		return nil, err
	}
	var entries []Entry
	for _, name := range names {
		if set, ok := Parse(ctl, name); ok && set.Kind == kind {
			entries = append(entries, Entry{Name: set.Name, At: set.At})
		}
	}
	return entries, nil
}

// CheckValueName refuses a name a value cannot have: a value's name
// follows the rule for a secret's.
func CheckValueName(name string) error {
	if permission.CheckSecretName(name) != nil {
		return fmt.Errorf("%q is not a name a value can have: a name holds no @, :, =, *, $, {, }, slash, backslash or blank, and does not start with - or .", name) //nolint:staticcheck // ST1005: the message ends with the character .
	}
	return nil
}

func base(name string) string { return name[strings.LastIndexByte(name, '/')+1:] }

// Named gives the secrets a job names: those its allow entries write out
// in full. An entry that covers secrets by a pattern permits them and names
// none.
func Named(allow []string) []string {
	var names []string
	seen := map[string]bool{}
	for _, entry := range allow {
		rest, ok := strings.CutPrefix(entry, "secret:")
		if !ok {
			continue
		}
		name, _, _ := strings.Cut(rest, "@")
		if name != "" && !strings.Contains(name, "*") && !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	return names
}
