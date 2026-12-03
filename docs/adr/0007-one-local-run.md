# One local run

`corbie test <file>` and a test case each ran a definition in this process. Each made its own `client.Local` with the ceilings that allow everything, and each had its own rule for when nothing can move a run: `corbie test` went on while a run waited on a ticket, which nothing in its process answered, and a test case stopped. `corbie test`'s choice of the other runs to print, and the lines that say why its runs stopped, were in the command line; a test case wrote the same lines again. Now `client` gives them:

| Name | What it gives |
|---|---|
| `NewTest` | a `Local` whose ceilings allow everything and whose controller sends a job to any runner |
| `Local.Idle` | the one rule: nothing but a message can move any run, a ticket's answer included |
| `Local.Stopped` | what `corbie test` prints once its runs stop: the other runs worth printing, a line for each send not delivered and each ticket a run waits on, and whether a send went to another location of the tree |

- `corbie test` waits through `WhileMoving`, and a test case through its own steps; both stop at `Local.Idle`.
- Each says in its own words that a file run alone gives the directory of its tree: `--in` for `corbie test`, `in:` for a test file.
- At a terminal, and without `--json`, `corbie test` asks for a ticket's answer once `Local.Idle` holds and a run waits on a ticket, one ticket at a time, and then waits again. `Local.Unanswered` gives the tickets.

## Considered options

- One function that runs a definition from its start to its stop. A test case sends, answers and moves the clock between its start and its stop, so it would use only the stop.
- A rule that goes on while a run waits on a ticket, as `Local.Still` did. Without a terminal nothing in a test's process answers a ticket, so the run would wait until the person stops it; at a terminal the person answers it once the runs are idle.
