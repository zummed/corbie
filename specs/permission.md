# Permissions

A job can do nothing outside itself unless it is permitted. This area is how a permission is written, who can give and limit one, and how it is checked.

## Writing one

A permission is a kind and a scope: `fs.read:/srv/reports/**`, `net:api.github.com`, `exec:git`.

There are nine kinds.

| Kind | Allows | Scope |
|---|---|---|
| `fs.read` | reading files | a path |
| `fs.write` | writing files | a path |
| `net` | connecting to a host | a host, with a port if it matters |
| `exec` | starting a program | a program's name or path |
| `env` | reading a variable of the runner's | a name |
| `secret` | sending a secret somewhere, and what that destination needs | a secret's name and a destination |
| `send` | sending to or calling a location | a location |
| `at` | submitting a tree at the prefix, exporting its files and reading its runs; in a client's ceiling, also sending within it and setting secrets and values there | a prefix, starting with `/` |
| `runs` | reading the runs at the prefix or under it | a prefix, starting with `/` |

A scope is one of four things, matched the same way wherever it appears: a path, a host, a name, or a location. Any of them may use `*` for a part.

- A host with no port means every port, and a host of `*` means every host.
- A host written as an address, `10.0.0.*`, matches no name.
- An IPv4 address is written with its four parts, and `net:10.*` is refused where it is written.
- A path is checked where it really points, after links are followed.
- A link that is removed or moved is checked itself, so a path with no `*` names both the link and where it points.

A location is a name in the store. Its parts are matched as a path's are, but no link is followed and case counts on every system.

- No part of a location is empty, `.`, `..` or `+`, and none holds `#`, a backslash or a control character.
- A location itself, as a tree's prefix, a location sent to or one a secret or value is set at, holds no `*`, which only a pattern holds.

In a definition a location is read from the tree's prefix by default, and as a full path when it starts with `/`; `../` is refused. In a ceiling or a start's list it starts with `/`.

On Windows:

- A path starts with its drive or share and is written with `/`, as `C:/Users/sam/**` or `//server/share/**`.
- A path with a leading `/` and no drive is on whichever drive is current, so as a scope it matches nothing, and a script that names it is refused.
- A path and a program's name match in any case, and a program's name matches with or without `.exe` or `.com`.
- A program named without its extension is found as its `.exe` or `.com`, and never as a batch file, whose arguments cmd.exe reads again as commands.

Kinds are gathered into groups: `network`, `disk`, `exec` and `env`. A group allows every scope of its kinds, and `send`, `at` and `runs` are in no group.

`all` allows everything, secrets, `send`, `at` and `runs` included, and means the same in every layer. Being allowed a secret is not the same as being sent it: a job is sent only the secrets its definition names (see Secrets).

## Layers

What a job may do is set by several layers, each written by a different hand.

```
the job in its definition    allow: [network, fs.read:/srv/**, exec:git]
the start                    allow: [network, fs.read:/srv/reports/**]
the client's ceiling         [network, disk]
the runner's ceiling         [disk, exec]

the job may                  read under /srv/reports
```

- A **definition** gives each script it runs its permissions: a list for the whole definition and more for each job.
- A **start** may narrow the whole run with a list of its own.
- A **parent** may narrow a child with a list on the job that starts it.
- The **client's ceiling** is set by the controller's owner, and the one that applies is that of the client that owns the run's tree.
- The **runner's ceiling** is set by the runner's owner.

Every layer is the same thing, a list to allow and a list to deny, and every layer is read the same way: what its deny list matches is refused, what its allow list matches passes, and anything else is refused. A job may do something only if every layer passes it. So a layer can narrow what is above it and can never widen it.

A start or a parent's job that carries no list adds no layer. A child machine that a definition names came with that definition and is the same author's words, so it runs with what its own definition says, and its permissions are not written out again where it is used.

```
parent                       the child's job may
  job: { machine: ./child.yaml }                              what child.yaml allows
  job: { machine: ./child.yaml, allow: [fs.read:/srv/**] }    what child.yaml allows, within /srv
  job: { machine: ${stages.plan.output} }                     nothing
  job: { machine: ${stages.plan.output}, allow: [net:a.example] }    what the made machine allows, within a.example
```

A machine made while running is not its parent's author's words: a script or a model wrote it. It is always narrowed by the job that starts it, and with no list it is allowed nothing. Everything below it is made while running too, and its steps are taken in a process of their own (see Controller).

Which hooks run for a made machine's jobs, and what it may address, is under Words from outside (see [Machines](machine.md#words-from-outside)).

The scope of a definition's allow entry may be filled from the machine's input, as in `fs.read:${input.dir}/**`. It reads nothing but the input, and since every layer above still applies, an input can choose a place within a limit and never move the limit. A value set at the run's location fills a scope the same way, as in `net:${values.HUB}` (see secret.md).

What fills a scope names one place: a value that holds `*` or a `..` part is refused.

## Where a run's authority comes from

A run's authority comes from its location, the path of its file under its tree's prefix:

```
its file's allow: and hooks:      what its jobs may do, and the hooks that run for them
its tree's client's ceiling       the most any run in that tree may do
secrets and values                those set at its location or above; the nearest wins (see secret.md)
```

- A start's list, a parent's job list and the runner's ceiling narrow it, as in Layers.
- A sender or a caller adds nothing to a run's authority and takes nothing from it. The input it gives may fill an allow scope, within the receiver's own patterns and every ceiling.
- A child started by `machine:` runs at its parent's location. A machine made while running runs at the location of the job that starts it.
- A made machine's sends would carry that job's location in `event.from`, which is why it addresses no other run.

A tree belongs to the client that first submitted it. Only that client submits there and cancels the runs at its locations, only it and the controller's owner remove the tree, and it and the clients a file's `read:` lists read them (see Reading). A client submits trees only at prefixes its ceiling's `at:` entries match.

```
work$ corbie client card | ssh ctl corbie controller enrol - --ceiling "at:/work,network,secret:*@*"
shop$ corbie client card | ssh ctl corbie controller enrol - --ceiling "at:/shop,send:/work/services/lookup,network,secret:ANTHROPIC_KEY@*"
```

- An `at:` entry is a `send:` entry for every location at or under its prefix, so each client's runs send within its own tree.
- The shop client can call `/work/services/lookup`, and cannot submit at `/work` or cancel the runs there.
- A run of `/work/services/lookup` has the work client's ceiling and the secrets set at its location, whoever called it.

## A job that runs a command

A job with `command:` runs a command as the client that owns its run's tree, where every layer of the job holds the permission the command needs (see [Machines](machine.md#a-job-that-runs-a-command)).

```
the job in /builder/change      command: submit, input: { at: /house }, allow: [at:/house]
the client's ceiling            [at:/builder, at:/house, network]

the job may                     submit /house
```

| Permission | Allows |
|---|---|
| `at:<prefix>` | `export` and `submit` of the tree at the prefix |
| `runs:<prefix>` | `ls` and `show` of the runs at the prefix or under it |

- The job acts as the client that owns the tree of its run. A tree another client owns is refused, and so is a run in another client's tree, also one whose file's `read:` lists that client.
- A refusal names the command, as `command submit: at:/house was refused by the job "submit" in the definition of "change"`, and the line to add.
- An `at:` entry is a `runs:` entry for its prefix, so a job allowed to submit a tree reads its runs.
- A job allowed `runs:` and no `at:` reads runs and changes nothing.
- The runner's ceiling takes no part, and holds neither kind: the controller carries the command out.
- No group holds `at` or `runs`, so a job has one only where its definition writes it or `all`. A start's list that narrows a run holds the entry for a command the run runs.
- A machine made while running has no such job, so a model does not give itself either.
- `approve: [at:/house]` marks each job that declares it, as it marks a job that declares any other permission.

## Sending and calling

A send or a call is checked on both sides:

1. Every layer of the sender holds a `send:` entry that matches the receiver's location, its client's ceiling included. Otherwise the send is `denied`.
2. The receiver's `receive:` accepts the sender. Otherwise the send is not delivered: a send action is noted in the sender's record and fails nothing, and a send job or a call job fails.

- A statechart's send action is checked against the chart's layers.
- The runner's ceiling takes no part, since no runner sends.
- A client sends to and calls the runs of a tree it owns with no `send:` entry, whatever their `receive:` says, since it can cancel and submit them already.
- A parent run and its children send to each other with no `send:` or `receive:` entry.

`receive:` is written in the receiver's file:

| `receive:` | Accepts |
|---|---|
| none | every location of its own tree, and the client that owns the tree |
| `[thermostats/*, client:panel]` | those senders, for every event |
| `{ set: [thermostats/*, client:panel], stop: [client:panel] }` | each event from its own list only |

An entry is a location, read as in a definition, or `client:<name>`. It matches the sender's location or the client that sent, never a run's ID. A written `receive:` replaces the default whole, so an event a mapping does not name, and a call, are accepted from no sender but the tree's client.

```yaml
# work/services/lookup.yaml             location /work/services/lookup
flow: lookup
receive: [agents/*, /shop/helper]
input: { customer: string }
stages:
  find:
    job:
      script: ./lookup.js
      input: { customer: "${input.customer}" }
      allow: ["secret:DB_PASSWORD@net:db.internal:5432"]
output: ${stages.find.output}

# shop/helper.yaml                      location /shop/helper
agent: shop-helper
input: { question: string }
model: { name: claude-sonnet-5-5, secret: ANTHROPIC_KEY }
prompt: ${input.question}
tools:
  customer:
    description: Look a customer up by their number.
    args: { customer: string }
    job: { call: /work/services/lookup, input: { customer: "${args.customer}" }, allow: [send:/work/services/lookup] }
```

- The call from `/shop/helper` passes the tool's `allow:`, the shop client's ceiling and the lookup's `receive:`.
- A call from `/shop/other` is refused by the lookup's `receive:`, and the call job fails.
- The controller writes the sender into `event.from`. Anything about the sender in the data is only the sender's claim.

A gateway acts as the client its caller's token names, and a request to it is a call to a location by that client, checked as above (see client.md). The file's `receive:` lists `client:<name>` for that client, or that client owns the tree.

## Reading

Every client reads every head; everything else is sealed to the clients that may read the run. A file's `read:` lists the clients, beside its tree's, that read its runs.

```yaml
# home/door.yaml                        location /home/door
statechart: door
read: [client:wall]
receive: [client:wall]
```

- The controller seals every entry of the record of a run at `/home/door`, and of every run below it, to itself, the tree's client and `wall`. The run's head lists `wall`.
- `wall` reads what the record holds: the input, the output, emits, tickets, the definition and the values set at its location or above. No record holds a secret.
- `wall` does not own the tree. It submits nothing there and cancels nothing, and it sends to the runs as `receive:` and its ceiling's `send:` allow. The controller writes `{ client: wall }` into `event.from`.
- A run keeps the list it started with. The controller seals nothing to a client it does not trust, and the head still lists the name; the submit's receipt names it.

## Checking

The check is made at the moment a script acts, in one place (see Plugins):

1. A plugin asks Corbie for a way to connect, a path, a program or a variable.
2. Corbie checks every layer and notes what was used.
3. Corbie hands over the thing, or refuses.

A plugin never checks a permission and never opens anything by itself. A tree is the one thing the controller checks: when it sends a job the tree's files, and again when it takes the tree the job submitted.

A connection is checked by the name asked for and again by the address it resolves to, and only a checked address is connected to. Where a service hands out further addresses, each is checked the same way.

## Refusals

A refused call stops the job with the status denied. Every refusal says three things: what was tried, which layer refused it, and what would fix it, down to the line to add or the command to run.

- The fix for a ceiling names the command and the one line, and never shows the rest of the ceiling.
- A denial passes up through parent machines unchanged, so the fix is shown to whoever can make it.

## Approval

A definition may list in `approve:` permissions a job may use only after a yes:

1. Before any job in that machine, or in a machine below it, starts, the permissions it declares are read against the list.
2. A job that declares one of them, or a group that contains one, is marked for approval, exactly as a job with `approve: true` is.
3. A marked job starts only after a `before` hook (see Machines).

Whether a job is marked depends on what it declares alone, before anything is sent for it.

- A called run takes only its own file's hooks: one that marks a job and has no `before` hook of its own is refused as it starts.
- A call and a `job: { send: … }` are jobs, so the caller's `approve: [send:…]` marks them.
- A call or a send job declares only `send:` to the location it names, so `approve: [send:a]` marks a call to `a` and not one to `b` in the same machine.
- A statechart's send action is no job, and is never held.

Approval only ever holds. An approved job gets exactly what its layers already allowed, and no hook gives a job what a layer refuses: the input a hook gives a command is checked as the job's own is. A job never stops halfway to wait for a person.

## What a job used

Every job's result lists the permissions it used, and a run's list holds `send:` and the location for each send and call it made. That gives a way to go from loose to strict: run with everything allowed, read what was used, and write that into the definition. Those entries allow the job everything it did.

## A job allowed nothing

A job with no permissions still has its input and its result, plain computation, making and reading blobs in its own run's record, what it emits, and defining machines. Its own process reads a machine it defines, under the job's time and memory limits, so what that costs falls on that job alone (see Runner). The limits every definition has also apply (see Machines):

- No file leads back to itself.
- A machine as it is stored is at most 4 MiB.
- A YAML alias may not contain itself, and a file whose aliases make more than about 100 times what it writes, past 1000 values, is refused.

A machine a job made runs only when a job starts it, which takes `machine: ${…}` in a running machine's definition. A script cannot start a machine.

Each step of a made machine is taken in a process of its own, with a limit on its memory and its time (see Controller):

- A step past either limit fails that machine and nothing else.
- That process checks the definition again and takes nothing a job's process said on trust.
- A bug in what that process runs harms that process and no more: the controller takes from it only what a definition could say, and works out every name, runner and flag itself.

## What Corbie does not defend against

A script acts outside itself only through the kinds above, and those are checked. Beyond that, these are true. `corbie manual limits` states those of runners, definitions, addresses and the store.

- A program a job starts does its own reading, writing and connecting, as the runner's user. The permissions govern the start and nothing after. A runner's owner can put a box around started programs (see Runner); Corbie does not build one.
- A job allowed `runs:/house` reads the record of every run at `/house` or under it in a tree its client owns: each input, output, emit and ticket. A ticket's value is the right to answer it.
- A job allowed `at:/house` writes every machine of `/house`, with each `allow:` there. It does all that the client's ceiling allows, with the secrets and values set at `/house` or under it, and its expressions run in the controller's own process, as an owner's do. A ceiling of `all` gives such a job everything.
- A model through `corbie mcp` runs every command of Corbie's, as the user who started `corbie mcp`. `--allow` gives it only the commands named.
- A model allowed `test` runs each script it writes as that user. Under `corbie test` the ceilings allow everything, so the only limit is the `allow:` lists the model wrote.
- A permission to connect to a host governs the connection and nothing sent over it. A job allowed an MCP server can call any of its tools; what a call can do is set by the credentials the server is given.
- A toolkit at a location uses its secrets for every caller its `receive:` accepts, which by default is every location of its tree. What a caller gives as its input is the caller's claim, and so is the `state` of a resume or a cancel: a caller that has another caller's state can resume or cancel that work.
- The name, the description and the instructions of a toolkit or a tool in another tree, or of one a toolkit's job reads from a server, are that owner's words, and the model reads them as it reads a tool's result. They change when that owner changes them. They are no control: what an owner must enforce is in its permissions and its hooks. The digest of a skill's file is the server's word too.
- A job that may read the runner's own files can read the runner's key, and with it every job sent to that runner.
- A runner takes a job only of a run at or under its prefixes, and the run's location is the controller's word. A controller can send a runner any job it signs.
- Whoever may read an identity's object in a bucket has that party's keys. Corbie does not check the bucket's policy.
- A script allowed to connect to a secret's destination can learn the secret from the other side.
- A tool that a model's own program runs for itself, where a definition has switched one on, is not checked by Corbie: it has everything its group allows, and only its use is noted (see Models).
- A plugin is trusted. One that opens something by itself, or uses a library that reads the computer's settings unasked, is a hole, and only review prevents it.
- Whether a connection is encrypted is known to Corbie when Corbie does the encrypting. Where a service's own protocol does it, that is the plugin's word.
- A job cannot listen for connections. Nothing a job opens outlives the job.
- A served directory's wire is private to the two computers. Someone on the network between them can see that they talk and how much, and can hold work up or cut it off, and nothing else (see Store).
- A runner or a client that a served directory's controller trusts can fill the serving computer's disk with values. A client's listing of the records reads every file in them, so many listings at once slow every run. Corbie limits neither (see Store).
- An owner's expression runs in the controller's own process. Nothing limits its memory, and its one second stops its own code and not a call to something built in, so `'a'.repeat(2**40)` ends the controller and a regular expression that backtracks holds a step without end. An owner can do this to a controller that takes their definitions. Only a definition a client submitted has its expressions run in the controller's own process; a definition a job stored runs in a process of its own (see Controller).
- An owner's expression is read and compiled in the controller's own process, and nothing stops that. Reading `=>` nested in what comes before another takes twice as long with each, and so does compiling a chain of `&&`, `||` or `??` whose left sides are fixed, so forty of either never finish. 4 MB of brackets ended a client for want of stack in 2.4 seconds, and the controller reads an expression with the same code.
- Nothing limits what reading a definition costs the process that reads it. An owner's definition costs this to their own client and controller. A job's costs that job, and past its limits the job fails and the runner goes on: 4 MB of brackets in a define ended the job's process, and 20 levels of files that each name the next twice ran to its time limit. These were measured reading and checking each:

```
  400 KB of brackets in one expression               2 seconds     1 GiB
  4 MiB of YAML that writes [1,1,…]                  2.3 seconds   660 MiB
  4 MiB of YAML that writes [{a},{a},…]              2 seconds     1 GiB
  14 levels of files that each name the next twice   3.9 seconds   230 MiB, twice that with each level
```

- Two clients whose ceilings match one prefix each set secrets and values there while it holds no tree. What one set stays when the other submits a tree there, and that tree's runs use it. Either removes all of it with `corbie run remove`, as each could remove it name by name. The controller's owner gives each client its own prefix.
- Whoever holds a token of a gateway is the client the token names, for everything a client does. With a token of a client whose ceiling has `at:`, they read the files of that client's trees, submit a tree and run any script within that ceiling.
- A gateway answers a page of any website. A page that has a token is the token's client, and a page that has none is refused.
- A gateway started with `--serve` starts a run for each request, from whoever can connect to it. Corbie limits neither how many nor how often. A request does only what the machine at the location does with its input.
- A request's headers, its cookies and its `Authorization` among them, are the input of the run a gateway started with `--serve` starts, and are in its record.
- A secret or a value set through a gateway is read by the gateway's process on its way to the controller.
- Whoever controls a gateway's computer is every client the gateway acts as: it holds their keys.
- A gateway trusts its OIDC issuer. Whoever the issuer signs a token for, with the gateway's audience and a client's name in the claim, is that client, and the principal is what the issuer wrote.
- A principal in a cause is the client's claim. A client writes any principal, or none. A machine whose expressions read `event.principal` or `run.principal` read that claim.
- A client browsing the store sees that runs exist, their heads, and how many entries each record has, with their sizes and times. It opens only what is sealed to it.
- A client a file's `read:` lists reads the tickets of the runs there, and so can answer them, as any client that holds a ticket can.
- A client taken off `read:` still opens what was sealed to it, and the runs still running keep the list they started with until they end.
- What is at a location is not secret from those who may send there. A run whose layers allow `send:` to a location learns from an undelivered note or a failed call, before `receive:` is read, whether a file is recorded there, its lifetime, whether its singleton is running and whether the location is at its `limits: { runs }`. A client learns from a refused start or call whether a file is recorded at a location and the client whose tree it is in, whatever its ceiling, and the location's lifetime and whether it is at its `limits: { runs }` when its ceiling allows `send:` there.
- A run whose tool calls a location in full, and whose call there would pass, learns the description and the shape of the input of the machine there.
- Machines made while running that each use a step's whole time delay other machines: a pass waits for four of those steps at a time, up to 10 seconds, and every other run pays that in each pass it needs. Beside four such machines, a run of 20 ms took 10 seconds.
- A step that asks for as much as fits in its 4 MiB delays other machines for as long as carrying it out takes.
- A host with less memory than four steps' 4 GiB stops a step's process or the whole controller. The step is then taken once more, and its machine fails.
- A stored definition is read as plain JSON by the controller, to keep or copy what it names and, for a made machine, for what its answer may not say. Each is at most 4 MiB, is read once in a pass, and nothing in it is compiled or evaluated.
- A value is checked against a shape in time and memory that grow with the size of both, and nothing limits a shape. An owner's shape costs this to the controller. A made machine's shape stops at the step's limits. No step compiles a shape a toolkit's job gives. These were measured with a value of 256 KiB, except in the row that gives how many numbers the value holds:

```
  a list of texts against items: { type: string }    0.07 µs for each character
  the same list with every item wrong                0.3 seconds, and an error of 4.8 MiB
  numbers against nine $refs of 200 types each       119 seconds
  3000 such numbers, every one wrong                 ended a process at 2.8 GiB
  forty $refs that each name the next twice          never ends
```

Jobs that must be kept apart go to different runners. A runner enrolled with `--at` is sent only the jobs of runs at or under its prefixes.
