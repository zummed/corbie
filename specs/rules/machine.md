# Machines

The detailed rules behind the [Machines overview](../machine.md). Area code: `machine`. What is shared by every machine type is stated here once and is not repeated under Flow, Statechart or Agent. Counting attempts, keeping timers and ending a machine whose timeout has passed are the controller's, under Controller; which permissions mark a job for approval is under Permissions.

## Steps

**R-machine-01** A step is given the definition, the state the machine was left in and the events that have arrived since, and returns the new state and a list of requests; it does no work itself.
*Accept:* a flow of one script stage and one child machine is started; the first step entry in its record holds the `start` event, the state after it and only the two requests, and the script's output and the child's first step appear in the record after it.

**R-machine-03** Steps of one run happen one at a time and in order.
*Accept:* three results for one flow arrive together while two copies of the controller are running; the record's steps are numbered with no gap and no repeat, and each step's state follows from the step before it.

**R-machine-04** Taking the same step twice gives the same answer.
*Accept:* a step is taken twice from the same definition, state, events and step time; the two results are identical, including the names of the jobs, timers and tickets asked for.

**R-machine-05** Everything a machine has done can be read back from its record.
*Accept:* for a finished run, giving each step's recorded events to the machine in order, starting from nothing, reproduces every recorded state and every recorded request.

**R-machine-06** A machine runs until a step of its own ends it, it is cancelled, or it passes its timeout; one that is cancelled ends as cancelled and takes no further step, and one that is waiting costs nothing.
*Accept:* parity case 41: the root ends `cancelled` and its record holds no step after the cancel. A chart with no timeout waits on a ticket over a long stretch of simulated time with nothing arriving: no step is written for it and no job exists for it, and an answer at the end is taken as usual.

## Definitions

**R-machine-09** A definition gives exactly one type, by one of the fields `flow:`, `statechart:` and `agent:`, written anywhere in its mapping or given by a file it includes, and that field's value is its name.
*Accept:* `stages: …` then `flow: late` is a flow named `late`. A file holding only `include: ./m.yaml`, where `m.yaml` writes `flow: post`, is a flow named `post`, and one that writes `flow: mine` beside the include is a flow named `mine`. A definition with no type is refused, saying it gives none. `flow: a` including a file with `statechart: b` is refused, naming each type with its file and line, and so is a list of two includes that give a type each. *Test:* `Test_machine_type_is_one_field_anywhere`

**R-machine-139** A definition of any type may carry `meta:`, with any value; Corbie keeps it with the stored definition, never reads it, and fills in no expression in it.
*Accept:* a flow, a statechart and an agent each carry `meta:` holding text that begins `${` and does not compile, and each is accepted. The flow's stored definition holds its `meta:` as written, a machine written in place keeps its own, and the flow runs to its end as it does without it.

**R-machine-161** A definition of any type may give `description:`, plain text that says what the machine is for. Corbie keeps it with the stored definition, and refuses an expression in it.
*Accept:* a flow, a statechart, an agent and a machine written in place each give `description:`, and each stored definition holds it as written. A description holding `${input.n}` is refused at `description`. *Test:* `Test_machine_description_is_kept_as_written`

**R-machine-147** A definition of any type may give `title:`, text or text with expressions that read `input`, `values` and `run`. The controller fills it in when the run starts, from the filled input, as one line of at most 200 characters, each run of white space made one space and the rest cut, and keeps it in the run's record and never in its head. A title that cannot be filled in fails the run at its first step.
*Accept:* a flow with `title: "${input.channel}: ${input.said}"` started with `{channel: "#testing", said: "give me\n\na release card"}` is shown to its client with the title `#testing: give me a release card`, a child written in place has its own title, and a run that a send starts has the title its own definition gives, from the send's data; a viewer is shown none, and no version of any head holds the title. A title of 301 characters is shown as its first 200. A title that reads `stages` is refused at `title`. Parity case 111: a title that reads a part of the input it is not given fails the run, naming `title`, and starts no job. *Test:* `Test_machine_title_is_filled_in_when_the_run_starts`, `Test_machine_what_every_run_keeps_to`

**R-machine-10** The controller fills in each missing name of a run's input that has a `default` in the definition's `input:`, in the input and in each object that `properties` and `items` lead to, and checks the filled input against `input:`; an input that does not fit fails the run at its first step, naming each place, and starts nothing. The filled input is the data of the `start` event.
*Accept:* parity case 14. Parity case 105: a flow started with `{urls: [a], fetch: {timeout: 5}, pages: [{}, {size: 3}]}` gives its stage `depth: 2`, `fetch: {retries: 3, timeout: 5}` and `pages: [{size: 10}, {size: 3}]` from the defaults of its `input:`.

**R-machine-137** A definition's `input:`, a tool's `args:` and an agent's `reply:` are each a shape: a JSON Schema of an object, 2020-12 unless its `$schema` names another dialect, written in full with `type: object` or in the short form, which the client fills out when the definition is submitted. The short form of `input:` takes a name it does not give, and a `blob` there is the blob itself.
*Accept:* a flow with `input: { n: number, report: "blob?" }` started with `{n: 1, more: true}` ends done, and so does one started with a file as `report`; started with `{n: "one", report: "a report"}`, it fails with an error naming `/n` and `/report`.

**R-machine-138** A `default` in `input:` that `properties` and `items` do not lead to from the top, outside an entry of `$defs` that no `$ref` names, and a default that does not fit its own place, are each refused when the definition is checked.
*Accept:* a default under `anyOf`, one in `$defs` behind a `$ref`, and `default: two` for a number are each refused, and the refusal names its place. Defaults under `properties` and under `items` are taken.

**R-machine-12** When a client sends a definition, every short form in it is filled out into the one full form, and only the full form is stored and run; each short form has one meaning and one place it can be written.
*Accept:* a statechart sent with a transition written as a bare state name, and the same chart with that transition written out, give the same stored definition, and the definition shown for the run contains no short form. A short form written in a place other than its own is reported as a problem naming that place.

**R-machine-16** A definition is checked as a whole, and everything wrong with it is reported together.
*Accept:* a definition with an unknown field, an expression that does not compile and a reference to a stage that does not exist is refused once, with three problems, each naming its place and its line. A definition whose child, named by the path `./kids/kid.yaml`, has an expression that does not compile is refused with one problem, which carries the file `kids/kid.yaml` and the line in it.

**R-machine-17** The client checks a definition before sending it, and the controller checks it again with the same code and refuses what fails.
*Accept:* a definition with a mistake is submitted; the command fails listing the problems, and nothing has been written to the store. A trusted client writes a start carrying a full-form definition with two mistakes straight into the controller's inbox; no run is made, and the receipt lists the same two problems, in the same words, that the client's own check gives for that definition.

**R-machine-19** A run never changes its definition; a machine changes how it works by changing a child's definition and starting the child again.
*Accept:* the definition shown for a long-running chart is the same after its hundredth step as after its first, and no message a client can send alters it. A chart runs a child whose machine is given by an expression; a script hands back a newly made definition and the chart enters the state again; the new child runs the new definition and the chart's own definition is unchanged.

**R-machine-132** Each mapping a definition may hold has one shape, which gives its fields, the kind of value each takes, what each is for, and, where the mapping is one of several sorts, which fields each sort holds; a definition is read by its shapes.
*Accept:* an agent's definition is described as its type and name field and what every type takes, the agent's own fields, and the shapes of a model, a tool and a job, each once. A field added to a model's shape and to its reader must be on the agent's page of the manual; added to one and not the other, it is the fault C-machine-23 refuses.

**C-machine-23** A reader that reads a field its shape does not name, reads one as another kind of value than its shape gives it, or leaves a field its shape names unread, is refused as a fault of Corbie's whenever a definition is read. A shape its reader could stray from would name a field that is then refused, or leave one that is read unsaid. *Test:* `Test_machine_reader_reads_exactly_what_its_shape_names`

**C-machine-04** A field its type does not know, a field written twice or a name in the wrong case is refused, in a written definition and in a stored one alike. A field quietly ignored is a mistake nobody is told about, and the controller does not take a client's word for what it stores. *Test:* `Test_machine_unknown_or_repeated_field_is_refused`

**C-machine-06** A YAML alias may not contain itself, and a file whose aliases make more than about 100 times what it writes, past 1000 values, is refused. The YAML reader does this only when it decodes, and a tree of its nodes holds each alias once, so a file with an alias is decoded first. 491 bytes of aliases otherwise ended a process capped at 4 GB in 5 seconds, and neither a client nor a job has a limit on its memory by default. *Test:* `Test_machine_alias_growth_is_refused`

**C-machine-08** A plain value that YAML would read as a date or a time stays the text that was written. An unquoted `2026-10-01` is otherwise changed before any expression sees it. *Test:* `Test_machine_date_like_value_stays_text`

**C-machine-10** An expression is compiled when the definition is checked, not only parsed. Some mistakes pass a parse and would otherwise first show when a step runs. *Test:* `Test_machine_check_compiles_every_expression`

**C-machine-25** No file a definition reads leads back to itself: a machine file or an included file that names a file already being read, with machines written in place between them as well, is refused, and the refusal names the chain. Such a definition is read without end. *Test:* `Test_machine_file_leading_back_to_itself_is_refused` and `Test_machine_made_definition_leading_back_to_itself_fails_its_job`

**C-machine-26** A machine as it is stored is at most 4 MiB, with a reference for each of its files and child definitions. One past it is refused at its place, by the client and by a job's `define`, and nothing is stored. A step reads no more of a stored definition, and one larger would be stored and then never read. *Test:* `Test_machine_definition_counted_as_stored` and `Test_machine_made_definition_past_the_most_fails_its_job`

## Values

**R-machine-21** A value that is exactly one expression takes the expression's value, whatever its type; text with expressions inside it is text with the values filled in; everything else is literal.
*Accept:* `count: "${input.n}"` with the input `{ n: 3 }` gives the number 3, and with `{ n: [1, 2] }` gives the list. `"Look into ${input.topic}."` with the topic `the disk` gives `Look into the disk.` `n: 3`, `title: hello` and a nested map arrive in a job's input exactly as written.

**R-machine-24** Expressions are JavaScript, and an expression reads `input`, `values`, `run` and what its machine's type adds, and nothing else. `run` holds the run's `id`, its `location`, its `key`, its `address`, its `context` and its `tree`, the prefix of its tree. `run.key` is the key of a run at a keyed location, and null for any other run. `run.address` is `{ at, run }`, with `key` for a keyed run: the address `event.from` gives for the run's sends.
*Accept:* `${input.urls.filter(u => u.startsWith("https")).length}` gives the number of matching items. A flow's expression that reads `states`, and an expression that names something outside the language itself such as `require` or `process`, are each refused when the definition is checked. `${run.id}` gives the run's ID in a flow's output, a statechart's final state, an agent's prompt and a limit's `timeout`, and `${run.location}` gives `/home/devices/boiler` and `${run.tree}` gives `/home` for a run there. A run there reads `run.key` as null and `run.address` as `{ at: /home/devices/boiler, run: <its ID> }`, and the run for the key `kitchen` at `/home/rooms/room` reads `kitchen` and `{ at: /home/rooms/room, key: kitchen, run: <its ID> }`. Parity case 137: the address a run hands out as `run.address` is the one its receiver reads as `event.from`. *Test:* `Test_machine_run_is_read_in_every_type`

**R-machine-27** An expression in a field that is a name is refused: a thing's name, a type, a permission's kind, a deny entry, a secret's name, a tag, a ticket's name. The path of a script or a machine is a name too, except that it may be exactly one expression that gives a stored definition or script.
*Accept:* seven definitions, each with `${input.x}` in one of these fields, are each refused when checked, and each refusal names the field. `machine: "${input.definition}"`, given a stored definition, runs it as a child; `script: "./${input.name}.js"` is refused when checked.

**R-machine-133** A condition, such as `when:`, is exactly one expression, written `${…}`; a condition written any other way is refused when the definition is checked. It holds unless its value is false, null, zero or empty text.
*Accept:* a flow stage with `when: ${input.n > 1}` runs for `{"n": 2}` and is skipped for `{"n": 1}`. A stage with `when: input.n > 1`, and a statechart transition with `when: "x ${input.n}"`, are each refused when checked.

**R-machine-29** An expression may run for one second.
*Accept:* a stage's input holds an expression that loops for ever; the run fails after about a second with an error that names the expression's place.

**C-machine-171** An expression whose value holds `NaN`, `Infinity`, a BigInt, a Symbol, a function, an invalid `Date` or an object other than a plain object or a list fails, and the error names the expression's place and the value, as `NaN is not data`. JSON has no such value: let through, `NaN`, `Infinity` and an invalid `Date` become null, a function is dropped, a `Map` becomes a map with nothing in it, and the run goes on with a value nothing wrote. `undefined` in a list or a map is null, and the map keeps its key, as in a script's value. *Test:* `Test_machine_expression_value_that_is_not_data_fails`

**R-machine-172** A step that cannot fill in its values fails with the error of every expression that failed, each naming its place, in the same order every time the step is taken.
*Accept:* parity case 172: a stage whose input holds two expressions that fail fails with both errors, `x` before `y`. A job whose `timeout:`, input mapping and input list hold failing expressions gives every one, with the same text on every fill. *Test:* `Test_machine_step_reports_every_failing_expression`

**R-machine-30** The time an expression sees is the time of the step, in UTC, taken from the step's inputs; random numbers differ from one expression to the next but are the same if the step is taken again.
*Accept:* two expressions in one step read the time and get the same value, and each asks for a random number and gets a different one. The step taken again, by another copy of the controller at a later moment, gives the same time and the same two numbers. On a computer set to another zone, `new Date().getHours()` gives the step's hour in UTC.

**C-machine-12** One expression cannot change what the next one sees. Anything shared that an expression could alter would make a step's answer depend on the order of evaluation. *Test:* `Test_machine_expression_cannot_alter_shared_names`

**C-machine-13** A value an expression throws is turned into text within the expression's one second. Turning it into text runs the definition's own code, which could otherwise run for ever. *Test:* `Test_machine_thrown_value_is_shown_within_the_limit`

**C-machine-14** Running out of time stops only the expression that ran out. A stop that arrives late must not end the next expression. *Test:* `Test_machine_expression_timeout_stops_one_expression`

**C-machine-15** An expression that calls itself without end fails with an error. Unbounded depth ends the process, not the expression. *Test:* `Test_machine_expression_depth_is_bounded`

**C-machine-174** An expression reads data however deep it nests. The engine's call depth is bounded, and a value frozen with one call for each level would fail an expression that reads a value a script returned. *Test:* `Test_machine_expression_reads_deeply_nested_data`

## Jobs

**R-machine-33** A job is a script, a machine, or a send. A machine is named by its file (`machine:`) or by its location (`call:`), and a send delivers an event and returns nothing. A runner executes a script. A machine named by its file is started by the controller as a child run, and one named by its location as a run of its own whose result is the job's output.
*Accept:* a flow with a script stage and a machine stage: the record shows one job sent to a runner and its result arriving as the first stage's `done`, and a new run whose head names the flow as its parent, with nothing sent to a runner for the second stage itself.

**R-machine-35** A job of either kind has an input, the permissions it may use, a limit on time, and optionally a restart policy, written the same way for both; a script also has a limit on memory and tags that choose its runners.
*Accept:* a script job written with all six is sent, carrying that input, those permissions and both limits, to a runner holding the tags; a machine job written with an input, a time limit and a restart policy behaves as parity cases 30, 98 and 62 show, and a machine job written with memory or tags is refused when checked.

**R-machine-175** A job may run a command: `command:` names `export`, `submit`, `ls` or `show`, written out, and the job takes `input:`, `allow:`, `deny:`, `timeout:`, `approve:` and `meta:` and nothing else. A hook runs no command, and a machine made while running that asks for a job that runs one fails.
*Accept:* `Test_machine_jobs_command_is_written_out_and_refused_when_stale` and `Test_controller_made_machine_runs_no_command`.

**R-machine-136** A program using Corbie as a library can list a definition's jobs, each with its place.
*Accept:* a flow of the two stages `a` and `b` gives `stages.a.job` and `stages.b.job`, in that order. An agent with the one tool `add` gives `turn`, `tools.add.job`, and the jobs of the tools for working with blobs that every agent has.

**R-machine-135** A `timeout:` with an expression is filled in when its job is asked for, and `limits: { timeout: }` when the run starts; a filled value that is not a length of time fails the machine.
*Accept:* a flow whose stage `it` has a job with `timeout: "${input.t}"` is started with `{t: "2s"}`, and its script is stopped after 2s; started with `{t: "soon"}`, the run fails, and the error names `stages.it.job.timeout`. A flow with `limits: { timeout: "${input.t}" }` started with `{t: "1s"}` fails as out of time after 1s; started with `{t: "soon"}`, it fails, and the error names `limits.timeout`.

**R-machine-146** A job's `restart:` says what happens when it ends: `after:` is `failure`, its default, or `always`; `limit:` is a number, or a number in a length of time, with no limit by default; `delay:` is one length of time, or two with `to` between them, `1s to 5m` by default. A policy that cannot be read is refused at its place. A job with no policy runs once.
*Accept:* `{ limit: 5 in 1h, delay: 2s to 1m }` reads as written, and `{ limit: 0 }`, `{ after: never }` and `{ delay: 1m to 1s }` are each refused. *Test:* `Test_machine_a_restart_reads_as_written`, `Test_machine_a_restart_is_checked`

**R-machine-36** A job may be written where it is used or kept in its own file; a script is a file named by its path, its job lists the files the script loads, and a client sends them along with the definition. A path in a definition reads from the context, or from the directory of the file it is written in when it starts `./`. A definition keeps every path from the context.
*Accept:* a stage whose child flow is written in place, and one that names the same flow in a file, produce records of the same shape and the same output. A job names `./fetch.js` and lists `./lib.js`: both are in the run's record before the first step is taken, and the script loads `./lib.js` and runs. A flow names the child `./kids/kid.yaml`, whose stage names `./kid.js`: the child runs `kids/kid.js`. A machine in `deep/down/` that names `lib/s.js` reads the file at the top of the context, and one that names `../s.js`, or a path from the top of the disk, is refused. *Test:* `Test_machine_paths_read_from_the_context`, `Test_machine_require_finds_what_a_job_names`

**R-machine-39** Every job has a name that says what asked for it: a stage, a state, a tool or an agent's `turn`. A hook's job has the name of the job it runs for, `.` and the hook's name. Jobs asked for in one step under one name add `.` and a number: an item of a list its position from 0, and an agent's second call of one tool in a turn, or its second preview, `.1`. A name that asks again in the run adds `#` and the count of times it has asked, and a later attempt adds `@` and its number.
*Accept:* parity cases 01, 16, 85 and 84, one for each: the record names the job after the stage, the state, the tool and `turn`. Parity case 63 names the hook's job `guarded.approval`, and parity case 66 `guarded.0.approval`. `each:` over three items gives three jobs named for the stage and the positions 0, 1 and 2, and parity case 10's error names the second item as item 1. A stage with `restart: { limit: 1 }` whose first fails has its second attempt's job named with `@2`. Parity case 89 calls `guarded_add` twice in one turn and names the jobs `guarded_add` and `guarded_add.1`. Parity case 16 enters the state `working` four times and names its jobs `working`, `working#2`, `working#3` and `working#4`, and parity case 90 names an agent's second turn `turn#2`.

## Events

**R-machine-44** Every event has the same shape: a name, where it came from, and its data.
*Accept:* a chart receives a start, a job's `done`, a job's `failed`, a timer, an answer to a ticket, an emitted value and an event from its parent; each is written in the record with those three parts, and the answer is also marked `answer: true`.

**R-machine-45** A machine is started by a `start` event carrying its input; a job that ends well arrives as `done` with its output, and one that does not arrives as `failed` with its error.
*Accept:* parity cases 30, 42 and 43.

**R-machine-48** A `failed` event also carries whatever output the job still gave.
*Accept:* a child chart ends in a final state with `end: failed` and an output; its parent's `failed` event carries the error and that output, whether the parent is a chart or a flow.

**R-machine-49** A timer arrives as an event under the timer's name, and an answer to a ticket under the ticket's name.
*Accept:* parity cases 20 and 21.

**R-machine-51** A script sends an event up while it runs by emitting a named value, and a child machine by sending to its parent; the two arrive the same way, as an event with that name from that job.
*Accept:* parity case 26 with the emitted value's own name in `on:`. A parent chart has a rule for `page` on a state with a job; once with the job a script that emits `page`, and once with the job a child chart that sends `page` to its parent, the parent's record shows an event of the same shape and the same transition taken.

**R-machine-53** A parent can send a named event down to a child machine, and any other run is sent to by its address. No client, machine or script can send an event named `start`, `done`, `failed`, `timer` or `call`.
*Accept:* parity case 33. Parity case 38: the bottom chart's event is delivered to the top only because the middle chart passes it on, and the answer comes down the same way. *Test:* `Test_machine_no_event_takes_a_name_of_corbies`, `Test_machine_emitted_value_takes_no_name_of_corbies` and `Test_runner_emit_cannot_take_a_name_of_corbies`

**R-machine-55** A value a script emits goes to the machine that asked for the script, and to no machine above it unless that machine sends it on.
*Accept:* parity case 37: the child chart's script emits two values, and the parent, which has a rule for them on the state that runs the child, never takes it.

**R-machine-56** The client that owns a root's tree takes the place of its parent: it can send the root named events by its address, and what the root sends up is written in its record, where the client and any watcher can see it.
*Accept:* a client sends `go` with data to a root chart that has a rule for it; the chart receives an event named `go`, from `{ client }`, with that data, and takes the rule. Parity case 23's chart is run; its record holds the three events it sent to its parent, in the order sent, and a client following the record sees each.

**R-machine-58** Events sent from one run to another, between a parent and a child or by address, arrive once each and in the order they were sent, across steps as well as within one.
*Accept:* a controller is stopped after carrying out half of a step that sends an event to a child, and the next pass repeats the step's work; the child's record shows the event once. Parity case 35's charts are run twenty times; each time the parent receives `up1` to `up5` in that order, and the child receives the five sent down in the order written. A child sends `begin` in one step and `end` in its next; the parent receives `begin` first, however the controller's passes fall.

**R-machine-61** An event sent to a child the sender knows is not running is noted in the sender's record as undelivered and fails nothing; one sent to a child that has ended before the sender has heard so is dropped by the child.
*Accept:* parity case 94: the parent's record notes the event `hello` as undelivered, and the parent carries on.

**R-machine-63** An event sent up is delivered to the parent whatever the two types are, and the parent's type handles it in its own way.
*Accept:* a chart under a chart: parity case 33. A chart under a flow: parity case 50, where the event is one of that stage's emitted items. A chart under an agent: parity case 103, received and ignored. A flow whose `emit:` names a stage, under a flow, under a chart and under an agent: the parent receives each item as the stage emits it. An agent child sends nothing up under any parent.

**R-machine-64** An event sent down is delivered to the child whatever its type, and the child's type handles it in its own way.
*Accept:* chart to chart: parity case 33. Chart to flow: parity case 45. Chart to agent: parity case 87. A flow and an agent have nothing to send with, so there are no other pairings.

**C-machine-17** An event sent down before the child has taken its first step waits for the child; it is not counted as undelivered. A parent may send in the very step that starts the child, and the start and the event travel separately. *Test:* `Test_machine_event_sent_before_child_starts_is_kept`

**C-machine-18** An emitted value the machine has been given is not given to it again, however many times the message about it arrives. Messages may arrive more than once, and an item started twice is work done twice. *Test:* `Test_machine_emit_delivered_twice_is_taken_once`

## Locations and addresses

**R-machine-153** A file's `lifetime:` says how runs start at its location: `singleton`, `keyed` or `transient`, the default, which is stored filled in. Only a type whose runs take sent events, the statechart, may be `keyed`. `lifetime:`, `update:`, `receive:`, `read:` and `limits: { runs: }` belong to a file at a location, and are refused in a machine written in place or made while running.
*Accept:* a file with no `lifetime:` is stored as `transient`; a type that takes no sent events with `lifetime: keyed` is refused at `lifetime`; `lifetime:` in a machine written in place and `limits: { runs: 2 }` in one made while running are each refused at their place. *Test:* `Test_machine_a_file_says_how_its_runs_start`

**R-machine-154** A file's `update:` is `restart` or `drain`, stored filled in: `restart` for a singleton and `drain` for any other by default. A singleton always restarts, and `update: drain` on one is refused.
*Accept:* `lifetime: singleton` alone is stored with `update: restart`; with `update: drain` it is refused at `update`. *Test:* `Test_machine_update_says_what_a_change_does`

**R-machine-155** `limits: { runs: N }` caps how many runs at a keyed or transient file's location are running at once. N is at least 1, and `runs` on a singleton is refused.
*Accept:* a keyed chart and a transient chart with `runs: 50` are stored with 50; `runs: 0` and `runs:` on a singleton are refused at `limits.runs`. Parity case 138. *Test:* `Test_machine_runs_limits_a_keyed_or_transient_file`

**R-machine-156** A file's `receive:` is a list, for every event, or a mapping from an event's name to a list. An entry is a location pattern or `client:<name>`, written out; a pattern is read from the tree's prefix unless it starts with `/`, and holds no `..`, `.`, empty name, `+` name, `#`, backslash or control character. An event's name in it is written out and is none that Corbie gives a machine itself.
*Accept:* `receive: [thermostats/*, /work/**, client:panel]` is stored for every event and `{ set: […], stop: [client:panel] }` by name; an entry with an expression, `client:`, `../up`, `a//b`, `x#y` or `+/z`, and the event `done`, are each refused at their place. *Test:* `Test_machine_receive_says_who_may_send`

**R-machine-164** A file's `read:` is a list of `client:<name>` entries, written out, each once.
*Accept:* `read: [client:wall, client:phone]` is stored as written; `wall`, `client:`, `client:${input.who}` and a second `client:wall` are each refused at their place, and so is `read:` in a machine written in place and in one made while running. *Test:* `Test_machine_read_names_clients`

**R-machine-165** An expression reads the principal a client sent an event for as `event.principal`, at an event to the run's address and at an answer to a ticket, and the principal a client started the run for as `run.principal`. Each is empty when the client named no principal.
*Accept:* a statechart started for `alice@example.com` whose rule for its ticket's answer is `when: "${event.principal != '' && event.principal != run.principal}"` stays where it is at an answer sent for Alice, and ends at one sent for `bob@example.com` with the two as its output. An event Bob's client sends to the run's address gives `event.principal` the same. Started and answered by a client that names no principal, the run stays where it is, and both read as empty. *Test:* `Test_machine_reads_the_principal_of_a_run_and_of_an_event`

**R-machine-157** An address is `{ at }`, `{ at, key }` or `{ at, run }`, or exactly one expression that gives one. `at`, `key` and `run` may hold expressions; a location written out is checked with the definition, and one with expressions when it is filled in, as is a whole address. A location is read from the tree's prefix unless it starts with `/`, and a name in it is not empty, `.`, `..` or `+`, and holds no `#`, backslash or control character. A key filled in is kept as it is, so a send to one that is empty or past 256 characters is undelivered. An address that names both a run and a key, as `event.from` does for a keyed run, goes to the run.
*Accept:* `{ at: devices/boiler }`, a key filled from the input, a full path with a run, and `${input.from}` giving `{ at, run, key }` or `{ client }` each fill in as written. `{ at: ../up }`, a written address with both `key` and `run`, `to: "to ${input.x}"` and an address with no `at` are refused when checked; `${input.at}` filled with `../x` or empty text, and `${input.id}` in `run` filled with `c1/../y`, fail the job. A key filled in as empty text is kept, empty. *Test:* `Test_machine_address_names_a_run`

**R-machine-158** An expression and an allow entry's scope read the values set at the run's location or above as `values.NAME`. A value is read by its name: `values[expr]` and `values` alone are refused when checked, and the names a definition, a draft with its children and a job read can be listed. An expression that reads a value not set fails, naming the value and the run's location.
*Accept:* a definition reading `values.GREETING`, `values['ROOM']` and `net:${values.HUB}:443` lists those three; with them set its job is filled as `kitchen` and `net:hub.lan:443`; with `HUB` not set it fails with `the value HUB is not set at /home/devices/boiler or above`. `${values[input.name]}` and `${Object.keys(values)}` are refused. *Test:* `Test_machine_values_are_read_by_name`

**R-machine-159** A send, written `send: { to, event, data }` inside `job:`, delivers an event to a run by its address and returns nothing (R-machine-33). Beside `send:` it takes `approve:`, `meta:`, `allow:` and `deny:`, and no other field of a job. A job writes exactly one of `script:`, `machine:`, `call:` and `send:`, and a sent event's name is written out and none that Corbie gives a machine itself.
*Accept:* a send with `approve:`, `meta:` and `allow:` passes; a send with `input:` and `timeout:`, a send with a script, a send of `done` and a send whose event is an expression are each refused at their place. *Test:* `Test_machine_a_job_sends`

**R-machine-160** A job may be `call: <location>`, with `key:` for a keyed location, and an input. A call of a transient location starts a run there and waits, and its output is that run's result. A call of a keyed location or a singleton gives the run there the event `call`, its data the input and its `event.from` the calling job, and the job's output is the data of that run's first send to `event.from`. `call:` and `key:` are text or expressions, and a call takes no memory, tags or files.
*Accept:* a call filled from the input names `services/weather` with its input and is no machine; a call with a key filled from the input names it; a call with `tags:`, one at `x/../y`, a `key:` with no `call:` and a `call:` written as a mapping are refused, the last naming the location as `call:` writes it. Parity cases 123 and 188, and 192: a hook's job calls a keyed location with its key. *Test:* `Test_machine_a_job_calls`

**C-machine-32** A key is any text of 1 to 256 characters. Past that, or empty, the send is noted as undelivered in the sender's record, and nothing is read or written for it. A key comes from outside, so one that is wrong fails the send and not the machine. *Test:* `Test_machine_key_past_its_bound_writes_nothing`

## Include

**R-machine-144** A mapping read by a shape, or a mapping of names, may name files with `include:`, one or a list, and a name may end in `#path` to take the value at that path. The client writes the definition out before it sends it: in a mapping the included fields are merged in at every depth. A value the including file writes wins, a file's values win over those of the files it includes and an earlier file's over a later one's, and where the two values are not both mappings the winner's is taken whole, so a list or a text the including file writes replaces the included one. A file merged in whole by two routes is merged once. The stored definition holds no `include:`, and `include:` in what a shape gives as a value stays as written.
*Accept:* `stages:` includes `./first.yaml` and `./second.yaml` and writes `own`; `first.yaml` writes `a` and `own` and includes `./inner.yaml`, which writes `a` and `b`; `second.yaml` writes `b` and `c`. The flow runs its own `own`, `first.yaml`'s `a`, `inner.yaml`'s `b` and `second.yaml`'s `c`. An agent writes `model: { effort: high }` and includes a file whose `model:` gives `name` and `secret`: its model has all three. A tool it writes with `description:` keeps the `job:` the included tool of that name gives. `tools: { read: { include: ./tools.yaml#read } }` takes `read` and no other tool of `tools.yaml`. A flow, a chart, an agent, a toolkit and an agent written in place each take fields from a file, and a definition and a machine written in place each take their type from a file they include. `include:` under a job's `input:`, in `meta:` and as a field of an input's shape stays as written. *Test:* `Test_machine_include_merges_at_every_depth` and `Test_machine_type_is_one_field_anywhere`

**R-machine-145** A path in an included file is read from that file's directory, and only a field a shape gives as a path is a path.
*Accept:* an agent in the top directory includes `./kit/base.yaml` and `./kit/tools.yaml`. Its stored definition names `./kit/ask.js`, a hook's script, `./kit/turn.js`, each tool's script, list and files, `./top.js` for a tool's `top.js`, and `./kit/lib/child.yaml`, whether written as a job's `machine:` or below a machine written in place. A chart's states included through two files name their script, a named job and a job's `machine:` from the last file's directory. Under `input:`, `script: ./x.js`, `files: [./y.js]` and `machine: ./z.yaml` stay as written, and a tool named `script` keeps its job's path right.

**R-machine-148** Inside a list that is not data, an item `{ include: <file> }` is replaced by that file's list, item by item, or by its value as one item, and `{ include: <file>#<path> }` by the value at that path. A path with nothing at it is refused at the include.
*Accept:* `allow:` holds `{ include: ./perms.yaml }`, whose list holds `{ include: ./more.yaml }`, then a written entry, then `{ include: ./base.yaml#extra.allow }`: the stored `allow:` holds the four entries in that order. `{ include: ./base.yaml#nothing }` is refused naming the file and the path, and an item `{ include: … }` in a job's `input:` list or in `meta:` stays as written. *Test:* `Test_machine_include_splices_into_a_list`

**R-machine-149** A text may be a list of pieces, each a text or `{ include: … }`, joined by one empty line, and a single `{ include: <file> }` in a text field is a text of one piece. A whole file included into a text is its text as written, and `#path` gives the text at that path.
*Accept:* `title:` of `{ include: ./intro.md }`, `Then go on.` and `{ include: ./base.yaml#words.closing }` stores the three texts joined by one empty line. A piece that is a number is refused at its place. *Test:* `Test_machine_text_is_joined_from_pieces`

**R-machine-150** `${…}` in an included text is an expression, checked with the definition and filled in at run time like any text. A literal `${` is written `${'${'}`.
*Accept:* a title included from `t.md` holding `On ${input.topic}` is filled in as `On bees`; one holding a mistake in its expression is refused at `title`. A job's input `"${'${'}x}"` gives the job `${x}`. *Test:* `Test_machine_included_text_holds_expressions`

**R-machine-151** The stored definition keeps the file and the line of each value it was written out from, by its place. The client can print the definition written out, in the order it is written, each value with its file and line, a machine written in place in place and a machine kept in its own file as its path.
*Accept:* the overview's `family.yaml` and `base.yaml` print exactly the lines it shows, and the stored definition gives `model.effort` as `family.yaml:3` and `allow[0]` as `base.yaml:3`. *Test:* `Test_machine_written_out_keeps_file_and_line`

**R-machine-162** A file of one line, `include: <file>`, places the machine that file holds at its own location: it takes the type, the name and every field from it, `lifetime:` and `receive:` among them, and a field it writes itself wins. Two placements of one file are two locations with one name, and a change to the included file changes each (R-machine-152).
*Accept:* `bot/chat/post.yaml` is `include: .packs/slack/chat/post.yaml`, which holds a flow named `post` that receives from `bot` and runs `./post.js`. Submitted at `/x`, it is a flow named `post` at `/x/bot/chat/post` that receives from `bot` and runs `.packs/slack/chat/post.js`, it is written out with `flow: post` first, and nothing is at a location below `/x/.packs`. `ops/chat/post.yaml` places the same file and writes `receive: [ops]`: it is a second location, named `post`, that receives from `ops`. Read alone from the top of the tree, the placed file runs. *Test:* `Test_machine_one_line_placement`

**R-machine-173** A file whose name ends in `.test.yaml` is a test file: it has no location and is no machine of its tree, whatever it holds. *Test:* `Test_machine_test_file_has_no_location`

**R-machine-152** A file is changed when the machine written out from it differs: its stored form, with each file it names by its contents and each child definition the same way. Where each value is written takes no part, so moving a line changes nothing.
*Accept:* adding a comment above the values of an included file leaves the hash as it was; changing a text piece it includes changes it. *Test:* `Test_machine_hash_leaves_out_lines`

**C-machine-33** An included file is read as a definition is: a number is a number, a plain value YAML would read as a date or a time stays the text written, and an empty file is refused, as an empty definition is. A file that is a list is included only into a list. Read otherwise, `restart: { limit: 2 }` in a job is refused and an unquoted `2026-01-02` changes before any expression sees it. *Test:* `Test_machine_included_file_is_read_as_a_definition_is`

**C-machine-34** A definition and what is below it write out at most 1,000 includes, a file included by two routes counting each time, and the rest are refused. Files that each include the next twice grow past what a process can hold from a few bytes each, and they do not lead back to themselves. *Test:* `Test_machine_includes_are_limited`

**C-machine-35** A problem in an included file names that file, and a problem in what a definition writes itself does not. A place alone would send an author to the wrong file. *Test:* `Test_machine_include_problems_name_the_file`

## Children

**R-machine-65** A child's ending well is one `done` event to its parent carrying the child's output, whatever the two types are.
*Accept:* a flow under a flow: parity case 54. A chart under a flow: parity case 47. An agent under a flow: parity case 86. A flow under a chart: parity case 42. A chart under a chart: parity case 30. An agent under a chart: parity case 87. A flow and a chart under an agent: parity case 85. An agent under an agent: parity case 91.

**R-machine-66** A child's failure is one `failed` event to its parent, which the parent may handle, whatever the two types are.
*Accept:* a flow under a flow: parity case 56. A chart under a flow: parity case 48, with the child's output readable as well. An agent under a flow: parity case 86. A flow under a chart: parity case 43. A chart under a chart: parity case 31, with the child's output in the event as well. A flow and a chart under an agent: parity case 85, where the model is told. An agent under a chart: a state whose agent child fails at its first turn takes its rule for `failed` with the agent's error. An agent under an agent: the lead's model is shown the helper's error and takes another turn.

**R-machine-67** A child's failure that its parent has no rule for fails the parent, whose error names the job and then gives the child's error.
*Accept:* a flow under a flow: parity case 55. A chart under a flow: parity case 49. A flow under a chart: parity case 44. A chart under a chart: parity case 32. An agent under a flow and an agent under a chart: the parent fails with an error that names the stage or the state and then gives the agent's error. An agent parent has no such case, because every tool's failure goes to its model.

**R-machine-68** A child never outlives its parent: when a machine is cancelled, every script job and every machine below it is cancelled too.
*Accept:* a flow over a flow: parity case 61. A flow over a chart: parity case 52. A chart over a flow: parity case 102. A chart over a chart: parity case 41. An agent over a chart: parity case 104. A flow over an agent, a chart over an agent, an agent over a flow and an agent over an agent: the root is cancelled while the child is busy for six seconds; root and child both end `cancelled`, and so does any script job either had running.

**R-machine-69** When a machine ends, by finishing or by failing, everything still running below it is cancelled.
*Accept:* parity cases 03, 10, 55 and 59, where a flow fails while a child runs; parity case 92 with two named jobs in one state.

**R-machine-72** Where a machine starts many children at once and one of them fails, the others are not disturbed unless the failure fails the parent.
*Accept:* a flow's `each:` over flows: parity case 58. Over charts: parity case 53. Over agents: three agents started by `each:`, the second failing at its first turn, give a list with two outputs and one error. A chart state with several named jobs: parity case 92, where the failure nobody takes fails the chart and the other child is cancelled. An agent's calls in one turn: parity case 85.

**R-machine-73** A definition made while a machine runs, by a script or by an agent, is filled out, checked and stored exactly as one sent by a client is, and can be run as a child.
*Accept:* a script defines a machine written with short forms and two mistakes, and is refused with both problems, worded as the client's check words them; with the mistakes mended, the same call gives back a stored definition in full form. A flow's first stage defines a machine and returns it; the second stage's job names it by exactly one expression, and the child runs to its end.

**R-machine-75** Whether a child's marked jobs have a `before` hook is settled where the child is started.
*Accept:* a definition made at run time marks a job for approval and writes no hook; started under a machine with no hook anywhere above it, its job is denied, saying that no hook runs before it, and nothing is sent to a runner for it; started under a machine with a `before` hook for it, it runs. *Test:* `Test_machine_made_definitions_approvals_are_checked_where_it_is_started`

**R-machine-76** By default a root may have sixteen levels of machines below it, a hook that is a machine uses a level like any child, and a job that would go deeper fails.
*Accept:* parity cases 79, 78 and 100.

**R-machine-79** A definition may limit how many jobs its run starts, and a job past the limit fails. The limit counts the jobs the run itself starts, a hook's among them, not the tree below it.
*Accept:* a flow limited to three jobs has four stages in a chain; the first three run and the fourth stage's job fails with `job limit reached`. Parity cases 80, 81, 82, 83, 99 and 101: every job they ask for starts and none fails for the limit.

**R-machine-81** A job past the depth limit or the job limit is not restarted, and neither is a call or a send that was refused or not delivered, whatever the lifetime of the location it names.
*Accept:* a stage with `restart: { limit: 2 }` whose child would be a ninth level; the record shows the job refused once with `depth limit reached` and no later attempt.

## Waiting on the outside

**R-machine-82** A machine waits for a person or an outside system by waiting on a ticket, which its step creates as a random value and hands to whoever should answer.
*Accept:* the review chart enters `waiting`; its head gives the ticket's name and not its value, the value is in its record, two runs of the chart get different values, and run as a child with a send that reads `${tickets.verdict}`, it gives its parent the value its record holds.

**R-machine-84** A client answers by naming the run and the ticket and giving a value; the value arrives as the event's data, any client that holds the ticket may answer, and what the answer says about who gave it is given to the machine as written, unchecked.
*Accept:* parity case 21. A second client, enrolled with the controller but not the one that started the run, answers with the ticket `{ by: "anyone", ok: true }`: the answer is taken, the machine receives an event with exactly that data, and that client's receipt says it was taken.

**R-machine-87** A ticket is answered once, and the receipt for an answer says whether it was the one taken.
*Accept:* two answers are sent for one ticket; the machine receives one event, with the first one's value; the first sender's receipt says taken and the second's says the ticket was already answered. In parity case 21 the answer with a ticket the run is not waiting on, and the answer sent after the chart has finished, each get a receipt saying so.

**R-machine-89** A ticket belongs to the run that made it, and a child's ticket is answered by naming the child.
*Accept:* a chart under a flow: parity cases 51 and 95. A chart under a chart: parity case 40. A chart under an agent: parity case 103.

**C-machine-20** A ticket cannot be worked out from anything outside the run's record: not from the head, which names what is being waited on, and not from the names of the jobs, wakes or blobs the same step made, which whoever runs the store can list. The ticket is the whole right to answer. *Test:* `Test_machine_ticket_not_derivable_from_public_names`

## Hooks

**R-machine-166** A definition names its hooks under `hooks:`. A hook writes one of `before:` and `after:`, each a job, and may write `when:`, a condition on the job. It runs once for each job its `when:` holds for, in its machine and in the machines below it, and for every job where it writes no `when:`. A hook's own job takes no hook.
*Accept:* parity case 142: the hook runs once for each of the two items. Parity case 145: the root's hooks run for the jobs of an agent it names and of a machine made while running. A hook that writes both `before:` and `after:`, one that writes neither, one whose name is no name, one named `cancel` and one whose `machine:` is an expression are each refused when checked. *Test:* `Test_machine_a_hook_writes_before_or_after` and `Test_machine_a_hook_runs_once_for_each_job`

**R-machine-167** Before a job starts, the controller holds it and runs its `before` hooks one at a time. A hook that returns `{ ok: true }` lets the job go on, with the `input` the hook gives in place of the job's own where it gives one, and the job starts once every one has returned it. A job a hook refuses never starts: its machine sees a failed job with the status denied, the hook's name and its note.
*Accept:* parity case 66: the two items the hook says yes to run, the other two appear with an error, and nothing was ever sent to a runner for them. Parity case 65: the note is in the error. Parity case 146: the hook gives the input 100 for the item 900, and the job runs with 100. Parity case 151: a root's hook gives the input of a job two machines below it.

**R-machine-168** After a job ends `done`, its `after` hooks run one at a time, and then the machine is given the outcome. A hook that returns `{ ok: true }` gives the machine the job's output, or the `output` the hook gives in its place. A job a hook refuses fails, with the hook's name and its note. No `after` hook runs for a job that failed or never started.
*Accept:* parity case 144: one tool's result is given to the model as the hook gave it, and the other as a failure with the hook's note. Parity case 150: a hook gives the output of a job that is a child machine. Parity case 147: the hook after `refund` runs for the job that ran, and not for the one a hook denied.

**R-machine-106** A hook whose `when:` cannot be evaluated, that cannot be filled in or started, that fails, or whose result is neither `{ ok: true }` nor `{ ok: false }` refuses the job. A hook that is a send returns nothing, and refuses nothing.
*Accept:* parity case 76: the first child's hook fails, the second's result holds no `ok`, and neither held job starts. An agent whose hook's input reads a field its input does not have: the held call is denied with an error naming `hooks.check.before.input`, and the agent carries on (`Test_machine_agent_hook_that_cannot_be_filled_denies`). Parity case 147: a hook that sends to `log` refuses nothing. *Test:* `Test_machine_denial_says_why_a_hook_refused`, `Test_machine_hook_whose_when_cannot_be_evaluated_denies`

**R-machine-97** Every hook whose `when:` holds runs for a job: its own machine's in the order of their names, then those of each machine above it, the nearest first. A machine adds hooks and takes none away.
*Accept:* parity case 73: the child's own hook says yes and the root's says no, and the job is denied. Parity case 70 (one level up, yes), parity case 71 (one level up, no) and parity case 72 (two levels up, through a machine that writes no hook). Parity case 152: `finance` runs before `team` for a refund over 100, and its no denies the call.

**R-machine-169** A hook's expressions read the `input`, `values` and `run` of the machine that declares it, and `job`: its `name`, `run: { id, machine }`, `input`, `allow`, `approve`, `meta`, what it runs and, for an agent's tool call, `tool`. An `after` hook's read `output`, the job's output. A hook that writes no `input:` is given `{ job }`, and after a job `{ job, output }`. `job.run.machine` is the name the run's definition gives, as `report` for `flow: report`.
*Accept:* parity case 63: the hook is given the job, its input and its script. Parity case 70: `job.run.machine` names each child. Parity case 89: `job.tool` holds the tool's name, the model's arguments and what the model said. A held call job is read as `call: <location>` and a held send job as `send: { to, event, data }` (`Test_controller_hook_reads_a_held_call_or_send`). A root's hook that runs for a child's job reads the root's `run.id` and has the root definition's `allow:`. *Test:* `Test_machine_hook_from_above_is_a_job_of_the_declaring_definition`

**R-machine-170** A job may write `meta:`, data of any kind, which hooks read as `job.meta` and nothing else reads. A job of a machine made while running gives hooks no `meta`.
*Accept:* parity case 152: each tool says in `meta:` where it is approved, one hook asks there, and a marked tool with no `meta:` is denied, since the hook cannot be filled in. *Test:* `Test_machine_made_machine_gives_hooks_no_meta`

**R-machine-91** A job marked for approval, by `approve: true` or by a permission its machine or a machine above it lists in `approve:` (see Permissions, R-permission-42), starts only after a `before` hook. With no `before` hook whose `when:` holds for it, it is denied.
*Accept:* parity case 63. Parity case 148: the one hook's `when:` does not hold for the marked job, which is denied.

**R-machine-109** A hook has no time limit of its own; its job's timeout is how long it may take.
*Accept:* a hook that is a chart with a timeout of one second waits on a ticket nobody answers; it fails as out of time and the held job is denied. The same hook with no timeout holds the job for as long as the test waits.

**R-machine-112** A job that is no longer wanted while a hook runs for it is dropped, and the hook's job is cancelled.
*Accept:* parity case 69: the state is left while its job is held. Parity case 149: the state is left while the hook after its job runs.

**R-machine-113** A job that starts a child is held like any other, before the child exists.
*Accept:* parity case 96.

**R-machine-114** A run whose definition marks a job for approval, and that has no `before` hook in its definition or in a machine above it, is refused as it starts: a client's start starts nothing, and a child run, or one a call or a send starts, fails with status `error`. A machine made while running is the exception (R-machine-163). A file in a tree is recorded all the same, since it may run as another machine's child, under that machine's hooks.
*Accept:* a root flow that marks a stage for approval and writes no hook is refused when started, and nothing is started; submitted in a tree, it is recorded at its location. Parity case 182: such a child under a parent with no hook fails as it starts, and the parent's stage fails. A called location with no hook of its own fails as it starts though its caller has a hook (`Test_controller_called_run_takes_only_its_own_files_hooks`).

**R-machine-115** A machine run as a hook takes no hook from above it, and the `approve:` lists above it mark none of its jobs: one that marks a job and has no `before` hook of its own is refused.
*Accept:* parity case 77.

**C-machine-21** A hook's input and permissions are filled from the input of the machine that declares it and from the job, its `allow:` scopes from that machine's input alone, and its job runs with the layers of that machine. The permissions and secrets of a hook from above go into the hook's own job and into no other job of the machine below. A job's input could otherwise widen the hook's permissions, and any job in a child could name the secrets its parent gave the hook. *Test:* `Test_machine_hook_from_above_filled_from_declaring_machine`

## Words from outside

**R-machine-163** Words from outside, a definition made while running, name no hook and no address. The hooks above a made machine that were not made while running run for its jobs, and with no `before` hook for it a marked job of it is denied; a made machine that writes `hooks:`, sends to an address or calls fails.
*Accept:* the tests of C-controller-64 and C-controller-76; a made machine whose layers allow `send:/home/**` has a send to `/home/devices/boiler` refused, and its send to its parent is delivered (parity case 133).

## Failure

**R-machine-118** A job fails in one of four ways, and its `failed` event says which: with an error, by running out of time, by being denied, or by being cancelled.
*Accept:* an error: parity case 03. Out of time: parity case 12. Denied: parity case 64. Cancelled: the controller's owner cancels a child while its parent runs, and the parent receives `failed` saying cancelled.

**R-machine-128** A machine reacts to a failure as to any event; a failure it has no rule for fails the machine, and its own failure is the event its parent receives.
*Accept:* parity cases 17 and 44.

**R-machine-130** If a step itself fails, the run fails, and everything below it is cancelled.
*Accept:* a stage's input holds an expression that throws while a child runs; the run ends `failed` with an error that names the expression's place and what it threw, and the child ends cancelled.

## Machine types

**R-machine-131** A type is an extension that supplies six things, the shape of its definitions, the filling-out of its short forms, the check of its definitions, its step, the state of its run a watcher is shown (R-run-72), and its page of the manual; everything in this area is supplied by Corbie, the same for every type.
*Accept:* a binary is built with a test extension that adds a fourth type; a definition of that type is submitted, checked, run to its end and watched, and `corbie manual` lists and prints its page. The checks of this area for values, jobs, events, tickets, hooks and limits pass unchanged with a flow, a statechart, an agent and the test extension's type as the machine.

## Interfaces

Uses:

- **Controller.** Takes every step and carries out what it asks for. It gives a machine its definition, its state and its events, and takes back the new state and the requests. It makes attempts and gives the machine only the final outcome (R-controller-53 to R-controller-58), keeps timers and ends a machine at its timeout (R-controller-69 to R-controller-71), and carries out what this area states about children, tickets, limits and hooks.
- **Runs.** A step is written as a step entry in the run's record; the head says what the run waits for; a client's message is answered by a receipt.
- **Runner.** A job that is a script is sent to a runner; what the script emits comes back as events, and its result as `done` or `failed`.
- **Permissions.** A job names the permissions it may use, and a definition's `approve:` names those that mark a job for approval; which jobs that marks is R-permission-42 to R-permission-47; a refusal comes back as a denial with its three parts, and passes up unchanged (R-permission-37 to R-permission-41).
- **Secrets.** A definition names the secrets a job uses; a machine holds only the names.
- **Blobs.** A value may hold a reference to a blob; a value handed up from a child is copied into the parent's record before the parent sees it.
- **Plugins.** A script defines a machine at run time through the `machines` plugin; a machine type is added as an extension.
- **Store.** Writes a draft's files and definitions a bounded number at a time, among a submit's uploads or into the record of the run that made the machine, and reads a stored definition back.

Used by:

- **Flow, Statechart, Agent.** Each supplies the six things a type supplies, and takes from this area values and expressions, jobs and their names, events, children, tickets, hooks, failure and limits.
- **Client.** Writes out each file's includes, fills out and checks the definition with this area's code before submitting it, and prints it written out with each value's file and line; sends events and answers to tickets.
- **Controller.** Checks a definition with this area's code before starting it, and calls a type's step. It gives a run its location, its values and what it read of the machines recorded at the locations a type names, reads a location in an address from the tree's prefix, and carries out a send and a call.
- **Plugins.** The `time` plugin takes the zone names and the rule timers use.
- **Manual.** Prints each type's page.
- **Applications.** A Go program using Corbie as a library lists a definition's jobs, each with its place.
