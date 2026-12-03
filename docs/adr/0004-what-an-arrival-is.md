# What an arrival is, worked out once

An arrival is a message or a wake the controller reads for a run. The controller worked out what one was in `accept`, by local flags, and again in each place that read it, by predicates built from its sender's kind, its message's kind and its address: `isSend`, `movable`, `fresh`, `routed`, and the field `wake`. Now `accept`, and `Pass` for a wake, set one field, `class`, and every place compares it. Its zero value is `forRun`:

| `class` | What arrived |
|---|---|
| `forRun` | a message for a run that no other class names: a start, an event, an answer, a cancel, a result, an emit or a note |
| `wake` | a timer, a timeout, a job's result falling due, the next attempt at a job |
| `forNone` | a client's submit or set, the owner's removal of a tree, or a job's submit or export |
| `route` | a client's send to an address, which the controller routes |
| `sendToRun` | an event the controller carried to `{ at, run }` |
| `sendToKey` | an event the controller carried to a singleton's `{ at }` or to `{ at, key }`, which goes on to the run that has the key |
| `sendToNew` | an event the controller carried to a transient location's `{ at }`, which starts a run of its own |

- `accept`'s rule for which message is refused is a switch that sets `class`.
- The sender's kind stays a field of its own, which the checks of who may do what read.
- A message's kind, a start's call and the client a receipt goes to are read from the message as before.

## Considered options

- Leaving the predicates. Each is short, but `movable` is built from `isSend` and `fresh`, and a reader follows three methods to see which events move.
- One type per class. A run's step reads every class from one list, in the order the messages were sent, so it would switch on the type where it now compares a field.
