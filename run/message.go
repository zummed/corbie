package run

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"maps"
	"slices"
	"time"

	"github.com/zummed/corbie/blob"
	"github.com/zummed/corbie/identity"
	"github.com/zummed/corbie/machine"
	"github.com/zummed/corbie/permission"
	"github.com/zummed/corbie/store"
)

// The kinds of message.
const (
	KindSubmit = "submit" // record a tree at a prefix
	KindStart  = "start"  // start a run
	KindCancel = "cancel" // cancel a run; to a runner, cancel a job
	KindEvent  = "event"  // send a run an event
	KindAnswer = "answer" // answer a ticket
	KindResult = "result" // a job's outcome: a script's from its runner, a child's from the controller
	KindEmit   = "emit"   // a value a job sent up that the machine wants
	KindJob    = "job"    // a job for a runner
	KindSend   = "send"   // an event sent to an address, with what starts a run for it if there is one
	KindNote   = "note"   // something to be written in a run's record
	KindSet    = "set"    // set, remove or list a client's secrets or values
)

// A Message is what one party leaves in another's inbox. Kind says which
// of the parts it carries.
type Message struct {
	Kind string `json:"kind"`
	// Run is the run the message is for.
	Run string `json:"run,omitzero"`
	// From is, in a message the controller sends itself, the run it
	// is sent on behalf of.
	From string `json:"from,omitzero"`
	// To is the address an event is sent to or a call starts a run at, and
	// Sender the run or client it is from. Only the controller writes
	// Sender.
	To     *machine.Address `json:"to,omitzero"`
	Sender *machine.Address `json:"sender,omitzero"`
	// Cause is, in a message the controller sends itself, what caused it:
	// the step that asked for it, or the client's message it carries on.
	Cause *Cause `json:"cause,omitzero"`
	// Principal is, in a client's message, the principal the client sends it
	// for. It is the client's claim.
	Principal string `json:"principal,omitzero"`

	Start  *Start         `json:"start,omitzero"`
	Submit *Submit        `json:"submit,omitzero"`
	Event  *machine.Event `json:"event,omitzero"`
	Answer *Answer        `json:"answer,omitzero"`
	Result *Result        `json:"result,omitzero"`
	Emit   *EmitNote      `json:"emit,omitzero"`
	Job    *Job           `json:"job,omitzero"`
	Note   string         `json:"note,omitzero"`
	Set    *Setting       `json:"set,omitzero"`
	// Cancel names, for a runner, the job that is cancelled.
	Cancel string `json:"cancel,omitzero"`
}

// Seal signs a message for its name and seals it to its one receiver.
func (m *Message) Seal(id *identity.Identity, name string, now, until time.Time, to identity.Card) ([]byte, error) {
	return id.Write(name, now, until, m, to)
}

// OpenMessage checks that a message in me's inbox was signed by from, the
// sender its name gives, and sealed to me, and opens it.
func OpenMessage(data []byte, name string, from identity.Card, me *identity.Identity) (*Message, identity.Value, error) {
	v, err := identity.Parse(data)
	if err != nil {
		return nil, v, err
	}
	if sender, _, ok := store.MessageOf(me.Name, name); !ok || sender != from.Name {
		return nil, v, identity.ErrAltered
	}
	if err := v.Check(from, name); err != nil {
		return nil, v, err
	}
	if !v.Sealed {
		return nil, v, identity.ErrNotForUs
	}
	var msg Message
	if err := v.Open(me, &msg); err != nil {
		return nil, v, err
	}
	return &msg, v, nil
}

// MessageLife is how long a message is good for when its sender says
// nothing.
const MessageLife = 5 * time.Minute

// MaxMessage is the largest a message may be, signed and sealed.
const MaxMessage = 256 << 10

// A Start starts a run. A client's start names a location, and its input
// is the blob InputBlob in the run's record; Definition and Input are
// written by the controller, from the file recorded there and that blob, or
// from the job that starts a child.
type Start struct {
	Definition blob.Ref          `json:"definition,omitzero"`
	Input      any               `json:"input,omitzero"`
	InputBlob  blob.Ref          `json:"input_blob,omitzero"`
	Labels     map[string]string `json:"labels,omitzero"`
	// Allow is the start's own list, which narrows the root and everything
	// below it.
	Allow *permission.Layer `json:"allow,omitzero"`
	// Timeout is how long the run may take, if the start says.
	Timeout machine.Duration `json:"timeout,omitzero"`
	// Seed is the secret the run's tickets and random numbers follow
	// from.
	Seed []byte `json:"seed"`
	// Above is set by the controller when it starts a child.
	Above *Above `json:"above,omitzero"`
	// Location is the location the run is started at: its machine is the
	// file recorded there.
	Location string `json:"location,omitzero"`
	// Key is, for an event sent to a key, the key of the run it starts.
	Key string `json:"key,omitzero"`
	// Tree is the prefix of the tree the location is in, for a child, which
	// runs at its parent's location.
	Tree string `json:"tree,omitzero"`
	// Replaces is, for a singleton a submit starts again, the runs it
	// replaces: the new run starts once every one has ended.
	Replaces []string `json:"replaces,omitzero"`
	// Run is the run an event sent to a key starts, where it names one: the
	// event's data is its input. What a client or a job starts is the
	// message's own run.
	Run string `json:"run,omitzero"`
}

// A Submit records a directory as a tree at a prefix. Files are its
// machines, by location, each uploaded with the message; Problems are the
// locations of files that could not be read, which keep what was recorded
// before. One with Remove removes the tree at the prefix, and the secrets
// and values set at or under it: it names no file.
type Submit struct {
	Prefix    string                `json:"prefix"`
	Directory string                `json:"directory,omitzero"`
	Files     map[string]SubmitFile `json:"files,omitzero"`
	Problems  []string              `json:"problems,omitzero"`
	Remove    bool                  `json:"remove,omitzero"`
	// Source is every file of the directory, by its path from it, among the
	// message's uploads.
	Source map[string]SourceFile `json:"source,omitzero"`
	// From is the version the tree must be at for the submit to be taken:
	// any, where it is empty.
	From string `json:"from,omitzero"`
	// Export marks a message that submits nothing and asks for the tree's
	// files.
	Export bool `json:"export,omitzero"`
	// Force marks a submit from a directory that replaces a tree last
	// changed from no directory, whatever the directory lacks of it.
	Force bool `json:"force,omitzero"`
	// File is, for a tree of one file, that file's path among the tree's
	// files: its machine is at the prefix.
	File string `json:"file,omitzero"`
	// Job is, for a submit or an export a run's step asked for, the job that
	// asked: the controller writes its result where it writes a client its
	// receipt. Only the controller writes it.
	Job string `json:"job,omitzero"`
}

// A SourceFile is one file of a tree: its contents, and their SHA-256.
type SourceFile struct {
	File blob.Ref `json:"file"`
	Hash string   `json:"hash"`
}

// TreeVersion is the version of a tree: the SHA-256 of its files' paths and
// of the hashes of their contents.
func TreeVersion(hashes map[string]string) string {
	sum := sha256.New()
	for _, name := range slices.Sorted(maps.Keys(hashes)) {
		sum.Write([]byte(name + "\x00" + hashes[name] + "\n"))
	}
	return hex.EncodeToString(sum.Sum(nil))
}

// A SubmitFile is one machine of a submit: its stored definition among the
// message's uploads, the hash of what it runs, and the names of the secrets
// and the values it uses.
type SubmitFile struct {
	Definition blob.Ref `json:"definition"`
	Hash       string   `json:"hash"`
	Secrets    []string `json:"secrets,omitzero"`
	Values     []string `json:"values,omitzero"`
}

// A Setting is a client's set, remove or list of the secrets or the plain
// values at the locations it may set them at. Of is secret or value, and Op
// set, remove or list. Value is what set sets.
type Setting struct {
	Of    string `json:"of"`
	Op    string `json:"op"`
	At    string `json:"at,omitzero"`
	Name  string `json:"name,omitzero"`
	Value string `json:"value,omitzero"`
}

// Hash is the SHA-256 of everything a Setting says, its value included: a
// receipt names by it the one setting it answered.
func (s Setting) Hash() string {
	data, _ := json.Marshal(s)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// What a Setting is of, and its operation.
const (
	OfSecret = "secret"
	OfValue  = "value"
	OpSet    = "set"
	OpRemove = "remove"
	OpList   = "list"
)

// An Answer answers a ticket: the ticket's value and the answer.
type Answer struct {
	Ticket string `json:"ticket"`
	Value  any    `json:"value,omitzero"`
}

// A Result is how a job ended.
type Result struct {
	Job     string `json:"job"` // the job, as its run's step named it
	Attempt int    `json:"attempt,omitzero"`
	// Status is done, or one of the ways a job fails.
	Status string         `json:"status"`
	Output any            `json:"output,omitzero"`
	Error  *machine.Error `json:"error,omitzero"`
	// Used lists the permissions a job used.
	Used []string `json:"used,omitzero"`
	// Final says a failure is not to be tried again.
	Final bool `json:"final,omitzero"`
}

// An EmitNote tells the controller of a value a job sent up that the
// machine wants to act on. Index is which value of that name it is from
// that job, counting from one.
type EmitNote struct {
	Job   string `json:"job"`
	Name  string `json:"name"`
	Index int    `json:"index"`
	Data  any    `json:"data,omitzero"`
}

// A Job is everything a runner needs to run a script: with the job and the
// store, and nothing else from the controller, the runner can run it.
type Job struct {
	Run string `json:"run"`
	// Machine is the name the definition of the job's run gives.
	Machine string `json:"machine"`
	Name    string `json:"name"` // the job's full name, its attempt included
	Attempt int    `json:"attempt"`
	// Number is the job's number in the run: the runner files its
	// emits under it.
	Number int `json:"number"`
	// Request names what asked: every attempt at the same job has the same.
	Request string `json:"request"`
	// Location is the location of the job's run, as the controller gives
	// it: the runner takes only the jobs of runs at or under its prefixes.
	Location string `json:"location,omitzero"`

	Script blob.Ref `json:"script"`
	// Path is the script's path as the definition names it, and none for
	// a stored script. Files are keyed the same way.
	Path  string              `json:"path,omitzero"`
	Files map[string]blob.Ref `json:"files,omitzero"`
	Input any                 `json:"input,omitzero"`

	// Layers are every layer of permissions that applies, each by name.
	Layers []permission.Layer `json:"layers"`
	// Secrets are the values of the secrets the job names.
	Secrets map[string]string `json:"secrets,omitzero"`

	Timeout machine.Duration `json:"timeout"`
	Memory  int64            `json:"memory,omitzero"`
	// Due is when the job's result is due.
	Due time.Time `json:"due"`
	// Wants names the emitted values the machine wants to hear about.
	Wants []string `json:"wants,omitzero"`
	// Readers are the cards of the clients what the job adds to the record
	// is sealed to, beside the controller: the client that owns the root's
	// tree, and those its root's file lists in read:.
	Readers []identity.Card `json:"readers"`
}
