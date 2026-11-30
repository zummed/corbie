package controller

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/zummed/corbie/blob"
	"github.com/zummed/corbie/identity"
	"github.com/zummed/corbie/instance"
	"github.com/zummed/corbie/machine"
	"github.com/zummed/corbie/permission"
	"github.com/zummed/corbie/secret"
	"github.com/zummed/corbie/store"
)

// A submit is taken in this order, and every write in it can be made again:
//
//  1. The tree's entry is written, naming the submit, the hash of its
//     message and what it does. The same submit taken again after a stop
//     is checked again, reads what it does from there, and is carried out
//     however late it is.
//  2. Each file of the directory the tree does not hold is copied to the
//     tree's prefix, and those the tree no longer names go. Each machine
//     that reads is copied to its location, then the entry of the location
//     is written, then the blobs it no longer names go.
//  3. The runs to be cancelled are sent a cancel, and each singleton to be
//     started is sent its start and then its key's file is written.
//  4. The locations whose files have gone are removed.
//  5. The receipt is written, then the uploads go, then the message.
//
// A removal is a submit with no file. Every location's file has gone, so
// steps 3 and 4 cancel every run and remove every location. Before step 5
// the secrets and values set at or under the prefix are deleted, and after
// the receipt is written the tree's entry is deleted. Its receipt is sealed
// to the controller as well, so a removal taken again after its receipt was
// written reads that it was taken and deletes the entry.
//
// An export is a submit with no file, marked as one. It copies the tree's
// files beside its receipt, and changes only the directory the tree's entry
// names.
//
// The owner's removal is one the controller's own key sent. It removes any
// client's tree, is refused nothing a client's ceiling or a tree's client
// would refuse, and has no receipt: taken again after the entry is deleted,
// it finds no tree and nothing set.

// A treeEntry is what the controller keeps at a tree's prefix, sealed to
// itself.
type treeEntry struct {
	Client    string              `json:"client"`
	Directory string              `json:"directory"`
	Files     map[string]treeFile `json:"files,omitzero"`
	// Submit is the message of the submit that wrote the entry, and Changes what
	// that submit changes.
	Submit  string  `json:"submit"`
	Changes changes `json:"changes"`
	// Message is the SHA-256 of what that submit's message says.
	Message string `json:"message"`
	// Owner says that submit is the owner's removal, sent with the
	// controller's own key.
	Owner bool `json:"owner,omitzero"`
	// Inbox is the party whose messages the submit that wrote the entry is
	// among, where it is not the client: the controller, for a tree a
	// job submitted.
	Inbox string `json:"inbox,omitzero"`
	// File is, for a tree of one file, that file's path.
	File string `json:"file,omitzero"`
	// Loose says a submit that named no directory, as a job's or a gateway
	// caller's, has changed the tree since a directory last submitted it.
	// Synced is the directory that then holds the tree's files: the one an
	// export wrote them into.
	Loose  bool   `json:"loose,omitzero"`
	Synced string `json:"synced,omitzero"`
	// Source is each file of the tree, by its path, kept at the prefix, and
	// Version the version they make.
	Source  map[string]instance.SourceFile `json:"source,omitzero"`
	Version string                         `json:"version,omitzero"`
}

// names says whether the entry was written for a submit: the one under a
// name, from a sender.
func (e *treeEntry) names(a *arrival, base string) bool {
	owner := a.kind == identity.Controller
	return e.Owner == owner && (owner || e.Client == a.sender) && e.Submit == base
}

// inbox gives the party whose messages the submit that wrote the entry is
// among.
func (e *treeEntry) inbox(ctl string) string {
	switch {
	case e.Owner:
		return ctl
	case e.Inbox != "":
		return e.Inbox
	}
	return e.Client
}

// uploads is where a submit's files are: among the uploads the client sent
// with it, or, for a tree a job submitted, among the blobs of the
// instance's record.
func (p *pass) uploads(a *arrival) string {
	if a.job != "" {
		return store.Blobs(p.ctl, a.job)
	}
	return store.Uploaded(p.ctl, a.sender, a.name[strings.LastIndexByte(a.name, '/')+1:])
}

// A treeFile is what the tree's entry keeps of one of its files.
type treeFile struct {
	Hash     string `json:"hash"`
	Lifetime string `json:"lifetime"`
	Runs     int    `json:"runs,omitzero"`
}

// changes is what a submit changes, worked out once.
type changes struct {
	// Done is what the receipt says of each location.
	Done []instance.Recorded `json:"done,omitzero"`
	// Copy are the locations whose files are recorded, Cancel those whose
	// runs are cancelled, and Remove those whose files have gone.
	Copy   []string `json:"copy,omitzero"`
	Cancel []string `json:"cancel,omitzero"`
	Remove []string `json:"remove,omitzero"`
	// Unset are the names in the store of the secrets and values a removal
	// deletes.
	Unset []string `json:"unset,omitzero"`
	// Before is the directory submitted before, when it was another.
	Before    string   `json:"before,omitzero"`
	Missing   []string `json:"missing,omitzero"`
	Untrusted []string `json:"untrusted,omitzero"`
}

// A located is what the controller keeps at a location: the file recorded
// there, as a stored definition among the location's blobs, and its tree.
type located struct {
	Tree       string   `json:"tree"`
	Client     string   `json:"client"`
	Definition blob.Ref `json:"definition"`
	Hash       string   `json:"hash"`
	Lifetime   string   `json:"lifetime"`
	// Runs is how many runs of a keyed or transient file may be running at
	// once: no limit where it is none.
	Runs int `json:"runs,omitzero"`
}

// What a submit did at a location.
const (
	didStart   = "started"
	didRestart = "restarted"
	didChange  = "changed"
	didRecord  = "recorded"
	didRemove  = "removed"
	didProblem = "problem"
)

// submit takes a client's submit of a tree.
func (p *pass) submit(a *arrival) error {
	msg, base := a.msg.Submit, a.name[strings.LastIndexByte(a.name, '/')+1:]
	answered, err := p.answered(a)
	if err != nil {
		return err
	}
	if msg.Export && !answered {
		return p.export(a, base)
	}
	if answered {
		if msg.Remove {
			if err := p.forget(a, base); err != nil {
				return err
			}
		}
		return p.submitted(a, base)
	}
	if err := store.CheckLocation(msg.Prefix); err != nil {
		return p.refuseSubmit(a, base, err.Error())
	}
	entry, mark, err := p.readTree(msg.Prefix)
	var other otherCase
	if errors.As(err, &other) {
		return p.refuseSubmit(a, base, other.Error())
	}
	if err != nil {
		return err
	}
	if entry != nil && entry.names(a, base) {
		// The entry names a submit under this name. The one it was written
		// for was taken then, and is carried out however late it is now,
		// once the checks a submit is given pass again. Another under the
		// name is not that submit: a client chooses its messages' names.
		if entry.Message != submitHash(msg) {
			return p.refuseSubmit(a, base, fmt.Sprintf("the name %s is that of another submit of the tree %s: a submit is sent under a new name", base, msg.Prefix))
		}
		refused, err := p.checkTree(a, msg)
		if err != nil {
			return err
		}
		if refused != "" {
			return p.refuseSubmit(a, base, refused)
		}
		return p.carryTree(a, base, entry)
	}
	if !a.good(p.now) {
		return p.refuseSubmit(a, base, fmt.Sprintf("the message came too late: it was good until %s", a.until.Format("2006-01-02T15:04:05Z07:00")))
	}
	refused, err := p.checkTree(a, msg)
	if err != nil {
		return err
	}
	if refused != "" {
		return p.refuseSubmit(a, base, refused)
	}
	if entry != nil && entry.Submit > base {
		return p.refuseSubmit(a, base, fmt.Sprintf("a later submit of the tree %s was taken before this one", msg.Prefix))
	}
	why := stale(msg, entry)
	if a.job != "" {
		why = staleFor(msg, entry)
	}
	if why != "" {
		return p.refuseSubmit(a, base, why)
	}
	if entry != nil {
		// The submit the entry names is carried out first: worked out
		// against what it is still to do, this one would leave undone a
		// restart that one was to make.
		waiting, err := p.store.ReadPart(p.ctx, store.Message(p.ctl, entry.inbox(p.ctl), entry.Submit), 0, 1)
		if err != nil {
			return err
		}
		if waiting != nil {
			p.due(p.now.Add(time.Second))
			return nil
		}
	}
	fresh, err := p.plan(a, base, entry)
	if err != nil {
		return err
	}
	how := store.OnlyIfNew
	if entry != nil {
		how = store.OnlyIfUnchanged(mark)
	}
	at := store.Tree(p.ctl, msg.Prefix)
	data, err := p.c.ID.Write(at, p.now, noEnd, fresh, p.c.ID.Card)
	if err != nil {
		return err
	}
	written, err := p.store.Write(p.ctx, at, data, how)
	if err != nil || !written {
		// Another copy wrote the entry first: the next pass reads it.
		p.later()
		return err
	}
	return p.carryTree(a, base, fresh)
}

// stale says why a submit is refused for what the tree holds, if it is: the
// tree is not at the version the submit names, or the submit is from a
// directory and the tree was last submitted from none, so that the
// directory lacks what that submit changed.
func stale(msg *instance.Submit, before *treeEntry) string {
	version := ""
	if before != nil {
		version = before.Version
	}
	switch {
	case msg.Remove:
	case msg.From != "" && msg.From != version && version == "":
		return fmt.Sprintf("the tree %s has no files, and the submit was made from version %s", msg.Prefix, msg.From)
	case msg.From != "" && msg.From != version:
		return fmt.Sprintf("the tree %s is at version %s, and the submit was made from version %s: read the tree's files again", msg.Prefix, version, msg.From)
	case before != nil && before.Loose && msg.Directory != "" && msg.Directory != before.Synced:
		return fmt.Sprintf("the tree %s was submitted from no directory, so %s lacks what that submit changed: run corbie run export %s %s first", msg.Prefix, msg.Directory, msg.Prefix, msg.Directory)
	}
	return ""
}

// staleFor says why a tree a job submits is refused for what the tree
// holds: it was built from one version, or from a prefix with no tree, and
// the tree is no longer so.
func staleFor(msg *instance.Submit, before *treeEntry) string {
	version := ""
	if before != nil {
		version = before.Version
	}
	switch {
	case msg.From == version:
		return ""
	case version == "":
		return fmt.Sprintf("the tree %s has no files, and the submit was built from version %s: export the tree again", msg.Prefix, msg.From)
	case msg.From == "":
		return fmt.Sprintf("the tree %s is at version %s, and the submit was built from a prefix with no tree: export the tree again", msg.Prefix, version)
	}
	return fmt.Sprintf("the tree %s is at version %s, and the submit was built from version %s: export the tree again", msg.Prefix, version, msg.From)
}

// export answers a client that asks for its tree's files: the receipt
// names each file, copied beside it, and the tree's entry names the
// directory they are written into.
func (p *pass) export(a *arrival, base string) error {
	msg := a.msg.Submit
	done := func(r *instance.Receipt) error {
		if err := p.answerSubmit(a, r); err != nil {
			return err
		}
		return p.submitted(a, base)
	}
	if err := store.CheckLocation(msg.Prefix); err != nil {
		return done(&instance.Receipt{Refused: err.Error()})
	}
	if len(msg.Files)+len(msg.Problems)+len(msg.Source) > 0 || msg.Remove {
		return done(&instance.Receipt{Refused: fmt.Sprintf("an export of the tree %s names no file", msg.Prefix)})
	}
	entry, mark, err := p.readTree(msg.Prefix)
	var other otherCase
	if errors.As(err, &other) {
		return done(&instance.Receipt{Refused: other.Error()})
	}
	if err != nil {
		return err
	}
	switch {
	case entry == nil && a.job != "":
		// A job builds a tree where none is: it is given no file and an
		// empty version, once the client may submit there.
		refused, err := p.refusePrefix(a.sender, msg.Prefix)
		if err != nil {
			return err
		}
		if refused != "" {
			return done(&instance.Receipt{Refused: refused})
		}
		return done(&instance.Receipt{Taken: true, Tree: &instance.Submitted{}})
	case entry == nil:
		return done(&instance.Receipt{Refused: fmt.Sprintf("no tree is recorded at %s", msg.Prefix)})
	case entry.Client != a.sender:
		return done(&instance.Receipt{Refused: fmt.Sprintf("the tree %s belongs to the client %s", msg.Prefix, entry.Client)})
	}
	// A submit still being carried out is done first: the entry is its.
	waiting, err := p.store.ReadPart(p.ctx, store.Message(p.ctl, entry.inbox(p.ctl), entry.Submit), 0, 1)
	if err != nil {
		return err
	}
	if waiting != nil {
		p.due(p.now.Add(time.Second))
		return nil
	}
	// A client's files are copied beside its receipt, and a job's into the
	// record of its run.
	beside := store.ReceiptBlobs(p.ctl, a.sender, base)
	if a.job != "" {
		beside = store.Blobs(p.ctl, a.job)
	}
	paths := sortedKeys(entry.Source)
	files := make([]blob.Ref, len(paths))
	err = p.each(len(paths), func(i int) (err error) {
		files[i], err = blob.Copy(p.ctx, p.store, entry.Source[paths[i]].File, p.ctl, beside)
		return err
	})
	if err != nil {
		return err
	}
	given := &instance.Submitted{Version: entry.Version, Files: map[string]blob.Ref{}, File: entry.File}
	for i, name := range paths {
		given.Files[name] = files[i]
	}
	if msg.Directory != "" && msg.Directory != entry.Synced {
		entry.Synced = msg.Directory
		at := store.Tree(p.ctl, msg.Prefix)
		data, err := p.c.ID.Write(at, p.now, noEnd, entry, p.c.ID.Card)
		if err != nil {
			return err
		}
		written, err := p.store.Write(p.ctx, at, data, store.OnlyIfUnchanged(mark))
		if err != nil || !written {
			p.later()
			return err
		}
	}
	return done(&instance.Receipt{Taken: true, Tree: given})
}

// submitHash is the SHA-256 of what a submit's message says.
func submitHash(msg *instance.Submit) string {
	data, _ := json.Marshal(msg, json.Deterministic(true))
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// checkTree says why a submit is refused, if it is: a prefix the client
// may not submit at, a location not in the tree or below another's, a file
// or a blob it names that is not among the submit's uploads.
func (p *pass) checkTree(a *arrival, msg *instance.Submit) (string, error) {
	refused, err := p.refusePrefix(a.sender, msg.Prefix)
	if err != nil || refused != "" {
		return refused, err
	}
	if msg.Remove && len(msg.Files)+len(msg.Problems) > 0 {
		return fmt.Sprintf("a removal of the tree %s names no file", msg.Prefix), nil
	}
	if msg.Remove {
		if _, refused, err := p.setUnder(msg.Prefix); err != nil || refused != "" {
			return refused, err
		}
	}
	locations := append(sortedKeys(msg.Files), msg.Problems...)
	slices.Sort(locations)
	given := map[string]bool{}
	for _, location := range locations {
		given[location] = true
	}
	for _, location := range locations {
		if err := store.CheckLocation(location); err != nil {
			return err.Error(), nil
		}
		if location != msg.Prefix && !strings.HasPrefix(location, msg.Prefix+"/") {
			return fmt.Sprintf("the location %s is not in the tree %s", location, msg.Prefix), nil
		}
		// A location has nothing below it. Two files with problems record
		// nothing, and are no pair.
		for above := path.Dir(location); above != "/" && above != "."; above = path.Dir(above) {
			_, file := msg.Files[location]
			_, aboveFile := msg.Files[above]
			if given[above] && (file || aboveFile) {
				return fmt.Sprintf("the location %s is below %s, and a location has nothing below it", location, above), nil
			}
		}
	}
	uploads := p.uploads(a)
	for _, name := range sortedKeys(msg.Source) {
		if !fs.ValidPath(name) || name == "." || strings.Contains(name, `\`) {
			return fmt.Sprintf("%q is not the path of a file in the tree %s", name, msg.Prefix), nil
		}
		if path.Dir(msg.Source[name].File.At) != uploads {
			return fmt.Sprintf("the file %s is not among the submit's uploads", name), nil
		}
	}
	if msg.Remove && len(msg.Source) > 0 {
		return fmt.Sprintf("a removal of the tree %s names no file", msg.Prefix), nil
	}
	for _, location := range sortedKeys(msg.Files) {
		def := msg.Files[location].Definition
		if path.Dir(def.At) != uploads {
			return fmt.Sprintf("the file at %s is not among the submit's uploads", location), nil
		}
		named, err := blob.Named(p.ctx, p.store, def)
		if blob.Unusable(err) {
			continue // a file that does not read is a problem of its own
		}
		if err != nil {
			return "", err
		}
		for _, ref := range named {
			if path.Dir(ref.At) != uploads {
				return fmt.Sprintf("the file at %s names a blob that is not among the submit's uploads", location), nil
			}
		}
	}
	return "", nil
}

// refusePrefix says why a client may not submit a tree at a prefix, if it
// may not: the client is not trusted, the prefix is /, the client's
// ceiling's at: entries do not match it, a tree is above it or below it, or
// the tree there is another client's. The owner, whose sender is the
// controller, is refused only / and a prefix above or below a tree.
func (p *pass) refusePrefix(sender, prefix string) (string, error) {
	owner := sender == p.ctl
	if !owner {
		client, err := p.trusted(sender)
		if err != nil {
			return "", err
		}
		if !client.Trusted() {
			return fmt.Sprintf("the client %s is not trusted", sender), nil
		}
		if r := (&permission.Set{Layers: []permission.Layer{ceilingOf(client)}}).Check(permission.At, prefix); r != nil && prefix != "/" {
			return r.Error(), nil
		}
	}
	if prefix == "/" {
		return "/ is never a tree: it is where secrets and values every tree uses are set", nil
	}
	// No tree is above it, and none below.
	for _, above := range store.Above(prefix)[1:] {
		if above == "/" {
			break
		}
		_, mark, err := p.store.Read(p.ctx, store.Tree(p.ctl, above))
		if err != nil {
			return "", err
		}
		if mark != store.None {
			return fmt.Sprintf("%s is inside the tree %s, and trees do not nest", prefix, above), nil
		}
	}
	below, err := store.Names(p.store.List(p.ctx, strings.TrimSuffix(store.LocationDir(p.ctl, prefix), "/+")))
	if err != nil {
		return "", err
	}
	for _, name := range below {
		if location, entry, ok := store.ParseLocation(p.ctl, name); ok && entry == "tree" && location != prefix {
			return fmt.Sprintf("the tree %s is inside %s, and trees do not nest", location, prefix), nil
		}
	}
	entry, _, err := p.readTree(prefix)
	var other otherCase
	if errors.As(err, &other) {
		return other.Error(), nil
	}
	if err != nil {
		return "", err
	}
	if entry != nil && entry.Client != sender && !owner {
		return fmt.Sprintf("the tree %s belongs to the client %s", prefix, entry.Client), nil
	}
	return "", nil
}

// plan works out what a submit does, from the tree's entry before it.
func (p *pass) plan(a *arrival, base string, before *treeEntry) (*treeEntry, error) {
	msg := a.msg.Submit
	entry := &treeEntry{Client: a.sender, Directory: msg.Directory, Files: map[string]treeFile{}, Submit: base, Message: submitHash(msg), File: msg.File}
	if a.job != "" {
		entry.Inbox = p.ctl
	}
	if a.kind == identity.Controller {
		// The owner's removal cancels the runs of the tree's client.
		entry.Owner, entry.Client = true, ""
		if before != nil {
			entry.Client = before.Client
		}
	}
	old := map[string]treeFile{}
	if before != nil {
		old = before.Files
		if before.Directory != msg.Directory && !msg.Remove {
			entry.Changes.Before = before.Directory
		}
	}
	// A file whose contents the tree holds already keeps its blob. Any other
	// is copied from the uploads under its own name.
	hashes := map[string]string{}
	for name, file := range msg.Source {
		hashes[name] = file.Hash
		if before != nil && before.Source[name].Hash == file.Hash {
			file = before.Source[name]
		} else {
			file.File.At = store.SourceBlob(p.ctl, msg.Prefix, path.Base(file.File.At))
		}
		if entry.Source == nil {
			entry.Source = map[string]instance.SourceFile{}
		}
		entry.Source[name] = file
	}
	if len(hashes) > 0 {
		entry.Version = instance.TreeVersion(hashes)
	}
	// A submit that names no directory leaves every directory without what
	// it changed, where the tree keeps files. One from a directory leaves
	// that directory with the tree's files.
	entry.Loose, entry.Synced = msg.Directory == "" && entry.Version != "", msg.Directory
	d := &entry.Changes
	for _, location := range sortedKeys(msg.Files) {
		file := msg.Files[location]
		def, err := machine.Load(p.ctx, p.store, file.Definition)
		if err != nil && !errors.Is(err, machine.ErrDefinition) {
			return nil, err
		}
		if err != nil {
			d.Done = append(d.Done, instance.Recorded{Location: location, What: didProblem})
			if kept, ok := old[location]; ok {
				entry.Files[location] = kept
			}
			continue
		}
		lifetime := def.Lifetime
		if lifetime == "" {
			lifetime = machine.LifetimeTransient
		}
		entry.Files[location] = treeFile{Hash: file.Hash, Lifetime: lifetime, Runs: def.Runs}
		// Every file is recorded, so its location has the lines it is
		// written at; one whose machine is the same is not changed.
		d.Copy = append(d.Copy, location)
		was, recorded := old[location]
		changed := !recorded || was.Hash != file.Hash || was.Lifetime != lifetime
		// A file whose lifetime changed is one removed and one new.
		restart := recorded && (was.Lifetime != lifetime || changed && (def.Update == machine.UpdateRestart || lifetime == machine.LifetimeSingleton))
		done := instance.Recorded{Location: location, Lifetime: lifetime, What: didRecord}
		if recorded && changed {
			done.What = didChange
		}
		if restart {
			d.Cancel = append(d.Cancel, location)
		}
		if restart && lifetime == machine.LifetimeSingleton {
			done.What = didRestart
		}
		if lifetime == machine.LifetimeSingleton {
			running, err := p.holds(location)
			if err != nil {
				return nil, err
			}
			// A changed singleton with no run running is started, not
			// started again.
			if !restart && !running || restart && !running && was.Lifetime == lifetime {
				done.What = didStart
			}
			if restart || !running {
				done.Run = store.RootInstance(a.sender, a.sent, base+"\x00"+location)
			}
		}
		d.Done = append(d.Done, done)
		missing, err := secret.Missing(p.ctx, p.store, p.c.ID, location, file.Secrets, file.Values)
		if err != nil {
			return nil, err
		}
		for _, name := range missing {
			d.Missing = append(d.Missing, name+" for "+location)
		}
		for _, entry := range def.Read {
			t, err := p.trusted(strings.TrimPrefix(entry, "client:"))
			if err != nil {
				return nil, err
			}
			if !t.Trusted() || t.Card.Kind != identity.Client {
				d.Untrusted = append(d.Untrusted, entry+" for "+location)
			}
		}
	}
	for _, location := range msg.Problems {
		d.Done = append(d.Done, instance.Recorded{Location: location, What: didProblem})
		if kept, ok := old[location]; ok {
			entry.Files[location] = kept
		}
	}
	for _, location := range sortedKeys(old) {
		if _, kept := entry.Files[location]; kept {
			continue
		}
		if _, given := msg.Files[location]; given {
			continue
		}
		d.Done = append(d.Done, instance.Recorded{Location: location, Lifetime: old[location].Lifetime, What: didRemove})
		d.Cancel = append(d.Cancel, location)
		d.Remove = append(d.Remove, location)
	}
	slices.SortFunc(d.Done, func(x, y instance.Recorded) int { return strings.Compare(x.Location, y.Location) })
	if msg.Remove {
		// The removal was refused already where one was set at a location
		// of another case.
		var err error
		if d.Unset, _, err = p.setUnder(msg.Prefix); err != nil {
			return nil, err
		}
	}
	return entry, nil
}

// setUnder gives the names in the store of the secrets and values set at a
// prefix or under it. On a file system that ignores case, /Work and /work
// are one directory: it says why a removal is refused where one of them was
// set at a location of another case, as a remove of that one is.
func (p *pass) setUnder(prefix string) (names []string, refused string, err error) {
	under, err := store.Names(p.store.List(p.ctx, strings.TrimSuffix(store.LocationDir(p.ctl, prefix), "/+")))
	if err != nil {
		return nil, "", err
	}
	for _, name := range under {
		if _, _, ok := settingAt(p.ctl, name); ok {
			names = append(names, name)
		}
	}
	others := make([]string, len(names))
	err = p.each(len(names), func(i int) error {
		data, _, err := p.store.Read(p.ctx, names[i])
		if v, bad := identity.Parse(data); err == nil && data != nil && bad == nil && v.At != names[i] && strings.EqualFold(v.At, names[i]) {
			others[i] = v.At
		}
		return err
	})
	if err != nil {
		return nil, "", err
	}
	for i, other := range others {
		if other != "" {
			what, at, _ := settingAt(p.ctl, names[i])
			_, set, _ := settingAt(p.ctl, other)
			return nil, fmt.Sprintf("the %s is set at %s, which this store keeps in the same file as %s because its file system ignores case", what, set, at), nil
		}
	}
	return names, "", nil
}

// settingAt reads the name in the store of a secret or a value set at a
// location, as a receipt gives it: "secret NAME" or "value NAME", and the
// location.
func settingAt(ctl, name string) (what, at string, ok bool) {
	at, entry, ok := store.ParseLocation(ctl, name)
	if !ok {
		return "", "", false
	}
	for kind, word := range map[string]string{"secrets/": "secret ", "values/": "value "} {
		if found, is := strings.CutPrefix(entry, kind); is && !strings.Contains(found, "/") {
			return word + found, at, true
		}
	}
	return "", "", false
}

// holds says whether a location's singleton has a run: its key's file names
// one that is running, or whose start is waiting.
func (p *pass) holds(location string) (bool, error) {
	file, _, err := instance.ReadKey(p.ctx, p.store, p.c.ID.Card, p.c.ID, store.Key(p.ctl, location, ""), "")
	if err != nil && !isAltered(err) || file == nil {
		return false, err
	}
	has, _, err := p.live(file)
	return has, err
}

// carryTree does what a submit's entry says it does.
func (p *pass) carryTree(a *arrival, base string, entry *treeEntry) error {
	msg, d := a.msg.Submit, &entry.Changes
	if err := p.keepSource(msg, entry); err != nil {
		return err
	}
	err := p.each(len(d.Copy), func(i int) error {
		return p.record(msg.Prefix, entry.Client, d.Copy[i], msg.Files[d.Copy[i]], entry.Files[d.Copy[i]])
	})
	if err != nil {
		return err
	}
	starts := map[string]bool{}
	for _, done := range d.Done {
		if done.Run != "" {
			starts[done.Run] = true
		}
	}
	running, err := p.cancelAt(entry.Client, base, d.Cancel, starts)
	if err != nil {
		return err
	}
	var cancelled []string
	for _, runs := range running {
		cancelled = append(cancelled, runs...)
	}
	slices.Sort(cancelled)
	for _, done := range d.Done {
		if done.Run != "" {
			if err := p.startSingleton(entry.Client, a.msg.Principal, base, done, running[done.Location]); err != nil {
				return err
			}
		}
	}
	for _, location := range d.Remove {
		if err := p.removeLocation(location); err != nil {
			return err
		}
	}
	err = p.each(len(d.Unset), func(i int) error {
		_, err := p.store.Delete(p.ctx, d.Unset[i], store.Overwrite)
		return err
	})
	if err != nil {
		return err
	}
	receipt := &instance.Receipt{Taken: true, Tree: &instance.Submitted{Locations: d.Done, Cancelled: cancelled, Before: d.Before, Missing: d.Missing, Untrusted: d.Untrusted, Version: entry.Version}}
	for _, name := range d.Unset {
		what, at, _ := settingAt(p.ctl, name)
		receipt.Tree.Removed = append(receipt.Tree.Removed, what+" at "+at)
	}
	if !msg.Remove {
		if err := p.answerSubmit(a, receipt); err != nil {
			return err
		}
		return p.submitted(a, base)
	}
	if a.kind != identity.Controller {
		to, err := p.trusted(a.sender)
		if err != nil || to == nil {
			return err
		}
		if _, err := p.write(store.Receipt(p.ctl, a.sender, base), p.now.Add(instance.ReceiptLife), receipt, to.Card, p.c.ID.Card); err != nil {
			return err
		}
	}
	if err := p.forget(a, base); err != nil {
		return err
	}
	return p.submitted(a, base)
}

// keepSource copies each file of a submit that the tree does not hold to the
// tree's prefix, and removes the files the tree no longer names. A file
// copied before is there already: its upload may have gone.
func (p *pass) keepSource(msg *instance.Submit, entry *treeEntry) error {
	dir := store.Source(p.ctl, msg.Prefix)
	keep := map[string]bool{}
	var fresh []string
	for _, name := range sortedKeys(entry.Source) {
		at := entry.Source[name].File.At
		keep[at] = true
		if given, ok := msg.Source[name]; ok && path.Base(given.File.At) == path.Base(at) {
			fresh = append(fresh, name)
		}
	}
	err := p.each(len(fresh), func(i int) error {
		there, err := p.store.ReadPart(p.ctx, entry.Source[fresh[i]].File.At, 0, 1)
		if err != nil || there != nil {
			return err
		}
		_, err = blob.Copy(p.ctx, p.store, msg.Source[fresh[i]].File, p.ctl, dir)
		return err
	})
	if err != nil {
		return err
	}
	return p.deleteAll(dir, func(name string) bool { return !keep[name] })
}

// forget deletes the entry of a tree once the receipt of its removal says
// the removal was taken, and only the entry written for that removal. The
// owner's removal has no receipt.
func (p *pass) forget(a *arrival, base string) error {
	msg := a.msg.Submit
	if a.kind != identity.Controller {
		receipt, err := p.ownReceipt(store.Receipt(p.ctl, a.sender, base))
		if err != nil || receipt == nil || !receipt.Taken {
			return err
		}
	}
	entry, mark, err := p.readTree(msg.Prefix)
	if errors.As(err, new(otherCase)) {
		return nil
	}
	if err != nil || entry == nil || !entry.names(a, base) || entry.Message != submitHash(msg) {
		return err
	}
	_, err = p.store.Delete(p.ctx, store.Tree(p.ctl, msg.Prefix), store.OnlyIfUnchanged(mark))
	return err
}

// record copies a file a submit uploaded to its location, writes the
// location's entry, and removes the blobs the location no longer names.
func (p *pass) record(tree, client, location string, file instance.SubmitFile, kept treeFile) error {
	// A carry-out done again finds this upload recorded already.
	recorded, err := p.readLocated(location)
	if err != nil && !isAltered(err) {
		return err
	}
	def := blob.Ref{}
	if recorded != nil && path.Base(recorded.Definition.At) == path.Base(file.Definition.At) {
		def = recorded.Definition
	} else {
		if def, err = blob.CopyWhole(p.ctx, p.store, file.Definition, p.ctl, store.LocationBlobs(p.ctl, location)); err != nil {
			if blob.Unusable(err) {
				return nil // an upload that cannot be read leaves the location as it was
			}
			return err
		}
		at := store.LocationFile(p.ctl, location)
		data, err := p.c.ID.Write(at, p.now, noEnd, located{Tree: tree, Client: client, Definition: def, Hash: file.Hash, Lifetime: kept.Lifetime, Runs: kept.Runs}, p.c.ID.Card)
		if err != nil {
			return err
		}
		if _, err := p.store.Write(p.ctx, at, data, store.Overwrite); err != nil {
			return err
		}
	}
	named, err := blob.Named(p.ctx, p.store, def)
	if err != nil {
		return err
	}
	keep := map[string]bool{def.At: true}
	for _, ref := range named {
		keep[ref.At] = true
	}
	return p.deleteAll(store.LocationBlobs(p.ctl, location), func(name string) bool { return !keep[name] })
}

// deleteAll deletes the names under a path that gone says are to go.
func (p *pass) deleteAll(under string, gone func(name string) bool) error {
	names, err := store.Names(p.store.List(p.ctx, under))
	if err != nil {
		return err
	}
	names = slices.DeleteFunc(names, func(name string) bool { return !gone(name) })
	return p.each(len(names), func(i int) error {
		_, err := p.store.Delete(p.ctx, names[i], store.Overwrite)
		return err
	})
}

// cancelAt cancels every root run at the locations given, of the runs of the
// tree's client, but for those the submit starts. It gives the runs by their
// locations.
func (p *pass) cancelAt(client, base string, locations []string, starts map[string]bool) (map[string][]string, error) {
	if len(locations) == 0 {
		return nil, nil
	}
	names, err := store.Names(p.store.List(p.ctx, store.Running(p.ctl)+"/"+client))
	if err != nil {
		return nil, err
	}
	heads := make([]*instance.Head, len(names))
	err = p.each(len(names), func(i int) error {
		head, _, err := instance.ReadHead(p.ctx, p.store, p.c.ID.Card, store.InstanceOf(p.ctl, names[i]))
		if isAltered(err) {
			return nil
		}
		heads[i] = head
		return err
	})
	if err != nil {
		return nil, err
	}
	cancelled := map[string][]string{}
	for _, head := range heads {
		if head == nil || head.Status != instance.Running || head.Parent != "" || starts[head.Name] || !slices.Contains(locations, head.Location) {
			continue
		}
		msg := &instance.Message{Kind: instance.KindCancel, Instance: head.Name}
		if _, err := p.send(store.Message(p.ctl, p.ctl, store.JobMessage(head.Name, base+".cancel")), noEnd, msg, p.c.ID.Card); err != nil {
			return nil, err
		}
		cancelled[head.Location] = append(cancelled[head.Location], head.Name)
	}
	for _, runs := range cancelled {
		slices.Sort(runs)
	}
	return cancelled, nil
}

// replacing says whether a singleton started again still waits: while a
// run it replaces is running, read by its head, and once those have ended,
// while any other run of the tree's client is running at the location.
func (p *pass) replacing(client, location, self string, replaces []string) (bool, error) {
	running := make([]bool, len(replaces))
	err := p.each(len(replaces), func(i int) error {
		head, _, err := instance.ReadHead(p.ctx, p.store, p.c.ID.Card, replaces[i])
		if isAltered(err) {
			return nil
		}
		running[i] = head != nil && head.Status == instance.Running
		return err
	})
	if err != nil || slices.Contains(running, true) {
		return true, err
	}
	return p.runningAt(client, location, self)
}

// runningAt says whether a run of a client's other than one named is
// running at a location, a child included.
func (p *pass) runningAt(client, location, other string) (bool, error) {
	names, err := store.Names(p.store.List(p.ctx, store.Running(p.ctl)+"/"+client))
	if err != nil {
		return false, err
	}
	heads := make([]*instance.Head, len(names))
	err = p.each(len(names), func(i int) error {
		head, _, err := instance.ReadHead(p.ctx, p.store, p.c.ID.Card, store.InstanceOf(p.ctl, names[i]))
		if isAltered(err) {
			return nil
		}
		heads[i] = head
		return err
	})
	if err != nil {
		return false, err
	}
	for _, head := range heads {
		if head != nil && head.Status == instance.Running && head.Location == location && head.Name != other {
			return true, nil
		}
	}
	return false, nil
}

// startSingleton starts a location's singleton: its start, which waits for
// the runs it replaces to end, and then its key's file, which names it. The
// runs it replaces are those running at the location, which the submit has
// cancelled; with none, those replaced gives. A start still waiting is
// never the one replaced: it waits itself, and is left once the key's file
// names this one.
func (p *pass) startSingleton(client, principal, base string, done instance.Recorded, running []string) error {
	at := store.Key(p.ctl, done.Location, "")
	name := store.Message(p.ctl, p.ctl, store.JobMessage(done.Run, base+".start"))
	for {
		file, mark, err := instance.ReadKey(p.ctx, p.store, p.c.ID.Card, p.c.ID, at, "")
		if err != nil && !isAltered(err) {
			return err
		}
		if file != nil && file.Run == done.Run {
			return nil
		}
		replaces := running
		if len(replaces) == 0 && file != nil {
			if replaces, err = p.replaced(file); err != nil {
				return err
			}
		}
		// The start is written only-if-new: one written before stands, with
		// its seed.
		seed := make([]byte, 32)
		rand.Read(seed)
		msg := &instance.Message{Kind: instance.KindStart, Instance: done.Run, Cause: &instance.Cause{Client: client, Message: base, Principal: principal},
			Start: &instance.Start{Location: done.Location, Replaces: replaces, Seed: seed}}
		if _, err := p.send(name, noEnd, msg, p.c.ID.Card); err != nil {
			return err
		}
		how := store.OnlyIfNew
		if mark != store.None {
			how = store.OnlyIfUnchanged(mark)
		}
		data, err := p.c.ID.Write(at, p.now, noEnd, instance.KeyFile{Run: done.Run, Start: name}, p.c.ID.Card)
		if err != nil {
			return err
		}
		if written, err := p.store.Write(p.ctx, at, data, how); err != nil || written {
			return err
		}
		// The file changed under the write: read it again.
	}
}

// replaced gives the runs a singleton's start replaces when none is running
// at its location: the run its key's file names, if that run has the key.
// While that run's start is still waiting, the runs that start replaces
// come after it.
func (p *pass) replaced(file *instance.KeyFile) ([]string, error) {
	step, err := instance.Current(p.ctx, p.store, p.c.ID.Card, p.c.ID, file.Run)
	if err != nil && !isAltered(err) {
		return nil, err
	}
	if step != nil {
		if step.State.Status != instance.Running {
			return nil, nil
		}
		return []string{file.Run}, nil
	}
	data, mark, err := p.store.Read(p.ctx, file.Start)
	if err != nil || mark == store.None {
		return nil, err
	}
	var msg instance.Message
	if _, err := identity.Read(data, file.Start, p.c.ID.Card, p.c.ID, &msg); err != nil {
		if isAltered(err) {
			return nil, nil
		}
		return nil, err
	}
	return append([]string{file.Run}, msg.Start.Replaces...), nil
}

// removeLocation removes what is recorded at a location whose file has
// gone: its entry, and then its blobs.
func (p *pass) removeLocation(location string) error {
	if _, err := p.store.Delete(p.ctx, store.LocationFile(p.ctl, location), store.Overwrite); err != nil {
		return err
	}
	return p.deleteAll(store.LocationBlobs(p.ctl, location), func(string) bool { return true })
}

// refuseSubmit answers a submit that is refused.
func (p *pass) refuseSubmit(a *arrival, base, why string) error {
	if err := p.answerSubmit(a, &instance.Receipt{Refused: why}); err != nil {
		return err
	}
	return p.submitted(a, base)
}

// submitted deletes what a submit leaves: its uploads, and then the message.
// The files of a tree a job submitted are its record's, and stay.
func (p *pass) submitted(a *arrival, base string) error {
	if a.job == "" {
		if err := p.deleteAll(store.Uploaded(p.ctl, a.sender, base), func(string) bool { return true }); err != nil {
			return err
		}
	}
	_, err := p.store.Delete(p.ctx, a.name, store.Overwrite)
	p.later()
	return err
}

// readTree reads the entry of a tree at a prefix: nil where there is none.
func (p *pass) readTree(prefix string) (*treeEntry, store.Mark, error) {
	at := store.Tree(p.ctl, prefix)
	data, mark, err := p.store.Read(p.ctx, at)
	if err != nil || mark == store.None {
		return nil, mark, err
	}
	var entry treeEntry
	v, err := identity.Read(data, at, p.c.ID.Card, p.c.ID, &entry)
	if err != nil && v.At != at && strings.EqualFold(v.At, at) {
		other, _, _ := store.ParseLocation(p.ctl, v.At)
		return nil, mark, otherCase{tree: other, prefix: prefix}
	}
	if err != nil {
		return nil, mark, fmt.Errorf("the tree at %s: %w", prefix, err)
	}
	return &entry, mark, nil
}

// otherCase is the entry of a tree at a prefix of another case, read where
// a file system that ignores case keeps both in one file.
type otherCase struct{ tree, prefix string }

func (o otherCase) Error() string {
	return fmt.Sprintf("the tree %s is kept in the same file as %s, because this store's file system ignores case", o.tree, o.prefix)
}

// readLocated reads what is recorded at a location: nil where nothing is.
func (p *pass) readLocated(location string) (*located, error) {
	at := store.LocationFile(p.ctl, location)
	data, mark, err := p.store.Read(p.ctx, at)
	if err != nil || mark == store.None {
		return nil, err
	}
	var file located
	if _, err := identity.Read(data, at, p.c.ID.Card, p.c.ID, &file); err != nil {
		return nil, fmt.Errorf("the file at %s: %w", location, err)
	}
	return &file, nil
}

// located gives the start of a run at a location, from the file recorded
// there, which the run's first step copies into its record; with the
// directory last submitted at its tree and the values set at the location
// or above, read once here. A send to a key, or a call, starts a run as a
// client's start does, and keeps the depth, the sender and the call its
// message gives. A client's start of a location in another client's tree
// is a call. It gives nil where the start is refused, is a call, or waits
// for a later pass.
func (b *build) located(start *arrival) (*instance.Start, error) {
	p, s := b.p, *start.msg.Start
	sent, call := start.isSend(), isCall(&s)
	no := func(format string, args ...any) (*instance.Start, error) {
		switch {
		case sent:
			b.undeliver(start, fmt.Sprintf(format, args...))
		case call:
			b.noCall(start, fmt.Sprintf(format, args...))
		default:
			b.refuse(start, format, args...)
		}
		return nil, nil
	}
	if err := store.CheckLocation(s.Location); err != nil {
		return no("%v", err)
	}
	if !sent && (s.Key != "" || s.Run != "") {
		return no("a start of a location names no key")
	}
	file, err := p.readLocated(s.Location)
	if err != nil && !isAltered(err) {
		return nil, err
	}
	switch {
	case file == nil:
		return no("nothing is recorded at %s: a run starts at the location of a file in a tree", s.Location)
	case start.kind == identity.Client && file.Client != start.sender:
		return nil, b.callIn(start, file, &s)
	case store.InstanceClient(b.inst) != file.Client:
		return no("%s is in a tree of the client %s, and only that client starts a run there", s.Location, file.Client)
	case sent && s.Key != "" && file.Lifetime != machine.LifetimeKeyed:
		return no("%s is not keyed", s.Location)
	case sent && s.Key == "" && file.Lifetime != machine.LifetimeTransient:
		return no("%s is not transient", s.Location)
	case sent:
	case call && file.Lifetime != machine.LifetimeTransient:
		return no("%s is no longer transient: it is %s", s.Location, file.Lifetime)
	case call:
	case start.kind == identity.Client && file.Lifetime == machine.LifetimeSingleton:
		return no("the file at %s is a singleton: its run starts when its tree is submitted", s.Location)
	case start.kind == identity.Client && file.Lifetime == machine.LifetimeKeyed:
		return no("the file at %s is keyed: a run starts there when an event is sent to a key", s.Location)
	case start.kind == identity.Controller && file.Lifetime != machine.LifetimeSingleton:
		b.drop(start)
		return nil, nil
	}
	// A transient location at its limits: { runs } starts no run. Its runs
	// are counted by their key files, as a keyed location's are. A start
	// taken again finds the key file of its own ID, and is counted already.
	if file.Lifetime == machine.LifetimeTransient && file.Runs > 0 {
		files, err := store.Names(p.store.List(p.ctx, store.Keys(p.ctl, s.Location)))
		if err != nil {
			return nil, err
		}
		if len(files) >= file.Runs && !slices.Contains(files, store.Key(p.ctl, s.Location, b.inst)) {
			return no("%s is at its limit of %d runs", s.Location, file.Runs)
		}
	}
	// A singleton started again waits for every run it replaces to end,
	// children included, and so does everything waiting for it: until no
	// other run is running at its location.
	if len(s.Replaces) > 0 {
		running, err := p.replacing(file.Client, s.Location, b.inst, s.Replaces)
		if err != nil {
			return nil, err
		}
		if running {
			b.out.rest = nil
			p.due(p.now.Add(time.Second))
			return nil, nil
		}
	}
	if start.kind == identity.Client {
		input, why, err := b.clientInput(&s)
		if err != nil || why != "" {
			if why != "" {
				return no("%s", why)
			}
			return nil, err
		}
		s.Input = input
	}
	tree, _, err := p.readTree(file.Tree)
	if err != nil && !isAltered(err) {
		return nil, err
	}
	values, err := secret.Values(p.ctx, p.store, p.c.ID, s.Location)
	if err != nil {
		if !isAltered(err) {
			return nil, err
		}
		return no("the values set at %s or above cannot be read: %v", s.Location, err)
	}
	above := &instance.Above{Values: values}
	if (sent || call) && s.Above != nil {
		// A run a send or a call starts is a root: it takes from its sender
		// how far down it is and the call it answers, and nothing else.
		above.Depth = s.Above.Depth
		above.CallJob, above.CallReceipt = s.Above.CallJob, s.Above.CallReceipt
	}
	if tree != nil {
		above.Context = tree.Directory
	}
	s.Definition, s.Above, s.Tree = file.Definition, above, file.Tree
	b.st.Lifetime, b.fromLocation = file.Lifetime, true
	return &s, nil
}

// clientInput reads a client's input: the blob its start names in the
// record of the run it names. It gives why it cannot be read, if it cannot.
func (b *build) clientInput(s *instance.Start) (input any, why string, err error) {
	p, in := b.p, s.InputBlob
	if in.At != store.Blob(p.ctl, b.inst, path.Base(in.At)) {
		return nil, "a client's start names its input, written in the run's record", nil
	}
	data, err := blob.ReadAll(p.ctx, p.store, in, blob.StepLimit)
	if err != nil {
		if p.blobError(err) != nil {
			return nil, "", err
		}
		return nil, "the start's input cannot be read: " + err.Error(), nil
	}
	if err := identity.Decode(data, &input); err != nil {
		return nil, "the start's input is not JSON", nil
	}
	return input, "", nil
}
