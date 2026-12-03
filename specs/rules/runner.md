# Runner

The detailed rules behind the [Runner overview](../runner.md).

## Taking a job

**R-runner-01** A runner reads its inbox in the store of each controller it trusts.
*Accept:* a runner trusts two controllers with two stores, and each has a job waiting for it: one pass takes both.

**R-runner-02** A runner acts on a job only if it is from a controller it trusts, signed by that controller, sealed to this runner and still good.
*Accept:* four jobs are left in a runner's inbox: one signed by a controller it does not trust, one altered after it was signed, one sealed to another runner, and one past the time it is good for. No script starts for any of them, and no mark is written.

**R-runner-03** A runner does not start a job whose result is already overdue by the runner's own clock.
*Accept:* a job is still good as a message, and its due time has passed by the runner's clock: no script starts and no result is sent.

**R-runner-04** A runner takes a job by writing its mark only-if-new, and only the copy that wrote the mark runs it, so a job is run once; a copy that finds the mark already there leaves the job alone.
*Accept:* ten copies of one runner and thirty jobs, each script adding one line to a file they share: thirty lines, one for each job, and thirty results. Copy B looks at a job that copy A has marked and is running: B starts nothing and writes no result, and the job's message is still in the inbox.

**R-runner-80** A runner takes a job only of a run at or under one of the prefixes it gave the job's controller, `/` where `corbie runner trust` named none, by the location the job carries. A job outside them ends `denied`, and its refusal names the location, the runner's trust of the controller as the layer, and the `corbie runner trust` command that allows it.
*Accept:* a runner trusts a controller with `--at /netops/tools`, and the controller's record of the runner has the prefix `/`: a job of a run at `/home` ends `denied`, no script starts, and the error names `/home`, the runner's trust of the controller and `corbie runner trust <controller> --at /netops/tools --at /home`. A job of a run at `/netops/tools/ping` runs. *Test:* `Test_runner_job_outside_its_prefixes_is_denied`

**R-runner-06** A runner runs several jobs at once, up to a number its owner sets, and leaves the rest waiting.
*Accept:* with the number set to two and five jobs waiting, never more than two scripts run at once, and all five have run in the end.

**C-runner-01** Whether a job is overdue is checked last, at the moment its script would start, against the clock as read then, and with no allowance in the job's favour. A serverless host freezes a copy between calls for any length of time, and a job read before the freeze and started after it runs long after its attempt was given up and another has done the work. *Test:* `Test_runner_thawed_copy_does_not_start_overdue_job`

**C-runner-02** A mark says which copy wrote it, and a copy whose write of a mark got no answer finds out whether the mark is its own before it leaves the job. A write only-if-new can land while its answer is lost, and a copy that cannot know the mark as its own leaves the job to nobody. *Test:* `Test_runner_mark_whose_answer_was_lost_is_known_as_own`

**C-runner-04** A copy that is at its number of jobs writes no mark for the next one. A mark written by a copy with no room holds the job away from copies that have room, and the first copy to look takes every job and runs them all itself. *Test:* `Test_runner_copy_at_its_limit_leaves_jobs_unmarked`

**C-runner-05** A copy that left a job for want of room looks at its inbox again as soon as one of its own jobs ends. Left to its next interval, a waiting job sits out an interval for every place that comes free. *Test:* `Test_runner_freed_place_takes_waiting_job_at_once`

**C-runner-06** A job is taken only if its whole time limit, and the writing of its result, fit in the time the host has left. A host stops a copy at its limit without warning, and a job cut off there has a mark and no result, so nothing answers for it but its due time. *Test:* `Test_runner_job_taken_only_if_limit_fits_time_left`

**C-runner-55** A job whose time limit is longer than the host gives any call is failed at once, with an error that names both times. No copy could ever take it, and left in the inbox it waits out its whole time and then fails saying nothing of why. *Test:* `Test_runner_job_no_call_could_finish_fails_at_once`

**C-runner-56** A copy reads from its inbox only the cancels and the jobs it has a place for and that no copy has marked, and clears old marks without reading them. Reading every waiting job at every look, and every mark at every pass, costs a request for each: ten copies before a thousand jobs spent their time reading, and jobs ran out of time in the queue. *Test:* `Test_runner_long_inbox_read_only_where_a_job_can_be_taken`

**C-runner-57** A write a job makes for the controller, an emit, a note of one or its result, whose answer was lost is sent again under the same name, a few times. The name is that job's alone, so finding the value there means the first one arrived; left unsent, a job that ran and finished waits out its time and is reported as a timeout. *Test:* `Test_runner_write_whose_answer_was_lost_is_sent_again`

**C-runner-58** A job's process reads a machine its script defines, and sends what it stores to the runner as blobs the job makes. The runner reads no definition: it checks each such blob as it checks any blob, by the size of the piece that announces it, and writes its bytes to the store as they arrive. Read in the runner, a define takes the runner's own memory and runs past its job's time limit, and whatever else it costs falls on every job of that runner. *Test:* `Test_runner_define_stops_at_its_jobs_time_limit` and `Test_runner_define_past_its_jobs_memory_is_killed`

**C-runner-07** Nothing of a job runs past the end of its copy's pass: a job still running then is stopped, and answered with a result that says why. A copy frozen with a job half run carries on with it whenever the host next thaws it. *Test:* `Test_runner_job_running_at_pass_end_is_stopped_and_answered`

## Running it

**R-runner-08** Each job runs in a process of its own, so it is stopped at its time limit, held to a memory limit if it has one, and cannot bring the runner down. A script may run for five minutes unless its job says otherwise, and has no memory limit unless one is set.
*Accept:* two jobs running at once on one runner are two processes, and neither is the runner's own. Parity case 12: a job is stopped at its time limit; a job with no time limit written is stopped at five minutes. A script whose job gives a memory limit goes on making values until it passes the limit: the job ends with a result saying it ran out of memory, and the other jobs on the runner are untouched; the same script with no limit set runs on. A job's process is killed from outside, or dies by itself: the job gets a result saying so, and the runner carries on and runs the next job.

**R-runner-12** A job's process starts with nothing of the runner's: no files open and no environment.
*Accept:* a runner is started with the variable `RUNNER_ONLY` set; a job permitted to start programs starts one that prints its variables, giving it none, and lists what it has open: `RUNNER_ONLY` is not printed, and nothing of the runner's is open, not its identity file, its config or its connections to the store.

**R-runner-15** The runner reads the script, the script's files and the input from the places in the run's record that the job names.
*Accept:* a job names a script, lists one file and gives an input: the script that runs is the one stored in the record, `require` of the file gives the stored file, and `input` is the stored input.

**R-runner-16** Every job has a scratch directory of its own, made for it and removed when it ends, however it ends.
*Accept:* two jobs running at once on one runner each find a different directory, and each is empty when its script starts. One job writes a file into its scratch directory and returns, a second throws, a third is stopped at its time limit: all three directories are gone afterwards.

**R-runner-18** A path a script writes without a leading `/`, or on Windows without a drive, is in the job's scratch directory. On Windows one with a leading `/` and no drive is refused.
*Accept:* a permitted script writes `out/report.txt`: the file is at that path under the job's scratch directory, and reading `out/report.txt` gives it back. On Windows, a script allowed `all` that reads `/srv/a` is refused, and is told to write the drive.

**R-runner-19** Everything a job starts is stopped when the job ends, however it ends.
*Accept:* a script starts a program that starts another, and neither would end for an hour. The script then returns, or throws, or runs out of time, or is cancelled: in each case both programs are gone moments after the job ends.

**R-runner-20** When the script returns, the runner writes any blobs in its output into the run's record and then sends the output to the controller as the job's result, along with the permissions it used.
*Accept:* a script returns `{ a: 1, f: <a file> }` having read one file and connected to one host: when the result is in the controller's inbox, the blob is already complete in the run's record; the machine receives `done` with `a` as 1 and `f` as a reference; and the result lists that read and that connection and nothing else.

**R-runner-23** If the script throws, or a promise is rejected with no handler, the result's status is `error`; if the script is refused something it is `denied`, and if it runs out of time, `timeout`. A thrown error's text is its message and nothing more. The line and column where it was thrown are a line of the job's log, after the file's name when it was thrown in a file the script loads.
*Accept:* `throw new Error("no")` gives the machine `failed` with the error `no`, and the job logs `thrown at line 1, column 7`. `throw new Error("a\n  b")` gives the error `a\n  b`. `throw "no"` gives the error `no`, and the job logs `thrown at line 1, column 1`. `async function f() { throw new Error("no") }` and then `f()` gives the error `no`, and `Promise.reject(new Error("no")).catch(() => 1)` fails nothing. A script that calls `sum([])` of `./lib/sum.js`, whose line 3 is `  return list.reduce((a, b) => a + b)`, gives the error `No initial value` and logs `thrown at lib/sum.js line 3, column 21`. A script allowed nothing reads a file: the result has the status denied and carries the refusal. A script that never returns, in a job with a one-second time limit: the result has the status timeout.

**R-runner-26** The runner deletes a job from its inbox only when the job's result is written.
*Accept:* stop the runner after a script has returned and before its result is written: the job is still in the inbox. Let another job finish as usual: its result is in the controller's inbox, and the job is gone from the runner's.

**R-runner-27** The runner removes a job's mark only once the job's due time has passed, allowing five minutes for clocks that differ, also when the job finished early and its message is gone.
*Accept:* a job finishes well before its due time: its mark is still there after the job's message has been deleted, and is still there four minutes after the due time. Six minutes after it, and one more pass, the mark is gone.

**C-runner-54** A runner that starts removes the scratch directories left by a runner that is gone, and leaves alone those of one still running. A runner that is killed removes nothing, and what its jobs wrote would lie there for the next job permitted to read the directory, until the disk was full. *Test:* `Test_runner_scratch_left_by_runner_that_is_gone_removed`

**C-runner-13** Everything a job starts is in one group with the job's process, and the group is stopped when the job ends and once more after the job's process has gone. A program started in the job's last moment is missed by the first stop. *Test:* `Test_runner_job_end_stops_what_started_at_the_last_moment`

**C-runner-14** The runner stops waiting for a job's output shortly after the job's process has ended, whether or not the output has been closed. A program the job started can hold the output open, and the runner would wait on it for ever. *Test:* `Test_runner_job_ends_though_started_program_holds_its_output`

**C-runner-15** What a job's process prints as errors is read to its end, with over-long lines cut. Left unread it fills, and the job stalls on its next line. *Test:* `Test_runner_long_error_output_does_not_stall_job`

**C-runner-17** Nothing a script, a plugin or a library prints can reach the channel between the job's process and the runner. A stray line there is read as part of a result. *Test:* `Test_runner_stray_print_cannot_corrupt_result`

**C-runner-19** A script past its time limit is interrupted inside its process first, and the process is killed from outside if it has not ended shortly after. An interrupt takes effect only in script code, and a script waiting inside a call or on a started program never sees it. *Test:* `Test_runner_time_limit_stops_script_stuck_in_a_call`

**C-runner-21** A memory limit is enforced twice: inside the process, by interrupting the script at the limit, and from outside, on Linux, by killing the process when the memory it really holds goes well past it. The script engine counts only its own values, and what a plugin holds is not seen from inside. *Test:* `Test_runner_memory_limit_enforced_from_outside`

**C-runner-22** A result too large to send is sent as an error that says it is too large and to put large output in a blob. With no result at all the controller waits out the due time, and the machine learns only of a timeout. *Test:* `Test_runner_result_too_large_is_an_error_result`

**C-runner-61** An emitted value the machine acts on that is too large to send fails the job with status `error`, whose text gives the value's name and its size in bytes and names a blob for large values. Sent as it is, it brings a value of any size into the controller's step and the run's output, past the limit every other message is held to. *Test:* `Test_runner_emitted_value_too_large_fails_the_job`

**C-runner-23** A job's result is written only after every emit of that job has been written. A result that overtakes its emits shows the machine a finished job before its values, and the values then arrive for a job nobody is waiting on. *Test:* `Test_runner_result_written_after_all_emits`

**C-runner-24** A result, and an emit told to the controller, stay good while the run they are for exists. Finished work has to wait for a controller that is away, and must not lapse into a timeout. *Test:* `Test_runner_result_stays_good_while_controller_is_away`

**C-runner-28** A job's process ends when its runner goes away for any reason, also when the runner is killed outright. An orphaned job runs on holding the job's secrets, with nothing to stop it at its limit and nothing to answer for it. *Test:* `Test_runner_job_process_does_not_outlive_killed_runner`

## Cancelling

**R-runner-28** The copy of the runner that is running a job looks for a cancel for it every few seconds; on finding one it stops the job and everything the job started, and sends a result saying the job was cancelled.
*Accept:* a cancel is left for a running job whose script had started a program: within ten seconds the script's process and the program are both gone, and the controller's inbox gains a result for that job with the status cancelled.

**R-runner-31** A copy that is not running the job leaves the cancel where it is while the job is still in the inbox, and a cancel that no copy acts on goes when it is no longer good.
*Accept:* of two copies, A runs the job and B reads the inbox first: the cancel is still there after B's pass, and A then stops the job. A cancel for a job that is answered and gone from the inbox is removed by the next pass of any copy.

**C-runner-30** A job whose cancel is already waiting is not started: the copy that would take it marks it and answers it as cancelled. Inbox order is the order of names, so a cancel can sort ahead of the job it is for, and a job started and then stopped has already begun what it does to the outside. *Test:* `Test_runner_job_with_cancel_waiting_is_not_started`

**C-runner-59** A cancel stops only a job of the run it names, whatever job it names, and any other cancel goes and changes nothing. One run's name for a job says nothing of another's, and a job that an owner's machine waits on would otherwise end for a message about another machine. *Test:* `Test_runner_cancel_stops_only_a_job_of_its_run`

**C-runner-32** A cancel stops a script that is waiting inside a call. Calls wait for their answer, and a cancel that is only noticed between calls waits with them. *Test:* `Test_runner_cancel_stops_script_waiting_in_a_call`

## What a script is

**R-runner-33** A script is JavaScript and is the body of a function: its `input` is the job's input, and what it returns is the job's output.
*Accept:* the script `return input.a + 1` with the input `{ "a": 1 }` gives the output 2.

**C-runner-62** A plugin is given a map a script gives it with its keys in the order the script wrote them, at every depth and in the options. A plugin that writes the map out, as the entries of an archive or the fields of a form, would otherwise write them in an order the script did not choose. *Test:* `Test_runner_script_map_reaches_a_plugin_in_its_order`

**R-runner-37** `emit(name, value)` sends a named value up while the script runs; `log(text)` and `progress(done, total)` are emits for a watcher's benefit.
*Accept:* a script emits `a`, logs `half way`, reports `progress(5, 10)` and then waits a minute inside a call: a watcher of the record sees the value, the log line and the note of progress in that order while the job is still running, and no message goes to the controller for the log or the progress. `log("failed:", { a: 1 }, new Error("boom"))` writes `failed: {"a":1} Error: boom` and the job goes on. *Test:* `Test_runner_log_writes_data_as_json_and_any_other_value_as_javascript_does`

**R-runner-41** `job` says which request this is, and every attempt at one job is told the same request name. A restart after a job ended well is a new job, and has a new one.
*Accept:* a script returns what `job` says, in a job that takes two attempts: both attempts see the same request name, and another job sees a different one. A job with `{ after: always, limit: 2 }` sees a new name each time.

**R-runner-42** `require` of a bare name gives a plugin or a library that comes with the binary; of a path starting `./` or `../`, the file at that path from the directory of the file that calls it, among the files the job lists; and nothing else.
*Accept:* `require("http").get` is the same call as `http.get`, and the bare name of a library that comes with the binary gives that library. A job names `./lib/fetch.js` and lists `./lib/util.js` and `./top.js`: `require("./util.js")` in `fetch.js` gives what `lib/util.js` offers, and `require("../top.js")` in `util.js` gives `top.js`. A path to a file the job does not list, a path that starts with `/` and a bare name that is neither a plugin nor a bundled library each fail the call with an error that says what was asked for, and none reads the runner's disk.

**R-runner-46** A script cannot start a job.
*Accept:* a script uses `machines` to define a machine and returns: no job and no run has been made by it, and the definition runs only when a machine asks for it as a job.

**C-runner-33** A batch of emits is written when it is full or a short time after its first emit, whichever comes first. Written one at a time, a model's reply is hundreds of writes; held until full, a single line of progress is not seen until the job ends. *Test:* `Test_runner_emits_batched_by_count_or_short_time`

**C-runner-34** A job's emit entries are numbered from one with none left out, an entry may carry several emits in the order they were made, and each attempt, being sent to a runner separately, begins again at one. A watcher and the controller tell what they have seen, and what they have missed, by the number alone. *Test:* `Test_runner_emit_entries_numbered_from_one_without_gaps`

**R-runner-54** `require` of one of the job's files whose path ends in `.yaml`, `.yml` or `.json` gives the file's data, read as the `yaml` plugin reads a document; of one ending in `.js` or `.cjs`, its `exports`; of any other text file, its text as written. None needs a permission.
*Accept:* a job allowed nothing names `./bridge/who.js` and lists `./people.yaml` and `./bridge/groups.json`: `require("../people.yaml")` gives its data, with a date left as the text written, `require("./groups.json")` gives its list, and two requires of one file give the same value. A listed `.js` file that throws while it loads throws at every require of it. A listed `.yml` file that is not YAML fails the call with an error naming the file and the line. A listed `./prompts/system.md` holding `${input.room}` gives its text with the `${` left as written, a listed file with no extension gives its text, and a listed `.cjs` file runs.

**R-runner-55** A script's local time is UTC: `Date`'s local methods give what its UTC methods give, whatever zone the runner's computer is set to.
*Accept:* on a computer set to a zone nine hours east of UTC, a script reads 12:30 UTC on 1 July 2026: `getHours()` gives 12, `getTimezoneOffset()` gives 0, and `new Date(2026, 0, 1)` is `Date.UTC(2026, 0, 1)`. *Test:* `Test_runner_script_local_time_is_utc`

**C-runner-35** `require` looks a path up only among the files the job lists, and never on the runner's disk. A path read from the disk is a file read outside every permission check. *Test:* `Test_runner_require_reads_only_listed_files`

**C-runner-36** No plugin or library can take the name of one of a script's own things: `input`, `job`, `emit`, `log`, `progress`, `require`. An extension added later would silently replace one of them in every script. *Test:* `Test_runner_plugin_cannot_take_a_scripts_own_name`

**C-runner-38** The line and column of a script's error are those in the script, or in the file it loads, as it was written. Each is run inside a function Corbie adds, and positions that count the added part point at the wrong line. *Test:* `Test_runner_error_position_matches_script_as_written`

**C-runner-39** A source map named in a script is never read. Reading one opens whatever file the script names, outside every permission check. *Test:* `Test_runner_source_map_named_in_script_is_never_read`

**C-runner-40** What Corbie itself uses of the script's language to pass values in and out is taken before the script runs. A script can replace those things, and with them change what Corbie reads as its output. *Test:* `Test_runner_script_cannot_swap_what_corbie_uses_of_the_language`

**C-runner-41** A value a plugin hands a script shows only the calls the plugin's page lists; nothing else of the object behind it can be reached. Whatever else shows is a call nobody checked. *Test:* `Test_runner_plugin_values_show_only_listed_calls`

**C-runner-42** To learn what kind of bytes a script's value is, the value is asked its type; it is never first converted out of the script engine to find out. For an empty view at the very end of its buffer the conversion makes a pointer one past the buffer, and the process is stopped. *Test:* `Test_runner_empty_bytes_view_at_end_of_buffer_is_safe`, run with pointer checks on, which find it every time and not one run in several.

**C-runner-43** Turning a script's value into data checks the job's time limit as it goes. A value of enormous length costs a script nothing to make, and the conversion happens where an interrupt of the script does not reach. *Test:* `Test_runner_enormous_sparse_value_stopped_at_time_limit`

**C-runner-46** Such a file is read to the size it had when it was opened; if it has been cut short the read fails, and if it has gone, or another file or a link is in its place, what is read is still the file that was opened. The file that is read must be the file that was checked. *Test:* `Test_runner_file_changed_after_opening_fails_the_read`

**C-runner-47** A file opened this way is held open until the job ends. A system gives a deleted file's identity to the next file made, so a file known only by its identity can be another file passing for the one that was checked. *Test:* `Test_runner_opened_file_held_until_job_ends`

**C-runner-60** A value a script returns, emits or gives a plugin that is not data (`NaN`, `Infinity`, a BigInt, a Symbol, a function, an invalid `Date`, an object other than a plain object, a list or bytes) fails the job with status `error`, and the error names the value and its place in the value. JSON has no such value: let through, it becomes text the script did not write, a map with nothing in it, or a result that cannot be sent and a job that ends with no reason. *Test:* `Test_runner_value_that_is_not_data_fails_the_job`

## Programs a job starts

**R-runner-48** Corbie checks which program is started and which secrets go to it; arguments and variables are matched against nothing.
*Accept:* a secret bound to `exec:deploy` is given as an argument to `deploy`: the program gets the value. Given to another program the job may start: refused, and nothing is started. `deploy` started with any arguments and any variables the script chooses, secrets apart, is allowed by `exec:deploy` alone.

**R-runner-49** What a started program then does is its own business: it runs as the runner's user and reads, writes and connects as that user can, and Corbie claims nothing about what it can use.
*Accept:* a job allowed `exec:cat` and no `fs.read` starts `cat` on a file the runner's user can read: the program prints the file. No refusal, result or page of the manual says a started program is confined.

**R-runner-50** A runner's owner can set an exec wrapper, a command put in front of every program a job starts, when the runner is started, and Corbie passes the wrapper the job's scratch directory and the job's permissions.
*Accept:* the setting names a wrapper that notes its arguments and then runs them; a job starts `git status`: the wrapper ran, with `git status` at the end of its arguments and the path of the job's scratch directory and the job's permissions in what it was started with. With the setting unset, `git` runs directly.

**C-runner-49** The exec wrapper goes in front of every program started for a job, whichever plugin starts it, and one named with no path is found where the runner looks for programs. Programs are started in one place, and a box with one way round it is no box. *Test:* `Test_runner_exec_wrapper_fronts_programs_a_plugin_starts`

**C-runner-50** Nothing in a job, a definition or a call can change the exec wrapper or leave it out: it is started with the scratch directory, the permissions and the runner's search path and no other variable, and the variables a call gives go to the program inside. The wrapper is the owner's, for the owner's computer, and a variable can make any program load code of the script's choosing. *Test:* `Test_runner_job_cannot_change_or_skip_exec_wrapper`

**C-runner-51** The permission check is made on the program the script named, before the exec wrapper is added, and that program is what the result lists as used. Checked after, every job needs leave to start the wrapper and none needs leave for what it really runs. *Test:* `Test_runner_exec_checked_against_program_the_script_named`

**C-runner-52** Stopping one program a job started stops that program only; the job and its other programs go on. The job's programs share one group, and a stop aimed at the group ends the job. *Test:* `Test_runner_stopping_one_program_leaves_the_others`

**C-runner-53** A program that cannot be started is an error like any other (not found); one that ran and ended badly is an answer, with its exit status; one that runs past the time its call gave it is a timeout error. A script that starts programs has to be able to tell the three apart. *Test:* `Test_runner_program_that_cannot_start_is_in_the_calls_answer`

## One runner is one box

**R-runner-52** Everything on a runner shares the runner's user, key and computer: a job that is permitted to read the runner's files can read its key, jobs on one runner are not walled off from each other, and on a serverless host the jobs that land on one warm copy share it in the same way.
*Accept:* a job whose every layer allows reading the runner's identity file reads it. A job permitted to write `/tmp/shared` writes it; a later job on the same runner, permitted to read it, reads what the first wrote, and only the first job's scratch directory was removed. Two calls of one function land on the same warm copy: the second job, permitted to, reads a file the first left outside its scratch directory.

## Interfaces

Uses:

- **Store**: lists and reads its own inbox, writes and removes its marks, deletes jobs and cancels it has dealt with, adds emits and blobs to records only-if-new, reads blobs in records, and writes results into the controller's inbox.
- **Role**: is run as passes, and is told how long its host will let a pass run; starts each job's process.
- **Controller**: the process that runs a job also takes a step of a machine made while running, by the same argument (C-role-18).
- **Identity**: opens jobs and cancels from controllers it trusts, signs what it adds to a record, seals results, and takes the ceiling and the prefixes it gave the controller that signed a job.
- **Permission**: checks every call that goes outside the script against each layer in the job and the runner's own ceiling, and notes what was used for the result (R-permission-50); the scratch directory needs an entry like any path (R-permission-12).
- **Secret**: gets the values a job carries, hands scripts handles to them, and has what comes back to a script, and what a job's process prints, searched for them (C-secret-25).
- **Plugin**: supplies the calls a script makes, the libraries a bare name loads and the reading of a document of YAML or JSON that `require` of a data file gives; a program is started through the one way out that the exec wrapper is put in front of; what a script leaves open is closed by its plugin when the job ends (C-plugin-07).
- **Blob**: reads the script, its files and the input, and writes blobs that leave a job into the run's record; a blob stays on the runner until its reference leaves the job (C-blob-06).
- **Run**: an emit entry is signed by the runner, tied to its job and sealed to the controller and the clients the job names: the root's client and those `read:` lists (R-store-44, R-run-32); an emit the machine wants is also told to the controller (R-run-29).
- **Manual**: gives each job the pages the binary carries, which the plugin `manual` reads (`manual.Pages`).

Used by:

- **Controller**: sends jobs and cancels; receives results and the emits a machine wants.
- **Run**: emit entries and blobs in a record are written by the runner doing the job.
- **Flow, Statechart, Agent**: every script job a machine asks for is carried out here.
- **Model**: a turn's call to a model is made by a job, and its pieces are emits.
- **Client**: a watcher reads the emits a job writes as they appear.
