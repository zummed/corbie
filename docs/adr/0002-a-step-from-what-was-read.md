# A step is worked out from what was read

The controller worked out a step while it read the store, and in two places wrote it: the copy of a location's file into a new run's record, and the tried note of a machine made by a process. A read that failed set a field, `b.err`, that every later part of the step had to test. Now a step is worked out in three parts, the last two repeated until nothing is missing:

1. `advance` reads what every step of the run needs: its definition, or, for a first step, the start's location file.
2. `build` works the step out from those facts, with no store, no `context.Context` and no pass. A fact it lacks it adds to a list of needs, and its step is then thrown away.
3. `advance` reads the needs side by side, adds them to the facts, and works the step out again.

- A fact is read once in a pass, so each attempt adds at least one, and the loop ends. Past a few attempts it is a fault in the controller, and the pass reports it.
- `build`'s error is the run's data at fault, never the store; a store that fails ends the pass in `advance`, as before.
- The answer of a machine made by a process is a fact, read for the step's input. `advance` writes the tried note, then runs the process, so the process runs once however many times the step is worked out.
- `build` names the copy of a location's file in the run's record; `advance` makes it before it takes the key, then writes the step. A file gone meanwhile is a fact, and the step is worked out again.
- `delivery.Decide` reads no store, and each attempt answers from the same facts with a fresh count of the runs it starts.

## Considered options

- Stages, each listing what it reads before it runs. Each list repeats the logic it lists for, and a hook's job is filled by two pieces of code that must agree.
- A reader `build` calls mid-step. The made machine's answer and the copy still need a second attempt, so there would be two ways a step gets what it lacks.
- Leaving a missing fact to the next pass. The made machine's answer would have to be kept between passes, in memory or in the store.

## Consequences

- A step that sends or starts a job is evaluated more than once in a pass: its machine's step runs again on the same input, which costs less than a millisecond.
- An attempt carries on past a missing fact, so it can ask for one the final step does not use. A store fault reading it ends the pass, as any other does.
- The tests of a step's rules give `build` facts written by hand, and need no store.
