# One delivery to an address

Six parts of the controller each worked out which run a message to an address goes to, and each named new runs, reported refusals and wrote key files its own way. One package, `controller/internal/delivery`, does this for every caller, with plain functions and structs and no Go interfaces:

| Name | What it does |
|---|---|
| `Facts.Read` | reads what each address needs, once and side by side |
| `Facts.Missing` | gives the addresses not read yet, and reads nothing |
| `Facts.Step` | gives an attempt at a step its view of the facts, which counts the runs it starts |
| `Decide` | answers a sending from that view, and reads and writes nothing |
| `Reserve` | writes the key's file of each run a step's answers start |
| `Carry` | writes the blobs, then the message, or tells the sender why it was not delivered |
| `Refuse` | tells the sender of a message no run takes why, and deletes the message |
| `Move` | reads, answers and writes an event moved on from a run that cannot take it, or refuses it |
| `Start` | writes a singleton's key's file, then its start, for a submit |
| `Hold` | gives the key's file a run's first step claims |
| `Take` | takes that file once the first step is worked out, before the step is written |
| `Free` | deletes a run's key's file as the run ends |

- A sending is an `Origin`, an address, and an event or the call job that asks. The origin is the sender, its step or message, the time, name and seed a new run takes, and the sender's depth.
- A client's origin is its message: the message's sent time and name, and a seed the controller's key derives from the two (`Identity.Secret`, an HMAC under a key derived from the private key by HKDF). The message delivered again starts the same run with the same seed, and the client cannot work the seed out, nor the tickets that follow from it. A client's call is a call job of the client's, with its input and timeout.
- `Decide` and `Move` check `limits: { runs }`, `receive:` and the size of the message as it is written, with its blob references moved into the receiving run's record, and give one wording for each reason. They are the one check of `receive:` for a send or a call: a running receiver is checked against the definition it started with, and a run about to start against its location's file. `Facts.Callable` gives a run's first step, for the tools it lists, the same check of a call. A run named by its ID that has no step yet has no definition to be checked against: the run checks an event sent to it by its ID as it takes it, with the same function, `Receiver.Refuses`, and tells the sender as it does for a run that has ended.
- A step records each answer in its `run.Ask`, so a carry-out done again writes the same files.
- The key's file is written first, then the blobs, then the message. No code outside `delivery` reads or writes a key's file, or names a run a delivery starts, and a step writes nothing for a delivery while it is worked out.
- `delivery` tells the sender of each send or call not delivered, one way for each kind of sender: a send action, and a send job whose event was written, by a note named `<message>.note`; a call job, and a send job before its event is written, by its failure named `<message>.failed`; a client by its receipt. An event a cancelled run kept under `defer:` has no message left, and the controller notes it in `delivery`'s wording.
- Besides the entry points and their types (`Env`, `Origin`, `Sending`, `Place`, `Target`, `Receiver`, `Facts`, `Sent`, `Singleton`, `Claim`), `delivery` exports only what the controller reads or writes for itself: `Location` and `ReadLocation`, `Facts.Client`, `Facts.Callable`, `SingletonRun`, `TooLarge`, and the wording of a refusal, `NothingAt`, `NotDelivered` and `AddressText`.

## Considered options

- An interface for each kind of sender and of address makes a new kind a new type. Corbie has three kinds of address and four kinds of sender, and a struct of a few fields says the same with less to learn.
- A deliverer built for one step has a short call for a run's send and one wide call for every other caller. Each other caller would set its own fields of one struct, a second way to do the same.
- A sending with a field for each kind of caller lets `Carry` choose how to report by the kind. Here the sending's job and its origin give how a refusal is reported, and `Refuse` reads the same from the message as it was written.

## Consequences

- A run's `send:` action, send job and call job, a client's send and call, a submit's start of a singleton, and an event moved on from a run that cannot take it, are its callers.
- A singleton's start is seeded from the SHA-256 of the submit's message, which only its sender and the controller read: the blobs it names have random keys. A restart replaces the run that has the key; any other start leaves it the key.
- No step records where a moved event goes, so `Move` reads, answers and writes in one call. It names a fresh run from the message's time and name and the run the event moves from: two copies of the controller name the same run, and it is never the run the event moves from.
- The controller checks a client's ceiling before it asks, as it checks a run's layers, and writes a refusal by it, with `denied`, in the receipt itself.
- `Decide` and `Move` measure a message with its blob references moved into the receiving run's record, as `Carry` and `Move` copy them. A reference to a blob that cannot be copied is written as it was, and its length can differ by a few bytes.
- A singleton's key's file holds the runs its start waits for, so `Start` done again, after a stop between the file and the start, writes the start with them.
- A key's file that names the run a send itself starts, which has not begun, is from the same send carried out before a stop: `Decide` starts that run again, so a client's send done again writes its start.
- A run that loses its key as it starts deletes the copy of its definition it made in its record.
- `Take` refuses a transient run at its location's `limits: { runs }`, its own file uncounted, so the limit is checked once more as such a run starts.
