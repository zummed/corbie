# Definition warnings

Corbie gives no warnings about a definition. A definition is refused with its problems, or taken. A warning would add a second way to report on a definition, beside the problems.

## Why this is out of scope

The request was a warning for a statechart state whose send job has no `failed:` rule. A send job that is not delivered fails, and a failure no state takes fails the chart (R-statechart-32), as an uncaught exception ends a program. A warning for that would be a special case, and the general form, a job with no `failed:`, would fire on almost every state.

`corbie test` already catches the case:

- The check of a directory prints each send to a location with no file: `nothing in the tree is at /t/gone, named by closer.yaml states.closing.job.send.to`.
- A case that runs the job, and does not stand in for it, fails: `status is failed, want done`.

Where delivery does not matter, a send on a transition or on entering the state is noted in the record and fails nothing. Where it matters, the state has a rule for `failed`.

## Prior requests

- #147: "a warning for a send job with no failed: rule"
