# Client

A client starts runs and reads what happened to them. This area is the client as a Go package, and the three things built on it and on nothing else: the command line, the gateway and the server for models.

## The package

The client is a public Go package in the Corbie repository. An application written in Go uses it directly. Everything else Corbie offers a client goes through it, so there is one behaviour and one set of words for all of them.

It does two kinds of thing.

It **sends**: submit a tree, export a tree, remove a tree, start a run of a location, cancel runs, send an event, answer a ticket, set, remove and list its secrets and values.

To submit a tree, the package:

1. Reads every file.
2. Writes each machine out with its includes resolved and its short forms filled out.
3. Checks the whole, and reports everything wrong at once.
4. Uploads the definitions, the files they name and every file of the directory side by side, a bounded number at a time.

A start names a location and may carry input, labels, a list that narrows what the run may do, and a timeout. Any value in the input may be a file, and the start is sent once every file is in the store.

A label is `name=value`, or `name` alone with the empty value. A name is 1 to 256 characters, with no whitespace and no `=`, and a start gives each name once. The package reads labels written as text, for the command line, the gateway and `corbie ui`, and refuses a name given twice, naming it.

The command line and the gateway give a file at a place in the input, written as a run shows a blob's place:

```
corbie run start /thumbs --input '{"files": [{"name": "a"}, {"name": "b"}]}' \
  --input-file 'files[0].file=a.txt' --input-file 'files[1].file=b.png'
```

- A map or a list on the way to the place is made where the input has none.
- A list takes a new item at its end, and a place further on is refused.
- A place that holds null takes the file, and a place that holds another value is refused.

It **reads**: list runs and follow the list as it changes; show one run as it is now and how it ended; read a run's record so far, children included, and follow it as it grows; fetch a file from a result; show the definition a run was started from.

Reading is the one way of watching described under Runs. The package handles these cases, so nothing built on it has to:

- A head is a moment behind its record.
- A run has been sent and not yet taken up.
- A start was refused.
- A receipt arrives before the head does.
- A head is moving from running to finished.

To a client a run is a root at a location in one of its trees, or one below it.

## One shape for a run

Wherever a run is shown, it has the same shape and the same words.

A run shows its location, its key at a keyed location, and its cause: the step of another run, or the client's message, that started it. A run is `waiting` to start, `running`, `done`, `failed` or `cancelled`, and shows more by its status:

| Run | It shows |
|---|---|
| running | its `state` after its latest step, with the outputs so far (see run.md) |
| failed | why: an `error`, a `timeout`, or `denied` with the refusal and the rest of its error, such as the skipped stages that read the failure |
| finished | its output, and the permissions it used: for a machine, those of every job in it and below it |

A run waiting on a ticket shows the ticket's name. The ticket's value is in the record, which only the client of the run's tree and the clients its file's `read:` lists can read. Only those clients are shown the run's title, its input, its output, the failure's text and the permissions it used.

- A client's `run ls` lists only the runs of its trees and those whose head lists it.
- Another client that asks for more than the run's status is told there is no such run of its own, and which client's tree the run is in.
- A client that called the run from outside the tree is shown its status and its output or error, from the call's result, and the run its call started (see run.md).

A blob in any value is shown as its type, its size and the path to ask for it by. The path is the blob's place in the value, and `file` for a value that is itself a blob. Its key is never shown, at the command line, over HTTP or to a model.

## The command line

```
corbie init                             create a controller, a runner and a client on this computer; by default the store is in the config, and corbie init store sets up the store's server alone
corbie start [<name> [<its flags>]]…    run the controller, a runner, the gateway, the store's server or a program, until stopped
corbie up [<name> [<its flags>]]…       run a controller, a runner and a gateway on a directory of machines, set up in the directory
corbie check                            start one small run, and report which part of a setup did not respond
corbie test flow.yaml                   run a definition or a script in this process, with no setup; given test files and directories, run each case and read every machine

corbie run submit flow.yaml             record one file as a tree, and start it if it is a singleton
corbie run submit <dir> --at <prefix>   record a directory as a tree, and start its singletons
corbie run export <prefix> [<dir>]      write a tree's files into a directory
corbie run diff <prefix> [<dir>]        compare a tree's files with a directory
corbie run remove <prefix>              remove a tree, with its runs and the secrets and values set in it
corbie run start <location>             start a run of a transient location and print its ID
corbie run ls                           list runs
corbie run show <id>                    show one run: its status and its result
corbie run cancel <id>                  cancel a run in one of this client's trees
corbie run send <id> <event> [data]     send an event to a run
corbie run reply <id> <ticket> [value]  answer a ticket that a run waits on

corbie controller …                     enrol and remove runners and clients, set ceilings, tags and prefixes, manage secrets and values, cancel any run, remove any tree
corbie runner …                         print a card, trust a controller
corbie client …                         print a card, trust a controller, show which client a command is sent as, manage secrets and values in this client's trees

corbie add <pack>                       write a pack of ready-made machines into a project
corbie ui                               serve the UI to a browser, until stopped

corbie manual [page]                    print a page of the manual, or list the pages
corbie manual web                       serve the pages to a browser on this computer, until stopped
corbie mcp                              serve the manual and the commands to a model, as an MCP server
corbie version                          print the version, the machine types and the plugins
```

The commands form a tree. A word at the top is a command, or begins several commands, as `run` begins the seven that act on runs.

`corbie help` prints the top, each word with its summary or the words that follow it, then the names of the programs on PATH. With `corbie-console` on PATH it prints:

```
  init         create a controller, a runner and a client on this computer
  start        run the controller, a runner, the gateway, the store's server or
               a program, until stopped
  check        start one small run, and report which part of a setup did not
               respond
  test         run a definition or a script in this process, with no setup
  run          submit, remove, start, ls, show, cancel, send, reply
  controller   card, enrol, remove, parties, secret, value, policy, cancel, tree
  runner       card, trust, remove
  client       card, trust, remove, show, secret, value
  manual       print a page of the manual, or list the pages; web
  mcp          serve the manual and the commands to a model, as an MCP server
  add          write a pack of ready-made machines into a project
  version      print the version, the machine types and the plugins
  ui           serve the UI to a browser until stopped

Programs on PATH, which corbie <name> runs: console.
```

- `corbie run` and `corbie run --help` list the commands of `corbie run` in the same rows, and the same holds for `controller`, `controller secret`, `controller value`, `runner`, `client`, `client secret` and `client value`.
- `corbie manual`'s help ends with the row of `web`.
- A command's usage line is in its own help, never in these rows.
- The rows fit 80 columns: a text too long goes on below, under itself.

`run show` prints a run as it is now: for a running run, its states, stages or turn and the outputs so far, from its latest step. `run show --record` prints what happened to it: each entry of its record so far, its children's included, and then the run as it is now.

```
$ corbie run show <id>
<id>  running  statechart door  step 1
  states: closed
  waiting on ticket knock

$ corbie run show <id> --record
15:56:21 4efcf50f63  step 1  <- start
<id>  running  statechart door  step 1
  states: closed
  waiting on ticket knock
```

A time Corbie prints is in UTC.

`run ls` prints after each run's step how long ago the controller wrote it, as `step 4  9d ago`, so a run that has not moved for days shows it. `--json` gives the time as `stepped`.

Following from a terminal is one flag, `--watch`. It prints what the command prints without it, and keeps going:

- `run ls --watch` prints the listing, then each run that appears or changes.
- `run show --watch` prints the record, then each entry as it is written, until the run ends.

`run show`, `run cancel` and `run send` name a run in one of three ways:

```
<id>                  one run, by its ID
/home/devices/boiler  the singleton at a location; for run show, the one run of this client's running there; for run cancel, every run there
/home/chats#alice     the running run of key alice at a keyed location
```

A location that cannot be one, such as `/a/../b`, is refused with the reason.

`run cancel <location>` prints a line for each run it cancelled, `<id>  taken` or `<id>  refused: <reason>`, and fails when one was refused. With `--json` it prints a list of their receipts, each with the run's ID as `id`. When no run is running there, it says `no run of this client's is running at <location>` on standard error, and with `--json` prints an empty list.

`run send` to a key with no running run starts one, as the file's `lifetime: keyed` says, and `run send` to a transient location starts a new run of it. A client sends to the runs of its own trees with no `send:` entry, and only it cancels them. A send to another tree needs `send:` in the client's ceiling and `client:<its name>` in the receiver's `receive:` (see permission.md).

For a run a script's error failed, `run show` prints `thrown at:` and the place logged by the job the run's error names, or by the hook that failed that job, as `line 2, column 7`, and `--json` gives it as `thrown`. For a job that restarted or ran more than once, the place is that of its last script. Where the job that failed the run is a machine or a call, the place is that of the run the job started, and a call into a tree of another client that this client cannot read gives none.

- `run show` prints a run's title, and `run ls` does not, since a listing reads only the heads.
- For a run another run started, `run show` prints `cause: <id> step <n>`.
- For a run a client's message started for a principal, `run show` prints `principal:`, and `--record` writes the principal after each event a client sent for one.
- In `--json`, a listing's row and `run show` give `cause`, and each step of a record gives the cause of each event and the run's `state` (see run.md).
- `run show` prints one step, one job's input and output, or the definition, saves a result's files to a directory, and with `--wait` stays until the run ends and prints its result.

`run start <location>` sends a start. Once the start is taken it prints the run's ID; a refused start prints the refusal and fails. With `--json` it prints the start's receipt with the run's ID, as a gateway answers a start: `{"taken": true, "id": "<id>"}`, or `{"taken": false, "refused": "<reason>", "id": "<id>"}`. `run start --wait` then waits for the run and `run start --watch` follows it, and with `--json` a taken start prints the run in place of its receipt.

The tree's client starts a transient location with no `send:` entry. Another client's start is a call:

- Its ceiling needs `send:` for the location, the file's `receive:` must list `client:<its name>`, and the start takes no labels or `--allow`.
- Under the ID it printed, the client is shown only the call's result: the run's status and its output or error, and the result's files.
- A cancel of that ID is refused, naming the run the call started and its tree's client, which alone cancels it.

A command that sends a message waits for its receipt while a controller may still take the message: for the message's life, five minutes by default or the time given with `--life`, and twice the clock allowance. When no receipt has come after two seconds the command prints one line to standard error, `waiting up to 15m for a controller to take it: is one running?`, and when none comes at all it fails, saying the message was not taken up.

A refused message is printed as `refused:` and the reason, and the command fails. A refusal by a permission adds the layer and the fix, and a refused definition its problems, on the lines below:

```
$ corbie run send /hello ping
refused: send:/hello
  by: the ceiling of the client "other"
  fix: the controller's owner runs: corbie controller enrol other --allow send:/hello
```

A secret's value is never on the command line. It is read only from the source the command names, and a value not found there is a mistake that sends nothing:

```
controller secret set NAME            typed at the terminal, not shown
controller secret set NAME --env      the environment variable NAME
controller secret set NAME -          standard input, to the end
```

`client secret set` reads it from the same three sources.

`--at <location>` sets a secret for the runs at that location and below. With no `--at`, `controller secret set` sets it at `/`, for every tree, and `client secret set` is a mistake. A client sets only where it could submit a tree, and its command prints `taken`, or the refusal and fails.

A plain value is not secret, so it is given on the line (see secret.md):

```
corbie controller value set DB_HOST db.prod.lan --at /prod
corbie controller value list
```

A file given alone is a tree of one file, at `--at`, by default `/` and the file's name without its extension. `run submit` reads its argument as a file or a directory, and `run start` as a location. `run show`, `run cancel` and `run send` read every argument that starts with `/` as a location.

A script file can be submitted as it is. The package wraps it in a flow of one stage, with the permissions it may use, its limits and the files it loads, which the command line takes as flags. The flow is read as a definition beside the script, so `--files ./lib.js` lists `lib.js` from the script's directory, as a job's `files:` lists it.

`corbie check` is the last step of setting anything up:

1. It submits a small transient machine of its own as a tree at `/corbie-check/<client>`, so several clients can check one controller.
2. It starts a run of it, which asks for one job and sets one timer.
3. It follows the run as any client does, and prints what it waits for while it waits.
4. It reports each thing that had to happen, with how long it took.

The run is kept for an hour.

The client's ceiling needs an `at:` entry that matches `/corbie-check/<client>`. Without one, the check's first line is the refused submit, with the line to add.

```
corbie check
  the controller took the start    ok     0.6s
  a runner took the job            never
    The job went to cloud-runner. … On a serverless host, the bucket does not
    call the runner's function when something is written under cloud-runner/inbox/ …
```

A line that is not `ok` gives the cause, on a computer and on a serverless host:

| Printed | What happened |
|---|---|
| `never` | it did not happen in the time waited |
| `late` | it took more than twenty seconds |

- On a serverless host the once-a-minute call does whatever the bucket's own call should have, so a missing call shows only as `late`.
- A timer is never late, since on a serverless host it waits for that call.
- When the run ended for a reason of its own, such as no runner having a tag it was sent to, the check shows that reason.

The check asks the host nothing. It reports what appeared in the store, so it is the same check on every host, and it fails unless every line is `ok`.

Every command can print its result as JSON, in the one shape above. A command ends with success, with a mistake in how it was written, or with failure, which includes a run that did not end well, and ends the same way whichever it prints.

`--json`, `--config` and `--store` may be written before the command as well as after it. The config and the store may be named by environment variables. No other flag is read from the environment.

A command finds its config in this order:

```
--config <directory>         the directory named
CORBIE_CONFIG                the directory named
.corbie                      in the current directory, or the nearest directory above it; corbie up makes it
the user's config directory  ~/.config/corbie on Linux
```

The commands, their help, the manual's pages about them and the names by which a model is allowed to run them all come from one table.

`corbie <word>`, where the word begins no command, runs the program `corbie-<word>` from PATH with the rest of the line, this process's standard input, output, error and environment, and ends with the program's exit status. A command in the table always wins. A model through `corbie mcp` runs a program only for a command the server's `--allow` names.

When no program `corbie-<word>` is on PATH, `corbie` names the program it looked for, prints `corbie --help lists the commands.` and ends with status 2.

`corbie help` lists the programs `corbie <word>` runs by their names, and starts none of them. A command, the words that begin commands, and a program each print their help with `--help`.

A program written in Go reads its command line with the package's `cli.Program`, from a table of commands as Corbie's own is made. It then reads as one of Corbie's commands:

- It takes the same `--help`, `--json`, `--config` and `--store`, and flags anywhere among its arguments, with the same mistakes, failures and exit statuses.
- Its help names which of the three flags it takes.
- The command named `""` runs when no other is named.

A program `corbie-board` with one command is written:

```go
os.Exit(cli.Program("board", []cli.Command{
	{Name: "new", Usage: "<board>", Summary: "make a board", Run: cmdNew},
}, os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
```

```
$ corbie board new
corbie board new: name one board

usage: corbie board new <board>
```

The program is given `manual` and `version` beside its own commands, and no `mcp`. `version` prints the program's version and the version of the Corbie it is built with. Its manual is Corbie's, with a page for each of its commands and any pages it adds to the manual.

A model runs its commands through `corbie mcp`, as For a model says:

```
corbie board manual                       Corbie's pages, the program's pages and its commands
corbie board manual board-cards           a page the program added
corbie mcp --allow "board new"            a model may run corbie board new, and no other command
```

```
$ corbie board version
corbie-board 0.7.0
corbie 0.15.0
```

`corbie start` with nothing named runs the roles the config holds: its controller, its runner, and the store's server when `corbie init store` set it up. A name means exactly what is named:

```
corbie start                      the controller and the runner, after corbie init
corbie start runner               the runner alone
corbie start ui                   the UI alone, beside roles that systemd runs
```

A runner that trusts no controller yet is started all the same. `corbie start` prints that, and the runner takes jobs once `corbie runner trust` has saved a controller's card.

On a config that holds a controller and no runner, `corbie start` prints that the computer has no runner yet, and starts the runner once `corbie runner card` has made its card. `corbie start runner` does the same.

The words after a name, up to the next name, are its own: a role's flags, or a program's arguments. `--config`, `--store`, `--json` and `--help` are `corbie start`'s wherever they are written.

```
corbie start controller --interval 1s runner --jobs 8 ui --listen 127.0.0.1:8383
```

A program's word that is itself a role's or a program's name begins the next name. `corbie start runner ui controller` runs the runner, the UI and the controller, and never the UI acting as the controller; that UI is run on its own, as `corbie ui controller`.

`corbie start controller runner console` starts `corbie-console` beside the roles, once they are set up.

- `corbie start` starts the program with the words written after its name and an empty standard input, and what it prints is `corbie start`'s own output, with no prefix.
- Its environment is this process's, with `CORBIE_CONFIG` and `CORBIE_STORE` set as `--config` and `--store` were given.
- Beside a gateway in the same process, its environment has the gateway's address in `CORBIE_GATEWAY` and its first token in `CORBIE_GATEWAY_TOKEN`.
- When the program stops, `corbie start` stops the roles and the other programs, waits for them, and fails naming the program.
- When `corbie start` is stopped, it interrupts each program and waits for it, for up to ten seconds before killing it.
- On a serverless host, `corbie start` refuses a program before anything starts.

`ui` is a command of the binary, and `corbie start` takes it as it takes a program's name. It starts `corbie ui` as a process of its own, from this binary, with the words written after `ui`. A binary built with the tag `noui` has no `ui` command.

`corbie up` does what `corbie init`, `corbie start` and `corbie run submit` do, in one process:

1. It sets up a controller, a runner and a client in the config `.corbie` of the current directory, as `corbie init --ceiling all` does, with the store in `.corbie/store`, unless they are set up.
2. It runs the controller, the runner and a gateway.
3. It submits the directory, as `corbie run submit` does, at `/` and the directory's name.
4. It starts each program named, as `corbie start` does.

```
corbie up                          the machines of the current directory
corbie up ui console               and the UI, and the program corbie-console
corbie up --in boards --at /b      another directory, at another prefix
corbie up --store s3://…           a bucket as the store, when .corbie is set up
```

- Every command run in the same directory, or below it, finds `.corbie` and uses it, as it uses any config.
- `.corbie` stays when `corbie up` stops, and `corbie up` run again continues with its runs, secrets and values. Removing `.corbie` removes all of it.
- `.corbie` holds a `.gitignore` that lists everything in it.
- On a serverless host the config is `.corbie` in the copy's temporary directory, since a function's own directory is read-only (see Roles).
- A file with a problem is reported before anything starts, and nothing is started.
- The gateway listens at a free port, and `gateway --listen` names another. A program is given `CORBIE_CONFIG`, `CORBIE_GATEWAY` and `CORBIE_GATEWAY_TOKEN`.
- `--value`, `--value-env`, `--secret` and `--secret-env` set values and secrets at `/` as it starts, as `corbie test` takes them.
- `--store` and `--ceiling` apply when the config is set up. `--config` names another config than `.corbie`.

`corbie test` is an ordinary run: the same roles, in one process, on a store in memory, with ceilings that allow everything. It records the file as a tree of one file and starts it.

- A script file is wrapped as `run submit` wraps it, and runs alone with the files it loads given by `--files`.
- A singleton is started by that submit, so a flag of a start given with one is a mistake.
- A keyed file is refused, since its runs start when an event is sent to a key.
- `corbie test <file> --in <dir>` records the directory as `corbie run submit <dir>` does, which starts its singletons, and runs the file at its location there, so its `call:` and `send:` go to the tree's machines.
- With `--in`, a file of the tree with a problem is reported, and nothing runs, as `corbie up` does.
- `corbie test <file> --definition` prints the machine as the client writes it out, each value with its file and line, runs nothing, and takes no flag of a start.
- With `--definition --in <dir>`, it reads the file at its location in that directory's tree, as a run with `--in` reads it.

In `corbie test`'s process only the runs send events. When no run has a job, a timer or a timeout outstanding, nothing can move any of them, so `corbie test` stops, prints each run still running, and fails:

```
$ corbie test door.yaml
client/…  running  statechart door  step 1
  states: closed
  at: /door
corbie test: each run still running waits on an event that nothing in this process sends
```

Below that line `corbie test` prints each send of its runs that was not delivered, and why, and each ticket a run waits on. For a file run alone that sent to another location of its tree, it says to give `--in`:

```
$ corbie test asker.yaml
…
corbie test: each run still running waits on an event that nothing in this process sends
  the event request sent to /asker/server was not delivered: nothing is recorded at /asker/server
  asker.yaml ran alone: give --in, the directory of the tree it is in
```

At a terminal, and without `--json`, `corbie test` asks for a ticket's answer when nothing else can move its runs, replies with it, waits for the receipt, and goes on. It reads the answer as JSON where it parses and as text otherwise, as `corbie run reply` does, and an empty line answers with no value. It asks for one ticket at a time, since an earlier answer can end a run or move it out of the state that issued a ticket. A run's ticket comes before those of the runs below it, and an older run's before a newer one's:

```yaml
statechart: ask
initial: waiting
states:
  waiting:
    ticket: verdict
    on:
      verdict: finished
  finished: { end: done, output: "${event.data}" }
```

```
$ corbie test ask.yaml
The run client/… waits on the ticket verdict. Type its answer, as JSON or text: {"ok": true}
client/…  done  statechart ask  step 2
  at: /ask
  output: {"ok":true}
```

Without a terminal, with `--json`, or once standard input ends, a chart that waits on a ticket stops the same way:

```
$ corbie test ask.yaml < /dev/null
…
corbie test: each run still running waits on an event that nothing in this process sends
  the run client/… waits on the ticket verdict: without --json, corbie test asks for its answer at a terminal, and a test file gives it with reply: verdict
```

Beside the run it started, `corbie test` prints each other run of its store that failed, and each run the submit or a send started at a singleton or keyed location, as the store holds them when it stops. With `--json` it prints one value, its run, with those runs as `others`.

`corbie test` sets values and secrets at `/` of the controller in its process, read from the sources `controller value set` and `controller secret set` read:

```
--value NAME=VALUE    a value
--value-env NAME      a value, read from the environment variable of its name
--secret NAME         a secret, typed at the terminal, not shown
--secret-env NAME     a secret, from the environment variable NAME
```

## A tree

`corbie run submit <dir> --at <prefix>` records a directory as a tree. Each `*.yaml` in it that names its type, in itself or in a file it includes, is a machine at a location: its path under the prefix, without `.yaml`. `--at` defaults to `/` and the directory's own name, and `.` uses the directory's real name.

```yaml
# house/devices/boiler.yaml
statechart: boiler
lifetime: singleton
initial: idle
states:
  idle:
    on: { set: applying }
  applying:
    job: { include: shared/boiler-job.yaml }
    on: { done: idle, failed: idle }

# house/shared/boiler-job.yaml            no type: no location
script: ./boiler.js
input: { target: "${event.data.target}" }
allow: ["secret:BOILER_PASSWORD@net:boiler.lan:443"]

# house/schedules/away.yaml
flow: away
allow: [send:devices/boiler]
stages:
  lower:
    job: { send: { to: { at: devices/boiler }, event: set, data: { target: 12 } } }
```

```
$ corbie run submit house --at /home
/home/devices/boiler   singleton   started <id>
/home/schedules/away   transient   recorded
not set at its location or above: secret BOILER_PASSWORD for /home/devices/boiler

$ corbie run start /home/schedules/away --wait
```

A submit does this, and exits when each run it cancelled has ended and each start has been taken. The controller's start of a singleton is good until it is taken, so the submit waits for it with no limit:

1. It reads every `*.yaml` in the directory and below it, but for directories whose names start with `.`, test files and the paths `.corbieignore` lists, and writes out and checks each machine.
2. It records every file at its location in the store, and removes the locations whose files have gone, cancelling every run there. It sends every file in the directory and below it, but for `.git`, `.corbie` and the paths `.corbieignore` lists, and the store keeps them as the tree's files.
3. For a changed file, the runs already running at its location do as its `update:` says.
4. It starts each singleton with no running run, and nothing else.
5. It prints the names of values and secrets the files use that are not set at their locations or above. This is a reminder, not a refusal.

It prints a row for each location, with its lifetime and what it did there:

| Printed | At the location |
|---|---|
| `started <id>` | a singleton's run started |
| `restarted <id>` | a changed singleton's run cancelled and started again |
| `changed` | a changed keyed or transient file recorded, its runs left as its `update:` says |
| `recorded` | a new keyed or transient file, or an unchanged file, recorded |
| `removed` | a file gone from the tree, and its location removed |
| `problem` | a file with a problem, and what was recorded before kept |

After the rows it prints `cancelled: <id>` for each run it cancelled, as `corbie run remove` does.

A `*.yaml` file is a machine when it names its type, in itself or in a file it includes, and no directory above it in the tree has a name starting with `.`.

- A file with no type, such as `shared/base.yaml` or `docker-compose.yaml`, has no location: nothing runs there, and a send or a call to its path is to no location. A machine still includes it and reads it with `files:`.
- A file under a directory whose name starts with `.`, such as `.packs/` or `.github/`, has no location whatever it holds. A machine still includes it, runs it with `machine:` and reads it with `files:`.
- The submit prints each `*.yaml` it read with no type, as `no type: shared/base.yaml`, after the rows.
- A `*.yaml` file that is not YAML, or whose include cannot be read, is a machine with a problem, and the submit fails.
- A file whose type is removed after a submit is no machine, so the next submit removes its location and cancels its runs.
- A file whose name ends in `.test.yaml` is a test file (see Test files). It has no location, and a submit sends nothing of it.
- A file given alone, to `corbie run submit <file>` or `corbie test <file>`, is a tree of its own, and must name its type.

`.corbieignore` at the top of the directory lists the paths a submit does not send, one a line, so that `node_modules/` or a `.env` holding keys stays out of the store:

```
node_modules/    a directory of that name, at any depth
.env             a file or directory of that name, at any depth
*.log            each name that ends in .log
build/out/       a path from the top of the directory
# a note         a comment
```

- `*` matches any characters within one name, and a line ending in `/` names only a directory. A line with no `/` but at its end matches a name at any depth; one with a `/` is a path from the top.
- A listed file has no location, and a machine that includes it or reads it with `files:` has a problem: `.env is listed in .corbieignore, so it is not sent`.
- `corbie run export` and `corbie run diff` pass over the directory's listed files.
- A line that is no pattern, such as `[a`, fails the submit: `.corbieignore line 2: [a is no pattern`.
- A directory with no `.corbieignore` sends every file.

A tree belongs to the client that first submitted it. Every run keeps the definition it started with, and a submit changes no other tree.

### The tree's files

The store holds the tree's files, and a directory is a copy of them.

```
corbie run submit <dir> --at <prefix>   replaces the tree's files with the directory's
a job with command: submit              replaces them with the tree a script built (see plugin.md)
POST /trees, to a gateway               replaces them with the files of the form
corbie run export <prefix> [<dir>]      writes the tree's files into the directory
corbie run diff <prefix> [<dir>]        compares the tree's files with the directory, and writes nothing
```

```
$ corbie run export /home house
devices/boiler.yaml   written
schedules/old.yaml    not in the tree
/home is at version 3f9a…
```

1. The client asks the controller for the tree's files. Only the tree's client is given them.
2. It writes each file that differs from the tree's into the directory, and prints it as `written`.
3. It prints each other file of the directory, but for `.git`, `.corbie` and what `.corbieignore` lists, as `not in the tree`, and removes none.
4. It prints the tree's version, the SHA-256 of its files' paths and contents.

- `<dir>` is the current directory by default, and is made where there is none.
- A file left in the directory is in the tree again after the next submit from it.
- An export overwrites a change made in the directory to a file the tree holds. A directory kept in git shows each as a difference.
- A link in the directory is no file of the tree, and neither is anything named `.git` or `.corbie`, in capitals or not, at any depth. A name that Windows or macOS takes for another is refused: one that ends in `.` or a space, holds `:` or a character that is not shown, or ends in `~` and a number. A tree that holds such a path is not exported.
- An export records nothing: the controller keeps no note of the directory.

```
$ corbie run diff /home house
devices/boiler.yaml   differs
notes/draft.md        only in the directory
schedules/old.yaml    only in the tree
/home is at version 3f9a…
```

`corbie run diff` reads the tree's files as an export does, compares them with the directory's, and writes nothing. It exits 0 when the two hold the same files, and 1 when they differ.

A job or a gateway's caller submits from no directory, and a directory then lacks what that submit changed. The next submit from a directory is checked against the tree:

1. The controller compares the directory's files with the tree's.
2. It refuses the submit when a file of the tree is not in the directory, or differs there: `the tree /home was last changed from no directory, and /srv/house lacks 1 of its files and differs in 2: corbie run diff /home /srv/house lists them, and corbie run submit --force replaces the tree`.
3. `corbie run submit <dir> --force` replaces the tree with the directory's files.

- A directory that holds every file of the tree as the tree has it, as one an export wrote, is submitted with no `--force`.
- After a submit from a directory is taken, the next is not checked.
- The check stops a mistake and guards nothing: the tree's client may replace its tree.
- A tree of one file keeps the files that were read: the file, and what it names.

`corbie run remove <prefix>` removes a tree, and exits when each run it cancelled has ended.

```
$ corbie run remove /home
/home/devices/boiler   singleton   removed
/home/schedules/away   transient   removed
cancelled: <id>
removed: secret BOILER_PASSWORD at /home/devices/boiler
```

1. The controller cancels every run at the tree's locations.
2. It removes every location of the tree.
3. It removes every secret and value set at the prefix or under it.
4. It removes the tree. The prefix then holds no tree, and a client whose ceiling matches it submits there.

- A secret or a value set above the prefix stays.
- A run that has ended is kept for the time its definition gives.
- Where the prefix holds no tree, the command removes the secrets and values set at it or under it.
- A prefix inside or above a tree, and another client's tree, are refused as a submit there is.

The owner removes any client's tree, also one whose client was removed:

```
$ corbie controller tree remove /home
the removal is in the controller's inbox; the controller acts on it when it next reads its inbox
```

- The command fails when no tree is recorded at the prefix.
- It does not wait, as `corbie controller cancel` does not.

- A submit at a prefix inside or above another tree is refused, naming that tree. `/` is never a tree.
- A submit at a tree another client owns is refused, naming the owner.
- A submit at a prefix that no `at:` entry of the client's ceiling matches is refused.
- A file beside a directory of the same name, as `boiler.yaml` beside `boiler/x.yaml`, is refused with the files below it, because a location has nothing below it. They are reported among the files with problems.
- A file with a problem is reported, and its location keeps what was recorded before. A problem with one file leaves the rest done. With `--json` the command prints `{ taken, refused, tree, problems, no_type }`, as a gateway answers a submit: `tree` is what the submit did, `problems` gives each problem's text by location, and `no_type` each `*.yaml` with no type.
- A file that marks a job for approval and has no `before` hook is recorded, since it may run as another machine's child under that machine's hooks. A run started at its location is refused.
- A singleton is given no input. One whose `input:` needs some is refused, and reported. It reads the context's absolute path as `${run.context}`.
- When a client submits a different directory at a prefix it holds, the submit prints `/home: last submitted from /srv/old-house`.
- `corbie run cancel <location>` after a submit cancels the runs there, so the next of each starts on the new definition.
- `corbie test` given directories reads their machines as this command does, prints each one ok or its problems and each `*.yaml` with no type, and starts and cancels nothing in any store but a test case's own. It reads no config and no store, so it changes nothing wherever it runs.
- It reads each directory as a tree at / and the directory's name, as a submit with no `--at` does, and checks each send and call whose `at:` is written out and is in the tree as the controller would: that the lifetime of the file there fits the address, that its `receive:` lists the sender, that the event is not one of the file's own, such as a timer's name, and that the sender's own `allow:` and `deny:` hold `send:` for it. A machine is checked with the machines it starts, which send from its location, narrowed by the lists of the jobs that start them. A list with an expression in it is left out, as only a run fills it in. What fails is a problem of the sender's file.
- A location of the tree that a send or a call names and that has no file is printed with where it is named, and fails nothing: the send may be one a condition leaves out.

## Test files

A test file holds cases for one machine or script: what a run is given, what a client does while it runs, and how it ends. It is named after the machine, `refund.test.yaml` beside `refund.yaml`.

```yaml
# refund.test.yaml
test: refund.yaml
cases:
  approved:
    input: { order: A1, amount: 30 }
    jobs:
      paying: { output: { id: r-77 } }
    steps:
      - reply: approve
        value: { ok: true }
    expect:
      output: { paid: 30, receipt: r-77 }
  card declined:
    input: { order: A1, amount: 30 }
    jobs:
      paying: { error: card declined }
    steps:
      - reply: approve
        value: { ok: true }
    expect:
      status: failed
```

```
$ corbie test refund.test.yaml
refund.test.yaml
  approved       ok
  card declined  ok
2 of 2 cases ok
```

`corbie test` runs each case as `corbie test <file>` runs a machine, with roles and a store of the case's own:

1. It reads the machine, alone or in the tree `in:` names, and puts each stand-in under `jobs:` in place of the job of that name.
2. It sets the clock, the values and the secrets, submits the tree, and starts the run: a transient file with `input:`, a singleton by the submit, a keyed file by a step's send.
3. It takes each step once the run can take it.
4. It checks the run against `expect:` once the run has ended.

`corbie test <dir>` prints each machine ok or its problems, then runs each test file in the directory and below it, but for those under a directory whose name starts with `.`. It prints a line for each case, then how many of the cases run were ok, and fails when a machine has a problem, a test file is written wrong or a case fails.

A test file written wrong prints a line for each thing wrong with it, and none of its cases run. A field of the wrong kind is printed by its line and its place: `line 4: cases.approved.clock: takes one value, and a mapping is written`.

A case that fails prints what is not as it expects, each line naming the field, the value and the value wanted:

```
$ corbie test refund.test.yaml
refund.test.yaml
  approved       fails
    output.receipt is "r-77", want "r-78"
      the output is {"paid":30,"receipt":"r-77"}
      want          {"paid":30,"receipt":"r-78"}
  card declined  ok
1 of 2 cases ok
```

The fields of a test file, its paths from its own directory:

| Field | What it is |
|---|---|
| `test` | the machine or script tested |
| `in` | the directory of the tree it is in, as `--in`; by default it is a tree of one file |
| `at` | the tree's prefix, as `corbie run submit --at` |
| `files` | a script's `files:`, as `corbie test --files` |
| `allow` | the permissions a script's job is given, as `corbie test --allow` |
| `cases` | each case, named by its key as written, run in the order written |

A case is run from the test file's directory. A machine or script outside it has its own directory as its context, as for `corbie test <file>`, and its `files:` are named from there. A file of a case's or a stand-in's `files:` is named from the test file's directory, and an absolute path fails the case.

The fields of a case:

| Field | What it is |
|---|---|
| `input` | the run's input; a singleton and a keyed file take none |
| `values` | `NAME: text`, set at `/`, and `/location/NAME: text`, set at the location |
| `secrets` | `NAME: VARIABLE`, each value read from the environment variable, set as `values` are |
| `clock` | the time the clock of every role of the case starts at, as `2026-11-30T21:59:00Z`; the computer's by default |
| `files` | `place: path`, a file given as input at each place, as `--input-file` gives one |
| `jobs` | a stand-in for each job, by its name |
| `steps` | what a client does while the run runs, in order |
| `expect` | how the run ends |
| `finding` | a fault of Corbie's the case shows |

A job's name is its stage's, state's, tool's or hook's, `turn` for an agent's model and `decide` for a decision's. A stand-in is a script with no permission in place of the job of that name, in the machine tested and every machine it runs: by its file, and at a location of the tree its `call:` or `send:` names:

| Stand-in | The job |
|---|---|
| `{ output: <value> }` | gives the value |
| `{ error: <text> }` | fails, and its error is the text |
| `{ failure: timeout }` | fails with status `timeout`, or with `denied`, as its runner fails it |
| `{ replies: [<reply>] }` | for `turn`: gives the model's `text:` and `calls:` of each turn, in order |

- A stand-in with `output:` or `error:` emits each `{ name, data }` of its `emit:` first, and one with `output:` gives a blob of a file at each place its `files:` names.
- A name no job has, and a name the jobs of two machines have, fail the case before it runs, naming them.
- A machine that a stood-in job would run does not run, and its jobs are not counted.
- The job keeps its `input:`, `approve:`, `meta:`, `restart:` and `timeout:`.
- A model needs no key under a stand-in, since nothing calls it.

A step does one thing, on the run tested by default:

| Step | What it does |
|---|---|
| `reply: <ticket>` | answers the ticket with `value:` |
| `send: <event>` | sends the event with `data:`, to the run or to the address `to:` |
| `cancel: true` | cancels the run |
| `wait: <time>` | moves the clock of every role of the case on |
| `values:`, `secrets:` | sets them, as a case's are |
| `submit: <dir>` | submits the directory at the tree's prefix, in place of the tree |
| `remove: <file>` | submits the tree again without the file |

| Field of a step | What it says |
|---|---|
| `machine: <name>` | the step's run is the first run of that machine |
| `input: <value>` | the step's run is one whose input holds the value |
| `ticket: <ticket>` | the step waits until its run waits on the ticket |
| `status: <status>` | the step waits until its run has the status |
| `refused: <text>` | the step is refused, with the text |

A step is taken once its run can take it:

- A reply waits until its run waits on its ticket.
- A send and a wait wait until no job runs and nothing but a timer, a timeout, a restart's delay, a call that waits for its answer or a ticket is outstanding.
- A step with `ticket:` or `status:` waits for that.
- A step with none of `reply:`, `send:`, `cancel:`, `wait:`, `values:`, `secrets:`, `submit:` and `remove:` only waits.
- A step that waits for what nothing in the case can bring fails the case at once, and the steps stop.
- A step or a run that waits with no job, timer or message outstanding is reported with each send of the case's runs that was not delivered, and why. For a test file with no `in:` whose machine sent to another location of its tree, the report says to give `in:`.
- A reply, a send, a cancel, a submit and a remove fail the case unless taken, and a send unless the run has a rule for its event. With `refused:` each fails it unless refused with that text.

`clock:` and `wait:` set the clock of the case's controller, runner and client, so a timer at `22:00` fires when `wait:` moves the clock past it. A script's `Date` is the computer's clock, which they do not move.

The fields of `expect:`:

| Field | What it checks |
|---|---|
| `status` | `done`, `failed`, `cancelled` or `running`; `done` by default |
| `failure` | `error`, `timeout` or `denied` |
| `output` | the output; `"<any>"` is any value, `"<blob>"` any blob, and `{ <contains>: text }` a text that holds the text |
| `error` | text the error holds, or a list of texts |
| `refused` | text the machine's refusal holds, when it is refused as it is read or started |
| `record` | a list of what the records of the case's runs hold |

- The run is checked once it has ended. With the status `running` it is checked once nothing but the clock or a client can move it, so a singleton and a keyed run are checked so.
- The records are read once nothing but a client can move a run, or after three seconds.
- A case is run for a minute at most.

Each item of `record:` is of the runs of one machine:

| Item | What the record holds |
|---|---|
| `{ machine, event: <value> }` | a run of it was given an event that holds the value |
| `{ machine, ask: <value> }` | a step of it asked for what holds the value, such as `{ kind: script, name: paying }` |
| `{ machine, emit: <value> }` | a job of it emitted what holds the value |
| `{ machine, status }` | every run of it has the status |
| `{ machine, order: [<name>] }` | of the events so named, it was given these, in this order |
| `absent: true` | there is no such event, ask or emit |
| `not_before: <value>` | with `ask:`, no step asked for it before an event that holds the value |

`finding:` marks a case, a step or an item of `record:` that shows a fault of Corbie's. The case is printed `finding` while the check fails, fails once it passes, and fails nothing else.

## The gateway

The gateway offers the package over HTTP for applications not written in Go. Its routes do everything a client does: submit a tree, read a tree's files, remove a tree, start a run of a location with an input, list, show and cancel runs, read a run's record, one step of it, its definition, its tickets and its files, send events and answers to a run, send an event to a location or to a key at one, and set, remove and list secrets and values. One route gives the client and principal the caller's token names.

- A listing and a record are each given as they are now, and with `?watch` as a stream that follows them.
- A stream the gateway closes ends with a message: `end` with the run when the run has ended, or `error` with the failure when the gateway could not read the store.
- A start is JSON, or an upload form when its input has files, which come out by their path in a result.

A submit is an upload form: the prefix, and each file of the directory by its path from the directory.

1. The gateway writes the files into a directory of its own computer.
2. It reads them as `corbie run submit` reads a directory, and sends the submit as the caller's client.
3. It answers with the receipt, and what is wrong with each file that has a problem, by its location.
4. The directory is gone when it answers.

`GET /trees?at=<prefix>` gives the tree's files to the tree's client, as `{ version, files }`. Each file is `{ text }`, or `{ base64 }` where its bytes are no UTF-8 text. `corbie run export` and `corbie run diff` through a gateway ask this route.

```
GET  /trees?at=/house                  { "version": "3f9a…", "files": { "rooms/hall.yaml": { "text": "…" } } }
```

A start is the caller's client starting a transient location, as `corbie run start <location>` does. The location's file lists `client:<that client>` in `receive:`, or that client owns the tree. A start in a tree another client owns is a call, and the run is shown from the call's result.

A route names a run by its ID. A listing gives the IDs of the runs, narrowed by:

| Query | The runs |
|---|---|
| `?at=<location>` | the runs there; with `&key=<key>`, those of the key at a keyed location |
| `?under=<prefix>` | the runs at the prefix or under it |
| `?newest=<n>` | at most n, the newest first |

A gateway is started with `corbie start gateway`, alone or beside a controller and a runner. A request with a field the gateway does not know is refused.

A gateway acts as one or more clients, and each of its tokens names one of them:

1. A caller shows a token.
2. The token names a client and the principal the token was given to.
3. The gateway sends the request as that client, and writes the principal into each message it sends.
4. The controller checks the message as it checks any client's, and writes the principal into the cause (see run.md).

```
corbie start gateway                                                       this config's client, and a new token
corbie start gateway --client viewer --client editor                       the clients of two configs, and a new token for each
corbie start gateway --client viewer --client editor --token-file tokens   the same clients, and the file's tokens
```

`--client <config>` names a config whose client the gateway acts as, and is written once for each client. With none, the gateway acts as the client of its own config.

`--token-file <file>` names a file with a line for each token: the token, the client's name, and the principal the token was given to.

```
179bd50585d0   editor   alice@example.com
93ab77c0e1f2   editor   bob@example.com
5c11d2a09b3e   viewer
```

- A line with no principal gives its requests none.
- An empty line and a line that starts with `#` are passed over.
- A line with a token alone names the client of a gateway that has one client.
- With no token file, the gateway makes a token for each client and prints it, and no request has a principal.
- A token on two lines stops the gateway from starting, and so do a token of fewer than 16 characters and a line whose client the gateway does not have. Each names the line.
- The gateway reads the file when it starts, and says how many tokens it gave each client, and for which principals.

A gateway also takes the tokens of an OIDC issuer, such as Microsoft Entra ID:

```
corbie start gateway --client editor --client viewer --oidc-issuer https://login.example.com/tenant/v2.0 --oidc-audience api://corbie
```

1. A caller shows a token the issuer signed.
2. The gateway checks the signature with the keys the issuer publishes, and that the token names the issuer and the audience, and that its time has come and has not passed.
3. The token's `roles` name the client: the first of the gateway's clients, in the order of `--client`, whose name is among them. The client that may do most is written first.
4. The token's `sub` is the principal.

| Flag | Default | |
|---|---|---|
| `--oidc-issuer <address>` | none | the issuer, as its tokens name it: `https`, or `http` on this computer |
| `--oidc-audience <text>` | none | who a token must be for; given with the issuer |
| `--oidc-client-claim <claim>` | `roles` | the claim that names the client: a text, or a list of texts |
| `--oidc-principal-claim <claim>` | `sub` | the claim that is the principal |

- The gateway reads the issuer's keys when it starts, from the address the issuer's `/.well-known/openid-configuration` gives. An issuer it cannot read, or that names itself otherwise, stops it from starting.
- A token signed with a key the gateway does not have makes it read the keys again, once a minute at most.
- A token signed with a key the gateway has makes it read the keys again when it last read them an hour ago or more. A key the issuer no longer publishes is then refused.
- A token is signed with RS256 by an RSA key of 2048 bits or more, or with ES256 by a key on the curve P-256. The key sets the algorithm, and a token that names another is refused.
- A token that is not taken is answered 401, saying why, with what the token has and what the gateway takes. The gateway prints nothing for a refused request: the caller is told.
- The gateway says when it starts which issuer and audience it takes, the order of its clients and the two claims.
- With an issuer and no token file, the gateway makes no token of its own.
- The gateway has no page to sign in at. A caller gets its token from the issuer.

A caller asks which client and principal its token names, and `corbie client show --gateway <address>` prints them:

```
client     editor
principal  "alice@example.com"
```

`POST /runs` waits for the start's receipt, as the other routes that send a message do, and answers it with the run's ID as `id`. One request starts a run and is answered with the run:

- `POST /runs?wait` starts the run and answers when it has ended, with the run, as `GET /runs/<id>?wait` does. A refused start is answered with its receipt. `?wait=30s` answers after 30 s at most.
- A `wait` that is no length of time is answered 400, and no run is started.
- An error after the run has started is answered with the run's ID, as `id` beside `error`.

`?files` puts the bytes of each blob of the run's output in the answer:

- A blob is then `{ "$blob": "<path>", "type", "size", "data": "<base64>" }`. Without `?files` it has no `data`, and `GET /runs/<id>/files/<path>` gives its bytes.
- `POST /runs?wait&files` and `GET /runs/<id>?files` take it. On a start `?files` needs `?wait`: alone it is answered 400, and no run is started.
- A blob written out inside a text has its `data` there too.
- A value that has a `$blob` key and is not a blob gets no `data`. A blob inside it gets `data`.
- The gateway gives at most 64 MiB of blobs in one answer, each counted at every place the output names it. Past that it reads no more and answers 413, with the run's ID and where each blob is read.
- A blob that cannot be read is answered 500, with the run's ID and the blob's path.
- While it answers, the gateway uses about six times the blobs' bytes in memory.

A page in a browser calls the gateway from any origin:

- The gateway answers the `OPTIONS` request a browser sends before a page's call, with no token.
- Every answer permits a page of any origin to read it.
- A page shows its token in `Authorization`, as every caller does. The gateway reads no cookie, so a page without a token is refused.
- A page reads a stream with `fetch`. A browser's `EventSource` sends no `Authorization`, and is refused.

A gateway started with `--serve <location>` answers every request as a page of that location, and has no other route:

1. The gateway starts a run at the location, with the request as its input.
2. It waits until the run has ended.
3. It sends the run's output as the response.

```
corbie start gateway --serve /site/router --listen 127.0.0.1:8080
```

The input is the request:

```
  method    "GET"
  path      "/blog/42"
  query     { "page": "2" }: each name with its first value
  headers   { "accept": "text/html" }: each name in lower case, several values joined with ", ", and those of `cookie` with "; "
  body      the body: a text where it is UTF-8 text, a blob of type `application/octet-stream` where it is not, absent where there is none
```

The output is the response:

```
  status    200 by default; 200 to 599
  headers   { "location": "/" }: each a text, or a list of texts for a header sent once for each
  body      a text or a blob, sent as its bytes; any other value is sent as JSON
```

- With no `content-type` in `headers`, a text is `text/html; charset=utf-8`, a blob has its own type, and JSON is `application/json`.
- The machine chooses the page by `path`: its job calls the location of each page with `job: { call: … }`, and that run's result is its output.
- The gateway reads no token on a request. It starts each run as its one client, as `corbie run start <location>` does. `--serve` with no location, with `--client` written twice, with `--token-file` or with an OIDC issuer is a mistake.
- A run that did not end `done` is answered 500 with no text: its error is in its record. A refused start is answered 503, and a start no controller read 504, after 15 minutes.
- An output that is no such mapping is answered 500, with what is wrong with it and none of its headers.
- A body of more than 16 MiB is answered 413, and starts no run.
- A query with the name `$blob` is answered 400, and starts no run: a start reads a mapping of `$blob` and `run` as a blob of another run of the client's.
- A request waits for as long as the run takes. A caller that leaves does not stop the run.
- No answer permits a page of another origin to read it. The machine is given a browser's `OPTIONS` request as any other, and its `headers` permit what it chooses.
- The gateway says when it starts which location it serves, as which client, and that it reads no token. A program started beside it is given no `CORBIE_GATEWAY`.
- `corbie start` runs one gateway. The routes of a client and the pages of a location are two processes, each with its own `--listen`.

Whoever has a token is the client it names. Nothing in a request raises that client's ceiling, names another client or names a principal. The gateway's computer holds the key of every client it acts as.

It keeps nothing itself, so it runs as a process that listens, or on a serverless host as a function of its own:

1. The host calls the function once for each request that comes to the function's URL.
2. The gateway answers the request as it answers any, as the client its token names.
3. The host sends the answer on as the gateway writes it, so a stream is a stream there too.

- A request's time ends ten seconds before the host's limit for a call. `?wait` then answers with the run as it is now, a stream closes, and a request that waits for the controller is answered 504, saying its time ended.
- On a serverless host a stream goes on until its run ends or the request's time does, also after its caller has left.
- The gateway takes its tokens from `--token-file` or from an issuer. With neither it does not start there: each copy of the function would make a token of its own.
- `corbie start` starts it beside no controller and no runner there: the host calls those for a pass, and the gateway for a request.
- `corbie up` there runs the gateway in one function with the controller and the runner (see Roles).
- The host limits the size of a request, and so of the tree a submit uploads.

## Through a gateway

The package sends to a store or to a gateway:

| A client made with | Does each thing |
|---|---|
| `client.New`, from an identity, a controller's card and a store | on the store, signed and sealed with the client's own key |
| `client.Remote`, from a gateway's address and a token | as one request to the gateway, which does it as the token's client |

A command a client sends takes `--gateway <address>`, and sends the token in `CORBIE_GATEWAY_TOKEN`:

```
export CORBIE_GATEWAY_TOKEN=179bd50585d0
corbie run submit house --gateway https://corbie.example.com
```

- `corbie run …`, `corbie client show`, `corbie client secret …` and `corbie client value …` take `--gateway`. Any other command refuses it.
- The command uses no config and no store, and holds no key.
- A command prints the same through a gateway as with the client's own config.
- A submit sends each file the directory's machines read: the machines, their scripts and the files they include.
- A file given to a start is at a place whose names are not empty and hold no `.`, `[` or `]`.
- The gateway names the run a start starts.

## For a model

`corbie mcp` serves two tools to a model: the manual, and the command line. A command runs with the config the server was started on, and a call that names a config, a store or a gateway is refused. The server needs nothing running and keeps nothing.

The server's briefing to the model names its version and the directory it was started in, where its commands run and a relative path is read from. A model is then told when its server was started before an upgrade, or in another project.

```
corbie mcp                                        the model may run every command of Corbie's
corbie mcp --allow "run ls" --allow "run show"    the model may run those two only
```

`--allow` names a command by its whole name. A host that gives the model a shell lets it run every command there, so `--allow` limits a model only where the host gives it no shell and the commands named run no script.

`--allow` may name a program's command, as in `--allow "board new"`. When the server starts, it runs `corbie board manual --json` once:

1. The program's pages join the manual, and its commands' pages name its commands.
2. The model is told the program's page named after it, `board`, after Corbie's briefing.
3. The model runs `board new` with the command tool, as `corbie board new` runs it, with the server's config and store, and gets back what the program printed.

Run in a project, the manual tool gives the pages of the project's packs too (see manual.md), and the briefing tells the model to read them first.

A model never runs a program the server's line does not name, and `corbie start` never starts a program for a model.

Each call runs by itself. A call that stays until a run ends keeps no other call from being answered, and it ends when the model's host stops it.
