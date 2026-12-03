# A config gives its parties

A command, the UI and a local run each found a config's parties themselves. The command line picked the controller a client trusts, loaded the identity and opened the store, and the UI copied those lines, the error's text included. `corbie init` made the three parties and the controller's trust of its runner and client, and `client.Local` wrote that trust again, with the client's `at:/**`. Now `identity` gives them:

| Name | What it gives |
|---|---|
| `identity.Party` | a party of a config: its identity, nil for a client with none, the controller it works with, and the address of that controller's store the config records |
| `Config.Party` | the controller's party, or the client's, with the controller it trusts; a runner works with each controller it trusts, and is refused |
| `Config.SetUp` | a controller, a runner and a client in the config, each trusting the others, on a store it sets up |
| `identity.TrustOwn` | the controller's trust of its own runner and client: the runner's with no ceiling, the client's with the ceiling and `at:/**` |

- The command line opens the store of a `Party` with `Env.Open`, which takes the one value. A runner makes a `Party` for each controller it trusts.
- The UI opens what it acts as from `Config.Party`, and keeps its own choice of which parties to open.
- `client.Local` has no config, and writes its trust with `TrustOwn`.
- The controller's own cancel and removal of a tree send through one function of the command line.

## Considered options

- The UI acting through the opened parties alone, with no commands. The UI runs Corbie's commands and shows the command.
- `enrol` and `trust` in `identity`. Each has one caller, and most of its rules are about what the command was given: `--ceiling`, `--tags`, `--at` and which of them a runner or a client takes.
- Opening the store in `identity`. Where a store is opened from (`--store`, `CORBIE_STORE`, a served directory, a store's members) is the command line's, until the store gives one way to open itself.
