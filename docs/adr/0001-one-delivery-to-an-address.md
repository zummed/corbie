# One delivery to an address

Six parts of the controller each worked out which run a message to an address goes to, and each named new runs, reported refusals and wrote key files its own way. One package, `controller/internal/delivery`, does this for every caller, with plain functions and structs and no Go interfaces:

| Name | What it does |
|---|---|
| `Facts.Read` | reads what each address needs, once and side by side |
| `Decide` | answers an ask from those facts, and writes nothing |
| `Reserve` | writes the key's file of each run a step's answers start |
| `Carry` | writes the blobs, then the message, or tells the sender why it was not delivered |
| `Start` | writes a singleton's key's file, then its start, for a submit |
| `Move` | reads, answers and writes an event moved on from a run that cannot take it |
| `Take` | takes a run's key's file once its first step is worked out, before the step is written |
| `Free` | deletes a run's key's file as the run ends, or as the start of a run that never began is refused |

- An ask is an `Origin`, an address, and an event or the call job that asks. The origin is the sender, its step or message, the time, name and seed a new run takes, and the sender's depth.
- A client's origin is its message: the message's sent time and name, and a seed the controller's key derives from the two (`Identity.Secret`). The message delivered again starts the same run with the same seed, and the client cannot work the seed out, nor the tickets that follow from it. A client's call is a call job of the client's, with its input and timeout.
- `Decide` checks `receive:`, `limits: { runs }` and the size of the message as `Carry` writes it, and gives one wording for each reason. It is the one check of `receive:`: the receiving run does not check again.
- A step records each answer in its `run.Ask`, so a carry-out done again writes the same files.
- The key's file is written first, then the blobs, then the message. No code outside `delivery` reads or writes a key's file, and a step writes nothing for a delivery while it is worked out.
- Besides the entry points and their types, `delivery` exports only what the controller writes or reads for itself: `Location` and `ReadLocation`, `TooLarge`, and the wording of a refusal, `NotDelivered`, `IsCall` and `AddressText`.

## Considered options

- An interface for each kind of sender and of address makes a new kind a new type. Corbie has three kinds of address and four kinds of sender, and a struct of a few fields says the same with less to learn.
- A deliverer built for one step has a short call for a run's send and one wide call for every other caller. Each other caller would set its own fields of one struct, a second way to do the same.
- An ask with a field for each kind of caller lets `Carry` choose how to report by the kind. Here the ask's job and its origin give how a refusal is reported: a send action's is a note, a send job or a call job fails under the name of its message with `.failed`, and a client's is its receipt.

## Consequences

- A run's `send:` action, send job and call job, a client's send and call, a submit's start of a singleton, and an event moved on from a run that cannot take it, are its callers.
- A singleton's start is seeded from the SHA-256 of the submit's message, which only its sender and the controller read: the blobs it names have random keys. A restart replaces the run that has the key; any other start leaves it the key.
- No step records where a moved event goes, so `Move` reads, answers and writes in one call. It names a fresh run from the message's time and name and the run the event moves from: two copies of the controller name the same run, and it is never the run the event moves from.
- The controller checks a client's ceiling before it asks, as it checks a run's layers, and writes a refusal by it, with `denied`, in the receipt itself.
- `Decide` measures a message with its blob references moved into the receiving run's record, as `Carry` copies them. A reference to a blob that cannot be copied is written as it was, and its length can differ by a few bytes.
- A singleton's key's file holds the runs its start waits for, so `Start` done again, after a stop between the file and the start, writes the start with them.
- `Take` refuses a transient run at its location's `limits: { runs }`, its own file uncounted, so the limit is checked once more as such a run starts.
