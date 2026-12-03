# Parity cases

Each directory of `machines/` is a case: a machine, alone or with machines inside it, and how its run should end. `parity_test.go` runs every case as `corbie test` runs a test file, with every role in one process and the store in memory.

    mise exec -- go test ./parity/
    mise exec -- go test ./parity/ -v -run 'TestParity/36'
    corbie test parity/machines/36-chart-chart-entry-and-exit-sends-to-own-child/root.test.yaml

There are 174 cases. Cases 36 and 92 are written a second way, in a directory inside the case, so the test has 176 runs.

## What is in a case

| File | What it is |
|---|---|
| `root.yaml` | the machine whose run is checked; other `.yaml` files are the machines it runs |
| `*.js` | the scripts |
| `root.test.yaml` | the test file, with one case: the run's input, what a client does while it runs, and how it should end; its comment names the rule the case checks |
| `.<name>/` | a directory inside the case that is a second way, or that a step submits; its name starts with `.`, so its files have no location in the case's tree |

Each test file writes `in: .` and `at: /case`, so the case's directory is the tree at `/case` and `root.yaml` is at `/case/root`. `corbie manual tests` gives every field of a test file.

The agent cases call no model. An agent's turn is stood in for with `jobs: { turn: { replies: … } }`, or, where a case reads what the model was shown, by a `turn:` script in the case that gives the next reply from a fixed list.

A secret a case sets is read from the environment variable `CORBIE_PARITY_TOKEN`, which `parity_test.go` sets.
