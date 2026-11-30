# Runner

A runner does the work. It takes jobs from its inbox, runs each one's script with the permissions the job was given, and sends back the result. This area is what a runner does with a job and the world a script runs in.

## Taking a job

A runner reads its inbox in the store of each controller it trusts. It acts on a job only if the job is from such a controller, signed by it, sealed to this runner, and still good. It does not start a job whose result is already overdue.

A runner takes a job only of a run at or under one of the prefixes it gave that controller with `--at`, `/` by default. A job outside them ends `denied`, and the refusal names the job's location, the runner's trust of the controller as what refused it, and the `corbie runner trust` command on the runner's computer that allows it. The location is the one the job carries, which is the controller's word.

A runner takes a job by writing its mark, only-if-new. Only one copy of a runner can write that mark, so a job is run once. A copy that finds the mark there leaves the job alone.

A copy reads only what it can act on. It reads every cancel, and it reads a job only when it has a place for one and no copy has marked it, which the names of the marks tell it. So a copy among many, before an inbox of a thousand jobs, reads a few and not all of them. Among the jobs that are free it picks at random, so copies that look at the same moment seldom reach for the same one. A mark's name carries its job's due time, and marks whose time has passed are cleared from the listing alone.

A runner runs several jobs at once, up to a number its owner sets, and leaves the rest waiting. It does not take a job it could not finish in the time its host has left, and leaves it for a copy with more time. A job that may take longer than the host gives any call can never be taken, so the runner fails it at once and says which of the two to change: the job's time limit or the host's.

## Running it

Each job runs in a process of its own, so it can be stopped at its time limit, held to a memory limit if it has one, and cannot bring the runner down. A script may run for five minutes unless its job says otherwise. The process starts with nothing of the runner's: no files, no environment. What it then reaches is what the job is permitted, and nothing else is kept from it.

The job names its script, the script's files and its input, and the runner reads them from the instance's record.

Every job has a scratch directory of its own, made for it and removed when it ends. A runner that starts removes the scratch directories left by one that was killed before it could. A path a script writes without a leading `/`, or on Windows without a drive, is in that directory; on Windows one with a leading `/` and no drive is refused. Everything a job starts is stopped when the job ends, however it ends.

When the script returns, the runner writes any blobs in the output into the instance's record and sends the output to the controller as the job's result, along with the permissions it used. If the script throws, the result's status is `error`; if it is refused something, `denied`; if it runs out of time, `timeout`. A promise rejected with no handler, as by an `async` function that throws, fails the job as a throw does. A thrown error's text is its `message`, as Node's `err.message` has it, and nothing more, so a machine reads the message as the script threw it. The runner writes where it was thrown as a line of the job's log, which `--watch` and the record print, and `run show` prints for a run the job failed: `thrown at line 3, column 9` in the script, and `thrown at lib.js line 11, column 22` in a file the script loads, named by its path in the job's `files:` without the leading `./`. A call inside a plugin's own library, or in code the script makes as it runs, is given as the line that made it. A script, or a file it loads, that cannot be read gives the line and column in its error, as it was written: `return (` gives `Unexpected end at line 1, column 9`. Everything a job writes for the controller is under a name that is that job's alone, so a write whose answer was lost is sent again. Only when the result is written does the runner delete the job from its inbox. It removes the mark once the job's due time has passed.

A result, and an emitted value the machine acts on, each go to the controller as a message of at most 256 KiB. One that is larger fails the job with an error that says to put the value in a blob. An emitted value the machine does not act on goes only into the record, with no limit.

## A machine a script defines

1. A script calls `machines.define`.
2. The job's process fills out and checks the definition, under the job's time and memory limits.
3. It sends each file and each stored definition to the runner as a blob the job makes.
4. The runner writes each one into the instance's record, as it writes any blob.

The runner reads no definition, so what reading one costs falls on that job alone. A job's process can store anything as a definition, as a script can with `blobs.make`, so the check that counts is the controller's, when a job starts the machine (see Machines).

## A tree a script submits

1. The job arrives with what it was sent of each tree it names in `trees:`: the tree's version and its files, as blobs in the instance's record.
2. A script calls `trees.submit`.
3. The job's process puts the script's files over the tree's, and fills out and checks every machine, under the job's time and memory limits.
4. It sends each changed file and each stored definition to the runner as a blob the job makes, and the runner writes each one into the instance's record.
5. The job's result names the tree's prefix, the version the job was sent and those blobs.

The runner reads no definition and records no tree. The controller records the tree when it takes the result, and takes nothing the job's process said on trust (see [Controller](controller.md)).

## Cancelling

The controller cancels a job by leaving a cancel for it in the runner's inbox. The copy of the runner that is running the job looks for one every few seconds, stops the job and everything it started, and sends a result saying it was cancelled. A copy that is not running that job leaves the cancel where it is, and it goes when it is no longer good. A cancel stops only a job of the instance it names.

## What a script is

A script is JavaScript, and is the body of a function. Its `input` is the job's input, and what it returns is the job's output.

```js
const page = http.get(input.url)
emit("fetched", { url: input.url, size: page.body.length })
return { title: html.parse(page.body).find("title").text }
```

A script starts with nothing: no files, no network, no environment. Everything it can do is a call to a plugin, and every call that reaches outside is checked (see Permissions). Calls wait for their answer, so a script reads from top to bottom with no callbacks.

Besides plugins, a script has JavaScript's own objects, such as `Math`, `JSON`, `Date` and `Map`, and `URL`, whose fields are read only. It has none of a browser's or Node's others: no `console`, `TextEncoder` or `setTimeout`. It has a few things of its own:

- `emit(name, value)` sends a named value up while the script runs. The name is text that is not empty. `log(text, ...)` and `progress(done, total)` are emits for a watcher's benefit. `log` writes its arguments on one line, apart by a space: text as it is, data as JSON, and any other value as JavaScript writes it as text, so `log("failed:", e)` writes `failed: Error: boom`. Emits are written to the record a few at a time, not one write each.
- `job` says which request this is. Every attempt after a failure has the same request name, so a script can use it to avoid doing something twice. A restart after a job ended well has a new one.
- `require` loads something by name or by path. A bare name is a plugin or a library that comes with the binary. A path starting `./` or `../` is read from the directory of the file that calls it, and is one of the files the job lists. Each of them is UTF-8 text, and a definition that lists a file that is not is refused when it is read. A file whose path ends in `.yaml`, `.yml` or `.json` gives its data, read as the `yaml` plugin reads a document, a `.js` or `.cjs` file runs and gives its `exports`, or throws at every require if it throws while it runs, and any other text file gives its text, so a script loads data and text shipped with its definition, such as a prompt in Markdown, with no permission and on any host.

Inside a job a map keeps its keys in the order they were written: in the script, in a map a plugin gives it, and in a map it gives a plugin. A job's input and output pass through the store as JSON, so the next job is given their maps with their keys sorted.

A value a script returns, emits or gives a plugin is data: text, a number, `true` or `false`, `null`, a list, a map, bytes, or a handle a plugin gave. A map is a plain object, as an instance of a class is, and bytes are a buffer or a view of one. `undefined` becomes `null`, and a `Date` becomes text. `NaN`, `Infinity`, a BigInt, a Symbol, a function, an invalid `Date` and any other object, such as a `Map`, a `Set`, an `Error` or a `Promise`, are not data: the job fails with status `error`, and the error names the value and its place in the value, as `a Map is not data` or `k.deep[1].x: -Infinity is not data`. A value nested more than 200 levels deep, or one that holds itself, fails the job the same way.

`Date` is the clock of the runner's computer, and its local time is UTC on every runner.

A script cannot start a job. Deciding what runs is a machine's work.

## Programs a job starts

A script that is permitted may start programs. Corbie checks the start: which program it is, and which secrets go to it. What the program then does is the program's own business. It runs as the runner's user and can read, write and connect as that user can.

A runner's owner can change that with one setting, the **exec wrapper**: a command put in front of every program a job starts. It is given when the runner is started.

```
corbie start runner --exec-wrapper "bwrap --ro-bind /usr /usr … --"

the script asks for      git status
the runner starts        bwrap --ro-bind /usr /usr … -- /usr/bin/git status
```

The wrapper can be a sandbox tool or a container, and so the owner sets what a started program can reach. Corbie passes it the job's scratch directory and permissions, in case it wants them, and claims nothing about what it does. A program finds its files in the scratch directory, so a wrapper must show that directory, and the programs, at the paths they have outside.

Nothing a script chooses reaches the wrapper itself. It is started with the scratch directory, the permissions and the runner's own search path, and no other variable. The variables a script gives a program are handed to the program inside, by the standard `env` tool, which the wrapper must be able to find; they then show in the computer's list of processes, as a program's arguments do.

## One runner is one box

Everything on a runner shares that runner: its user, its key, its computer. A job that is permitted to read the runner's files can read its key. Scratch directories are removed, but jobs on one runner are not walled off from each other, and on a serverless host the jobs that land on one warm copy share it in the same way.

Jobs that must be kept apart go to different runners. A runner is cheap to set apart: a container, a user of its own, or a function of its own. Enrolled with `--at`, it is sent only the jobs of runs at or under its prefixes.
