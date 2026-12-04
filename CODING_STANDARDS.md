# Coding standards

A review applies these to a diff, with `CLAUDE.md` and, to what a reader sees, `WRITING.md`. Each is a judgement no linter makes.

## One word for one thing

- Each new or renamed exported name, ADR title, and noun in a spec or the manual is a word `GLOSSARY.md` defines or a plain English word.
- A word `GLOSSARY.md` defines keeps that meaning in a name: `Operation` in the glossary and an `Op` type elsewhere that is not a client's operation are two meanings of one word.
- A word the diff uses as a noun for a Corbie thing, and the glossary lacks, is added to the glossary in the same diff.
- A rename reaches every place the old word was a name: the code, the specs, the manual, `changes.txt` and the glossary's `_Avoid_:` line.
- A word `GLOSSARY.md` defines takes the verb its definition uses: a step is written, a job is taken, a message is written into an inbox.
