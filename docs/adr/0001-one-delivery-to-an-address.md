# One delivery to an address

Six parts of the controller each worked out which run a message to an address goes to, and each named new runs, reported refusals and wrote key files its own way. One package, `controller/internal/delivery`, does this for every caller, with plain functions and structs and no Go interfaces:

| Name | What it does |
|---|---|
| `Facts.Read` | reads what each address needs, once and side by side |
| `Decide` | answers an ask from those facts, and writes nothing |
| `Reserve` | writes the key's file of each run a step's answers start |
| `Carry` | writes the blobs, then the message, or tells the sender why it was not delivered |
| `Move` | reads, answers and writes an event moved on from a run that cannot take it |
| `Take`, `Free` | a run's claim of its key's file, and the file's deletion (to come) |

- An ask is an `Origin`, an address, and an event or the call job that asks. The origin is the sender, its step or message, the time, name and seed a new run takes, and the sender's depth.
- `Decide` checks `receive:`, `limits: { runs }` and the message's size, and gives one wording for each reason.
- A step records each answer in its `run.Ask`, so a carry-out done again writes the same files.
- The key's file is written first, then the blobs, then the message.

## Considered options

- An interface for each kind of sender and of address makes a new kind a new type. Corbie has three kinds of address and four kinds of sender, and a struct of a few fields says the same with less to learn.
- A deliverer built for one step has a short call for a run's send and one wide call for every other caller. Each other caller would set its own fields of one struct, a second way to do the same.
- An ask with a field for each kind of caller lets `Carry` choose how to report by the kind. Here the ask's job gives how a refusal is reported: a send action's is a note, and a send job or a call job fails under the name of its message with `.failed`.

## Consequences

- A run's `send:` action, send job and call job are its callers, and so is an event moved on from a run that cannot take it. A client's sends and starts and a singleton's start move onto the package one at a time, and keep their own code until then.
- No step records where a moved event goes, so `Move` reads, answers and writes in one call. It names a fresh run from the message's time and name and the run the event moves from: two copies of the controller name the same run, and it is never the run the event moves from.
- A run's send or call has its `receive:` checked twice while the receiving run keeps its own check for the other callers.
- `Decide` measures a message before its blobs are copied, so a message whose blob references grow as they are copied can pass the limit by a few bytes.
