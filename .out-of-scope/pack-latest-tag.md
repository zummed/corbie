# corbie add --latest

`corbie add` has no flag that fetches the newest tag of a pack's repository.

## Why this is out of scope

A pack named with no ref already follows the repository's default branch, so a second way to ask for "newest" is not needed. Finding the newest tag means listing the repository's tags and sorting them as versions, and a tag is not a version on every host. The newest packs may also need a newer Corbie than the one installed, and a flag that fetched them without a word would hide that.

A pack added at a tag stays at it. To move it, name it at the new tag, as `corbie add github.com/zummed/corbie-packs/bot@v0.10.0`: a pack named with no `--set` keeps the words its `.pack` records (#145).

## Prior requests

- #138, item 7: "A corbie add --latest would help."
