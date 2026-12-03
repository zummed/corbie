# What a reader asks of an ask

A step's asks (`run.Ask`) are one flat struct of optional fields for fifteen kinds. The controller, the client and the UI each worked out from those fields where a send went, which run it reached, why it was not delivered and which asks start a job, and the UI copied the controller's name for a timer's wake. Now package `run` answers each of those questions once, and every reader calls it:

| Name | What it gives |
|---|---|
| `Ask.RunSentTo` | the run a send or a call was sent to or started |
| `Ask.Address` | where a send or a call was sent |
| `Ask.StartsJob` | whether the ask starts a job |
| `Ask.Why` | why an event was not delivered |
| `WakeTimer`, `TimerOf` | the wake of a timer, and the timer it is for |

- `run.Ask`'s comment lists the fields each kind holds.
- The record's JSON is unchanged: test files, `corbie run show --record --json`, the gateway and the packs read it as before.
- In the controller, each write that fails a job when the message cannot be written goes through one function, with its own wording and cause.

## Considered options

- A struct for each kind, under the ask's kind. An event, a call and an answer share most of their fields, and an event's ask becomes an answer's, so they would share one struct and gain little. Every `ask:` in the test files, two manual pages and the packs would change.
- A constructor for each kind. A struct literal names its fields already, and fifteen functions would be a second way to make an ask.

## Consequences

- The UI links the step a timer starts to the step that set the timer: its own copy of the wake's name kept the timer's number, and found none.
