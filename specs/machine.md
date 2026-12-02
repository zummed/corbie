# Machines

A machine is a definition that Corbie runs, of one of five types: flow, statechart, agent, decision and toolkit. Flow, statechart and toolkit each have an area, and agent and decision, which call a model, share one. This area gives what every type shares: how a machine runs, how a definition is written, where it lives, what a machine can receive, and the hooks that run before and after its jobs.

## Steps

A machine runs as a series of steps, never as one long process. Steps of one run are taken one at a time, in order.

```
  a step is given   the definition, the state the machine was left in, and the events that arrived since
  a step returns    the new state and a list of requests
```

A step does nothing else: its jobs, which are scripts and other machines, do the work it asks for.

Because a step depends on nothing but what it is given, taking the same step twice gives the same answer, and everything a machine has ever done can be read back from its record.

A machine runs until a step of its own ends it, it is cancelled, or it passes its timeout. One with no timeout may run for ever. A machine that is waiting costs nothing: it is a record in the store.

## Definitions

A definition is data, written in YAML, and may give the shape of its input, how long its runs are kept, and its limits. Exactly one of its fields is `flow:`, `statechart:`, `agent:`, `decision:` or `toolkit:`, which gives its type and its name, written anywhere in the mapping or in a file the definition includes. A definition with none or with two is refused.

A definition may carry `meta:`, with any value. Corbie keeps it with the stored definition, never reads it, and fills in no expression in it. An application keeps its own data there, such as when to start the machine.

A definition may give `description:`, plain text that says what the machine is for. Corbie keeps it with the stored definition, and refuses an expression in it.

A definition may give `title:`, which names a run to a person. Its expressions read `input`, `values` and `run`, and the controller fills it in when the run starts and keeps it in the run's record, never in its head, so only the clients that read the run's record see it. A title is one line of at most 200 characters: each run of white space, line breaks among it, becomes one space, and a longer title is cut.

```yaml
title: "${input.channel}: ${input.said}"     # a run's title: "#testing: give me a release card for 4.2"
```

A title that cannot be filled in fails the run at its first step, as an input that does not fit does.

People and models write definitions, so each type offers short forms where they read better, each with one meaning and one place it can be written. When a client sends a definition, it fills out every short form into one full form, and only the full form is stored and run. A type offers a convenience over something Corbie already does as a short form over the existing mechanism, and the machine that runs never learns of it.

What a definition may hold is said once. Each mapping in it has a shape: the definition itself, a job, an agent's model, a state. A shape is the mapping's fields, with the kind of value each takes and what each is for.

```
 a model      name     a word     the model's name, as its service knows it
              effort   a word     how much effort the model is to take
              reply    a number   the most a reply may hold, in tokens
```

A definition is read by its shapes and by nothing else. A field is read only if its shape names it, as the kind of value its shape gives it, and a field its shape names is always read.

A mapping may be one of several sorts of thing that hold different fields. Its shape then says which field tells the sorts apart, and which fields each sort holds.

```
 a model, by its service     anthropic, openai     name  secret  service  effort  address  reply_tokens
                             claude-code           name  secret  service  effort  own
```

A field its sort does not hold is refused if it is written.

A field its shape does not name is refused, and the problem names the fields the mapping takes, those of its sort where it has one:

```
line 9: tools.tell.does: "does" is not a field that belongs here: a tool takes description, args, job, list, call, input, approve, when
line 3: model.colour: "colour" is not a field that belongs here: a model with service: anthropic takes name, secret, service, address, effort, reply_tokens
```

Another kind of value written where a mapping should be is refused the same way. A job whose `send:` is text is refused for that alone:

```
line 5: stages.c.job.send: this should be a mapping of fields, and is text: an event a job sends takes to, event, data
```

A definition may take values from other files with `include:`, which names a file or a list of them. A name may end in `#path` to take one part of a file: `base.yaml#allow`, `base.yaml#tools.read_file`.

```yaml
# family.yaml
agent: family
include: ./base.yaml
model: { effort: high }
system:
  - { include: ./style.md }
  - You look after one house.
allow:
  - { include: ./base.yaml#allow }
  - send:devices/*
tools:
  lights: { include: tools/lights.yaml }
```

```yaml
# base.yaml
model: { name: claude-sonnet-5-5, secret: ANTHROPIC_KEY }
prompt: ${input.said}
allow: ["fs.read:${input.dir}/**"]
```

The client writes the definition out before it sends it:

1. It reads each file the definition names, which holds any fields. A file may give the type, which the definition takes, and a definition that writes a type too writes the same one. `base.yaml` gives none, so in a tree it is no machine (see Locations).
2. In a mapping, it merges in the included fields at every depth. `family.yaml`'s `model:` gets `name` and `secret` from `base.yaml`, and keeps its own `effort`.
3. In a list or a text, it replaces an item `{ include: <file> }` with that file's list or text, and `{ include: <file>#<path> }` with the value at that path.
4. It sends the result, which holds no `include:` and keeps each value's file and line.

- A value the including file writes wins over an included one, at every depth. A file's values win over those of the files it includes, and an earlier file's over a later one's. A file merged in whole by two routes is merged once; a `#path` item is always replaced.
- A list or a text the including file writes replaces the included one whole. `family.yaml`'s `allow:` replaces `base.yaml`'s, so it takes the base's items back with `#allow`.
- Nothing an include gives can be taken away. A file takes only part of another by naming each part with `#path`: `tools: { read: { include: ./tools.yaml#read } }` takes one tool, and a tool added to `tools.yaml` later is not added to it.
- A text may be a list of pieces, each a text or `{ include: … }`, joined by one empty line. A single `{ include: file.md }` in a text field is a text of one piece.
- `${…}` in an included text is an expression, filled in at run time like any text. A literal `${` is written `${'${'}`.
- An included file is part of the machine that includes it. Its expressions read that machine's `input`, `values` and `run`, its secret names are looked up at that machine's location, and that machine's `allow:`, `deny:` and `approve:` cover its jobs.
- The stored definition is the one written out, so changing a file changes nothing for a run already started.

`corbie test family.yaml --definition` prints the machine written out, each value with its file and line. Part of it:

```
model:
  name: claude-sonnet-5-5                    # base.yaml:1
  secret: ANTHROPIC_KEY                      # base.yaml:1
  effort: high                               # family.yaml:3
allow:
  - fs.read:${input.dir}/**                  # base.yaml:3
  - send:devices/*                           # family.yaml:9
```

- A file is read as a definition is: a number is a number, and a value YAML would read as a date stays the text written. An empty file is refused.
- A path in a file reads as any path does, and `./` from that file's own directory. What a shape gives as a value, such as `input:` or `meta:`, stays as it is written, whatever it holds.
- A problem in an included file names that file: `tools/lights.yaml:4: tools.lights.colour: …`.
- More than 1,000 includes written out by one definition, and what is below it, are refused. A file included by two routes counts each time, though its values are merged once.

A definition is checked as a whole, and everything wrong with it is reported together. Each problem names its place, the line of the value written nearest it, and its file when the problem is in another file, as a path from the definition's directory: `line 8: tools.tell.does: …`, `kids/kid.yaml:2: value: …`.

- The client checks a definition before sending it, so mistakes are found at once.
- The controller checks it again with the same code, since it does not take a client's word. A stored definition has no lines, so the controller's check gives none.

A run never changes its definition. A machine that wants to change how it works changes a child's definition and starts the child again.

## Locations

A client submits a directory at a prefix, and the directory becomes a tree (see client.md). Each `*.yaml` in it that names its type, in itself or in a file it includes, is a machine with a location: its path under the prefix, without `.yaml`.

A file with no type, and every file under a directory whose name starts with `.`, has no location: nothing runs there and nothing can be sent to it. A machine still includes such a file and reads it with `files:`, and runs one that has a type as a child. A test file, whose name ends in `.test.yaml`, has none either: it is no machine, and `corbie test` runs its cases (see client.md).

`lifetime:` says how runs start at a location:

| `lifetime:` | Runs at the location | Started by |
|---|---|---|
| `singleton` | one | the submit |
| `keyed` | one per key, statecharts only | a send to a key with no running run (see statechart.md) |
| `transient` | any number; the default | a call, a send to `{ at }`, or `corbie run start <location>` by the tree's client |

```
$ corbie run submit house --at /home
/home/devices/boiler     singleton   started <id>
/home/rooms/thermostat   keyed       recorded
/home/services/weather   transient   recorded
no type: shared/base.yaml
```

The submit starts the boiler's run. The thermostat starts a run for each room a send names, and the weather service one for each call or send. `house/shared/base.yaml` names no type, so it has no location and is printed after the rows.

Every run has a location, and its authority comes from it: its file's `allow:` and `hooks:`, its tree client's ceiling, and the secrets and values set at its location or above (see permission.md and secret.md).

- A child started by `machine:` runs at its parent's location.
- A machine made while running has no file of its own. It runs at the location of the job that starts it, narrowed by that job's list.
- `limits: { runs: N }` on a keyed or transient file caps how many runs at its location are running at once. At the cap a send action that would start a run is noted as undelivered, a send job or a call fails with the reason, and a client's start is refused in its receipt. N is at least 1, and `runs` on a singleton is refused.
- `read: [client:wall]` lists the clients, beside the tree's, that read the runs at the location (see permission.md).
- `lifetime:`, `update:`, `receive:`, `read:` and `limits: { runs: }` belong to a file at a location, and are refused in a machine written in place or made while running.

A file of one line places a machine that a file under a `.` directory holds at its own location:

```yaml
# project/.packs/slack/chat/post.yaml        under .packs/: no location
flow: post
input: { in: string, text: string }
receive: [bot/bot]
stages:
  post: { job: { script: ./post.js, input: "${input}", allow: [net:slack.com] } }

# project/bot/chat/post.yaml
include: .packs/slack/chat/post.yaml

# project/ops/chat/post.yaml
include: .packs/slack/chat/post.yaml
receive: [ops/ops]
```

```
$ corbie run submit project --at /x
/x/bot/chat/post   transient   recorded
/x/ops/chat/post   transient   recorded
```

- A placed file takes its type, its name and every field from the file it includes, `lifetime:` and `receive:` among them. Placing a singleton gives a singleton.
- A field the placed file writes wins: `/x/ops/chat/post` receives only from `ops/ops`.
- Two placements of one file are two locations, and the runs of both are named `post`.
- A `./` path in the included file is read from that file's directory, so both run `.packs/slack/chat/post.js`.
- A change to the included file changes every placement, and the next submit acts on each as on any changed file.

A run keeps the definition it started with, and a submit changes what new runs get. `update:` says what a changed file does to the runs already running at its location:

| `update:` | Runs already running |
|---|---|
| `restart` | are cancelled; a singleton starts again on the new definition with no input, and a keyed run starts fresh on the next send to its key |
| `drain` | finish on the definition they started with; the default for keyed and transient |

- A file is changed when the machine written out from it differs, with each file it names and each machine it runs with `machine:`. Where its values are written takes no part, so moving a line changes nothing.
- A singleton always restarts, and `update: drain` on one is refused.
- Removing a file from a tree, by deleting or renaming it and submitting, cancels every run at its location.
- After a submit, `corbie run cancel <location>` ends a `drain` file's runs, so the next ones start on the new definition.

## Values

Any value in a definition may be an expression, written `${…}`:

```
  exactly one expression        the expression's value, whatever its type
  text with expressions in it   the text with the values filled in
  anything else                 literal
```

A condition, such as `when:`, is exactly one expression. It holds unless its value is false, null, zero or empty text.

Expressions are JavaScript. They read `input`, which is what the machine was started with, `values`, the plain values set at the run's location or above (see secret.md), `run`, which is the run they are in, and whatever its type adds: a flow's stages, a statechart's states and current event, an agent tool's arguments.

```
  run.id         the run's ID
  run.location   the run's location, such as /home/devices/boiler
  run.key        the run's key at a keyed location, such as kitchen; null for any other run
  run.address    the address other runs send to this run with: { at, run }, with key for a keyed run
  run.context    the absolute path of the directory last submitted at the run's tree
  run.tree       the prefix of the run's tree, such as /home
  run.principal  the principal a client started the run for; empty when the client named none
```

`run.address` is what `event.from` gives a receiver of this run's sends, so a run hands out its own return address:

```yaml
send: { to: { at: services/report }, event: make, data: { reply_to: "${run.address}" } }
```

A field that a value does not have reads as `undefined`, as with a stage that has no output or a job with no `meta:`. A value that is exactly such an expression is null, and in text it is empty; in a list or a map it is null, and the map keeps its key, as in a script. Reading a field of `undefined` fails the expression, so `?.` reads a field that may be absent: `${stages.push.output?.url}`, `${job.meta?.limit}`.

A value that holds `NaN`, `Infinity`, a BigInt, a Symbol, a function, an invalid `Date` or an object other than a plain object or a list, such as a `Map`, is not data, as in a script, and the expression fails, naming its place and the value. With the input `{ price: 3 }`, a stage `total` whose input is `total: "${input.price * input.qty}"` fails with `stages.total.job.input.total: ${input.price * input.qty}: NaN is not data`, and `${input.price * (input.qty ?? 1)}` gives 3. An expression reads data however deep it nests.

A step that cannot fill in its values fails with the error of every expression that failed, one to a line, as the check reports its problems. Each names its place, a mapping's keys in sorted order and a list's items by position. Started with `{}`, a stage `s` whose input is `{ x: "${input.a.b}", y: "${input.c.d}" }` fails with:

```
stages.s.job.input.x: ${input.a.b}: TypeError: Cannot read property 'b' of undefined
stages.s.job.input.y: ${input.c.d}: TypeError: Cannot read property 'd' of undefined
```

Everything else that varies from one run of a definition to the next comes in through `input`, and from one tree to the next through `values`.

A value is read by its name, as `values.HUB` or `values['HUB']`. `values[input.name]` and `values` alone are refused, so the values a file reads can be listed. An expression that reads a value not set at the run's location or above fails, naming the value and the location.

Some fields are names, not values, and an expression in them is refused: a thing's name, a type, a permission's kind, a deny entry, a secret's name, a tag, a ticket's name. The path of a script or a machine is a name too, with one exception: it may be exactly one expression that gives a stored definition or script.

An expression may run for one second. That limit stops its own code, and not a call to something built in that is under way; a step of a machine made while running has limits that stop everything (see Controller). The time it sees is the time of the step, in UTC, and random numbers differ from one expression to the next but are the same if the step is taken again.

## Shapes

A shape is a JSON Schema of an object, 2020-12 unless its `$schema` names another dialect. A definition's `input:`, a tool's `args:` and an agent's `reply:` are shapes. A definition writes one in full, or in a short form that gives each name a type:

```yaml
input: { urls: list, depth: number? }
```

```
  string, number, boolean   that JSON type
  list, map                 an array, an object
  blob                      a blob: in input:, the blob; in args: and reply:, the name the model was shown
  any                       any value
  ? after the type          the name may be left out
```

A shape with `type: object` is the full form, and any other is the short form. The client fills out the short form when the definition is submitted. The short form of `args:` and `reply:` refuses a name it does not give, and that of `input:` takes it.

A `$ref` resolves only within its own shape. One that names a file or an address is refused when the definition is checked.

A shape may lead back to itself, and so describe a tree:

```yaml
args:
  type: object
  properties:
    name: { type: string }
    kids: { type: array, items: { $ref: "#" } }
```

A `$ref` that leads back with no part of the value between has no end, and a value checked against it fails.

An error names each place in a value that does not fit.

## Input

A definition's `input:` is the shape of what a run is started with. A definition without one takes any input.

1. The controller fills in each missing name that has a `default`, in the input and in each object that `properties` and `items` lead to. A default filled in is filled the same way.
2. The controller checks the filled input against `input:`.
3. An input that does not fit fails the run at its first step, naming each place, and nothing starts.
4. The filled input is the data of the `start` event, and what every expression reads as `input`.

```yaml
input:
  type: object
  properties:
    urls:  { type: array }
    depth: { type: number, default: 2 }
    fetch: { type: object, default: {}, properties: { retries: { type: number, default: 3 } } }
  required: [urls]
```

```
  started with                         input reads
  { urls: [a] }                        { urls: [a], depth: 2, fetch: { retries: 3 } }
  { urls: [a], fetch: { wait: 5 } }    { urls: [a], depth: 2, fetch: { wait: 5, retries: 3 } }
  { depth: 2 }                         the run fails: missing property 'urls'
```

A `default` that `properties` and `items` do not lead to from the top, such as one under `anyOf` or behind a `$ref`, is refused when the definition is checked, and so is a default that does not fit its own place. An entry of `$defs` that no `$ref` names is not read, and neither is a default in it.

## Jobs

A machine contains jobs, which do its work. A job is a script, a machine or a send, or it runs a command. A machine is named by its file (`machine:`) or by its location (`call:`), a send delivers an event and returns nothing, and a job with `command:` runs one of Corbie's commands, which the controller carries out as the client of the run's tree.

| Job | What runs |
|---|---|
| `script: ./fetch.js` | the script, on a runner |
| `machine: ./child.yaml` | the machine of that file, as a child run |
| `call: services/weather` | the machine at that location, as a run of its own whose result is the job's output, or the run there that answers the call (see Sending and calling) |
| `send: { to, event, data }` | nothing: the job delivers the event to a run and returns nothing |
| `command: submit` | no script: the controller runs the command of that name, as the client of the run's tree (see A job that runs a command) |

A script or a machine has an input, the permissions it may use, a limit on time, and optionally a restart policy. A script also has a limit on memory and tags that choose which runners may take it.

A program using Corbie as a library can list a definition's jobs, each with its place, such as `stages.a.job`.

A `timeout:` with an expression is filled in when its job is asked for, and `limits: { timeout: }` when the run starts; a filled value that is not a length of time fails the machine.

A job may be written where it is used or kept in its own file. A script is a file named by its path, and its job lists the files the script loads; a client sends them along with the definition.

The context is where a definition's files are read from:

```
  a tree                         the directory the client submits as the tree
  a single file                  the directory the client submits from, or the file's own directory for a file outside it
  a machine made while running   the files it was given
```

Every file a definition names is in the context or below it, and nothing outside it is read.

| A path written as | Is read from |
|---|---|
| `toolkits/net.yaml` | the context |
| `./tools/pve.js` | the directory of the file it is written in |

`../` and a path from the top of the disk are refused in a definition. A script that loads another with `require` names it from its own directory, with `./` or `../`, since a bare name there is a plugin.

No file leads back to itself. A machine file or an included file that names a file already being read is refused, with machines written in place between them as well, and the refusal names the chain: `b.yaml:3: tools.include: the definition leads back to itself: s.yaml -> b.yaml -> s.yaml`.

A machine as it is stored is at most 4 MiB, as much as a step may read of one stored definition, with a reference for each of its files and child definitions. One past it is refused at its place, by the client and by a job's `define`, and nothing is stored.

A YAML alias may not contain itself, and a file whose aliases make more than about 100 times what it writes, past 1000 values, is refused. That is the YAML reader's own check. Nothing else counts what a definition reads: what reading one costs falls on the process that reads it (see Permissions).

Every job has a name that says what asked for it: a stage, a state, a tool, an agent's `turn`. A hook's job has the name of the job it runs for and its own, as `refund.small`. A job's name has a suffix when other jobs have the same name:

```
get_title.0   one of several jobs asked for in one step
turn#2        the second time the name asked for a job in the run
get_title@2   the second attempt
```

- An item of a list adds its position from 0: `get_title.0`, `get_title.1`.
- A tool called twice in one agent turn has jobs named `shelf` and `shelf.1`, and a second preview before one turn is `preview.1`.

The record and every watcher use these names.

## Events

Everything a machine is given is an event, and every event has the same shape: a name, where it came from, and its data.

```
  start             the machine is started; its data is the input
  done              a job ended well; its data is the job's output
  failed            a job did not end well; its data is its error and whatever output it still gave
  a timer's name    the timer came due
  a ticket's name   an answer to the ticket
```

An answer to a ticket is marked as an answer, and no other event can be.

A job can also send events up while it is still going. A script does it by emitting a named value, and a child machine by sending an event to its parent. The two are the same thing and arrive the same way, as an event with that name from that job.

A parent can send a named event down to a child machine. Any other run is sent to by its address (see Sending and calling).

The client that owns a root's tree takes the place of its parent. It can send the root named events, and what the root sends up is written in its record, where the client and any watcher can see it.

Events from one run to another arrive once each, in the order they were sent. Nothing is promised between two senders. An event sent to a child that is not running is noted in the record as undelivered and fails nothing.

Each type handles an event in its own way, and its own area says which it acts on and which it ignores.

## Sending and calling

A machine sends an event to a run by its address, or calls a location and waits for the result or the answer.

| Address | Sends to |
|---|---|
| `{ at: devices/boiler }` | the run of a `singleton` location |
| `{ at: services/report }` | a new run of a `transient` location |
| `{ at: rooms/thermostat, key: kitchen }` | the run for that key at a `keyed` location, started if none is running |
| `{ at: devices/boiler, run: <ID> }` | one run by its ID, a child run included |

```yaml
# a statechart's send action
send: { to: { at: rooms/thermostat, key: "${event.data.room}" }, event: set, data: { celsius: 21 } }
send: { to: "${event.from}", event: applied, data: "${event.data}" }    # a reply to the sender
# a job of a flow stage or an agent tool
job: { send: { to: { at: devices/boiler }, event: set, data: { target: 12 } } }
job: { call: services/weather, input: { days: 2 } }
job: { call: sessions, key: "${input.user}" }
```

- A location in an address, a `send:` entry or a `receive:` entry is read from the tree's prefix, unless it starts with `/`, which is a full path into any tree. A name in it is not empty, `.`, `..` or `+`, and holds no `#`, backslash or control character.
- `job: { send: … }` ends `done`, with no output, once the message is written. A send that is not delivered fails the job with the reason, an event too large to write, past 256 KiB, among them. Beside `send:` it takes `approve:`, `meta:`, `allow:` and `deny:`, and no other field of a job.
- `at`, `key` and `run` may hold expressions, and `to` may be one expression that gives an address. An address is checked once it is filled in.
- `job: { call: <location>, key, input }` calls a location and waits, as the next table says. `call:` and `key:` may hold expressions, and `key:` is given only for a keyed location. A `call:` written as a mapping is refused with its location as `call:` writes it: `stages.read.job.call: a call is written as its location: call: services/weather`.
- A key is any text of 1 to 256 characters. It is written in the run's head, as a label is, so anyone who can list runs can read it, and it holds no secret.

| A call of | Goes to | The job's output |
|---|---|---|
| a `transient` location | a new run, with the input | that run's result |
| a `keyed` location, with `key:` | the run for the key, started with the input if none is running | the run's answer |
| a `singleton` location | its run | the run's answer |

A call of a keyed location or a singleton gives the run the event `call`, its data the input, as a send to `{ at, key }` or `{ at }` does:

1. `event.from` names the calling job: `{ at, run, job }`.
2. The data of the run's first send to that address is the job's output. That send needs no `send:` entry.
3. The job fails when the call is not delivered, when the run has no rule for `call` in the state it is in, and when the run ends without answering.
4. The job's `timeout:` limits the wait.

```yaml
# sessions.yaml: one run per user
statechart: sessions
lifetime: keyed
initial: open
states:
  open:
    on:
      call: { send: { to: "${event.from}", event: answer, data: { user: "${run.key}" } } }
```

- Cancelling the calling job, or ending its run, leaves the run it called running.
- A second send to the caller's address is noted as undelivered, and an answer that comes after the job was cancelled is dropped.
- A run keeps at most 256 calls it has not answered. Past that, the oldest call's job fails.
- No client, machine or script sends an event named `call`. A statechart's `on:` and `defer:`, and a file's `receive:`, may name it.

A send to a transient location's `{ at }` is a send to a key no other send names: it always starts a new run.

1. The event's data is the new run's input.
2. A statechart is then given the event, as a keyed run is. Any other machine takes no sent event, and is given only the start.

`receive:`, the depth limit, `event.from` and `limits: { runs }` work as for a keyed run.

A send or a call needs two lists to agree:

1. Every permission layer of the sender, its tree client's ceiling included, holds `send:<location pattern>` (see permission.md). A tree's own client needs none for its own tree.
2. The receiver's `receive:` accepts the sender.

```yaml
receive: [thermostats/*, client:panel]                                # for every event
receive: { set: [thermostats/*, client:panel], stop: [client:panel] }  # by event name
```

- With no `receive:`, a file accepts from every location of its own tree and from its tree's client.
- A written `receive:` replaces that with exactly its list. The tree's own client is accepted whatever the list says.
- A call is checked as the event `call`: a list takes it, and a mapping by its `call:` entry.
- An entry is a location pattern or `client:<name>`.

The controller writes the sender into `event.from`: `{ at, run }`, with `key` for a keyed run and `job` for a call, or `{ client }`. A send to it is a reply, and an address that names both a run and a key goes to the run. Anything about the sender in the data is only the sender's claim.

The controller writes the principal a client sent an event for into `event.principal`, and the principal a client started the run for into `run.principal` (see run.md):

- An event to the run's address and an answer to a ticket each have `event.principal`.
- Both are empty when the client named no principal, and for what another run sent or started.
- A principal is the client's claim. A machine whose conditions read one trusts every client its `receive:` admits, and every client that holds its ticket.

```yaml
on:
  approval:
    - { when: "${event.principal != '' && event.principal != run.principal}", go: approved }    # not the principal that asked
```

| What happens to a send | Result |
|---|---|
| the sender's own layers refuse it | `denied` |
| the receiver's `receive:` refuses it | not delivered |
| no running statechart can take it: it names a run that is no statechart's, a run that has ended, or a key that is empty or past 256 characters | not delivered |
| it would start a run at a location at its `limits: { runs: }` | not delivered |
| a run kept it under `defer:` and was cancelled or restarted | not delivered |
| it is named `start`, `done`, `failed`, `timer`, `call`, a timer's name or a ticket's name | not delivered |

A send action not delivered is noted in the sender's record, fails nothing, and the sender goes on; the note is written even after the sender has ended. A send job or a call job not delivered fails with the reason (see controller.md).

A run started by a send or a call:

- It is a root of its own tree's client and no child of its sender. Ending the sender does not cancel it, but cancelling a calling job cancels the transient run it called.
- It counts one level below its sender, and fails as it starts if that passes its own file's depth limit. A run that fails as it starts, such as one given data that does not fit its input, adds the reason to the sender's record.
- Its authority is its location's. The sender adds nothing to it and takes nothing away, but the input it gives may fill an allow scope within the receiver's own patterns and every ceiling.
- Its jobs take only its own file's hooks (see Hooks).
- It holds a copy of the blobs the event names, so it needs nothing of the sender's record.

For what a machine made while running may address, see [Words from outside](#words-from-outside).

## A job that runs a command

A job with `command:` names one of Corbie's commands, by the name the command line has for it. The controller carries it out as the client that owns the tree of the job's run, by the code that takes that client's own message, and the job's output is what the client would be given.

```yaml
job:
  command: submit
  input: { at: /house, tree: "${stages.build.output.tree}" }
  allow: [at:/house]
```

| `command:` | `input:` | Needs | Output |
|---|---|---|---|
| `export` | `at`, a tree's prefix | `at:<prefix>` | `{ at, version, files }`, each file a blob by its path |
| `submit` | `at`, and `tree`, which `trees.build` gave | `at:<prefix>` | `{ version, missing, untrusted }`, as a submit's receipt gives them |
| `ls` | `at`, a prefix, and optionally `limit`, from 1 to 1000 and 100 by default | `runs:<prefix>` | `{ runs }`, each as `corbie run ls --json` gives it, the newest first |
| `show` | `run`, a run's ID, and optionally `record` | `runs:<prefix>` at or above the run's location | the run as `corbie run show --json` gives it; where `record` is true, with `record`, a blob that holds the entries of its record |

- The job has an input, the permissions it may use and a limit on time. No runner takes part, and no script runs.
- The command is all the job names: `input:` is filled as any job's is, and `command:` is written out.
- A refusal the client would be given fails the job, with the controller's words as its error.
- `ls` and `show` give the runs in the trees that client owns. A run in another client's tree is refused, also where its file's `read:` lists the client.
- `show` gives a run that has started at a location. A run waiting to start, a refused start and a client's call into another client's tree are refused.
- `ls` gives at most 100 runs by default.
- A record is at most 4 MiB. `show` with `record` fails for a larger one, with the reason.
- The command is carried out while the job waits. A job that timed out, or was cancelled with its run, before the controller took its submit records nothing.
- A machine made while running has no such job: one that asks for it fails.

A flow reads a tree, changes it in a script and submits it in three stages (see [Plugins](plugin.md#trees)).

## Children

Larger machines are built from smaller ones: a job starts a child, and the child's ending is one event to its parent. A child never outlives its parent: when a machine ends or is cancelled, every script job and every machine below it is cancelled. A run started by a send or a call is a root and no child of its sender.

A script or an agent can make a definition while a machine runs, and run it as a child:

1. The definition is filled out, checked and stored exactly as one sent by a client is, in the process of the job that defines it (see Runner).
2. It is checked again when a job starts it, as any definition is, with whether its marked jobs have a `before` hook, since that depends on what is above it.
3. Each of its steps is taken in a process of its own (see Controller).

By default a root may have sixteen levels of machines below it, and a hook that is a machine uses a level like any child. A definition may limit how many jobs a run starts. A job past either limit fails and is not restarted.

## Waiting on the outside

A machine waits for a person or an outside system with a ticket: a random value that gives the right to answer one question, once.

1. A state issues the ticket, and the step makes its value.
2. The machine, or the client that owns the run's tree, hands the value to whoever should answer.
3. That person or system answers with any client, naming the run and the ticket and giving a value.
4. The answer arrives as an event with the ticket's name. No other event is taken under that name.

The ticket is the authority: any client that holds it may answer, and Corbie does not check who did. What an answer says about who gave it is the answerer's word, which the machine's definition checks or does not. The receipt for an answer says whether it was the one taken.

Services that carry questions to people, such as a chat program, are clients at the edge and no part of Corbie.

## Hooks

A hook is a job that runs before another job starts, or after it has ended. A definition names its hooks under `hooks:`, and they are for the jobs of its machine and of the machines below it.

1. A machine asks for a job. The controller holds it, and runs each `before` hook whose `when:` holds, one at a time.
2. A hook that returns `{ ok: true }` lets the job go on to the next. Any other result, or a failure, denies the job.
3. The job starts once every one of them has returned `{ ok: true }`.
4. When the job ends `done`, each `after` hook whose `when:` holds runs, and then the machine is given the outcome.

```yaml
# refunds.yaml
flow: refunds
hooks:
  small: { before: { script: ./small.js } }
stages:
  refund:
    each: [20, 900]
    job: { script: ./refund.js, input: { amount: "${item}" } }
output: ${stages.refund.output}
```

```js
// small.js
return { ok: input.job.input.amount <= 100, note: "over 100" }
```

```
output: [{"item":20,"output":"refunded 20"},{"error":"the hook small refused it: over 100","item":900}]
```

| Field of a hook | What it says |
|---|---|
| `before:` | a job, which runs before a job starts |
| `after:` | a job, which runs after a job has ended `done` |
| `when:` | a condition on the job: the hook runs for the jobs it holds for, and for every job by default |

A hook writes one of `before:` and `after:`. Its job is a script, a machine, a call or a send, as any job is. A hook's name is a name, and not `cancel`.

### What a hook returns

| A hook returns | Before a job | After a job |
|---|---|---|
| `{ ok: true }` | the job goes on | the machine is given the job's output |
| `{ ok: true, input }` | the job goes on, with that input | |
| `{ ok: true, output }` | | the machine is given that output |
| `{ ok: false, note }`, any other result, or a failure | the job never starts, and fails as `denied` | the job fails |

- A refused job's error holds the hook's name and its `note`. Its machine may handle it like any other failure.
- A hook that is refused a permission passes the denial up unchanged: the job fails as `denied`, and the refusal names the hook, as `the hook "small" in the definition of "refunds"`.
- A hook whose `when:` cannot be evaluated, or whose job cannot be filled in or started, refuses the job as one that returned `{ ok: false }` does.
- A send returns nothing, so a hook that is a send refuses nothing.
- A changed input changes no permission: a job's `allow:` is filled before its hooks run.
- The record holds each hook's result, so it shows a changed input and a changed output. The machine is not told of a changed input: a stage's own values, and an agent's conversation, hold what was first asked for.
- An `after` hook changes what the machine is given. The record still holds the job's own output.

### What a hook reads

A hook's expressions read the `input`, `values` and `run` of the machine that declares it, and `job`. An `after` hook's read `output`, the job's output. A hook that writes no `input:` is given `{ job }`, and after a job `{ job, output }`.

| `job.` | What it is |
|---|---|
| `name` | the stage, state or tool that asked for the job |
| `run` | the run the job is a job of: `{ id, machine }`, where `machine` is the name its definition gives, as `report` for `flow: report` |
| `input` | the input the job is given |
| `allow` | the permissions the job declares |
| `approve` | true when the job is marked for approval |
| `meta` | the job's `meta:` |
| `script`, `machine`, `call` or `send` | what the job runs |
| `tool` | for an agent's tool call, `{ name, args, said }`, with `toolkit` for a toolkit's tool and `open` for an open (see agent.md); for a job of a toolkit, `{ toolkit, name, args }`, and `said` where its request gives it (see toolkit.md) |

A hook's `allow:` scopes are filled from the declaring machine's input and values, and never from `job`. A hook's job is a job of the definition that declares it, for every job it runs for: a script, a call or a send has that definition's `allow:` and `deny:` with its own, and it runs with the layers of that machine.

### Which jobs

- A hook with no `when:` is for every job, an agent's `turn` among them. A hook's own job takes no hook.
- Every hook whose `when:` holds runs for a job: its own machine's, in the order of their names, then those of each machine above, the nearest first. A machine adds hooks and takes none away.
- A hook runs once for one job.
- A machine run as a hook takes no hook from above it, and no event from the machine whose job it runs for.
- A hook's `machine:` is named by its file. An expression there is refused: it would give a machine made while running.
- A run started by a send or a call takes no hook from its sender, so no run changes a job in another tree.
- A machine made while running writes no hooks: one that does fails as it starts. The hooks above it are for its jobs (see [Words from outside](#words-from-outside)).
- A hook that is a machine uses a level, as any child does. A hook's job is a job its run starts: it is counted against `limits: { jobs: }`, and a hook past the limit refuses its job.
- A job that is no longer wanted while a hook runs for it is dropped, and the hook's job is cancelled.
- A hook has no time limit of its own: its job's `timeout:` is how long it may take.

A hook from above is how a machine changes a job in a machine it runs and did not write:

```yaml
# mine.yaml
flow: mine
hooks:
  quiet:
    before: { script: ./quiet.js }
    when: "${job.name == 'post'}"
stages:
  report: { job: { machine: ./vendor/report.yaml, input: { customer: acme } } }
output: ${stages.report.output}
```

```js
// quiet.js
return { ok: true, input: { ...input.job.input, channel: "#test" } }
```

`post` is a stage of a machine that `vendor/report.yaml` runs. It posts in `#test`.

### Approval

A job can be made to wait for a yes before it starts. A job is marked for approval by `approve: true`, or when it declares a permission that its machine, or a machine above it, lists in `approve:` (see permission.md). Being approved gives a job nothing it was not already allowed.

- `job.approve` is true for a marked job, so a hook with `when: "${job.approve}"` is for the jobs that wait for a yes.
- A marked job that no `before` hook's `when:` holds for is denied.
- A run whose definition marks a job, and that has no `before` hook in it or in a machine above it, is refused as it starts. A client's start starts nothing, and a child run, or one a call or a send starts, fails with status `error`. A machine made while running is not refused: its marked job is denied when it is asked for.
- A file in a tree that marks a job and has no `before` hook is recorded all the same, since it may run as a child under another machine's hooks.
- A call or a `job: { send }` is a job, and declares only `send:` to the location it names, so `approve: [send:…]` marks it when the list names that location. A statechart's send action is no job, and takes no hook.

Waiting for a person happens inside the hook, typically a statechart that issues a ticket and ends with `{ ok }`.

### Meta

A job may write `meta:`, data of any kind. Hooks read it as `job.meta`, and Corbie gives it no meaning. A tool says where it is approved, and one hook asks there:

```yaml
# toolkits/orders.yaml
toolkit: orders
description: Orders and refunds.
tools:
  refund:
    description: Refund an order
    args: { order: number, amount: number }
    job: { script: ./tool.js, input: { args: "${args}" }, approve: true, meta: { channel: "#orders-team", approvers: "orders:approve" } }

# helper.yaml
tools:
  orders: { machine: ./toolkits/orders.yaml }
hooks:
  team:
    when: "${job.approve}"
    before: { script: ./ask-in.js, input: { channel: "${job.meta.channel}", approvers: "${job.meta.approvers}", tool: "${job.tool.name}", args: "${job.tool.args}" } }
  finance:
    when: "${job.approve && job.tool.name == 'refund' && job.tool.args.amount > 100}"
    before: { script: ./ask-in.js, input: { channel: "#finance", approvers: finance, tool: "${job.tool.name}", args: "${job.tool.args}" } }
```

- A refund of 20 is asked about in `#orders-team`. A refund of 900 is asked about in `#finance` too, and starts only when both return `{ ok: true }`.
- A marked tool whose `meta:` lacks what a hook reads is denied: the hook cannot be filled in.
- A job of a machine made while running gives hooks no `meta`, since a script or a model wrote it.

## Words from outside

A definition made while running, which a script or a model wrote, is words from outside: no owner wrote it. It names no hook and no address, and each of its steps is taken in a process of its own (see Controller).

- A machine made while running may address only its parent and its children. One that sends to an address or calls a location fails then.
- The hooks above a machine made while running that were not made while running are for its jobs, and it gives hooks no `meta`. One that writes `hooks:` fails as it starts.
- A machine made while running writes the names of its jobs and tools, so a hook whose `when:` reads `job.name` or `job.tool` may not run for them. One whose `when:` reads `job.approve`, which the controller works out, does.
- The tools and toolkits a toolkit's job gives are words from outside too. Corbie keeps each one's kind, its name, its description and the shape of its arguments, as data: no step compiles them, and nothing else is read from them (see toolkit.md).

## Failure

A job fails with an error, by running out of time, by being denied, or by being cancelled. A denial says what was refused, which layer refused it and what would fix it, and passes through a machine to its parent unchanged.

By default nothing runs again: a job runs again only by its `restart:`. The policy is on the job and not on what it runs, so a definition says only what a machine does, and a machine is restarted by wrapping it in a job.

```yaml
job: { script: ./fetch.js, restart: { limit: 2 } }

job:
  machine: ./listen.yaml
  restart: { after: always, limit: 5 in 1h, delay: 1s to 5m }
```

| Field | What it says | Default |
|---|---|---|
| `after` | `failure` restarts after an error or a timeout, and `always` after the job ends well too | `failure` |
| `limit` | how many restarts: a number, or a number in a length of time | no limit |
| `delay` | the wait: `1s to 5m` doubles from the first to the second, and `30s` is the same each time | `1s to 5m` |

- The controller restarts a job with the input it was first given, and not the input a hook gave in its place. A machine job restarts as a new child run, from its start.
- A denial and a cancel are never restarted, so a job cancelled by hand stays stopped.
- A call or a send that is refused or not delivered is never restarted, at a transient location, a keyed one and a singleton alike. A call whose run ran and failed, or ended with the call not answered, is.
- A delay that doubles starts again once an attempt has stayed up for twice its longest wait.
- The machine sees only the final outcome, which is the last attempt's once the limit is passed. The record shows each attempt.
- Every value an attempt emits is delivered, so a job that repeats itself delivers its values again.
- A job with `after: always` and no limit gives its machine no outcome, so a stage that waits for it never ends.
- A restart after a failure is the same job. Its `before` hooks do not run again, and it is not counted against `limits: { jobs: }`.
- A restart after a job ended well is a new job. Its `before` hooks run again, it has a new request name, and it counts against `limits: { jobs: }`.
- A hook's job that ends well is final, whatever its policy says.

A machine reacts to a failure as to any event. A failure it has no rule for fails the machine, and its own failure is the event its parent receives. If a step itself fails, the run fails.

## Machine types

A type is an extension like any other. It supplies the shape of its definitions, the filling-out of its short forms, the check of its definitions, its step, the state of its run a watcher is shown (see Runs), and its page of the manual. Everything in this area is supplied by Corbie, the same for every type, and no type has its own version of any of it.

- A type that takes shapes from outside as it runs reports that it does, from a definition read as plain JSON.
- A type whose runs read, at their first step, the machine recorded at a location names those locations, from a definition read as plain JSON.
- A type may give, from a run's definition, state and input, the value that run hands to the run a submit starts in its place.
