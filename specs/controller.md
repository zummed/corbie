# Controller

The controller runs machines. It owns every run's head and record, and it is the only party that takes a step. It has no listener and no interface of its own: it reads its inbox in the store, and everything it does is a write to the store.

It brings nothing with it but its private key. Its list of trusted parties, its trees, and the secrets and values set at locations are in the store, like everything else.

## What arrives

Everything that makes a machine move arrives as a message in the controller's inbox or as a wake coming due:

```
  a client's message        a submit, a start, a cancel, an event, a call, a ticket's answer, or its secrets and values
  a runner's message        a job's result, or an emit the machine wants
  the controller's message  a child's start or end, an event between parent and child, a send or a call between runs
  a wake                    a timer, a timeout, a job's result falling due, the next attempt at a job
```

The controller accepts a message only from a party it trusts, signed by that party and sealed to itself.

- A client may cancel only runs at its own trees' locations, and may answer any ticket it holds.
- A client starts a run in another client's tree only with a call or a send: its start of a location in another client's tree is a call.
- A client's send or call is checked as a run's is (see Sending and calling).
- A result or an emit is accepted only for a job the run is still waiting on, from the runner the job was sent to.

A sender's messages are named so that they sort in the order they were sent, and the controller takes them in that order.

Messages may arrive more than once and nothing is harmed. Each kind is checked against the run's state: a result the run is not waiting for is dropped, a start for a run that exists is dropped, an answer to a ticket already answered changes nothing.

## Taking a step

For each run with something waiting, the controller does five things in this order.

1. **Find the latest step.** The head says roughly where the run is; the controller reads step entries from there to the last one.
2. **Write the next step.** It gives the machine the events from every message and due wake for the run, in order, and writes the result as the next numbered step, only-if-new, naming the messages and wakes it used. If the number is taken, another copy wrote that step first: read what it wrote and go back to 1.
3. **Carry out what the entry asks for.** Send script jobs, start children, send events, write wakes, copy blobs to a parent and write receipts, each only-if-new under a name the entry gives. The entry gives where each script and machine is, and how long the run is kept, so this reads no definition.
4. **Bring the head up to date,** only-if-unchanged and only forward.
5. **Delete the messages and wakes the entry names.**

A controller stopped at any point leaves the same messages and wakes waiting. The next pass starts again at 1, and everything it repeats is harmless.

A step may ask for more than one pass can carry out, such as a thousand jobs on a host that gives a pass a few seconds. The controller notes in the record how far it has got, a batch at a time, and the next pass goes on from there.

Some steps are the controller's own and the machine is not consulted: an attempt failed and another is due, a job is being held for a hook, a hook's job has ended, a result did not come in time, the run was cancelled or its timeout passed, a step of a machine made while running passed a limit. They are written in the record like any step, so the record shows them and nothing about a run is remembered anywhere else.

When a machine's last step both sends events and ends the machine, the events are sent first, so a parent sees a child's last words before its result.

## A step in a process of its own

Every step of a machine made while running is taken in a process of its own: it reads words from outside (see [Machines](machine.md#words-from-outside)). Every other step is taken in the controller's own process. The machine above an agent, and a tool's machine below it, are taken as their own definitions say.

## A machine made while running

A machine is made while running when the job that starts it gave a stored definition by an expression, as `machine: ${…}` does. The controller notes this in the record when it starts the child, and nothing a definition says changes it.

- Everything below a machine made while running is made while running too, in place or by name, however deep.
- A machine run as a hook for one of its jobs is not, since the hook was written by a machine not made while running, unless that hook itself gave a stored definition.

A step of such a machine reads its definition in a process of its own, with a limit on its memory and its time, and a step that passes either fails that machine and nothing else.

```
  time     10 seconds    a step takes about 15 ms
  memory   1 GiB         a step holds about 25 MiB, and 60 MiB when it reads 4 MiB of state
```

1. The controller reads the definition as plain JSON and notes in the record that the step is being taken.
2. It starts the process and gives it the definition, the state before and the events.
3. The process reads the definition and gives back what the machine asks for.
4. The controller takes that as it takes what any machine asks for, writes the step and carries it out.

Everything that compiles or evaluates happens in that process: checking the definition, compiling and filling in its expressions, compiling its shapes and checking values against them, and running the type's step. The process holds no key, reads and writes no store, and is given no secret.

A bug in what the process runs gives a made definition that process, so its answer is a definition's word and no more. The answer holds what the machine asks for and nothing of the controller's. The same code then runs for a made machine as for any other.

```
  the definition, as plain JSON   the machine's name and type, approve, keep, limit on jobs, deny list, scripts and machines
  the answer                      the machine's own state, its requests, its input with defaults, its time limit, its filled-in allow list
  the controller                  every name in the store, every runner, every status, every flag, every receipt, what a step used
```

- A made machine's `keep` is no longer than its parent's, and its time limit no longer than the job that starts it allows.
- Whether a job is marked for approval, and which hooks run for it, is worked out by the controller, from the lists and the hooks above the machine.
- Which hooks run for a made machine's jobs is under Words from outside (see Machines). Nothing a made machine wrote of a hook is kept, so a process that skips the check of its `hooks:` gains nothing, and its jobs give hooks no `meta`.
- Every hook is an owner's words, and the controller fills it in from the input of the machine that declares it and from the job, in its own process. No process fills in a hook, and an answer cannot name one.
- A name in an answer goes into names in the store, so it is one a definition could hold, of at most 100 characters. Any other fails the machine.
- The controller knows which machines are made while running from its own record, and fails one whose answer sends to an address, calls or runs a command.

An answer is data of at most 4 MiB, nested at most 1000 deep, of at most 1024 sends, and with the state it adds to at most 4 MiB. Past any of these the machine fails, since a step is read on every later pass. The controller compiles and evaluates none of it, and no step an answer leads to can end the controller or stop its passes.

A step past a limit, or whose process ends without an answer, ends the machine as failed, with the reason, in a step of the controller's own. Its parent receives an ordinary failure.

A controller that stops ends the step's process too, and leaves the note. A pass that finds the note acts by its age:

```
  under 15 seconds     the step is left alone
  15 seconds or more   the step is taken once more
```

- 15 seconds is a step's 10 seconds and 5 more.
- A step whose note is younger may be under way in another copy of the controller.

A step taken twice with no answer ends the machine, so a step that ends its controller does so twice at most.

## Sending a job

A script job is sent as a message to a runner, signed by the controller and sealed to that runner. The message carries everything the runner needs:

- It names where in the record to read the script, its files and the input.
- It gives each layer of permissions that applies, by name, so a refusal can say which layer refused.
- It holds the values of the secrets the job may use, set at its location or above, and the job's limits.
- It names where in the record the job writes what it emits, and the clients that is sealed to.
- It names the emitted names the machine wants to be given.

A job goes to a runner that has every tag the job names and one of whose prefixes holds the location of the job's run. A job that names no tag may go to any runner whose prefixes hold that location. It is any such runner, not the nearest: the tag chooses and the prefix limits.

- Where several qualify, the controller picks one from the request and the attempt, and takes no account of load.
- The same attempt always goes to the same runner, and a later attempt goes to a different one where more than one qualifies.

A job's run is at the run's own location: a child, and a machine made while running, is at the location of the run that starts it. The job carries that location to its runner.

A job no runner qualifies for fails before anything is sent, and its error says which of the two failed: no runner is sent the jobs of runs at that location, or none of those has the tags. A job that names a value or secret not set at its location or above fails the same way, naming the name and the location.

Every job has a time by which its result is due, counted from the controller's clock when it takes the step that sends the job, so a timer that came due while no controller ran does not use up the time of the job it starts. If no result has come by then, the machine receives a timeout in its place. A result that has arrived is taken in place of its own due time, however late the controller reads it.

## What the controller does for every machine

Some things are the same whatever the machine's type, and the controller does them so that no type has to.

- **Restarts.** It makes the restarts a job asks for and gives the machine only the final outcome. Values an attempt emitted stay delivered, and the next attempt's are delivered too, so a job that repeats itself delivers its values again.
- **Children.** It starts child machines, passes events between parent and child in order, copies what a child hands up into the parent's record, and cancels everything below a machine that ends or is cancelled. A script job is cancelled by a message to its runner.
- **Time.** It keeps timers and delivers them, and ends a machine whose timeout has passed. That machine fails as out of time and everything below it is cancelled.
- **Tickets.** It makes tickets and takes their answers.
- **Limits.** It counts depth and jobs against their limits, a hook's job as any other, since every job starts by one route, and a keyed or transient location's running runs against `limits: { runs }`.
- **Hooks.** It holds a job while the hooks before it run, each once for the job, and starts or refuses it as they end. It keeps a job's outcome while the hooks after it run, and then gives the machine the outcome.

## Trees and locations

A client submits a directory at a prefix, and the controller records it as a tree.

```
$ corbie run submit house --at /home
```

| File | Location |
|---|---|
| `house/devices/boiler.yaml` | `/home/devices/boiler` |
| `house/rooms/room.yaml` | `/home/rooms/room` |
| `house/tools/lookup.yaml` | `/home/tools/lookup` |
| `house/shared/base.yaml` | none: it names no type |

1. The controller refuses a prefix that the client's ceiling's `at:` entries do not match.
2. It refuses a prefix inside or above another tree, and a tree another client owns, naming that tree or its owner.
3. It refuses a file whose location would be below another's, such as `boiler/x.yaml` beside `boiler.yaml`.
4. It refuses a file whose path has a name that is `.git` or `.corbie`, in capitals or not, or that Windows or macOS takes for another name, at any depth, as it refuses a path that is no path inside the tree: a directory's submit sends none, and an export would write it into a directory.
5. It keeps every file of the directory at the tree's prefix, and records each machine, written out with its includes, at its location. It acts on what changed (see A changed or removed file).
6. The receipt names the directory that last submitted there, the values and secrets the files use that are not set at their locations or above, and the clients the files' `read:` lists that the controller does not trust.

The controller writes the tree's entry before anything else, naming the submit and the SHA-256 of what its message says. Nothing of a submit is recorded unless steps 1 to 3 pass at that moment, and a submit is carried on only where it is the one the tree's entry was written for:

- A submit taken again after a stop is carried on however late it is, once steps 1 to 3 pass again.
- A message under the same name with another content is refused, and records nothing.

A submit changes no other tree. Only the tree's client cancels the runs at its locations, and it and the clients a file's `read:` lists read them. Another client starts a run there only with a call or a send (see Sending and calling).

The tree's files are every file the directory held, each a blob at the tree's prefix. The tree's version is the SHA-256 of their paths and of the hashes of their contents, and the receipt gives it.

- A file whose contents the tree holds keeps its blob, and a file gone from the directory goes.
- After a submit that named no directory, as a job's and a gateway's caller's do, a submit from a directory is refused when a file of the tree is not among its files, or differs there. The refusal counts those files and gives the commands, `corbie run diff <prefix> <dir>` and `corbie run submit --force`. A submit marked forced is taken.
- A submit from a directory that is taken ends the check, until the next submit that names none.
- A tree that keeps no files, as one an application built from definitions, refuses neither.

An export is a submit that names no file and is marked as an export. The controller refuses it as it refuses a submit at the prefix, by steps 1 and 2, so it answers only the tree's client, within that client's ceiling:

1. It copies each of the tree's files beside the receipt.
2. Where the export names a directory, the tree's entry names it as the directory that holds the tree's files, and a submit from it is taken.
3. The receipt gives the tree's version and each file by its path, sealed to the client.

An export waits for a submit of the tree still being carried out, and changes no machine and no run.

A job with `command:` is carried out by the controller, as the client that owns the tree of the job's run (see [Machines](machine.md#a-job-that-runs-a-command)):

1. While the run's step is worked out, the controller checks that every layer of the job, its tree's client's ceiling included, holds the permission the command needs. Otherwise the job ends `denied`, and its error names the command.
2. When it carries out the step, it writes the message that client would send into its own inbox, named by the run, the step and the job.
3. It takes the message by the steps it takes a client's by, with every check of those steps.
4. Where it writes a client its receipt, it first writes the job's result: the receipt's content as the output, or the refusal as the error. The receipt is written beside it, in that client's receipts, and marks the message as answered.

| Command | The message | What differs from a client's |
|---|---|---|
| `export` | a submit marked as an export, naming no directory | each file is copied into the run's record, and the output names it there |
| `submit` | the submit the job's process built | its files are blobs of the run's record, it names no directory, and it is refused when the tree is not at the version it was built from |
| `ls`, `show` | none: the controller reads the heads and the record itself | it gives only the runs in that client's trees |

- The submit takes what a client's does and no more: it is no removal and no export, and a tree of one file stays one.
- A submit whose tree holds a file that is no blob of the run's record, or names another prefix than the job's `at`, is refused.
- The job ends when the tree is recorded, so a job after it reads the new version.
- The message is good until the job's result is due. One taken later, or after the job stopped waiting, timed out or cancelled with its run, is refused and records nothing. A submit already begun is finished.
- A client's submits of one tree are taken in the order of their names, which that client's clock gives. A job's submit is ordered by the version it was built from, and no name is compared with it.
- The runs a job's submit starts name the job's run and step as their cause.
- `ls` and `show` shape a run by the code a client's `run ls` and `run show` use. The controller opens every record with its own key, so it gives a job only the runs in that client's trees, and no run whose head lists the client: a client opens of those only what was sealed to it. Any other run is refused as it is to the client: there is no such run of its own.
- `ls` reads the heads of that client's runs alone. A record a job is given is at most 4 MiB, as a tree a job built is, and a larger one fails the job.
- A carry-out done again writes the same message, the same result and the same blob of a record, and a message taken again after a stop writes the same result.

A removal of a tree is a submit that names no file and is marked as a removal. The controller checks it by steps 1 and 2, refuses one that names a file, and then does this:

1. It writes the tree's entry, naming the removal, the files gone and the secrets and values set at the prefix or under it.
2. It cancels every run at the tree's locations and removes the locations, as for a file gone from the tree.
3. It deletes those secrets and values.
4. It writes the receipt, sealed to the client and to itself: each location, the runs cancelled, and each secret and value removed.
5. It deletes the tree's entry, and then the message.

The prefix then holds no tree. A removal taken again after a stop reads from its receipt that it was taken, and deletes the entry only where the entry was written for it. A removal at a prefix with no tree does steps 1 and 3 to 5.

The owner's removal is one written with the controller's own key, which `corbie controller tree remove` writes into the controller's inbox. It removes any client's tree by the same steps:

- The controller refuses it only at `/` and at a prefix inside or above a tree, and checks no ceiling and no client.
- It cancels the runs of the tree's client.
- It writes no receipt. Taken again after the entry is deleted, it finds no tree and nothing set.
- A submit written with the controller's own key that is no removal is no message.

A client's set or remove of a secret or a value names a location. The controller takes it where the client could submit a tree at the location or above it, by the checks of steps 1 and 2, and keeps it as one the owner set (see secret.md). It refuses one where the client may not set before it reads what is set there, so the refusal says nothing of another client's tree.

1. The controller writes the receipt, sealed to the client and to itself, with the SHA-256 of the setting it answers: kind, operation, location, name and value.
2. It checks again that the client may set at the location, and only then sets the secret or the value, or removes it, as a taken receipt says.
3. It deletes the message.

The controller carries out a set or a remove only where the client may set there at that moment, and only the one the receipt answered.

- A message taken again after a stop is answered by the receipt already written, and a taken set or remove is carried out again.
- A message under a name whose receipt answered another setting is deleted, and nothing is carried out.
- A list is answered in its receipt.

## Starting runs

| `lifetime:` | The controller starts a run |
|---|---|
| `singleton` | at a submit, when the location has no running run |
| `keyed` | at a send or a call to a key with no running run, with the event's data as input |
| `transient` (default) | at a call, at a send to `{ at }` with the event's data as input, or at `corbie run start <location>` from the tree's client |

- Every run keeps the definition it started with, in its own record.
- A run's authority comes from its location: its file's `allow:` and `hooks:`, its tree client's ceiling, and the secrets and values set at its location or above (see permission.md).
- The controller reads the values at a run's first step and keeps them in its record.
- At the same step it reads the machine recorded at each location an agent's tool calls in full: its description, the shape of its input, its type and its lifetime, given only where a call from the run would pass, and otherwise the refusal a call would get. It keeps what it read in the run's record (see Agent). A machine made while running reads none.
- A child started by `machine:` runs at its parent's location.
- A run started by a send or a call counts one level below its sender, and fails as it starts if that passes its own file's depth limit.

## A changed or removed file

| The submit finds | The controller |
|---|---|
| a new `singleton` file | starts its run |
| a changed file with `update: restart` | cancels its runs, and starts a singleton again on the new file |
| a changed file with `update: drain` | leaves its runs to finish on the definition they started with |
| a file gone from the tree | cancels every run at its location |

- `drain` is the default for keyed and transient files. A singleton is always `restart`, and its new run starts once every run it replaces has ended, their children included.
- A singleton started again is given no input, as one started the first time.
- Only the controller's start of a singleton names the runs it replaces. A client's start that names any is refused.
- A client's start whose list cannot be read as permissions written out in full is refused, and the receipt names the entry.
- A keyed run cancelled by a restart starts fresh at the next send to its key.
- Events a cancelled run had kept under `defer:` are noted as undelivered in each sender's record.
- The controller finds a location's runs by listing its tree client's running heads, each of which names its location.

## Sending and calling

Addresses and `receive:` are written as machine.md says.

1. While the sender's step is worked out, the controller checks `send:` in every permission layer of the sender. A refusal is `denied` (see permission.md).
2. It names the receiving run, or the run the send or the call starts, from what the store held before the step. It checks there the receiver's `receive:`, the location's `limits: { runs }` and the size of the message as it is written.
3. When it carries out the step, it writes the key's file of a run the send starts, then the blobs the event names into the receiving run's record, then the message.
4. The controller writes the sender into `event.from`: `{ at, run }`, with `key` for a keyed run and `job` for a call, or `{ client }`, whatever a client wrote.

`receive:` lists every location and the client of the receiver's own tree by default. A running receiver is checked against the definition it started with, and a run the send starts against its location's file. A run named by its ID that has no step yet is checked as it takes the event.

The sender's record names the run the step named, or the run the send started, and the receiving run's record names the sender.

- A run that ended first passes the event on. When the event goes to another run than the one the step named, as when another send took the key first, a note in the sender's record names the run that took it, one note for each move.
- A client's send is routed the same way, and its receipt names the run that took it.
- A client's send or call that its ceiling refuses is `denied` in its receipt, with what was refused, the layer and the fix.
- The tree's client names a run of its own by its ID alone.

These sends are not delivered:

- The receiver's `receive:` does not list the sender.
- No run at the address is running, or the run is no statechart's.
- The send would start a run, and its location has `limits: { runs }` running already.
- The event is named `start`, `done`, `failed`, `call`, a timer's name or a ticket's name.
- The address names a run by its ID that is not at the location the address gives, or a client.
- The message would be larger than 256 KiB.
- A run that had kept the event under `defer:` was cancelled.

| Sender | When the send is not delivered |
|---|---|
| a `send:` action | a note in the sender's record, `<message>.note`, which fails nothing |
| a send job, before its event is written | the job fails, `<message>.failed`, and is not tried again |
| a send job, after its event is written | a note in the sender's record, `<message>.note`: the job has ended `done` |
| a call job | the job fails, `<message>.failed`, and is not tried again |
| a client | its receipt refuses it |

`<message>` is the name of the message the send or the call writes, so a refusal found as the step is worked out and one found after the message was written have the same name.

- The note and the job's error read `the event <name> sent to <address> was not delivered: <reason>`, or `the call to <address> was not delivered: <reason>`.
- A send or a call that its step finds undelivered writes no message. The step gives the reason, and the note or the job's failure is written as the step is carried out.
- A note is written after the sender's end if it has ended.
- A message found undelivered after it was written is deleted after its sender is told. A run's event to `{ at }` or `{ at, key }` is deleted first, since another copy of the controller may have moved it on: a controller stopped between the two writes no note.
- A note or a failure written twice, as by a carry-out done again, is in the record once.

Events from one run to one run arrive once each, in the order sent, and nothing is promised between two senders.

A call is a job the controller carries out itself, and a client's start of a location in another client's tree is one too. A call of a transient location starts a run there:

```yaml
job:
  call: tools/lookup
  input: { room: "${input.room}" }
```

1. The controller starts a run of the `transient` location with the input, as a root of that location's tree client.
2. The job's output is that run's result, and a client's call has the result written beside its receipt (see run.md).
3. The job fails if `receive:` refuses the caller, the location is at its `limits: { runs }`, or the run fails.
4. Cancelling the calling job, or ending the run that holds it, cancels the run.

- The caller's record names the run it called, and that run's head names the caller's step as its cause.
- A call is checked against `receive:` as the event `call`: a list takes it, and a mapping by its `call:` entry.
- A called run takes only its own file's hooks, and its marked jobs are denied when it has no `before` hook for them.

A call of a keyed location or a singleton is a send of the event `call`, and goes where a send to `{ at, key }` or `{ at }` goes:

1. While the caller's step is worked out, the controller checks the call as a send, names the run it goes to and sets the wake for the job's timeout.
2. It writes the event, with the input as its data and the calling job in the sender's address.
3. The run that takes it keeps the caller's address in its state, until it answers.
4. The run's first send to that address is written as the calling job's result, with the blobs its data names copied into the caller's record. It needs no `send:` entry.

The calling job fails, with the reason, in each of these cases, and where the call was not delivered it is not made again:

- The call is not delivered, for any reason a send is not.
- The run that takes it has no rule for `call` in the state it is in, as it takes the call or as it offers a kept call again.
- The run ends with the call not answered.
- The run has 256 calls it has not answered, and this one is the oldest.
- No answer comes within the job's timeout.

A send to the address of a call the run has answered, or never took, is noted as undelivered in the run's record. The calling job and the run it called are not cancelled with each other. An answer that comes after its job was cancelled is dropped.

## Keyed runs

A key's file is at its location (see store.md), named by the SHA-256 of the key. It holds the key, the run, the message that starts the run and, for a singleton's start, the runs that start waits for, signed by the controller and sealed to it.

A singleton's run is named the same way, by the file of the empty key, which the submit writes before the message that starts the run. A submit that starts a singleton again replaces the file; any other start leaves a file whose run has the key. A send to a singleton's `{ at }` never starts a run: with no running singleton it is noted as undelivered.

A send to a transient location's `{ at }` is a send to a key no other send names, and always starts a new run, named from the sender's message. The run's first step takes the start and the event, as a keyed run's does; a flow or an agent takes the start alone.

A transient run takes a key's file only where its file has `limits: { runs }`: the file of its own ID, which counts it, freed as a key's is. A start taken again after the controller stopped finds that file, and the limit does not refuse it.

1. A send reads the file once, while the step is worked out, and the step names the run the event goes to: the run the file names or, when it names none at a keyed location, a new run. A carry-out done again goes to the same run.
2. A message that starts a run at a key writes the key's file for that run, only-if-new, before the message is written, and deletes it when the message is too large to write. A run that has begun is left as it is.
3. A message to a key carries the event, and what would start a run there. The new run's first step takes both, and the run with the key takes the event alone.
4. A run takes its key once its first step is worked out, and before the step is written: the file is its own, or it writes it only-if-new. A run that loses writes no step, and a run that is refused deletes the file written for it.
5. A run's last step is written, then its key's file is deleted, then the step is carried out.

A run's next step is worked out only after its last step is carried out, and a client's sends are routed in the order it sent them. So every send from one run to a key goes to the run the first of them started, while that run runs, and so does every send from one client.

Sends from different runs at the same moment can each find no file and each start a run. One of those runs keeps the key, the start of each other moves on to it, and a note in that sender's record names the run its event went to.

The message of an event sent to a key is deleted only when a step of a running run has used it. A run that ended with the event in its record has taken it, and the message is dropped.

A run that cannot take the message, because it has ended, never began or lost the key, leaves it in the inbox. The controller rewrites it in place, one write, to name the run that has the key or, with none at a keyed location, the run it starts: the run it was sent to, where that never began, or a fresh one. A message rewritten in place keeps its name, so it sorts as it did.

1. The controller names a fresh run from the message's time, its name and the run it moves from, so the fresh run is never that run.
2. It checks `limits: { runs }`, the receiver's `receive:` and the message's size, as for a send. A message that fails one is not delivered.
3. It writes the key's file of the run the message starts, then the blobs the event names, then the message.

An event moved on to a run whose start is still waiting can start that run, and the run begins with whichever of the two sorts first. So when a sender's event is on its way to a run that has ended and its later event starts a run, that run takes the earlier event first.

A run's own start written again by a carry-out, after the run began, is deleted. Another message that would have started the run is an event like any other.

| The file names | What it means |
|---|---|
| a run that is running | the key is in use |
| a run whose start is still in the inbox | the key is in use: the run has not begun |
| a run that has ended | the file is replaced, only-if-unchanged |
| a run with no step and no start | the file is replaced, only-if-unchanged |

A file that does not check, or that is sealed to another receiver, does not end the pass:

| The file | What the controller reads |
|---|---|
| a key's file | no file: no run has the key, and the next run that takes the key replaces it |
| a location's file | nothing recorded at the location |
| the latest step of the run a key's file names | a run with no step |
| the start a key's file names, also one that opens as another kind of message | a start that waits for no run |

Such a key's file counts against `limits: { runs }` for a send to any other key, and not for a send to its own key, which starts the run that replaces it.

An event sent to a key is the first event of its step, since the events of a step after one that ends the machine are not acted on, and this one has to be. An event sent to a run by its ID is taken in such a step and not acted on, as an event with no rule is.

An event sent to a key waits for the next pass while an earlier event from the same sender to the same key is on its way to another run, so no event is taken before one sent ahead of it. An event sent to a run by its ID waits the same way behind an earlier one from the same sender to that location.

A run remembers the last message taken from each of its 64 most recent senders, and one that does not sort after it is a copy from a carry-out done again.

`limits: { runs }` is checked while the step of a run that sends or calls is worked out, by listing the key files at the location and counting the runs the step starts there, and again when a message moves on to start a run. At a transient location it is checked again as the run starts, for a send, a call and a client's start alike. Starts from several runs at once may each find room, so the count can pass the cap by a few.

```
  a send           one read of the file, and one of the location's file when it starts a run
  taking a key     a read and a write, and a read of the run it names when another has it
  freeing a key    a read and a delete
```

- A send that starts a run at a key writes the file as its step is carried out, side by side with the step's others: a read of the run's step, a read of the file and a write.
- A send, and a run starting at a transient location, lists nothing when the location has no `limits: { runs }`.
- A step's files are read side by side, since a step that does not fit in a pass is never written.

## Housekeeping

The controller removes what is past keeping when a wake comes due, as for everything due at a time:

```
  a finished run, after the time its definition gives                  the run's wake for its end
  the older history of a run still running                             the run's wake for its history
  receipts with the results of calls, and their blobs beside them      the controller's own wake, once an hour
  uploads for runs that never started and for submits never taken      the controller's own wake, once an hour
```

It removes them a little at a time as part of its passes, and a pass that is busy with machines does not put them first.

## When things go wrong

When the controller could not reach the store, nothing fails. The pass ends, and what was waiting is still waiting for the next one.

If a message is too large to send, or a result too large to deliver, the job it belongs to fails with a reason, and nothing is left waiting for something that will never come. The same goes for a message to the controller itself that finds its name holding another message. A carry-out done again finds the same message there, and that is no fault.
