# Corbie

Corbie runs machines (flows, statecharts, toolkits, and the two that call an AI model: agents and decisions) whose work is done by JavaScript jobs on runners. Every party reads and writes one store directly, and nothing important is held in memory.

It is one Go module, its packages grouped by area of the design, and the binary in `cmd/corbie`. The UI, `corbie ui`, is the packages under `ui/`.

## Where to start

- `specs/README.md`: the whole system in a page, and the map of areas.
- `GLOSSARY.md`: the one meaning of each word, in the specs, the code, the manual and what is printed.
- `specs/<area>.md`: the overview of an area, in prose. These are the authority, and what the author reads.
- `specs/rules/<area>.md`: the requirements (`R-…`) and constraints (`C-…`) behind an overview. Code is built and tested against these.
- `specs/ui/`: the UI's overviews and rules, laid out the same way. Its code is `ui/<area>`.
- `parity/machines/`: machines alone and inside one another, as cases, each with how its run should end. A rule names the case that is its check.

## What the code is for

In this order:

1. Simple. Drop anything that can be dropped.
2. One path to do each thing. Flag anything that adds a second.
3. Obvious logic. Prefer the plain way to the clever one.
4. Simple error handling. An error is returned up, wrapped at most once with what failed, and one outermost place per step, job or command reports everything that went wrong together.
5. Data flowing through functions, where that is sensible: the controller works out a step from what it read, and writes only after.

And these hold everywhere:

- The core holds only generic mechanisms. Models are not special: a model call is a plugin and its key is a secret.
- Nothing important lives in memory. Everything is in the store, and any process can stop at any moment.
- Security rests on a few rules that can be said in a sentence. Do not add a check where there is no real boundary, and do not add fiddly mechanism for a special case. What Corbie does not defend against is said plainly in `specs/permission.md`.
- If a normal person would need a special config, package or key to set something up, the design is wrong.
- The simple case is the default and needs no setting. Each further feature is optional, is added to the simple case without changing it, and is documented after it. A process prints what it is set up to do when it starts, and a refusal says why, so that a person sets it up and finds a fault without reading the code.
- Corbie's ideals come before any one application's convenience.

## Working on the specs

- An overview describes how things are now. No history, no "previously", no alternatives. Something removed is simply gone.
- A rule earns its place. It states a behaviour that a definition, a script or a client relies on, or it guards a secret, a record or the owner's computer, or it settles that there is one way. Wording, layout, small edges and what another rule already says are left to the overview and the tests. A change that adds rules cuts those it makes redundant.
- A requirement says nothing its overview does not. A constraint may state an implementation fact, with its reason and its test. If a behaviour is needed and no overview gives it, the overview changes first, and only after the author agrees.
- A behaviour change updates its overview and its rules in the same commit as the code.
- A rule keeps its number. An area's rules take its name as their prefix, a UI area's take `ui-` and its name, and a cut rule's number disappears.
- A change that a user's definitions, scripts, commands, calls to the gateway or Go programs must follow is added to `manual/pages/changes.txt` in the same commit, under the release it comes after. An entry only a Go program must follow goes last, under `For a Go program:`.
- The author thinks visually. Worked examples and concrete runs help more than abstract description. Write as `WRITING.md` says.

## Writing

Before writing anything a reader sees, read `WRITING.md` and write as it says: a spec, a page of the manual, the README, text Corbie prints, a report to the author.

Each word's one meaning is in `GLOSSARY.md`, loaded here.

@GLOSSARY.md

## Working on the code

- Run Go through mise, which pins the version: `mise exec -- go …`. `mise run check` vets, lints and tests.
- In a new clone, run `mise run hooks`: git then runs `mise run lint` before a commit and `mise run check` before a push.
- `mise run lint` runs golangci-lint, pinned in `mise.toml`, with `errcheck`, `errorlint`, `forbidigo`, `staticcheck` and `gofmt` as `.golangci.yml` sets; a finding fails `check`. `mise run fmt` formats.
- Pure Go, no cgo. Tests need no network, no container, no key and no model. The tests of what a page of the UI draws run in Chrome or Chromium, which they find by its usual name or at `$CHROME`.
- What a browser is given is embedded in the binary, Solid included. No npm, no bundler and no build step. `mise run solid` replaces Solid's files with a release's, and is the one task that needs npm.
- `mise run build-noui` builds the binary without the UI.
- A package belongs to one area: the area's own package, or one under it (`machine/flow`, `controller/delivery`). An area may have several packages, and no package serves two areas.
- What a package does not offer outside its area is under its `internal/`. A core package imports no `client`, `cmd` or `ui` package.
- A package is given what it needs as arguments, not through a package variable another package sets.
- A registry is allowed: a package adds itself with the registry's `Register` from its `init()`.
- A process that runs JavaScript keeps time in UTC: goja's `Date` reads `time.Local`, which `machine` sets.
- A package is tested through its exported names. A pure function it does not export, such as the controller's working out of a step, may be tested beside it, in the package.
- Each constraint names its test, `Test_<area>_<words>`, or `Test_ui_<area>_<words>` for the UI. Write the test under that name. Any other test has Go's usual name, `TestWords`, and `cmd/corbie/specs_test.go` checks both. A rule names its parity case.
- No references to the specs in code comments. A constraint links to its test by name; a requirement links to its code by the commit message.
- Match what is there: the same words the specs use for the same things.
- Errors: check every error; return it or handle it, never both; wrap it at most once, with what failed (`fmt.Errorf("read %s: %w", name, err)`); test it with `errors.Is` or `errors.As`, never `==` or its text; panic for no error a caller can expect. Nothing retries but where a spec says so.
- Until version 1, nothing is kept backwards compatible: a schema or a file's shape is changed in place, with no migration and no reading of older files. A store made by an older Corbie is made again.

## Agent skills

### Issue tracker

Issues live in this repository's GitHub Issues. See `docs/agents/issue-tracker.md`.

### Triage labels

The five default labels: `needs-triage`, `needs-info`, `ready-for-agent`, `ready-for-human`, `wontfix`. See `docs/agents/triage-labels.md`.

### Domain docs

Single-context: one `GLOSSARY.md` at the root. ADRs go in `docs/adr/` at the root, which the first ADR makes. See `docs/agents/domain.md`.

## Commits

- The message starts with the area, and names the rule when one applies: `store: listing reads to the end (C-store-02)`.
- Refactors and tooling need only the area.
- Never push straight to `main`: push a branch.
- CI runs on a push to `main` and on a pull request, not on a branch. After a push to `main`, read the `ci` check of the commit: `gh api repos/zummed/corbie/commits/<sha>/check-runs`.
