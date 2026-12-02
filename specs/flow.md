# Flow

A flow is a set of stages that run once each, in an order that follows from the data they pass. It is for work that goes one way. Branching back and looping belong in a statechart, and a flow can run one as a child.

```yaml
flow: digest
input: { urls: list }

stages:
  fetch:
    each: ${input.urls}
    job: { script: ./fetch.js, input: { url: "${item}" } }
  summarise:
    job: { script: ./summarise.js, input: { pages: "${stages.fetch.output}" } }
  tell_someone:
    when: ${stages.summarise.failed}
    job: { script: ./notify.js, input: { why: "${stages.summarise.error}" } }

output: ${stages.summarise.output}
```

## Stages and order

Each stage has a job. The order of a flow comes from the data its stages pass, and is not written separately:

- A stage that uses another stage's output runs after it.
- `follows:` orders two stages that pass nothing: the stage runs once each stage it names is done or skipped.
- Stages that do not depend on each other run at the same time.

A flow with a cycle is refused, and so is a read of a stage the flow does not have or of a part a stage does not have, in a stage or in `output:`.

A flow's `output:` is its result, filled in once every stage has settled, and reads the flow's input and its stages. A flow of one stage needs no `output:`, and gives that stage's output. A stage with `each:` is the exception: its flow writes `output:` to read the items, since reading them handles their failures.

## Skipping

`when:` makes a stage optional: it runs only if its condition holds. A stage that depends on a skipped stage for its output, by reading its output or emitted items or following its emits, is skipped as well, unless its own condition asks whether that stage was skipped. A skipped stage has no output, so `${stages.small.output ?? stages.big.output}` gives the output of the one that ran.

A stage that reads only a skipped stage's `failed`, `error`, `status` or `skipped`, or only names it in `follows:`, is not skipped for it. `when: ${!stages.a.skipped}` skips a stage with `a`. A skipped stage's `failed` reads false, `error` and `status` null, and `skipped` true, so `when: ${stages.charge.failed || stages.ship.failed}` runs when `charge` fails and `ship` is skipped.

## Failure

A stage fails when its job fails after whatever restarts it was given.

A stage handles another's failure when its `when:` reads whether that stage failed, its error, or its status, which is the failed job's: `error`, `timeout`, `denied` or `cancelled`. A failure counts as handled only when such a stage actually runs, or when the flow's `output:` reads it. If neither reads a failure, the flow fails the moment it arrives, and if only a stage does and it is then skipped, the flow fails then, with an error that names the skipped stages.

A stage that depends on a failed stage for its output or names it in `follows:`, and whose `when:` does not read the failure, is skipped.

## Once per item

`each:` runs a stage once for every item of a list. The stage's output is then a list in the order of the items: for each, the item and its output, or the item and its error. Items run at the same time unless `each:` says `serial: true`.

An item that fails does not fail the flow by itself. It appears in the stage's output with its error, and the flow fails only if nothing reads that output. A stage that names it in `follows:` does not read it.

To do several things for each item, the stage's job is a machine, usually another flow, which may be written in place. Each item is then a run of its own, with its own stages, skips and failures. Nothing in a flow has a second meaning for the per-item case.

`each:` names where the items come from, one of three places, and may add `serial: true`.

- **A list,** written as `{ items: … }`, in the definition or given by an expression. A value that is neither a list nor a blob fails the flow. A list or an expression written as `each:` itself is short for this.
- **What another stage emits,** written as `{ emitted: <stage> }`. Each item starts as soon as it is emitted, without waiting for the emitting stage to finish. If the emitting stage fails, no more items start and those already started finish.
- **A blob,** whose items depend on its type: lines of text, rows of a table, entries of a list. A job of the stage's own name reads the blob and emits its items, and each item starts as it arrives. If the reading job fails, the stage fails.

A flow keeps every item's result in its state, so `each:` suits lists of hundreds. Work on many thousands of items belongs in a job that reads and writes blobs.

## Events

What a stage's job sends up while it works, a script's emits or a child machine's events, is available to later stages as that stage's emitted items, as they arrive. A flow's `emit:` can name one stage whose emitted items it emits to its own parent as they arrive, which is how a flow gives partial results.

A flow does not wait on tickets or timers, and ignores events sent down to it. A send to a flow run by its address is noted as undelivered in the sender's record. A send to a transient flow's location starts a new run of it, with the event's data as its input (see machine.md).

## Sending and calling

A stage's job may send an event to a run, or call a location and wait for its result. The address in `to:` is written as machine.md says.

```yaml
# house/schedules/away.yaml             location /home/schedules/away
flow: away
allow: [send:devices/boiler, send:services/weather]
stages:
  forecast:
    job: { call: services/weather, input: { days: 2 } }               # gives { target: 12 }
  lower:
    job: { send: { to: { at: devices/boiler }, event: set, data: { target: "${stages.forecast.output.target}" } } }
```

- `job: { send: … }` ends `done` once the message is written. A send the receiver refuses, or that finds no run able to take it, is noted as undelivered in the flow's record and fails nothing.
- `job: { call: <location>, input }` starts a run of a `transient` location and waits. The job's output is that run's result. The called run is a root of its own tree's client, counts one level below the flow, and is cancelled when the calling job is cancelled.
- `job: { call: <location>, key, input }` of a keyed location, or a call of a singleton, gives the run there the event `call`, and the job's output is that run's answer (see machine.md).
- A call fails if the receiver refuses it, if the called run fails or ends without answering, or if no answer comes within the job's `timeout:`.
- Both need `send:` in every layer of the flow, and the receiver's `receive:` must accept the flow (see permission.md). A refused `send:` stops the job with the status `denied`.
- Both are jobs, so `approve: [send:…]` marks them, and hooks run for them.
