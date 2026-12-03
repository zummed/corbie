# A rule's test is spelled for it

A constraint names its test, spelled `Test_<area>_<words>`, and a check finds a named test that no test file has. Nothing held the other way: 215 tests were spelled `Test_<area>_<words>` and no rule named them, so the spelling did not say whether a rule stands behind a test. Now:

- A test is spelled `Test_<area>_<words>`, or `Test_ui_<area>_<words>`, exactly when a rule names it.
- Any other test has Go's usual name, `TestWords`, or in JavaScript a name without `Test_`.
- `cmd/corbie/specs_test.go` checks both ways.

## Considered options

- Each test a rule. A rule earns its place by what a definition, a script or a client relies on; many tests check an edge or a wording that the overview and the tests leave to themselves.
- The spelling free for any test. Then a reader cannot tell from a test's name that removing it breaks a rule.
