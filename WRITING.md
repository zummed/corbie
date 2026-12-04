# Writing

These rules hold for everything a reader sees: the manual, the specs, the README, what Corbie prints, and reports to the author.

## Words

- Use the precise technical word. The developer's word is the plain word: process, file, directory, S3 bucket, network connection, permission, environment variable, default, timeout, poll, encrypted, signed.
- Name the real thing: the field (`allow:`, `job:`), the command, the status (`denied`), the path.
- No metaphor and no soft verbs. Not "decides", "reaches", "touches", "meets", "holds on to", "is owed", "stands", "says so". Not "unless it says": write "by default".
- One word for one thing, the same in the specs, the code, the manual and what is printed. A word with two meanings is a fault, and so is a second word for the same thing. A word is changed everywhere or not at all.
- Each word's one meaning is in `GLOSSARY.md`. A word is added there when it is settled, before it is used.
- The manual does not use the words `GLOSSARY.md` lists under "Words only the code uses". It says what happens instead. A command's or a path's real name is used as it is.

## Sentences

- Few words. Every sentence states a fact the reader needs. If a sentence can be deleted with nothing lost, delete it. Say a thing once.
- Cut every word that carries no fact: "also", "that is", "which is", "in order to", a subject said again, a reason the reader does not need. After writing a paragraph, cut it by a third and check that no fact went.
- A paragraph is at most three sentences. Facts of the same kind go in a list, not in a paragraph.
- Choose the list by what its items are. A term and a few words about it (a field, a flag, a command, a path) is a row of two columns. Steps in order are a numbered list. Anything else is a dash list, and each item of it is a whole sentence with a subject and a verb: "When the script sends the handle to another host, Corbie refuses", never "Sent to another host: Corbie refuses". Do not set sentences in two columns.
- For example, this paragraph:

  "The bucket calls a function when a file is written to that function's inbox directory: the controller's function for the controller's inbox, and a runner's function for that runner's inbox. The function processes everything that is waiting and returns. A schedule also calls the controller's function once a minute."

  is written as:

  ```
    a file written to the controller's inbox   the controller's function
    a file written to a runner's inbox         that runner's function
    a schedule, once a minute                  the controller's function, for timers

  A function handles everything that is waiting, then exits.
  ```
- Say who does what: "The controller writes the step, then sends the job."
- Whole sentences. No slogans, no two-part titles, no comma fragments. A title is a short name.
- A row in a list is one line. A fact added to a row is a few words in that line, not another sentence.
- Never claim more than is true. Check a statement against the code, or run it.
- No diagram drawn in text: no boxes, lines or arrows made of characters. They confuse the author every time. Say the same thing as a short table or a numbered list of one-line steps, and do not let the replacement grow longer than the diagram was.

## A page of the manual

- It answers three things: what the thing is, why a reader wants it, and how to do it.
- Its first line is `Title: one sentence that says what the page is for.`
- It gives the definition first, then a real example: the real files, the real command and the output Corbie printed. Every example is run as a test.
- A mechanism is stated first, in three or four numbered one-line steps, before any example. A simple mechanism must read as simple: one example, and the detail left to the reference page. `manual/pages/hooks.txt` is the model.
- Headings are short and say what the section does. No numbered captions at the top of a page.
- Another page is named as `corbie manual <page>`. A page ends with what to read next, or with a `Reference` list of pages.
- A reader should come away with Corbie's few ideas and how they fit: a machine, its jobs, permissions, the three processes and the store, and state kept in the store. `manual/pages/corbie.txt` states them, `manual/pages/first-machine.txt` is the model for a page with an example, and `manual/pages/how-a-run-works.txt` is the model for how few words a page needs.
- Do not add a page or a figure to fill a gap without asking the author. The aim is fewer and shorter pages.
