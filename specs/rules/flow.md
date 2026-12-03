# Flow

The detailed rules behind the [Flow overview](../flow.md). Area code: `flow`. What a flow shares with every machine type (values, jobs and their names, events, children, hooks, attempts, limits) is under Machines and is not repeated here.

## Stages and order

**R-flow-01** Each stage has a job, and each stage runs once.
*Accept:* a stage written with no job is refused when the definition is checked. Parity case 01: each of the four stages is asked for once.

**R-flow-03** A stage that uses another stage's output runs after it, and `follows:` orders two stages that pass nothing.
*Accept:* parity case 01, where `last` names `third` in `follows:`, runs after it and takes no data from it.

**R-flow-05** Stages that do not depend on each other run at the same time.
*Accept:* a flow of three stages with no arrows between them asks for all three jobs in its first step.

**R-flow-06** A flow with a cycle is refused.
*Accept:* stage `a` reads `b`'s output and `b` has `follows: [a]`; the definition is refused when checked, and the refusal names both stages.

**R-flow-07** A flow's `output:` is its result, filled in once every stage has settled; it reads the flow's input and its stages. A flow of one stage that has no `each:`, with no `output:`, gives that stage's output, and any other flow with no `output:` ends well with no output.
*Accept:* parity case 54. The digest flow's `output: ${stages.summarise.output}` gives the summary, and an `output:` of `${input.urls.length}` gives the number of addresses. Parity case 15. Parity case 141.

**C-flow-01** Two ways of writing one reference to a stage draw the same arrow. An arrow the check misses lets a stage run before the one it reads. *Test:* `Test_flow_reference_spellings_draw_the_same_arrow`

**C-flow-02** A reference to a stage the flow does not have, or to a part a stage does not have, is reported when the definition is checked, in a stage and in `output:`. The arrows come from the data, and an arrow to nothing leaves a stage waiting for ever; a part a stage does not have reads as null. *Test:* `Test_flow_reference_to_missing_stage_is_refused`

## Skipping

**R-flow-10** A stage with `when:` runs only if its condition holds.
*Accept:* parity case 02: `gate` is skipped and no job is asked for it.

**R-flow-11** A stage that depends on a skipped stage for its output, by reading its output or emitted items or following its emits, is skipped as well, unless its own condition asks whether that stage was skipped. A stage that reads only a skipped stage's `failed`, `error`, `status` or `skipped`, or only names it in `follows:`, is not skipped for it, and runs once that stage is skipped: the skipped stage's `failed` reads false, `error` and `status` null, and `skipped` true.
*Accept:* parity case 02: the stage that reads `gate`'s output is skipped, so is the stage that reads that stage's, and the stage that names `gate` in `follows:` and the stage whose condition asks whether `gate` was skipped run. Parity case 193: in a flow of three bookings and two undos, the hotel fails, `cancel_hotel` is skipped, and `cancel_flight`, which names `cancel_hotel` in `follows:`, runs. Parity case 164: `ship` reads the failed `charge`'s output and is skipped, and `apologise`, whose `when:` reads `stages.charge.failed || stages.ship.failed`, runs and reads `stages.ship.failed` as false; the flow's `output:` reads `ship`'s `failed`, `error`, `status` and `skipped` as false, null, null and true.

**R-flow-14** A skipped stage has settled, and a flow whose stages have all run or been skipped ends well.
*Accept:* parity case 02: the flow ends well, and its output says which stages were skipped.

## Failure

**R-flow-16** A stage handles another's failure when its `when:` reads whether that stage failed, its error, or its status, and so does the flow's `output:` when it reads them; reading them elsewhere, such as in a stage's input, handles nothing.
*Accept:* parity case 04. Parity case 165: each failure is handled by a stage whose `when:` reads only its status. Parity case 05's flow is run; the only stage that reads the error reads it in its input, and the flow fails with `bad`'s error. A flow whose only reader of `bad`'s failure is its `output:`, which reads `stages.bad.error`, ends well with the error in its output.

**R-flow-18** A failure counts as handled only when a stage whose `when:` reads it actually runs, or when the flow's `output:` reads it: if neither reads it, the flow fails the moment it arrives, and if only a stage does and it is then skipped, the flow fails then, with an error that names the skipped stages.
*Accept:* parity case 03: the flow fails at once with an error that names the stage, and the child still running is cancelled. Parity case 29's flow is run and fails, with the failed stage's error and the name of the skipped `handler`. `bad` fails while `slow` is still running, and the only reader of the failure also needs the output of a stage that is skipped once `slow` has ended: the flow is still running until that stage is skipped, and fails then, with `bad`'s error.

**R-flow-21** A stage that depends on a failed stage for its output, and whose `when:` does not read the failure, is skipped.
*Accept:* parity cases 04 and 56.

**R-flow-22** A stage that handles a failure can read the failed stage's error, whatever output it still gave, and its status: the failed job's status, `error`, `timeout`, `denied` or `cancelled`.
*Accept:* parity case 48's flow is run; the handling stage reads `reached gave_up` as the error and the failed final state's output as the output. Parity case 165: the stages read `timeout`, `denied` and `error`, and a `when:` that compares `denied` with `timeout` is false.

## Once per item

**R-flow-24** `each:` runs a stage once for every item of a list, and the stage's output is a list in the order of the items, holding for each the item and its output, or the item and its error.
*Accept:* parity case 06: `bump` runs three times, once with each number, and its output has three entries in item order, whichever job finished first. Parity case 09: the failed item appears with its error in its place.

**R-flow-26** A stage that reads a per-item stage's output runs once and is given the whole list; nothing in a flow has a second meaning for the per-item case.
*Accept:* `each:` over three numbers, and a second stage whose input is the first stage's output; the second stage runs once and its input is the list of three entries.

**R-flow-28** Items run at the same time unless the stage's `each:` says `serial: true`.
*Accept:* `each:` over three items asks for three jobs in one step; the same stage with `serial: true` asks for the second job only after the first has settled, in item order.

**R-flow-29** An item that fails does not fail the flow by itself; the flow fails only if nothing reads the stage's output.
*Accept:* read: parity case 09, and with a child per item parity cases 53 and 58. Not read: parity cases 10 and 59, and parity case 200, in which a stage only follows it.

**R-flow-33** The items may be what another stage emits, written as `{ emitted: <stage> }`: each item starts as soon as it is emitted, without waiting for the emitting stage to finish, and the output is in the order the items were emitted.
*Accept:* parity case 07, which names the stage: the first item's job is asked for before `source`'s result arrives, and the gathered outputs are in emitted order.

**R-flow-35** If the emitting stage fails, no more items start and those already started finish.
*Accept:* `source` emits two items and then fails, and another stage's `when:` reads the failure; the two items' jobs finish and appear in the output, and no third job is asked for.

**R-flow-36** The items may come from a blob, and what an item is depends on the blob's type: a line of text, a row of a table, an entry of a list. A job of the stage's own name reads the blob and emits its items, each item starts as it arrives, and if the reading job fails the stage fails.
*Accept:* `each:` over a text of three lines, a table of three rows and a list of three entries each asks for three jobs, whose items are the lines, the rows and the entries. `each:` over a blob of a type that has no items, such as a document or an image, fails the stage with the reading job's error, which says what has items. The stored definition holds no stage but those written; the record shows the reading job under the stage's name, and for a large blob the first item's job is asked for before the reading job has finished. A flow with a stage `read` that reads a blob and a stage of its own named `read_items` runs both.

**R-flow-38** A flow keeps every item's result in its state, and `each:` works over lists of hundreds.
*Accept:* `each:` over five hundred items ends well, with five hundred entries in item order.

**C-flow-03** A flow's own `output:` counts as a reader of a per-item stage's output. A flow whose result is the list would otherwise fail on the first bad item, though the list with its errors is exactly what was asked for. *Test:* `Test_flow_output_counts_as_reader_of_item_failures`

**C-flow-04** A stage that follows another's emits waits for its other inputs before it takes its first item. Items otherwise start with inputs that are not ready. *Test:* `Test_flow_following_stage_waits_for_other_inputs`

**C-flow-05** `each:` given a value that is neither a list nor a blob fails the flow with an error saying what it needs. A text or a number quietly treated as one item, or as none, hides a mistake in the expression. *Test:* `Test_flow_each_refuses_what_is_not_a_list`

## Events

**R-flow-39** What a stage's job sends up while it works, a script's emits or a child machine's events, is available to later stages as that stage's emitted items, as they arrive.
*Accept:* parity case 07. Parity case 194: each item's job of a per-item stage emits a value, and a later stage follows them and the flow's output reads them. Parity case 50: the per-item stage runs once, for the event the chart sent, and nothing arrives for the values the chart's own script emitted.

**R-flow-41** A stage that reads another stage's emitted items in an expression runs after that stage has settled, and is given them all in the order emitted.
*Accept:* parity case 08: its `each:` is given by an expression over `source`'s emitted items, and every item's job is asked for only after `source` has finished.

**R-flow-42** A flow's `emit:` can name one stage whose emitted items it emits to its own parent as they arrive, which is how a flow gives partial results; a flow that names no such stage emits nothing.
*Accept:* a child flow names its emitting stage, which emits three values; the parent flow's per-item stage that follows the child's stage starts its first item before the child has finished, and runs three items in all. A root flow names a stage that emits three values a second apart; a client following the record sees each value as an event sent up, before the flow has ended. Parity cases 57 and 45, where nothing is named and nothing is emitted.

**R-flow-45** A flow does not wait on tickets or timers, and ignores events sent down to it. A send to a flow run by its address is noted as undelivered in the sender's record, and one to a transient flow's `{ at }` starts a new run of it with the event's data as its input.
*Accept:* a flow written with a `ticket:` or a `timers:` is refused when checked; a running flow's head never names a ticket or counts a timer. Parity case 45: the flow receives the event, carries on and finishes. For a root flow, the receipt of the client that sent the event says the flow had no rule for it. Parity case 119: a send to a flow run by its address is noted as undelivered. Parity case 137: a send to a transient flow's location starts a run of it, given only its start.

**R-flow-46** A stage's job may call a location and wait: a run of a `transient` location, whose result is the stage's output, or the run of a keyed location or a singleton, whose answer is. The call fails if the receiver refuses it, if the called run fails or ends without answering, or if no answer comes in time, and a stage that reads the failure runs. A transient called run is a root of its own tree's client, one level below the flow, and is cancelled with the stage's job.
*Accept:* parity cases 122, 123, 125, 126, 188 and 189.

## Interfaces

Uses:

- **Machines.** Values and expressions, jobs and their names, events, children, hooks, failure and attempts, and limits. A flow adds `stages` and, in a per-item stage, `item` to what an expression reads.
- **Controller.** Takes the flow's steps, makes each stage's attempts, starts and cancels its children, carries out a stage's send and call jobs, and passes on the emitted values the flow has said it wants.
- **Runner.** Executes each script stage's job, including the job that reads a blob into items.
- **Blobs.** A blob's type sets what its items are; the reading is done by a job and not by a step.

Used by:

- **Machines.** A flow is one of the five types, and supplies the shape of its definitions, the filling-out of its short forms, its check, its step, the state a watcher is shown (R-run-72), and its manual page.
- **Statechart, Agent.** Either may run a flow as a child, and a flow may run either.
- **Client.** Wraps a script submitted by itself in a flow of one stage.
