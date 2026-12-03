# A client acts through one adapter

`client.Client` read and wrote the store, or sent to a gateway, and 29 of its functions chose between the two with `if c.remote != nil`. Now each operation of a `Client` calls its adapter:

| Name | What it is |
|---|---|
| `adapter` | the interface: a method for each operation the two do differently |
| `storeAdapter` | the store adapter: it reads and writes the controller's store with the client's key |
| `gatewayAdapter` | the gateway adapter: it sends each operation to a gateway, in `client/remote.go` |
| `Client.gateway` | the gateway adapter `Remote` sets |
| `Client.adapter()` | the gateway adapter where `Remote` set one, and the store adapter otherwise |

Each method is one operation, because the two differ in nearly every operation:

| Operations | Methods |
|---|---|
| who the client is | `who`, `as`, `newRun` |
| messages sent | `start`, `submit`, `removeTree`, `cancel`, `sendTo`, `reply`, `setting`, `export`, `receipt`, `notice` |
| runs read | `runAddress`, `list`, `watch`, `show`, `follow`, `record`, `tickets`, `fetch`, `files`, `outputWithBytes`, `definition`, `step`, `reads`, `latest`, `stateAt` |

- `Client` keeps what both do: the checks of a start's labels and list, of a listing's filter, of an address and of an exported tree, and the waits `Sent.Wait`, `Wait`, `Taken` and `Started`, which look again at each `notice`.
- The store adapter is the default, so a `Client` made by `New`, by `As` or as a struct literal acts through its store.
- Each adapter holds the `Client` it acts for and reads its fields when it acts: an application or a test may set `Store` or `ID` after `New`.
- The gateway adapter refuses an operation a gateway does not offer with the errors it gave before, and gives no state of a run: `reads` is false, and `latest` and `stateAt` give none.
- The store reads that the store adapter's operations share (`current`, `readable`, `heads`, `find` and the rest) stay methods of `Client`.

## Considered options

- One `send` for every message, with the gateway choosing its route by the message's kind. The store checks a start, a cancel and a send each its own way, and a start and a submit upload files first, so both adapters would switch on the kind again.
- The `Client` as an argument of each method. The gateway adapter would take it in every method and use it in three.
- Every store read moved onto the store adapter. Most of the package would move with no change in what it does.
