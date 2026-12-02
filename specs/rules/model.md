# Models: rules

The detailed rules behind the [Models overview](../model.md). Requirements are `R-model-nn`, constraints `C-model-nn`. A "stand-in service" is a model service built for the tests, answering as it is told to.

## Chat

**R-model-01** A script holds a conversation with a model with the `llm` plugin's `chat`, giving the conversation so far, the tools on offer and what shape of answer is wanted.
*Accept:* a script makes the call with a conversation of two messages, one tool and a shape. The stand-in service receives all three. The `llm` page of the manual lists the call, and the standard turn of an agent uses it. `Test_model_content_and_results_are_written_as_data`: data in a message's content and in a tool's result is sent to the stand-in as JSON, and a secret or a blob in either fails the call as bad input, with nothing sent. A part of role `system`, and a file that is not a blob, each fail the call as bad input, with nothing sent.

**R-model-02** The call gives back what the model said, the tools it asked for, why it stopped, and how many tokens were used.
*Accept:* the stand-in answers with a sentence and a request for one tool. The script's result holds the sentence, the tool's name and arguments, the reason the model stopped, and the tokens in, out and read from the cache. `Test_model_a_call_whose_arguments_are_not_json_fails`: for each service on the web, a call whose arguments are not JSON fails as refused, naming the tool.

**R-model-23** `chat` takes a tool's arguments and the shape of answer only as JSON Schema, and refuses any other form as bad input. A field marked `format: blob` with no `description` is described to the model as the name of a blob as it was shown.
*Accept:* a script calls `chat` with a tool whose arguments are `{ shelf: string }`: the call is refused as bad input. With the same arguments as a JSON Schema whose `cover` is marked `format: blob`, the stand-in receives `cover` described as a blob's name; with a `description` of its own, it receives that one.

**R-model-03** The model's text is emitted as it arrives, a few pieces at a time, so a watcher sees a reply being written.
*Accept:* the stand-in sends a reply in two hundred pieces over ten seconds. A watcher of the run's record sees emit entries holding the reply's text before the call has returned, the pieces put together in order are the whole reply, and the record gained far fewer than two hundred entries for them.

**R-model-24** `chat` gives `offered`, how the tools it was given differ from those the last reply of the conversation was offered: each tool added, whole, and each name removed. With `tool_changes: true`, for a service that has such a message, the request's tools are those the first reply was offered, each later change is sent as a message at the place it was made, and the request carries the header `anthropic-beta: inline-tools-2026-09-15`. Where a reply of the conversation holds no `offered`, the tools of the turn are sent in `tools`. A model of a service with no such message that writes `tool_changes:` is refused when the definition is checked.
*Accept:* `Test_model_agent_tool_changes_are_sent_as_messages`: an agent that opens two toolkits is sent the same tools at each of four turns, with the header; the second turn holds one `tool_addition` of `net_show` after the open's result, the fourth holds it at the same place and a `tool_removal` of `open` with a `tool_addition` of `payments_pay` last, and the messages before a change are sent again as they were. A run that carries the conversation on is sent the same tools and the same three changes. Without the field the second turn's `tools` hold `net_show`, with no header and no such message. `tool_changes:` on a model of the service `openai` is refused.

**R-model-05** Why the model stopped is always passed on, for every service, and a reply that ended because it ran out of room is told apart from one that was finished.
*Accept:* for each service that comes with Corbie, a reply that finished, a reply that asked for tools and a reply that ran out of room each give the script a result that says which it was. The stand-in sends the same text twice, once finished and once cut off at its length limit: the two results differ in why the model stopped, and an agent given the second tells the model and takes another turn (see Agent). `Test_model_a_reply_the_model_refused_fails`: a stop that each service gives for a refusal or its content filter fails the call as refused, and OpenAI's reply cut at its limit stops for `length`.

**C-model-01** A request for a tool whose arguments were cut off is never handed back as a request. Half of its arguments would run the tool with the wrong input. *Test:* `Test_model_cut_off_tool_request_not_passed_on`

**C-model-02** A reply that holds requests for tools counts as having stopped to ask for tools, even when the service says it simply finished. Some services that speak another's way of talking say so. *Test:* `Test_model_tool_requests_mean_stopped_for_tools`

**C-model-03** A service's running out of its whole window is passed on as running out of room. To whoever called, both mean the reply was cut short. *Test:* `Test_model_window_full_is_out_of_room`

**C-model-04** The tokens counted as input include what the service read from and wrote to its own cache, and `cached` counts those it read, for every service, 0 where a service reports none. Left out, the input is far too small, and no record shows whether the cache was read. *Test:* `Test_model_usage_counts_cached_input`

**C-model-21** Every request to Anthropic's service asks it to keep the request's start, with `cache_control` on the request's last block, and an agent's turn offered the same tools as the turn before sends that turn's tools, system text and messages unchanged but for that field, with its new messages after them. The service reads from its cache only a start it was sent before; without both, each turn pays for the whole conversation again. *Test:* `Test_model_turn_starts_with_the_turn_before`

**C-model-05** Parts of a reply that a service wants back unchanged, such as its own reasoning, are kept as they came and sent back with the next call, and are dropped when the conversation is sent to another service. A service turns away, or loses its place in, a conversation whose parts were altered, and another model cannot read them. *Test:* `Test_model_kept_parts_sent_back_unchanged`

## Decide

**R-model-21** A script puts questions to a System One model with the `llm` plugin's `decide`, giving `state`, the text or data the questions are about, and named questions in the System One format, and gets back the answers as the service wrote them, the model that answered and how many tokens were used.
*Accept:* a script makes the call with a state and three questions, one of each type. The stand-in receives them at `/v1/systemone` as they were written, with the key as a bearer token. The script's result holds each answer as the stand-in sent it, a field the plugin does not know included, the model's version and the tokens in and out.

**R-model-22** Corbie comes with the `systemone` service, at `https://api.typesafe.ai`, which `jev-…` models are of by default. `address:` sends the call to another host, and a call with no `key:` sends no `Authorization` header.
*Accept:* a call that names `jev-latest` and no service is of `systemone`, whose address is `https://api.typesafe.ai`. A call that gives a plain address on the runner's computer and no key goes there, and the request carries no `Authorization` header.

**C-model-19** An agent's model is of a service that has `chat`, and a definition whose model is of `systemone` is refused when it is checked, by the client and by the controller. A System One model writes no text and picks no tool, so no turn could be made. *Test:* `Test_model_agent_model_has_chat`

## Services

**R-model-07** Each model service is an extension that speaks one service's way of talking and says where the service usually lives.
*Accept:* a binary built with the stand-in service as an extension runs an agent that names it and gives no address; each turn goes through it, to the service's usual address, and the connection written into each turn's permissions is to that host.

**R-model-09** A service says which kinds of content it accepts beside text, such as images or documents, and which levels of effort it takes; content of a type it takes is sent to the model as it is, under the name the model knows it by; a definition that asks a service for something it does not take is refused when the definition is checked, by the client before it is sent and by the controller again.
*Accept:* a conversation holding an image goes to a stand-in that accepts images, and the image arrives, after a line of text that gives its name; sent to a stand-in that does not, the call fails as bad input, naming the kind, and nothing is sent. An agent's tool returns a picture and a table: every call from the next turn on carries the picture beside its handle, and the table only as its handle. An agent's definition asks for a level the stand-in takes: it passes its check, and the level is sent to the service with each turn. One that asks for a level the service does not list fails its check, the report naming the level and the levels the service takes. A definition that names a service the binary does not hold fails its check the same way.

**R-model-20** A model's part of a definition holds what its service's models hold: one of a service on the web an address and a size of reply, one of a program tools of its own, and either a level of effort where the service takes levels; a field its service's models do not hold is refused when the definition is checked. A model, and a tool of a program's own, may be named by any name.
*Accept:* an agent names a model of a service that is a program and gives it a size of reply: the check fails, saying the program cannot be held to one. The same model under a name the service has never used, with a tool of its own of any name, passes its check, and its turns go to that model.

**R-model-12** Corbie comes with services for Anthropic, for OpenAI in its two forms, and for a model run as a local program, each an extension kept apart from the others: a service on the web is reached with an address and a key, and one that is a program has neither an address nor need of a key.
*Accept:* in the binary as it comes, an agent naming each of the four runs a turn, the first three against stand-in servers that speak as those services do and the fourth against a stand-in program. A definition that gives the program's service an address fails its check.

**R-model-13** A self-hosted model gives its own address.
*Accept:* a definition names a service and an address. Its turns go to that address in that service's way of talking, and the connection written into each turn's permissions is to the given host and not the usual one.

**C-model-07** OpenAI's two forms are its Responses way and its Chat Completions way. In the first, nothing is kept at the service: its reasoning is asked for sealed, kept with the conversation and sent back. Some models refuse tools together with reasoning in the second way, and every agent has tools. *Test:* `Test_model_openai_two_forms`

**C-model-08** For OpenAI in both forms, an image or a document in a tool's result is sent in a message of the user's that follows the result. These services take only text in a tool's result. *Test:* `Test_model_openai_tool_result_content_follows`

**C-model-09** For OpenAI, tools are offered without the service's strict reading of the shapes of their arguments. Its strict reading refuses most shapes a tool's arguments take. *Test:* `Test_model_openai_tools_not_strict`

**C-model-10** Where a service must be told the most a reply may hold, Corbie sends a figure of its own when the definition gives none. Such a service refuses a call without it. *Test:* `Test_model_reply_size_always_sent_where_needed`

**C-model-11** Content too large for the service is refused before anything is sent. A service answers an oversized call with an error that says little, after the whole of it has been sent. *Test:* `Test_model_too_large_content_refused_before_sending`

**C-model-12** A model run as a local program is started with the program's own tools, saved sessions and settings turned off, in a fresh directory, unless the definition switches a tool of its own on by name. A tool the program runs for itself is one Corbie does not run and cannot hold to a permission, and what it saves would pass from one job to the next. *Test:* `Test_model_local_program_starts_bare`

**C-model-18** A tool of the program's own is allowed only where the whole of what it could use is allowed, in every layer: `network` for one that browses, `disk` for one that reads or writes files, `all` for a shell, a skill or one that is not known; and it is refused before the program is started. Corbie cannot check what such a tool does, so the only honest leave is leave for everything it could do. *Test:* `Test_model_programs_own_tool_needs_its_whole_group`

**C-model-20** The offered tools are given to a model run as a local program as tools of that program, each with its name, its description and the shape of its arguments, over the program's own input and output. A call of one is the model's request: at the end of the message that holds it, Corbie stops the program and gives the message's calls and text as the reply, each call under the tool's own name. The program is given leave to run none of them, and Corbie answers a call that comes to it as an error. A message that also holds the answer, a subagent's call, and a call whose input is cut off or is not an object are left to the program. A tool described only in words is called with every argument as text. *Test:* `Test_model_program_direct_call_is_the_call`

**C-model-13** Names made up for a local program's tool requests never repeat within a conversation, even when earlier parts of it have been dropped. Two requests under one name cannot be matched to their results. *Test:* `Test_model_made_up_request_names_never_repeat`

**C-model-14** A local program that does not read what it is sent, or does not end when stopped, does not hold the call. The call has a time limit like any other wait. *Test:* `Test_model_local_program_cannot_hold_the_call`

**C-model-15** A service's address that holds a user name or a password is refused, and the refusal does not repeat the address. The address is kept with the definition and shown in errors. *Test:* `Test_model_address_with_login_refused`

## Keys

**R-model-14** A model service's key is an ordinary secret, named in the agent's definition.
*Accept:* an agent's definition gives its `secret:` as `ANTHROPIC_KEY`. With that set at `/`, the stand-in server receives the value with each turn. With it set at the run's location instead, the same.

**R-model-15** When an agent's definition is submitted, the client writes into each turn's permissions exactly what the turn needs, the connection to the service and the key bound to that connection, and a turn gets nothing else from the definition's permissions.
*Accept:* the stored definition of that agent, shown by the client, gives its turn `net:` for the service's host and `secret:ANTHROPIC_KEY@net:` for the same host, and nothing else. The agent's definition allows `fs.read:/srv/**` for the whole definition: a turn script of the agent's own that reads `/srv/a` ends denied, and a tool of the same agent reads it.

**R-model-18** For a model run as a local program, what the turn needs is the start of that program, written into its turn's permissions in place of a connection, with the key bound to the program or, where the definition names none, the variable that says where the runner's user is signed in; and the group each of its own tools that is switched on needs.
*Accept:* the stored definition of an agent that names the local-program service gives its turn `exec:` for the program, `env:HOME` and `env:USERPROFILE`, which says the same on Windows, and nothing else; with a key, `exec:` and the key bound to the program; with its web search switched on, `network` as well.

**C-model-16** A call to a model service follows no redirect. The key is bound to the service's host, and an answer from anywhere else is not the service's. *Test:* `Test_model_no_redirect_followed`

**C-model-17** For a self-hosted model at a plain address, the client writes the key as bound to that host over a connection that is not encrypted, beside the connection. A key bound with `net` never goes over a plain connection, so every turn would otherwise be refused. *Test:* `Test_model_plain_address_key_bound_to_it`

## Interfaces

- **Plugins** hold `llm` as a plugin of the one shape, with its two calls, and a model service is an extension like any other.
- **Agent** makes each turn as a job that calls the model through the standard turn, and acts on why the model stopped.
- **Client** writes each turn's permissions when it fills out an agent's definition, and checks the definition against what the service says it takes.
- **Machines** have the controller check the definition again, with the same code.
- **Secrets** hold the key: a secret set at the run's location or above, bound to the service's connection and masked where it comes back (R-secret-45).
- **Permissions** apply every layer to a turn's connection and key as to any job's.
- **Runner** writes the pieces of a reply to the record a few at a time, as it does all emits (C-runner-33).
- **Runs** hold those pieces as emit entries, where a watcher reads them.
- **Blobs** supply the images and documents a conversation holds.
- **Manual** holds the `llm` page, and the pages a service's extension carries.
