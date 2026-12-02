# Controller

The detailed rules behind the [Controller overview](../controller.md). What the controller does for every machine is stated once: attempts, timers and timeouts are here; what a machine sees of children, tickets, limits and hooks is under Machines, and which permissions mark a job for approval is under Permissions.

## What arrives

**R-controller-04** What the controller tells itself, a child's start, a child's ending or an event between a parent and a child, is a message in its own inbox in the store.
*Accept:* stop the controller straight after a parent's step that starts a child: the child's start is in the controller's inbox in the store, and a controller started afresh takes it.

**R-controller-07** A client may cancel only runs at its own trees' locations, sends an event to a run by its address as a run does (R-controller-122, R-controller-123), and may answer any ticket it holds; the controller's owner can cancel any run with the controller's own key.
*Accept:* client B sends a cancel for a run in client A's tree, and an event to it with no `send:` in its ceiling: the run goes on, the machine receives nothing, and B's receipts say each was refused and why. B answers a ticket of that run, naming the run and the ticket: the machine receives the answer, and B's receipt says it was taken. A run whose client has been removed, and a root with no timeout, are each cancelled with the `corbie controller` command that cancels a run: each, and everything below it, ends cancelled.

**R-controller-11** A result or an emit is accepted only for a job the run is still waiting on, from the runner the job was sent to.
*Accept:* a result and an emit arrive for a job whose run has moved on without it: both are dropped, and no step entry is written. A trusted runner that was not sent the job writes a well-formed result for it: dropped, and the run still waits for the job.

**R-controller-13** The controller takes one sender's messages in the order they were sent.
*Accept:* a client sends the events `a`, `b`, `c` to a waiting statechart before any pass: the step entry holds them in the order `a`, `b`, `c`.

**R-controller-14** A message that arrives more than once harms nothing, because each kind is checked against the run's state: a result the run is not waiting for is dropped, a start for a run that exists is dropped, and an answer to a ticket already answered changes nothing.
*Accept:* the same result is left twice: the machine receives one `done`, and the second is gone from the inbox with no step written for it. The same start is delivered twice: there is one run with one first step, and the receipt reads the same after the second delivery as after the first. Two different answers are sent for one ticket: the machine receives the first only, and the second's receipt says it was not the one taken.

**R-controller-19** A message for a run that has ended is refused and changes nothing, but for a note of the controller's, which is written in its record after its end. An event sent to `{ at }` or `{ at, key }` goes on to the run that has the key, and its sender's record is told that run; one sent to the run by its ID is noted as undelivered.
*Accept:* parity case 41: an answer to a ticket, sent after the run was cancelled, is refused as for a run that has finished. `Test_controller_event_for_a_run_that_ended_starts_anew_or_is_noted`, `Test_controller_event_for_a_run_that_ended_moves_on_beside_a_note`, `Test_controller_direct_send_waits_behind_a_moved_send`, `Test_controller_undelivered_note_reaches_an_ended_sender` and `Test_controller_ended_run_with_a_note_takes_what_comes_later`.

**C-controller-01** A message the controller sends itself stays good for as long as the run it is for is kept. A controller can be away for longer than a few minutes, and a child's ending that has stopped being good by then leaves its parent waiting for something that will never come. *Test:* `Test_controller_message_to_self_outlives_absent_controller`

**C-controller-02** A start is given to a step by itself, and any other message for that run waits for the step after. Inbox order is the order of names, so a message can sort ahead of the start it depends on. *Test:* `Test_controller_start_taken_alone_before_other_messages`

**C-controller-03** Within the events of one step, a cancel or a passed timeout is acted on first, and no event after it is given to the machine. A run that is to end must not first start work on the strength of an event that happened to sort ahead. *Test:* `Test_controller_cancel_or_timeout_beats_events_in_one_step`

**C-controller-06** The receipt for a refused message is written before the message is deleted. Stopped between the two the other way round, the controller leaves a client with no answer and nothing waiting that would ever produce one. *Test:* `Test_controller_refusal_receipt_written_before_message_deleted`

## Taking a step

**R-controller-20** The controller finds a run's latest step by reading step entries from the number its head gives to the last one there.
*Accept:* a run's head says step 3 while step entries 4 and 5 exist: the next step written is 6.

**R-controller-21** A step is given the events from every message and every due wake waiting for the run, in order, and its result is written as the next numbered step entry, only-if-new, naming the messages and wakes it used.
*Accept:* three results from one runner are waiting for one flow when a pass begins: the record gains exactly one more step entry, numbered one above the last, holding three events in the order the results were sent and naming the three results. A step set off by a timer names that wake.

**R-controller-25** After the step is written the controller carries out what the entry asks for, each thing written only-if-new under a name the entry gives: it sends script jobs, starts children, sends events, writes wakes, copies blobs to a parent and writes receipts.
*Accept:* for each kind in turn, after a step that asks for it the thing is in the store: the job in a runner's inbox, the child's start and the event in the controller's own inbox, the wake under its time, the blob in the parent's record, the receipt under its message's name. Carry out one entry twice: the listing of every inbox, of the wakes, of the receipts and of the records is the same after the second time as after the first.

**R-controller-27** After carrying out, the head is brought up to date with the step, only-if-unchanged and only forward.
*Accept:* after a step numbered 5 that leaves two jobs waiting, the head says step 5, running, two jobs. A copy that is slow in carrying out step 5 comes to write its head after another copy has brought the head to step 6: the head still says step 6.

**R-controller-29** Last, the messages and wakes the entry names are deleted, and only then; every message and wake it does not name stays.
*Accept:* stop the controller at each point before the last action: the messages and wakes are in the store every time. After a pass that completes a step, none of the messages and wakes the entry names is in the store, and every one it does not name is still there.

**R-controller-31** A controller stopped at any point leaves the same messages and wakes waiting, and the next pass, starting again from finding the latest step, repeats only what is harmless.
*Accept:* for a run with a script job, a child, a timer and a second attempt, stop the controller after each single write to the store in turn and let a fresh controller carry on: every such run ends as a run never stopped does, each machine given the same events and asking for the same things, each script job is sent once and run once, and nothing is left in the inbox or among the wakes.

**R-controller-32** Some steps are the controller's own and the machine is not consulted: an attempt failed and another is due, a job is being held for a hook, a hook's job has ended, a result did not come in time, the run was cancelled or its timeout passed, a step of a machine made while running passed a limit. They are written in the record like any step.
*Accept:* a job with `restart: { limit: 1 }` fails its first: the record gains a step entry that shows attempt one's failure and asks for the wake for attempt two, with the machine's state unchanged. A step asks for a job marked for approval: a step entry shows the job held and the hook's job started for it, and when the hook says yes, a further entry shows the job started. A job goes to a runner that never answers: when its due time passes the record gains an entry that shows the job timed out. A cancel and a passed timeout are each written as the run's last step.

**R-controller-36** When a machine's last step both sends events and ends the machine, the events are sent before the ending, so a parent sees a child's last words before its result.
*Accept:* parity case 93: the parent receives the child's event before the child's result, in every run.

**C-controller-09** For a message whose run has no head, the controller looks for a first step entry before it treats the run as one that does not exist. A controller stopped after writing the first step and before writing the head leaves exactly that, and the start must then finish the step, not be refused or begin another. *Test:* `Test_controller_first_step_without_head_is_finished`

**C-controller-11** Before it writes another step, the controller finishes the latest one: while any message or wake the latest entry names is still there, that entry's carry-out, head and deleting come first, and those messages are never given to a step again. Given to a step again they would make the machine act twice on one event, and a new step written over an unfinished one leaves jobs that were asked for and never sent. *Test:* `Test_controller_unfinished_step_finished_before_next_is_written`

**C-controller-16** A copy that finds the step's number taken throws away its own result and acts only on the entry that was written. Two copies can see different messages waiting, so their results can differ, and carrying out the loser's sends jobs no entry asks for. *Test:* `Test_controller_loser_of_step_carries_out_winners_entry`

**C-controller-49** A copy that read a message before another copy took its step, carried it out and deleted the message carries nothing out again; and copies begin at different places among the runs that have something waiting. A host that calls once for every message runs many copies over one inbox, and each repeating what another has finished costs a run several times its requests. *Test:* `Test_controller_copy_that_read_too_early_finishes_nothing`

**C-controller-17** Whether a message is past its time is asked only when it is about to be given to a step. A message the latest entry already names is deleted by that step's last action, however old it is. A controller stopped between writing a step and carrying it out, and away for longer than the message is good for, would otherwise drop the one thing that leads it back to the unfinished step. *Test:* `Test_controller_message_past_its_time_named_by_step_still_finishes_it`

**C-controller-19** A wake's time is fixed by the step entry and not by the clock at the moment of carrying out. The time is part of a wake's name, so a carry-out repeated later with a time of its own leaves two wakes for one thing. *Test:* `Test_controller_wake_time_fixed_by_entry`

**C-controller-20** A job written again by a repeated carry-out is the same job: the same name, the same due time, the same time until which it is good. A runner's mark goes once the due time has passed, and after that only the job's own due time stops it being run a second time. *Test:* `Test_controller_job_sent_again_keeps_name_and_due_time`

**C-controller-21** A carry-out too large for one pass still finishes: how far it has got is noted in the record a batch at a time, and a later pass goes on from the note and does not spend its time doing again what an earlier one did. A pass on a serverless host has a fixed time, and one that begins each time from the first job of a thousand never sends the last. *Test:* `Test_controller_carry_out_larger_than_a_pass_finishes`

**C-controller-26** The names of a last step's events sort ahead of the name of its ending, and the events are written first. The parent takes its messages in the order of their names, also when it finds the events and the ending waiting together. *Test:* `Test_controller_stopped_between_last_events_and_ending_parent_sees_events_first`

**C-controller-28** A wake that comes due for something the run no longer waits on is deleted and changes nothing: a job whose result has come, a timer whose state was left, an attempt that was overtaken. *Test:* `Test_controller_wake_for_something_no_longer_waited_on_does_nothing`

**C-controller-29** Deleting a wake a step used removes that wake only: a wake of the same name that the same step set again stays. A timer started afresh, or the next attempt, carries the name of the one that has just come due, and clearing by name alone removes the new with the old. *Test:* `Test_controller_wake_set_again_survives_delete_of_used_one`

**C-controller-86** A wake set again in the step that set it is written and comes due: one the step asked for and then no longer wants is taken out of what the step asks for, and is not named among what it used. A state entered again in the step that entered it asks for its timer's wake again under the same name, and that wake would otherwise be deleted with the one it replaces. *Test:* `Test_controller_wake_set_again_in_one_step_survives`

## Sending a job

**R-controller-37** A script job is sent as a message to one runner, signed by the controller and sealed to that runner, carrying everything its runner needs: with the message and the store, and nothing else from the controller, the runner can run the job.
*Accept:* the job in a runner's inbox checks against the controller's card and opens with that runner's key and with no other party's. A runner that has never seen the definition runs the job from the message alone, reading the script, its files and the input from the places in the record that the job names.

**R-controller-43** A job goes to a runner that has every tag it names and one of whose prefixes holds the location of the job's run, and a job that names no tag may go to any runner whose prefixes hold it. A child and a machine made while running are at the location of the run that starts them, and the job carries the location to its runner.
*Accept:* runner A has the tag `gpu`, runner B has `gpu` and `eu`: a job that names `gpu` and `eu` goes to B every time. Over many jobs that name no tag, with one runner that has tags and one that has none, both receive jobs. Runner C has the tag `onprem` and the prefix `/netops/tools`, and runner D no tag and the prefix `/`: a job of a run at `/netops/tools/ping` that names `onprem` goes to C, and its message carries `/netops/tools/ping`; over many jobs of runs at `/home` that name no tag, every one goes to D; the jobs of a child that run starts by `machine:`, and of a machine it makes while running, go to C when they name `onprem`.

**R-controller-45** Where several runners qualify the controller picks one from the request and the attempt, taking no account of load, so the same attempt always goes to the same runner and a later attempt goes to a different one.
*Accept:* one step entry is carried out by two copies at once and again by a third later, with three runners that qualify: the job is in one runner's inbox and in no other's. A job with `restart: { limit: 2 }` and two runners that qualify, the first picked of which never answers: attempt two is in the other runner's inbox. Giving one of two qualifying runners a hundred waiting jobs changes none of the picks.

**R-controller-48** A job no runner qualifies for fails before anything is sent, and its error says which of the two failed: no runner is sent the jobs of runs at its location, or none of those has its tags.
*Accept:* a job names a tag no enrolled runner has: the machine receives `failed` with an error that names the tags, and no runner's inbox gains anything. With one runner, at `/netops/tools` with the tag `onprem`, a job of a run at `/home` that names `onprem` fails with an error that names `/home` and no tag, and no runner's inbox gains anything.

**R-controller-50** Every job has a time by which its result is due, counted from the controller's clock when it takes the step that sends the job; if none has come by then the machine receives a timeout in its place, and a result that has arrived always wins over its own due time, however late the controller is in looking.
*Accept:* a job with a one-minute time limit and no further attempt goes to a runner that never answers: after the due time the machine receives `failed` as a timeout. A result is left one second before its job's due time and the controller's next pass comes an hour later, with the result and the due wake both waiting: the machine receives `done` with the output, and the record holds no timeout. A timer starts a job with a one-minute time limit, and the controller's next pass comes ten minutes after the timer's time: the job's due time is after that pass, and a result left a minute later gives `done`.

**C-controller-32** A due wake for a job is not acted on in a pass that has not yet read the inbox for that job's result. A pass that runs out of time between listing wakes and reading messages would otherwise answer `timeout` for a job whose result is waiting. *Test:* `Test_controller_due_wake_not_acted_on_before_inbox_is_read`

**C-controller-33** The same attempt goes to the same runner also when it is carried out twice and the set of runners that qualify has changed in between; which runner it went to is settled once and found by every later copy. Two copies, or one copy repeating a carry-out, read the trusted runners at different moments, and each choosing from what it sees sends one job to two runners. *Test:* `Test_controller_attempt_goes_to_one_runner_when_runners_change`

**C-controller-34** A job fails for want of a runner only when every trusted runner's tags have been read. If one cannot be read because the store cannot be read, the pass ends instead; passing it over fails a job for good because of a moment's trouble. *Test:* `Test_controller_unreadable_runner_ends_pass_not_run`

## What the controller does for every machine

**R-controller-53** The controller makes the restarts a job's policy asks for and gives the machine only the final outcome. An error or a timeout restarts a job, and with `after: always` a job that ended well too; a denial and a cancel never do, and a job with no policy runs once.
*Accept:* parity case 11: the flow receives one result for each stage, whatever the restarts. A job with `restart: { limit: 2 }` whose script is refused a permission: the job is sent once, and the machine receives `failed` with the status denied; the same for a job that is cancelled. *Test:* `Test_controller_restart_after_a_failure`, `Test_controller_a_job_with_no_restart_runs_once`, `Test_controller_a_cancelled_job_is_not_restarted`, `Test_controller_no_limit_goes_on_until_it_works`

**R-controller-105** A job past its limit gives its last outcome. A limit with a length of time counts only the restarts in that length of time, and without one it counts them all.
*Accept:* a job limited to one restart in 1h fails on its second attempt, and limited to one in 200ms, restarting every 250ms, it is never past it. *Test:* `Test_controller_a_limit_in_a_length_of_time_forgets_old_restarts`

**R-controller-106** A restart after a job ended well is a new job, with a new request name: its `before` hooks run again, for the input the job was first given, and it counts against the limit of jobs. A restart after a failure is the same job: its `before` hooks do not run again, and it is not counted. A hook's job that ends well is final.
*Accept:* for a held job with `{ limit: 2 }` that fails twice the hook runs once, and with `{ after: always, limit: 2 }` that ends well three times it runs three times. With `limits: { jobs: 3 }`, a job with `after: always` fails on its fourth run with `job limit reached`. *Test:* `Test_controller_a_restart_is_held_only_after_a_job_ended_well`, `Test_controller_a_new_job_counts_against_the_limit_of_jobs`, `Test_controller_a_restart_after_a_failure_is_the_same_job`, `Test_controller_after_always_runs_again_after_it_ends_well`, `Test_controller_a_hooks_job_ends_when_it_ends_well`, `Test_machine_restarted_job_has_the_input_first_given`

**R-controller-55** A restart waits for its delay and is never made at once. A delay given as two lengths of time doubles from the first to the second, and starts again once an attempt has stayed up for twice the second.
*Accept:* after attempt one fails, no job for attempt two exists until a wake for it comes due; then it is sent. `1s to 5s` waits 1s, 2s, 4s, 5s and 5s, and 1s again after an attempt that stayed up 10s. A delay a step's process wrote as nothing or less waits the default. *Test:* `Test_machine_a_delay_doubles_and_starts_again`, `Test_machine_a_wait_takes_nothing_on_trust`

**R-controller-56** The record shows each attempt, under the job's name with the attempt's number added, and each attempt at a job that is a machine is a new run of the child.
*Accept:* after a job that took two attempts, the record holds the emits of both under names that differ only by the attempt's number, and a step entry shows the first failure. Parity case 62 for a child.

**R-controller-58** Values an attempt emitted stay delivered, and every value of the next attempt is delivered.
*Accept:* attempt one emits two values of a name the machine acts on and then throws: the machine has received both, they remain in the record, and nothing withdraws them when attempt two starts. Attempt two emits the same two values and a third: the machine receives all three, so it has five. *Test:* `Test_controller_a_restart_delivers_all_it_emits`

**R-controller-68** A script job is cancelled by a message to the runner it was sent to.
*Accept:* a run with a job running is cancelled: a cancel for that job is in the inbox of the runner the job went to, and in no other's.

**R-controller-69** A timer a machine asks for is delivered to it as a `timer` event in the first pass at or after its time; one the machine has cancelled is not delivered.
*Accept:* parity case 19: the eight-second timer never arrives. A state with a one-second and a two-second timer, each leaving for a different state, under `corbie test`: the one-second timer arrives alone about a second after the start and the other is never delivered; parity case 22's two timers arrive in one step only when the controller first looks after both are due, and the chart then does as R-statechart-64 says.

**R-controller-71** A machine whose timeout has passed is ended by the controller, fails as out of time, and everything below it is cancelled.
*Accept:* parity case 98: the bottom chart ends with the status timeout and an error saying its timeout passed. Parity case 13's flow is run: the flow ends as out of time, and its child is listed as `cancelled`.

**C-controller-35** An attempt's n-th value of a name is passed to the machine once, however many times its message arrives, and a value from an attempt that another has followed is not passed. The next attempt's values count from the first and are each passed. A runner may pass on one emit twice, and an attempt that a later one has replaced would otherwise mix its values into the later one's. *Test:* `Test_controller_later_attempt_emits_not_delivered_twice`

**C-controller-36** The names of events sent on one link sort in the order the step asked for them, and after the names of every earlier step's events on that link. The receiver takes messages in the order of their names and has nothing else to order them by. *Test:* `Test_controller_events_on_one_link_arrive_in_order_sent`

**C-controller-37** A cancel sent to a runner stays good until its job's due time. A job can wait in an inbox for a free place longer than a few minutes, and a cancel that has stopped being good by the time the job is taken leaves it to run in full for a machine that has ended. *Test:* `Test_controller_cancel_good_until_jobs_due_time`

**C-controller-38** A cancel for a child whose start has not yet been taken is not dropped as being for no run. A parent can end in the pass after it asked for a child, and a cancel dropped then lets the child start afterwards and run under nothing. *Test:* `Test_controller_cancel_reaches_child_not_yet_started`

## A machine made while running

**R-controller-103** A step of a machine made while running is taken in a process of its own, with a limit on its memory and its time, and a step that passes either fails that machine and nothing else.
*Accept:* `'a'.repeat(2**40)`, `1n<<(1n<<40n)`, `/(a+)+\1b/` and `new Array(2**32-1).indexOf(1)`, each in a made machine's `output:`, a `when:`, a job's input, a timer's time, its timeout, a permission and a child two levels below it: the machine fails, the controller goes on, and another run ends `done`. *Test:* `Test_controller_made_step_past_a_limit_fails_that_machine`, `Test_controller_made_step_limits_hold_at_every_place` and `Test_controller_made_definition_past_a_limit_fails_that_machine`

**R-controller-104** A made machine runs as any other: only where its steps are taken differs.
*Accept:* a made statechart waits on a ticket, an event and a timer across several steps and ends `done`. A made agent calls a tool and answers, with the stand-in model. *Test:* `Test_controller_made_statechart_waits_across_steps` and `Test_controller_made_agent_works_as_any_other`

**C-controller-50** That a machine was made while running is noted by the controller in the child's start, from what the job that starts it gave, and passes to everything below it. A definition cannot say so or deny it, and a repeated pass reads the same answer from the record. *Test:* `Test_controller_made_step_of_a_definition_stored_as_a_blob`

**C-controller-51** Carrying out a step reads no definition: the step says where each job's script or machine is, and the state says how long the run is kept and which hooks run for its jobs. A definition may have gone by the time a carry-out is repeated, and a step already written must still finish. *Test:* `Test_controller_made_step_past_a_limit_stopped_after_any_write` and `Test_controller_keep_is_in_the_record`

**C-controller-52** A step past a limit, or whose process ends without an answer, ends the machine in a step of the controller's own, and a controller stopped at any point takes the step again at most once before the machine has ended. A step that was simply repeated would end the controller's passes for ever. *Test:* `Test_controller_made_step_past_a_limit_stopped_after_any_write` and `Test_controller_made_step_past_a_limit_is_an_ordinary_failure`

**C-controller-53** Before a step's process starts, the controller notes in the record that the step is being taken. A copy that finds the note less than a step's time and 5 seconds old leaves the step alone, and the step is taken at most twice with no answer. A step's process can bring its controller down, and copies at work on one step must not count against its machine. *Test:* `Test_controller_made_step_lost_twice_fails_its_machine` and `Test_controller_made_step_is_taken_by_one_copy`

**C-controller-54** A pass takes at most four such steps at a time and leaves the rest for the next pass: at once on a computer, and at the next call on a serverless host. Each may hold a gigabyte, and a pass waits for them. *Test:* `Test_controller_made_steps_at_once_are_bounded`

**C-controller-55** What a step's process says is read up to 4 MiB and no further, nests at most 1000 deep, sends at most 1024 events, and with the state it adds to comes to at most 4 MiB. Past any of these the machine fails. It is data: nothing in it is compiled or evaluated, and carrying it out takes time in proportion to it. A step is read on every later pass, and JSON nested past 10000 cannot be written at all, so such a step would be taken for ever. *Test:* `Test_controller_made_step_answer_is_bounded`, `Test_controller_made_step_answer_past_a_steps_limit_fails_its_machine`, `Test_controller_made_step_state_past_a_steps_limit_fails_its_machine`, `Test_controller_answer_nested_too_deep_fails_its_machine`, `Test_controller_answer_with_many_sends_fails_its_machine` and `Test_secret_named_takes_time_in_proportion_to_the_list`

**C-controller-56** A step of any other machine is taken in the controller's own process. *Test:* `Test_controller_owner_step_spawns_no_process`

**C-controller-57** A step's process gives back what the machine asks for and nothing of the controller's: no name in the store, no runner, no status, no flag, no receipt, nothing of what the step used. The controller works out each of those by the code that serves every machine. That process can be taken over through a bug in what it runs, and what the controller takes from it is all of it that is written to the store. *Test:* `Test_controller_answer_says_nothing_of_what_a_step_used`, `Test_controller_answer_cannot_mark_a_job_as_from_above`, `Test_controller_answer_cannot_drop_a_made_machines_narrowing`, `Test_controller_answer_cannot_send_to_another_run`, `Test_controller_answer_cannot_forge_a_receipt`, `Test_controller_answer_cannot_cancel_another_runs_job`, `Test_controller_answer_cannot_take_a_message_name`, `Test_controller_answer_cannot_end_its_machine_by_saying_so` and `Test_controller_answer_of_a_made_machine_sends_to_no_address`

**C-controller-58** A made machine's name, type, `approve`, `keep`, limit on jobs, deny list, scripts and machines are read by the controller from its definition as plain JSON, in which nothing is compiled or evaluated. Its `keep` is no longer than its parent's, and its time limit, which an expression may give and so comes from the answer, no longer than the job that starts it allows. An answer that gave these could clear the marks of approval or outlive what the record above it may. *Test:* `Test_controller_answer_cannot_change_what_the_controller_holds`, `Test_controller_answer_cannot_outlast_its_job`, `Test_controller_keep_of_a_made_machine_is_no_longer_than_its_parents` and `Test_controller_answer_cannot_pass_what_its_definition_limits`

**C-controller-59** Whether a job of a made machine is marked for approval, and which hooks run for it, is worked out by the controller from the job as it will be sent and the lists and hooks it holds. Every hook is read from a definition and filled in by the controller from the input of the machine that declares it and from the job, and an answer says of no job that it is a hook. A hook's job runs with the layers of the machine that declares it, so a script an answer chose would run with those layers, and an expression an answer wrote would run in the controller. A hook's machine takes no event from the machine whose job it runs for, so an answer cannot send the hook that holds its own job the event it waits for. *Test:* `Test_controller_answer_cannot_clear_what_approval_holds`, `Test_controller_answer_cannot_fill_an_owners_hook`, `Test_controller_answer_cannot_mark_a_job_as_from_above` and `Test_controller_answer_cannot_send_to_the_hook_of_its_own_job`

**C-controller-60** A name a step's answer gives for a job, a timer or a ticket, and a made definition's own, is words of letters, digits, `_` and `-` with `.` between them, of at most 100 characters; a job's name does not end in `.cancel`. Any other fails that machine. These go into names in the store and into a head, and a name past what the store holds would stop every pass. *Test:* `Test_controller_answer_with_a_name_no_definition_holds_fails_its_machine`, `Test_controller_made_definition_with_a_name_past_the_limit_fails_its_machine` and `Test_controller_names_of_the_types_pass_the_check_of_an_answer`

**C-controller-61** No step entry an answer leads to can end a controller, or stop its passes, when it is written, carried out, read after a restart or taken further. A step's process is a boundary, and a step that ended the controller would be found again by the next one. *Test:* `Test_controller_answer_holding_nothing_ends_no_controller`, `Test_controller_answer_with_strange_values_ends_no_controller`, `Test_controller_answer_ending_with_a_reference_to_nothing_ends_as_any_other`, `Test_controller_answer_of_an_agent_cannot_send_to_an_address` and `Test_controller_stored_step_with_hostile_content_ends_no_controller`

**C-controller-62** A pass takes a step in a process of its own only if the step's whole time and 5 seconds fit in the time the host has left, and otherwise the step waits for the next call with no try spent. A host whose calls are too short for that fails the machine with the reason. A host stops a pass at its limit, and a step cut off twice for that would fail a healthy machine. *Test:* `Test_controller_made_step_waits_for_a_call_with_time_for_it` and `Test_controller_made_step_too_long_for_any_call_fails_its_machine`

**C-controller-63** A message the controller sends itself that finds its name holding another message fails what it was for, with the reason. A carry-out done again finds the same message there, and that is no fault. A runner's inbox cannot be read, and only one job has a job's name. A write that goes unnoticed leaves a machine waiting for something that will never come. *Test:* `Test_controller_message_finds_its_name_taken` and `Test_controller_carry_out_done_again_finds_only_its_own_messages`

**C-controller-64** A machine made while running has no hooks of its own. The hooks above it that were not made while running run for its jobs, and it hands them down to the machines below it. A marked job of it with no `before` hook above is denied, with a note that says no hook runs before it. A made machine that writes `hooks:` fails as it starts, with the reason. Nothing it wrote of a hook is kept, so a step's process that skips that check gains nothing. A machine run as a hook for its job is not made while running, so its own hooks are its own. A definition produced at run time would otherwise replace the hooks the owner named, and one written into what a machine hands down would do so a level below. *Test:* `Test_controller_made_machine_has_no_hooks_of_its_own`, `Test_controller_made_machine_hands_down_the_hooks_above_it`, `Test_controller_made_machine_that_writes_hooks_fails`, `Test_controller_made_machine_with_no_hook_above_is_denied`, `Test_controller_hook_that_is_a_machine_runs_for_a_made_machine`, `Test_controller_owners_hook_machine_for_a_made_machine_keeps_its_own_hooks` and `Test_agent_made_while_running_takes_the_hooks_above_it`

**C-controller-106** Which locations a run reads at its first step is read by the controller from the definition, as plain JSON, and a machine made while running reads none. A made machine names no address, and what it read would tell words from outside about a location. *Test:* `Test_controller_made_machine_reads_no_recorded_machine`

**C-controller-66** A client's start names a location, and its run begins from the file recorded there, which the controller copies into the run's record; a definition the start names is not read, and a start that names no location is refused. A definition a client wrote would be read in the controller as an owner's is, and one that ends the process would end the controller on every pass. *Test:* `Test_controller_client_start_names_a_location`

## Trees and locations

**R-controller-107** A submit records a directory as a tree at a prefix, and each file the client gives a location at it: the file's path under the prefix, without `.yaml`. A submit changes no other tree.
*Accept:* `house/devices/boiler.yaml` submitted at `/home` is recorded at `/home/devices/boiler`, and a file with no type is at no location (`Test_client_file_with_no_type_has_no_location`). A second tree submitted at `/work` leaves `/home`'s locations and runs as they were.

**R-controller-108** A submit is refused, with its receipt saying why, at a prefix no `at:` entry of the client's ceiling matches, inside or above another tree, at a tree another client owns, at `/`, or with a location below another's or outside the prefix. The refusal names the tree or the owner, and for the ceiling the line that allows it.
*Accept:* `Test_controller_submit_needs_an_at_entry` and `Test_controller_submit_is_refused_naming_the_tree`.

**R-controller-109** The receipt of a submit says what was done at each location, the directory last submitted there when it was another, the secrets and values the files use that are not set at their locations or above, and the clients the files' `read:` lists that the controller does not trust; none of these refuses anything.
*Accept:* `Test_controller_submit_receipt_names_what_it_did`.

**R-controller-110** A file with a problem keeps what was recorded at its location before, and its runs, and the rest of the submit is done.
*Accept:* a tree's singleton is running; its file is changed to one that does not read and another file is added: the new file's singleton starts, and the first runs on.

**C-controller-78** A submit can be taken again after a stop at any write and leaves what one never stopped leaves. The tree's entry is written first, naming the submit and what it does, and a submit taken again does exactly that, however late it is, as C-controller-103 allows; every later write is only-if-new, writes what is there already, or deletes. Its receipt names as cancelled the runs still running when it is taken again, so a cancel another copy has carried out meanwhile is not named. Worked out again after its first writes, or refused as too late, a submit would find its own files recorded and do nothing to the runs it was to cancel or start. *Test:* `Test_controller_submit_stopped_after_every_write`

**C-controller-79** The controller reads a submit's files, and every blob they name, only from that submit's own uploads, and keeps a tree's entry and each location's file sealed to itself. A file named elsewhere could be another client's upload, and a location's file holds the keys of its blobs. *Test:* `Test_controller_submit_reads_only_its_own_uploads`

**C-controller-103** Nothing of a submit is recorded unless the checks a submit is given pass at that moment, and a submit is carried on only where it is the one the tree's entry was written for: the entry holds the SHA-256 of what its message says, a message under the same name with another content is refused, and the same message taken again is checked again (R-controller-108, C-controller-79) but not for its life. A client chooses its messages' names, and a day after a submit its receipt is gone while the tree's entry still names it: carried on from the entry alone, a message under that name would be recorded with no check of the ceiling, the message's life or where its files are. *Test:* `Test_controller_submit_carried_on_only_as_entered_and_allowed`

**C-controller-100** A client's set, remove or list of secrets or values is answered by a receipt written before it is carried out, sealed to the client and to the controller; taken again, the message is answered by that receipt, and a taken set or remove is carried out again, as C-controller-102 allows. Carried out first, a remove taken again after a stop would be refused as not set, and two copies taking it at once could answer it both ways. *Test:* `Test_controller_setting_taken_again_gives_the_same_answer`

**R-controller-156** A submit keeps every file of the directory at the tree's prefix, each a blob, and the tree's version is the SHA-256 of their paths and of the hashes of their contents; the receipt gives it. A file whose contents the tree holds keeps its blob, a file gone from the directory goes, and a removal of the tree leaves none.
*Accept:* `Test_controller_submit_keeps_the_trees_files`. A submit stopped after any write leaves the files one never stopped leaves (`Test_controller_submit_stopped_after_every_write`).

**R-controller-157** A tree a job built is refused, at the job's submit, while the tree is not at the version it was built from, and the refusal names both. A client's submit is taken at any version. A client's submits of one tree are taken in the order of their names; no name is compared with a job's submit, which the controller's own clock names.
*Accept:* `Test_controller_job_submit_is_checked_again` and `Test_controller_job_submit_is_not_ordered_by_names`.

**R-controller-158** After a submit that named no directory, a submit from a directory is refused when a file the tree keeps is not among the submit's files or differs there, unless the submit is marked forced. The refusal counts the files and gives the commands `corbie run diff <prefix> <dir>` and `corbie run submit --force`. A submit from a directory that is taken ends the check. A tree that keeps no files refuses nothing.
*Accept:* `Test_controller_directory_submit_is_checked_against_a_loose_tree`.

**R-controller-159** An export, which is a submit marked as an export that names no file, is refused as a submit at the prefix is, so it is answered only for the tree's client, within that client's ceiling: the receipt gives the tree's version and each file by its path, copied beside the receipt and sealed to the client. It records nothing, changes no machine and no run, and is refused where no tree is recorded.
*Accept:* `Test_controller_export_is_only_for_the_trees_client` and `Test_controller_export_is_refused_as_a_submit_is`.

**C-controller-112** The controller keeps as a tree's files only blobs among that submit's own uploads, each under a path inside the tree. A file named elsewhere could be another client's upload, and an export would copy it beside the receipt of whoever named it. *Test:* `Test_controller_submit_keeps_only_files_among_its_uploads`

**C-controller-117** The controller keeps no file whose path has a name that is `.git` or `.corbie`, in capitals or not, or that Windows or macOS takes for another name, at any depth, or that is no path inside the tree: an export writes each file by its path, so such a file would be written into the directory's repository or its config. A directory's submit, `trees.build`, the controller and an export check a path by one function. *Test:* `Test_controller_job_submit_is_checked_again`

**C-controller-118** A client's start whose list is not permissions written out in full is refused, and the receipt names the entry: a deny entry that matches nothing would be believed in force. The client's package refuses it first, by the same check. *Test:* `Test_controller_start_with_a_list_that_cannot_be_read_is_refused`

**C-controller-119** A note the controller writes a run is in the run's record once, however often the carry-out that wrote it is done again. *Test:* `Test_controller_ended_run_with_a_note_takes_what_comes_later`

**R-controller-161** A job with `command:` is carried out by the controller as the client that owns the tree of the job's run: it writes the message that client would send into its own inbox, takes it by the steps of a client's message, and where it writes that client a receipt it first writes the job's result, the receipt's content as the output or the refusal as the error. The runs a job's submit starts name the job's run and step as their cause. An `export` copies each file into the run's record and gives `{ at, version, files }`, and gives no file and an empty version where no tree is; a `submit` gives `{ version, missing, untrusted }` once the tree is recorded. `ls` and `show` send no message: the controller gives the runs in that client's trees, shaped by the code a client's `run ls` and `run show` use.
*Accept:* `Test_controller_job_exports_and_submits_a_tree`, `Test_plugin_job_exports_builds_and_submits_a_tree` and `Test_permission_job_lists_and_shows_runs`. A controller stopped after any write of a job's export and submit leaves what one never stopped leaves (`Test_controller_commands_stopped_after_every_write`).

**C-controller-115** A submit or an export a job asked for is carried out only while the job waits for it: one the controller takes after the job's result was due, or after the job timed out or was cancelled with its run, is refused and records nothing. A flow that went on as failed would otherwise have its tree changed afterwards. *Test:* `Test_controller_job_submit_taken_late_records_nothing`

**C-controller-116** A job's `ls` and `show` give only the runs in the trees of the client that owns the job's run's tree, and no run whose head lists that client. The controller opens every record with its own key, where a client opens only what was sealed to it, so a head's list would give a job records that client cannot open. A record a job is given is at most 4 MiB. *Test:* `Test_controller_job_reads_only_runs_in_its_clients_trees`

**C-controller-114** Nothing a job's process says of a tree it built is taken on trust: the tree is a blob of the run's record and is built for the prefix the job names, every file and definition is among the blobs of that record, the client may submit at the prefix, and the tree is at the version it was built from; the directory, a removal and an export are not the process's to say. Otherwise the job fails with the reason and nothing is recorded. A runner writes any blob it likes into a record, and a file named elsewhere could be another client's. *Test:* `Test_controller_job_submit_is_checked_again`

**C-controller-101** A set or a remove where the client may not set is refused before the controller reads what is set there, and a list gives nothing set where the client may not set. A remove refused as not set would tell a client which names are set in another client's tree. *Test:* `Test_controller_setting_refused_learns_nothing`

**C-controller-102** The controller carries out a set or a remove only where the client may set there at that moment, and only the one the receipt answered: the receipt holds the SHA-256 of the setting it answers (kind, act, location, name and value), and a message under that name with another setting is deleted, carried out not at all. A client chooses its messages' names and can send a message again under the name of one already deleted, and a receipt alone would let it carry out anything, at `/` included. *Test:* `Test_controller_setting_carried_out_only_as_answered_and_allowed`

## Starting runs

**R-controller-111** A submit starts a singleton when its location has no running run, and starts nothing for a singleton that runs. A run of a transient location is started by its tree's client naming the location; a start of a singleton or keyed location by a client, or of a location in another client's tree, is refused.
*Accept:* `Test_controller_singleton_is_started_once` and `Test_controller_client_starts_its_own_transient_locations`.

**R-controller-112** A run at a location starts from the file recorded there, which the controller copies into the run's record at its first step, and keeps that definition whatever a later submit records.
*Accept:* a transient file is changed with `update: drain` while a run of it waits: that run ends on the old definition, and the next run started there on the new one.

**R-controller-113** A run reads the values set at its location or above once, at its first step, the one set nearest winning, and keeps them; a job's secrets are those set nearest its run's location. A child runs at its parent's location, with its parent's values and context. A value a run reads that is not set fails it, naming the value and the location.
*Accept:* `Test_controller_values_are_read_at_the_first_step` and `Test_controller_values_and_secrets_by_location`.

**R-controller-152** At a run's first step the controller reads the machine recorded at each location its definition's type names: its description, its input, its type and its lifetime. It gives them to the step only where a call from the run would pass, and otherwise the refusal a call would get, and the run keeps what it read.
*Accept:* the tests of R-agent-92.

**R-controller-114** A root a client or a submit starts counts its depth limit from its own file's `limits: { depth }`, sixteen by default.
*Accept:* parity case 79.

## A changed or removed file

**R-controller-115** A changed file with `update: restart` has its root runs cancelled, and a singleton is started again on the new file. A file whose lifetime changed counts as removed and recorded anew. With `update: drain` the runs finish on the definition they started with.
*Accept:* parity case 131. `Test_controller_singleton_restart_has_no_overlap` and `Test_controller_restart_starts_a_singleton_again_and_notes_kept_events`.

**R-controller-116** A file gone from the tree has every root run at its location cancelled, and its location removed. A child running at the location ends with its parent.
*Accept:* parity cases 132 and 136. `Test_controller_removal_cancels_only_root_runs`.

**R-controller-153** A removal of a tree, which is a submit marked as a removal that names no file, cancels every root run at the tree's locations and removes its locations, every secret and value set at its prefix or under it, and the tree's entry. What is set above the prefix, and every other tree, stay. It is refused where a submit at the prefix is (R-controller-108), when it names a file, and, on a file system that ignores case, while a secret or a value under the prefix was set at a location of another case. Its receipt names each location, the runs cancelled and each secret and value removed.
*Accept:* `Test_controller_remove_removes_the_tree_and_what_is_set_under_it`, `Test_controller_remove_names_no_file` and `Test_controller_remove_refuses_what_is_set_at_another_case`.

**C-controller-107** A removal can be taken again after a stop at any write and leaves what one never stopped leaves. Its receipt is sealed to the controller as well, and the tree's entry is deleted after the receipt is written: a removal taken again reads from the receipt that it was taken, and deletes the entry only where the entry names it by the SHA-256 of its message. An entry deleted before the receipt would leave a removal taken again to find no tree and answer that it removed nothing, and an entry left after a stop would keep the prefix from every other client. *Test:* `Test_controller_removal_stopped_after_every_write`

**R-controller-154** The controller's owner removes any client's tree with the controller's own key, also one whose client is not trusted: the removal does what a client's does (R-controller-153), is refused only at `/` and at a prefix inside or above a tree, and has no receipt. No other submit written with the controller's key is a message.
*Accept:* `Test_controller_owner_removes_any_tree`.

**C-controller-108** The owner's removal can be taken again after a stop at any write and leaves what one never stopped leaves: the tree's entry names it as the owner's, and is deleted last before the message. With no receipt to read, one taken again after the entry is deleted finds no tree and nothing set, and only deletes its message. An entry that named it by the tree's client would be taken for that client's submit under the same name. *Test:* `Test_controller_owner_removal_stopped_after_every_write`

**C-controller-87** A client's start that names runs it replaces is refused: only the controller's start of a singleton names them. A start that names runs waits until they have ended, and a client could name another client's run. *Test:* `Test_controller_client_start_replaces_no_run`

**C-controller-80** A singleton started again starts once every run it replaces has ended, their children included: the start names each run running at its location, or with none the run its key's file names, waits while any run it names is running, and then while any run of the tree's client other than itself is running at the location. A later submit's start of the same singleton takes its key's file and the runs the earlier start named, and an earlier start that finds it so is left. Two runs of one singleton would act on the same thing at once, and a transient file changed to a singleton may have many runs. *Test:* `Test_controller_singleton_restart_has_no_overlap`, `Test_controller_singleton_waits_for_every_run_it_replaces`, `Test_controller_singleton_waits_for_the_children_of_the_run_it_replaces` and `Test_controller_start_taken_in_place_of_one_not_yet_taken`

**C-controller-85** A submit whose tree's entry names an earlier submit still in the inbox waits until that submit has been carried out, and is then worked out against the entry it left. Two controller copies can take an earlier and a later submit of one tree at once, and the later one worked out against an entry not yet carried out would find the changed files recorded and leave their runs as they were. *Test:* `Test_controller_submit_waits_for_an_earlier_one_carried_out`

**C-controller-81** The runs a submit cancels are found among its tree client's running heads, by their location, and only roots are sent a cancel. A child runs at its parent's location, and a cancel of its own would end it while its parent waits on it. *Test:* `Test_controller_removal_cancels_only_root_runs`

## Sending and calling

**R-controller-119** A send to an address names the run it goes to while the sender's step is worked out, and the controller writes the event when it carries out the step, with the sender's address in `event.from`: `{ at, run }`, with `key` for a keyed run, or `{ client }`. The sender's record names the run the step named, or the run it started, and the receiving run's record names the sender. An event that goes to another run, as when another send took the key first, adds a note naming that run to the sender's record, one for each move.
*Accept:* parity cases 108 and 114. `Test_statechart_send_to_a_key_starts_a_run_then_delivers`, `Test_controller_event_from_is_the_senders_address` and `Test_controller_event_moved_twice_is_noted_twice`.

**R-controller-120** A run takes an event sent to it by address only if its `receive:` lists the sender, by default every location and the client of its own tree. The tree's own client is always listed. A run checks the definition it started with, and a run about to start checks its location's file. A run's `send:` action, send job and call job are checked so while the sender's step is worked out, and one refused writes no message.
*Accept:* parity cases 116 and 117. `Test_controller_receive_default_is_own_tree_and_owner`, `Test_controller_receive_list_names_who_may_send` and `Test_controller_receive_mapping_is_by_event`.

**R-controller-121** A send that no run takes is not delivered: the receiver's `receive:` does not list the sender; no singleton is running at `{ at }`; the run named by its ID has ended or is not at the location the address names; a running run it names is a flow or an agent; the key is empty or past 256 characters; the location has nothing recorded, is keyed and the address names no key, is not keyed and the address names one, or is at its `limits: { runs }`; the event has a name of Corbie's or a timer's or a ticket's name of the receiver; the address is a client's; the message would be larger than 256 KiB. A run's `send:` action has one note for each in the run's record, `the event <name> sent to <address> was not delivered: <reason>`, and fails nothing. A send job or a call job fails with the same text, `the call to <address> was not delivered: <reason>` for a call, and is not tried again. A client's send is refused in its receipt.
*Accept:* parity cases 109, 119 and 120. `Test_controller_send_not_delivered_is_noted_one_way`, `Test_statechart_send_to_a_singleton_with_no_run_is_undelivered`, `Test_controller_send_to_a_run_not_at_its_address_is_undelivered`, `Test_controller_send_to_a_flow_or_agent_run_is_undelivered`, `Test_controller_send_to_a_location_that_was_removed_is_undelivered` and `Test_controller_send_to_client_is_undelivered`.

**R-controller-122** A run's send to an address needs `send:` for the location in every permission layer of the run: its definition's lists, the lists it was started under and its tree client's ceiling. The runner's ceiling takes no part. A send a layer refuses ends the run as `denied`, naming the layer and the line that allows it.
*Accept:* parity case 118. `Test_controller_send_denied_by_a_layer_fails_the_chart`.

**R-controller-123** A client's send to an address is checked as a run's is: against its ceiling's `send:` entries unless the client owns the location's tree, and against the receiver's `receive:`. The controller writes the client's name as the sender, whatever the client wrote. The receipt names the run that took the event and whether the machine acted on it, or says why it was refused, and a refusal by the client's ceiling is `denied`, with what was refused, the layer and the fix.
*Accept:* parity case 121. `Test_controller_owner_client_needs_no_send_entry`, `Test_controller_other_client_needs_send_and_receive`, `Test_controller_client_send_receipt_names_the_run_and_whether_it_acted`, `Test_controller_client_cannot_write_its_sender` and `Test_controller_client_send_to_a_location_no_store_holds_is_refused`.

**R-controller-124** `limits: { runs }` is checked while the step of a run that sends or calls is worked out, by listing the key files at the location and counting the runs the step starts there, and again when a message moves on to start a run; at a transient location, again as the run starts. A send that would start a run past it is undelivered, and sends to running keys still go through. At a transient location past it, a call fails with the reason and a client's start is refused in its receipt. A transient run at a location with `limits: { runs }` takes the key file of its own ID, which is deleted as its run ends, and a start taken again is not refused for its own file.
*Accept:* parity cases 113, 138 and 162. `Test_controller_limit_runs_caps_new_keys`, `Test_controller_limit_runs_checked_when_a_message_moves_on`, `Test_controller_limit_runs_caps_a_transient_location`, `Test_controller_limit_runs_counts_calls_in_one_step` and `Test_controller_limit_runs_transient_start_stopped_after_every_write`.

**R-controller-125** A run started by a send is a root of its location's tree client, started from the file recorded there. It counts one level below its sender, and fails as it starts if that passes its own file's depth limit, and a run that fails as it starts adds the reason to its sender's record.
*Accept:* `Test_controller_chain_of_sends_ends_at_the_depth_limit`, `Test_controller_send_whose_data_does_not_fit_fails_in_the_senders_record` and `Test_controller_sent_root_fails_at_start_and_tells_its_sender`.

**R-controller-127** A call job starts a run of a `transient` location with the job's input, a root of that location's tree client and one level below its caller, and the job's output is that run's result. The blobs the input names are copied into the called run's record before it starts, and those its result names into the caller's record. The caller's record names the run it called, and that run's head names the caller's step as its cause.
*Accept:* parity case 122. `Test_controller_call_returns_the_runs_result` and `Test_controller_call_copies_blobs_both_ways`.

**R-controller-128** A call job fails when nothing is recorded at its location, when a keyed location is called with no key or another with one, when the location is at its `limits: { runs }`, when a layer of the caller refuses `send:` for it (`denied`), when the receiver's `receive:` does not list the caller, when the called run fails as it starts or past its own file's depth limit, and when the called run fails. A call is checked against `receive:` as the event `call`: a list takes it, and a mapping by its `call:` entry. A call no run takes leaves no run.
*Accept:* parity cases 124, 125, 138 and 189. `Test_controller_call_fails_its_job` and `Test_controller_call_counts_one_level_below_its_caller`.

**R-controller-129** Cancelling a calling job, or ending the run that holds it, cancels the transient run it called, and leaves a keyed run or a singleton running.
*Accept:* parity case 126. `Test_controller_cancelling_a_call_cancels_the_run`, and `Test_controller_call_of_a_keyed_run_is_answered`, where the keyed run runs on after the calling job times out.

**R-controller-130** A client's start of a location in a tree another client owns is a call. It needs `send:` for the location in the client's ceiling, a `transient` location, and no labels or allow list, and the receiver's `receive:` must list `client:<name>`; otherwise the start's receipt refuses it, and a refusal by the client's ceiling is `denied`, with what was refused, the layer and the fix. A call that is taken has a receipt naming the run, written as that run starts, and its result beside the receipt when that run ends (R-run-69).
*Accept:* `Test_controller_taken_call_receipt_waits_for_its_result`, `Test_controller_client_call_is_refused` and `Test_controller_client_starts_its_own_transient_locations`.

**R-controller-131** A send job, `job: { send }`, is checked as a send action is, against its own lists and the definition's, the lists the run was started under and its tree client's ceiling, and a refusal fails the job `denied`. Its event is written as the step is carried out, and then the job ends `done` with no output. A send job whose event is not delivered fails with the reason (R-controller-121).
*Accept:* parity case 129. `Test_controller_send_job_is_done_once_written`, `Test_controller_send_job_not_delivered_fails_with_the_reason`, `Test_controller_send_job_too_large_to_write_fails` and `Test_controller_job_that_cannot_be_built_fails`.

**R-controller-155** A call of a keyed location, with a key, or of a singleton is a send of the event `call` to `{ at, key }` or `{ at }`, with the input as its data, and goes where such a send goes. Its `event.from` is the caller's address with `job`, the calling job. The run's first send to that address is the job's output, and needs no `send:` entry; a later one is noted as undelivered in the run's record. The job fails when the call is not delivered, when the run has no rule for `call` in the state it is in, as it takes the call or as it offers a kept call again, when the run ends with the call not answered, and when no answer comes within the job's `timeout:`.
*Accept:* parity cases 123, 188, 189 and 191. `Test_controller_call_of_a_keyed_run_is_answered`, `Test_controller_call_is_answered_once` and `Test_controller_call_is_answered_by_a_send_job`.

**C-controller-109** A run keeps at most 256 calls it has not answered, and past that fails the oldest call's job. A store run lives for months, and its state would otherwise grow with each call it takes and never answers. *Test:* `Test_controller_a_run_keeps_at_most_256_unanswered_calls`

**C-controller-110** A call of a keyed run or a singleton, its answer and the failure of an unanswered call can be carried out again after a stop at any write and leave what one never stopped leaves. The call is a send written only-if-new under a name its step gives, the answer and each failure are results written only-if-new under names the answering step gives, and the run that takes the call has heard it once. A call carried out twice would be answered twice. *Test:* `Test_controller_answered_call_stopped_after_every_write`

**C-controller-82** A step names the run a call started by `Run`, never by `Child`, so removing the caller past keeping, and trimming what is below a running caller, never follows it. The called run is a root of another tree's client, and its record would otherwise go with its caller's. *Test:* `Test_controller_removing_a_caller_leaves_the_run_it_called`

**C-controller-83** A taken call's receipt is written with no end in its frame, and housekeeping reads only that frame to keep it until its result has been written a day. Housekeeping passes over such receipts, however many there are, to those past keeping, and when the run ends with no card held for the client the receipt is deleted. A receipt is sealed to its client alone, and a call that runs past a day would otherwise lose its receipt while its run is running. *Test:* `Test_controller_taken_call_receipt_waits_for_its_result`, `Test_controller_receipts_past_keeping_behind_running_calls_go` and `Test_controller_taken_call_receipt_goes_when_its_client_is_gone`

**C-controller-84** A call can be carried out again after a stop at any write and leaves what one never stopped leaves. The called run is named from the message that starts it; a client's call is written to the controller's own inbox before the client's start is deleted; a call whose run does not start writes its failure under a name that follows from the start's before the start is deleted; a result's blobs are copied before the result is written; and every write is only-if-new. A call carried out twice would start two runs and answer the caller twice. *Test:* `Test_controller_call_stopped_after_every_write`

## Keyed runs

**R-controller-126** A send to a key at a keyed location with no running run starts one, with the event's data as its input, and then gives it the event. Further sends to the key go to that run, also while its start is waiting; every send from one run or one client goes there with no note in the sender's record. When it ends, the next send to the key starts a fresh one.
*Accept:* parity cases 115 and 190. `Test_controller_later_step_sends_to_the_run_an_earlier_step_started`, `Test_statechart_send_to_a_key_starts_a_run_then_delivers`, `Test_controller_key_is_free_once_its_run_ends` and `Test_controller_event_for_a_run_that_ended_starts_anew_or_is_noted`, `Test_controller_direct_send_waits_behind_a_moved_send` and `Test_controller_undelivered_note_reaches_an_ended_sender`.

**R-controller-132** A send to a transient location's `{ at }` starts a new run there each time, as a send to a key no other send names would. The event's data is the run's input. A statechart is then given the event; a flow or an agent is given only the start, and the send is not noted as undelivered. The run takes a key's file only where its file has `limits: { runs }` (R-controller-124).
*Accept:* parity case 137. `Test_controller_send_to_a_transient_location_starts_a_run` and `Test_controller_send_to_a_transient_location_is_refused_by_receive`.

**C-controller-67** A run takes its key's file only-if-new after its definition has been read and its location's `receive:` takes the event, and before anything of the run is written; a file that names it already is its own. A run that loses has done nothing, and its start moves on to the run that won, which takes it as an event. A claim made after the step would have a machine act on an event that a second run also acts on. *Test:* `Test_controller_two_senders_race_for_one_key`, `Test_controller_two_copies_race_for_one_key` and `Test_controller_two_senders_stopped_after_every_write`

**C-controller-111** A message that starts a run at a key writes the key's file for that run, only-if-new and before the message is written, as its step is carried out, its client's send is routed or a moved event is rewritten; a run that has begun is left as it is. A run's next step is worked out only after its last is carried out, and a client's sends are routed in order, so a later send from the same run or client reads the file and goes to that run. Starts from different runs at the same moment can each find no file: one run keeps the key, and each other start moves on to it with a note. A file written only as the run takes its key would leave that run unknown to the sender's next step, which would start a second run. *Test:* `Test_controller_later_step_sends_to_the_run_an_earlier_step_started`

**C-controller-68** A run's last step is written, then its key's file is deleted, then the step is carried out. An event sent to a singleton's `{ at }` or to `{ at, key }` leaves the inbox only when a step of a running run used it, or when the run's last step shows it was taken. A run that cannot take it leaves it, and the controller rewrites it in place, in one write, for the run that has the key or, with none at a keyed location, the run it starts: every event sent to a key carries what would start a run. A send reads the file once and names the run in its step, so a carry-out done again goes to that run and finds the event taken. An event dropped at a run that had just ended would be lost, and a second message for it would give a gap between two writes. A client's send is written to the controller's own inbox before the client's message is deleted, and one routed again finds it there and only deletes the client's. *Test:* `Test_controller_key_stopped_after_every_write`, `Test_controller_client_send_stopped_after_every_write`, `Test_controller_event_for_a_run_that_ended_starts_anew_or_is_noted`, `Test_controller_event_in_flight_goes_to_the_run_that_has_the_key_now` and `Test_controller_singleton_restart_passes_a_send_in_flight_to_the_new_run`

**C-controller-69** A key's file naming a run that has ended, or one with no step and no start waiting, is replaced only-if-unchanged by the next run that takes the key. A file whose start is still waiting is kept. A controller can be stopped between any two writes, and a file left behind must not block its key for ever. *Test:* `Test_controller_stale_key_file_blocks_no_key` and `Test_controller_key_file_of_a_start_still_waiting_is_kept`

**C-controller-70** A run started by a send holds a copy, in its own record, of its location's file, of what that names and of the blobs the event names, made after it takes its key and before its first step. It is a root and outlives the record of its sender and a submit that changes its file. A run that is refused or loses leaves nothing in the store: a refused run, or a message too large to write, deletes the key's file written for it. *Test:* `Test_controller_keyed_root_outlives_its_sender` and `Test_controller_refused_start_leaves_no_key_file`

**C-controller-71** Events from one sender to one run arrive once each, in the order sent. Each is written one after another; one sent to a singleton's `{ at }` or to `{ at, key }` is the first event of its step, and waits while an earlier one from the same sender to the same key is on its way to another run; one sent to a run by its ID waits while an earlier one from the same sender to that location is on its way to another run. An event moved on to a run whose start is still waiting can start it, and the run begins with whichever sorts first. A run remembers the last message of each of its 64 most recent senders, a client among them, and takes as a copy one that does not sort after it. A step's later events are not acted on once an event ends the machine, and a second message overtaking a first would be taken for a copy of it. *Test:* `Test_controller_keyed_events_arrive_once_in_order`, `Test_controller_keyed_event_is_never_given_after_the_run_ends`, `Test_controller_direct_event_with_the_runs_end_is_taken_and_not_acted_on`, `Test_controller_carry_out_done_again_gives_a_key_no_event_twice`, `Test_controller_event_on_its_way_is_not_overtaken`, `Test_controller_direct_send_waits_behind_a_moved_send`, `Test_controller_event_moved_to_a_run_not_yet_begun_is_taken_first`, `Test_controller_client_sends_arrive_in_order` and `Test_controller_senders_with_names_that_begin_alike_are_apart`

**C-controller-72** A run started by a send takes nothing from its sender but how far down it is: no layer, no label, no hook and no value, and a seed of its own. The controller works these out from the location and never from an answer. A sender's layers would otherwise follow the event into a tree that is not its own, and runs that shared a seed would issue one ticket. *Test:* `Test_controller_sent_root_takes_nothing_from_its_sender` and `Test_controller_keyed_runs_of_one_sender_share_no_ticket`

**C-controller-73** A run started by a send counts one level below its sender, so a chain of sends that each start a run ends where a file's depth limit is passed. Nothing else would bound a chain, since no run in it is a child of another. *Test:* `Test_controller_chain_of_sends_ends_at_the_depth_limit`

**C-controller-74** A send to a key costs one read of its key's file, read side by side with the step's others, and one read of the location's file when it starts a run. One that starts a run writes the file as its step is carried out, side by side with the step's others, for a read of the run's step, a read of the file and a write. It lists the location's key files only where the location has `limits: { runs }`, once a step. A machine takes all the events waiting in one step, so a step sends to as many keys as there are events to send on, and a step that does not fit in a pass is never written. *Test:* `Test_controller_send_to_a_key_lists_nothing` and `Test_controller_step_sends_to_any_number_of_keys`

**C-controller-75** A step of a machine whose type cannot send to an address cannot say it does: the machine fails. A made agent's answer is that agent's word, and no agent's definition sends. *Test:* `Test_controller_answer_of_an_agent_cannot_send_to_an_address`

**C-controller-76** A machine made while running that asks to send to an address or to call fails, whatever the job above it lists and whatever its answer says of itself. It may have been written by a model, and a forged event sent to a keyed run looks like any other to that run. *Test:* `Test_controller_made_machine_sends_to_no_address` and `Test_controller_answer_of_a_made_machine_sends_to_no_address`

**C-controller-77** A step's events, its calls of a keyed run or a singleton among them, are written one after another in the order sent, after what the step's other asks write. A run takes a message that sorts before one it has heard as a copy, so an event written out of order by a controller stopped between two writes would be lost. *Test:* `Test_controller_events_of_a_step_stopped_after_every_write` and `Test_controller_answered_call_stopped_after_every_write`

## Housekeeping

**R-controller-98** The controller removes what is past keeping (finished runs, the older history of runs still running, receipts with the results of calls and their blobs, and uploads for runs that never started and for submits never taken) a little at a time as part of its passes, and a pass that has machines to advance does that first.
*Accept:* with ten thousand finished runs past keeping and messages waiting, every waiting message is handled in the pass before anything is removed, each pass ends within its time having removed some, and after enough passes all are gone. What is removed and when is as the Runs rules say (R-run-33 to R-run-41, R-run-62, R-blob-29).

**C-controller-44** How far housekeeping has got is not kept in memory: a controller started afresh for each pass still gets through all of it. On a serverless host every pass is a fresh start, and housekeeping that begins again from the first name each time never removes the last. *Test:* `Test_controller_housekeeping_gets_through_all_across_fresh_starts`

**C-controller-45** A message or a wake left for a run that has been removed is deleted. Nothing else will ever take it, and every pass would list it. *Test:* `Test_controller_message_for_removed_run_dropped`

## When things go wrong

**R-controller-100** If the store cannot be read or written nothing fails: the pass ends, and what was waiting is still waiting for the next one.
*Accept:* the store refuses every request partway through a step and then answers again: no run is marked failed, no start is refused, no sender is treated as a stranger, no receipt says refused, and the run ends as it would have.

**R-controller-101** A message too large to send, or a result too large to deliver, fails the job it belongs to with a reason, and nothing is left waiting for something that will never come.
*Accept:* a job whose input, written inline, is larger than a message may be: the machine receives `failed` with an error saying the job could not be sent because it is too large, and no runner's inbox gains anything. A child ends with an inline output too large to pass to its parent: the parent receives `failed` for that job with an error saying the result is too large. After either, the run's head no longer counts that job, and no wake for it changes anything later.

**C-controller-47** A step that could not finish because the store could not be read or written, or because its pass was ending, is not a step that failed: nothing is written for it, and it is taken again in the next pass. The two look alike from where the step is called and must be told apart there. *Test:* `Test_controller_step_that_cannot_reach_store_is_not_a_failed_step`

**C-controller-48** A job that fails before anything is sent is given to its machine as a result is: as a message in the controller's own inbox, written during the carry-out under a name the entry gives. A failure found during a carry-out and held in memory is lost when the controller stops, and the machine waits for ever. *Test:* `Test_controller_job_that_cannot_be_sent_fails_though_controller_stops`

## Interfaces

Uses:

- **Store**: reads and writes everything in its own area with the three ways of writing, lists its inbox and its wakes in order, and writes jobs and cancels into runners' inboxes.
- **Role**: is run as passes, and is told how long a pass may take; starts the process of a step of a machine made while running.
- **Identity**: asks whether a sender is trusted, reads a client's ceiling and a runner's tags and prefixes, opens messages sealed to it, signs heads, and seals jobs, cancels, receipts and the results of calls; a message it does not accept is deleted without a receipt (R-identity-47).
- **Run**: writes heads, step entries, receipts and the results of calls in the form that area gives, moves a head from running to finished, and removes what is past keeping by that area's rules.
- **Machine**: gives a type's step the definition, the state before and the events, and takes back the new state and the requests; checks a definition with the same code as the client (R-machine-17); starts children, counts depth and jobs, makes tickets and takes their answers, and runs the hooks before and after a job, as the Machines rules state (R-machine-65 to R-machine-115); gives a run its location and values, and what it read of the machines recorded at the locations its type names (R-controller-152), and carries out sends and calls to addresses (R-machine-153 to R-machine-160).
- **Blob**: copies what a child hands up into the parent's record, once and for every type (R-blob-23); copies a submit's uploads to their locations, a location's file into each run's record, and a called run's output beside the call's result (R-blob-19); reads the small blobs a step needs.
- **Permission**: puts each layer that applies into a job by name, and reads the permissions a job declares against the `approve:` lists (R-permission-42); checks `send:` against a sender's layers and the receiver's `receive:` for a send or a call, and `at:` against the client's ceiling at a submit.
- **Client**: shows runs to a job that does `ls` or `show` by that area's own code, which the client package hands the controller where both are in one binary; a controller built without it fails such a job with the reason (R-controller-161).
- **Secret**: puts into a job the values of the secrets it names and every layer allows, set nearest its run's location (R-secret-14); fails a job that names a secret that is not set (R-secret-20), and denies one that names a secret a layer does not allow; reads a run's values at its first step, and the secrets and values a submit's files use that are not set. Sets, removes and lists a client's secrets and values as the owner's are (R-secret-64).

Used by:

- **Client**: leaves submits, starts, cancels, events, answers and sets of secrets and values in the controller's inbox, with a submit's files among its uploads, and reads the receipts, heads and records the controller writes.
- **Runner**: is sent jobs and cancels; returns results and the emits a machine wants.
- **Flow, Statechart, Agent**: each supplies the step the controller runs, and relies on the controller for attempts, children, timers, tickets, limits and hooks.
- **Role**: a controller's pass is the unit that area starts and bounds.
- **UI**: reads a tree's entry and the file recorded at a location, with the controller's key, by the controller's own reader (`ReadTree`, `ReadRecorded`).
