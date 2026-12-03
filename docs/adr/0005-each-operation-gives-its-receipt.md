# Each operation gives its receipt

A client's operation (start, submit, removal of a tree, cancel, send, reply, and each setting of a secret or a value) sends one message, and the controller answers it with a receipt. Each operation gave the message's name, and each caller waited for the receipt by that name, with the life it had sent the message with, and turned the receipt into text itself. A client that sends to a gateway is answered at once, so it kept each receipt under a made-up name until the wait asked for it. Now each operation gives a `Sent`:

| Name | What it gives |
|---|---|
| `Sent.Run` | the run the message names, where it names one: a start's new run, a cancel's, a reply's or a send's |
| `Sent.Wait` | the receipt of a message the controller took; a `*Refused` for one it refused; `ErrNotTaken` once no controller may take it |
| `Sent.Receipt` | the receipt as the store holds it now, or nil |
| `Refused` | the refused receipt, and the refusal in words, which `run.Receipt.Text` gives |
| `Client.Interval` | how long a wait looks again when the store reports no write; a second by default |

- A `Sent` holds the life the message was sent with, and the gateway's receipt for a client that sends to one.
- `run.Receipt.Text` is the one text of a refusal: the reason, and the layer and the fix of a permission, or the problems of a definition.
- `--json` prints a receipt for every operation. A start's and each of a cancel's at a location hold the run's `id`, as a gateway's answer to a start does (`client.RunReceipt`).
- Only the client reads a receipt by a message's name: a start's, by the run's name, for a cancel and for `run show`.

## Considered options

- Each operation waits, and gives the receipt. The controller's tests send a message, run one pass, and read the receipt, and a role's tests do the same with faults between passes; an operation that waits would never return there.
- A typed answer for each operation. Every operation's answer is a receipt, and each field of it is filled by the operations that need it.
- The UI calling the client's operations. The UI runs Corbie's commands and shows the command, so it reads what a command prints.
