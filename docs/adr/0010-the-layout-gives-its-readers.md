# The layout gives its readers

`store/layout.go` made every name Corbie writes, and read some of them back. The controller, the runner, housekeeping and `blob` split the rest by hand, and `grants` wrote each party's row of the table as its own path patterns. Now `layout.go` gives a reader beside each maker another package reads, and `grants` is written from the makers:

| Name | What it reads |
|---|---|
| `MessageOf` | the sender and the message of a name in an inbox |
| `MessageTime` | the time a message's name begins with |
| `UploadOf` | the message of an upload |
| `IsReceiptBlob` | whether a name is a receipt's blob |
| `ParseStamp` | the time `Stamp` wrote |

- `Uploads(ctl)` is the directory of every client's uploads, which housekeeping lists.
- No package outside `store` builds or splits a store name by hand.

## Considered options

- A type for each kind of name, parsed once. Most names are made in one place and read in one other, and a string with a reader beside its maker serves both.
