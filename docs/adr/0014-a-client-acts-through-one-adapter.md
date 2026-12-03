# A client acts through one adapter

`client.Client` read and wrote the store, or sent to a gateway, and 29 of its functions chose between the two with `if c.remote != nil`. Now a `Client` holds one adapter, which `New` or `Remote` sets, and each act calls it:

| Name | What it is |
|---|---|
| `adapter` | the interface: a method for each act the two do differently |
| `direct` | the adapter of a client that reads and writes the controller's store with its own key |
| `remote` | the adapter of a client that sends each act to a gateway, in `client/remote.go` |
| `Client.via` | the adapter a client holds |

The two differ in nearly every act, so the methods are the acts:

| Acts | Methods |
|---|---|
| who the client is | `who`, `as`, `newRun` |
| messages sent | `start`, `submit`, `removeTree`, `cancel`, `sendTo`, `reply`, `setting`, `export`, `receipt`, `notice` |
| runs read | `runAddress`, `list`, `watch`, `show`, `follow`, `record`, `tickets`, `fetch`, `files`, `outputWithBytes`, `definition`, `step` |

- `Client` keeps what both do: the checks of a start's labels and list, of a listing's filter, of an address and of an exported tree, and the waits `Sent.Wait`, `Wait`, `Taken` and `Started`, which look again at each `notice`.
- `Latest`, `StateAt` and `Reads` give nothing to a client with no identity, and a client that sends to a gateway has none.
- Each adapter holds the `Client` it acts for and reads its fields when it acts: an application or a test may set `Store` or `ID` after `New`.
- `remote` refuses an act a gateway does not offer, in the words it was refused with before.
- The store reads that `direct`'s acts share (`current`, `readable`, `heads`, `find` and the rest) stay methods of `Client`.

## Considered options

- One `send` for every message, with the gateway choosing its route by the message's kind. The store checks a start, a cancel and a send each its own way, and a start and a submit upload files first, so both adapters would switch on the kind again.
- A method for `Latest`, `StateAt` and `Reads`. The gateway would give nothing for each, which a client with no identity is given already.
- The `Client` as an argument of each method. The gateway would take it in every method and use it in three.
- Every store read moved onto `direct`. Most of the package would move with no change in what it does.
