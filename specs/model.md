# Models

An agent's turns are calls to a model, made through the `llm` plugin. This area is that plugin and the model services behind it. The plugin has three calls:

```
  chat     holds a conversation with a model
  decide   puts questions with fixed answers to a System One model
  takes    says whether a service accepts a blob as content
```

## Chat

A script calls a model with one call: it gives the model's name, the conversation so far, the tools on offer and what shape of answer is wanted, and gets back what the model said, the tools it asked for, why it stopped, and how many tokens were used.

- The conversation is a list of parts of role `user`, `assistant` or `tool`, and a part of any other role fails the call before anything is sent.
- A message's content and a tool's result are text, or data the plugin writes as JSON.
- A tool's arguments and the shape of answer are each a JSON Schema, and the plugin takes no other form.
- A field marked `format: blob` with no `description` is described to the model as the name of a blob as it was shown.
- A service that has a way of its own to hold an answer to a shape is given the shape that way. Any other is told it in the system text, and its text is given as the model wrote it, unchecked.
- The model's text is emitted as it arrives, a few pieces at a time, so a watcher sees a reply being written.

Why the model stopped is always passed on. A reply that ended because it ran out of room is told apart from one that was finished. A reply the model refused to give, and a tool call whose arguments are not a JSON object, fail the call.

The tokens used are given as `usage`, with three counts:

```
  input    the whole of the input
  output   the reply
  cached   how many of input the service read from its cache; 0 from a service that reports none
```

A service keeps the start of a request it was sent in the last five minutes, and charges less to read it again. Corbie asks Anthropic's service to keep it with every request, with `cache_control` on the request's last block, and an agent's turn sends the tools, system text and messages of the turn before unchanged. When the tools offered change, as when a toolkit is opened, none of the request is read from the cache.

Anthropic's service takes a change of tools as a message of the conversation, which keeps the cache. A model with `tool_changes: true` uses it:

1. Each reply holds `offered`: the tools its call was given that the reply before was not, each whole, and the names of those it no longer has. `chat` gives it, and the turn's script keeps it in the assistant part.
2. The request's `tools` are those the first reply was offered, at every turn.
3. Each later change is sent as a message of role `system`, before the reply whose turn first had it, with a `tool_removal` for each name and a `tool_addition` holding each definition.
4. The change of the turn being made is the last message.

- The request carries the header `anthropic-beta: inline-tools-2026-09-15`.
- Only a model that takes it accepts the request: Opus 4.8 and later, Sonnet 5.5, Haiku 5.5 and the Fable and Mythos models, at Anthropic's own API. Any other fails the turn with the service's refusal. So it is a field a definition writes, and no default.
- A conversation in which a reply holds no `offered`, as one a turn script of the definition's own wrote, is sent with the tools of the turn in `tools`, as without the field.
- A tool whose definition differs from the one last offered under its name is added again, which replaces it from there. A definition that changes between two runs of one conversation loses the cache once, from that message.
- A service with no such message refuses `tool_changes:` when the definition is checked.

## Decide

A System One model writes no text. It is given the text or data the questions are about, sent as `state`, and named questions, and answers every question at once with probabilities. A question has a type, its instructions, and for two of the types its criteria.

```
  noul     whether a statement is true: the probability that it is
  choice   one of the options in its criteria, with a probability for each
  score    a level of the ordered scale in its criteria, with a probability for each level
```

The questions are written in the System One format, which TypeSafe's Jev set. The answers come back as the service wrote them, with the model that answered and the tokens used. Corbie does not read the questions or the answers: what the service's documentation says they hold is what a script writes and reads.

```
const r = llm.decide("Checkout has been failing for every customer for the last hour.", {
  model: "jev-latest", key: secrets.get("TYPESAFE_KEY"),
  questions: { urgent: { type: "noul", instructions: "The customer cannot use the product." } },
})
r.answers.urgent.noul      0.99
r.model                    jev-1.13.0
```

An answer's `confidence` is how concentrated its probabilities are, not how likely it is right, so a condition reads a probability. The model that answered is a version, since `jev-latest` names a different version after each release.

The `systemone` service is at `https://api.typesafe.ai`, and a `jev-…` model is of it by default. `address:` sends the call to another host, such as a model served on the runner's computer, and a call with no `key:` sends no key.

An agent's model is of a service that has `chat`, and a decision's of one that has `decide` (see [Agent](agent.md#decisions)). A definition that names a model of the other kind is refused when it is checked.

## Services

Each model service is an extension, kept apart from the rest and from each other. It lists the kinds of content it accepts beside text, such as images or documents, and the levels of effort it takes; a definition that asks it for anything else is refused when the definition is checked. A model, and a tool of a program's own, may be named by any name.

A model's part of a definition holds what its service's models hold, and nothing else. One of a service on the web has an address and may be held to a size of reply; one of a program has neither, and has tools of its own. A field its service's models do not hold is refused when the definition is checked.

There are two kinds. A service **on the web** speaks one service's way of talking, and is called with two things: an address and a key. The address is the service's scheme, host and port, and the plugin adds the path; an address that starts `http://` sends the key over a connection that is not encrypted.

Corbie comes with four ways of talking: Anthropic's, OpenAI's two, and the System One format. Each knows where its service usually lives, so a definition that names a `claude-…` or `gpt-…` model need say nothing more. A model anywhere else that speaks one of these ways, self-hosted or offered by a cloud, is named by the way it speaks and its own address.

```
model: { name: claude-sonnet-5-5, secret: ANTHROPIC_KEY }
model: { name: my-model, service: openai-chat, address: https://models.example, secret: MODELS_KEY }
model: { name: sonnet, service: claude-code }
```

A service that is **a program** starts that program on the runner's computer and has it write one reply; Corbie comes with one, for Claude Code. It has no address, it cannot be held to a size of reply, and its key is optional: without one, the program is signed in as the runner's user is. Its key is a key of the API, or a subscription's token (`claude setup-token` prints one), so a runner with nobody signed in on it can still use a subscription.

## Content beside text

A conversation may carry images and documents. One of a type the service takes is sent to the model as it is, under the name the model knows it by; one too large for the service, of a type it does not take, or that is not a blob, is refused before anything is sent.

## A program's own tools

A model run as a program is started bare: its own tools, saved sessions and whatever its user has set up for it are turned off, in a fresh directory, so the only tools the model has are the ones Corbie runs and checks.

A definition may switch some of the program's own tools on by name, such as its web search. Corbie does not run such a tool and cannot hold it to a scope, so one is allowed only where the whole of what it could use is allowed, in every layer: a tool that browses needs `network`, one that reads or writes files needs `disk`, and a shell, a skill or anything else needs `all`. Each use is noted in the record, though nothing about it was checked.

```
model: { name: sonnet, service: claude-code, own: [WebSearch, WebFetch] }      needs network
model: { name: sonnet, service: claude-code, own: [Skill] }                    needs all
```

The tools Corbie offers are given to the program as tools, each with its name, its description and the shape of its arguments, so the model asks for one as it asks for any tool, with each argument in its own type. Corbie gives them over the program's own input and output: it opens no connection and starts no second program.

The program runs none of them:

1. The model's message asks for one or more offered tools.
2. At the end of that message, Corbie stops the program.
3. Corbie runs the tools, each checked as any job is, and the next turn starts the program again with their results.

The program names an offered tool `mcp__corbie__<name>`, and Corbie records the call under the tool's own name. A message that also holds the answer is left to the program, and so is a call by a subagent of the program's own or one whose input is not an object. The program refuses such a call, since Corbie gives it leave for none.

## Keys

A model service's key is an ordinary secret. When an agent's definition is submitted, the client writes into each turn's permissions exactly what the turn needs, and nothing else from the definition's permissions:

- For a service on the web, the client writes the connection to the service, and the key bound to that connection.
- For a model run as a program, the client writes the start of that program in place of a connection, with the key bound to the program or, where there is none, the variable that says where the runner's user is signed in.
- For each of the program's own tools that is switched on, the client writes the group it needs.
