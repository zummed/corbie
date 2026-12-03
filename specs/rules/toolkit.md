# Toolkit

The detailed rules behind the [Toolkit overview](../toolkit.md). Area code: `toolkit`. What a toolkit shares with every machine type (values, jobs and their names, events, children, hooks, locations, limits) is under Machines and is not repeated here.

## The definition

**R-toolkit-01** A toolkit's definition has a `description:`, and either `tools:`, with `instructions:` if it gives any, or one `job:`. A toolkit with both, with neither, with no description or with `lifetime: singleton` is refused when the definition is checked. A tool written in place has a `description:`, `args:` and a `job:`, and a job that reads an argument its `args:` does not name is refused.
*Accept:* `Test_toolkit_definition_is_checked`: each of these is refused, and the refusal names its place.

## Requests

**R-toolkit-02** A run of a toolkit reads `request:` in its input. Its `do:` is `open`, `call`, `resume` or `cancel`; a request holds `do`, `toolkit`, `tool`, `args`, `state`, `responses` and `said` and no other field; every request but an open names its `tool`; a resume and a cancel give `state`; `said` is a text, and an open has none. A request of any other form fails the run with an error that names the field, and no job starts.
*Accept:* `Test_toolkit_refuses_a_request_it_cannot_read`: a run with no request, with `do: list`, with a field `at`, a call with no tool, a resume with no state, a call whose `said` is a number and an open with `said` each end failed with no job asked for.

**R-toolkit-03** A toolkit with `tools:` answers an open with `{ instructions, tools }`: its `instructions:` filled from the input, and `{ kind: tool, name, description, args }` for each tool, in the order of their names, `args` in full form.
*Accept:* parity case 153: the open gives the instructions with the shelf filled in, and the tool `add_note` with the full shape of its arguments.

**R-toolkit-04** A toolkit with `tools:` answers a call, a resume and a cancel by checking `args` against the tool's `args:`, then starting the tool's job, which reads `input` and `args`, and the request as `input.request`. The run ends with `{ result }`, the job's output, or fails as the job did; a job whose output is `{ working, state }` or `{ requests, state }` ends a call or a resume with that answer. A tool the toolkit does not have, arguments that do not fit and a request with `toolkit:` each fail the run before any job starts.
*Accept:* parity case 153: the call's result is the job's output, made from the input's shelf and the argument's text. Parity case 157: an argument of the wrong type, a tool the toolkit does not have and a resume with no arguments each fail, and no script is asked for. Parity case 159: the call ends with the `{ working, state }` its job gave.

**R-toolkit-05** A toolkit with `job:` starts that job for every request, with the toolkit's input or the `input:` the job writes, and the job's output is the answer. An answer to an open is `{ instructions, tools }`; to a call or a resume, `{ result }`, `{ working, state }` or `{ requests, state }`; to a cancel, `{ result }`. An answer of any other form fails the run.
*Accept:* parity case 154: the open, a call that gives a result and a call that gives `{ working, state }` each end with the job's answer, and an answer of `{ result, at }` fails the run.

**R-toolkit-06** The job a toolkit starts for a call, a resume or a cancel carries `job.tool`, `{ toolkit, name, args }`: the toolkit's name, the request's tool and its arguments, with `said` where the request gives it. The hooks that run for the job read it.
*Accept:* parity case 156: the toolkit's hook, whose `when:` reads `job.tool.name`, is given `{ toolkit: notes, name: add_note, args: { text: milk }, said: we are out }` for a request with that `said`, and the caller's hook does not run for the tool's job.

**R-toolkit-07** A resume whose job answers `{ working, state }` sets a timer for `working.wait` seconds, 5 by default and 1 at the least, and at the timer starts the job again with that state as the request's. It ends with the first answer that is not `working`, or with `{ working, state }` where the wait would end after `limits: { resume: }`, ten minutes by default. A call ends with `working` at once.
*Accept:* parity case 159: a resume of work that ends at the third ask starts the job twice and ends with the result, and the same resume of a toolkit with `limits: { resume: 1s }` starts it once and ends working.

**R-toolkit-08** A toolkit with `files:` has the tool `read`, which takes `path`, one of the files as written from the toolkit's directory, and gives that file's text. Its job is a script of Corbie's own, which holds the files' text and is allowed nothing. A tool the definition writes under the name `read` is refused.
*Accept:* `Test_toolkit_agent_opens_a_skill_written_as_a_toolkit`: a toolkit whose instructions include `SKILL.md` and whose `files:` name a checklist is opened with the text of `SKILL.md`, offers `read` with its three paths, gives the text of the checklist, of a script that throws and of a YAML file, and refuses the path `SKILL.md` as arguments that do not fit; a toolkit with `files:` and a tool `read` is refused.

**R-toolkit-09** A tool written `machine:` or `call:` names a machine by its file, or by its location in the toolkit's tree, and has no `description:`, `args:` or `job:`. Its description is the machine's, and its arguments are the machine's `input:` without the names the tool's `input:` fixes, and no other name. A call starts the machine with the arguments and the fixed input over them, which reads the toolkit's input; the job carries the tool's `approve:` and `meta:`, and `send:` for a location. A machine that is a toolkit, a location written from `/`, and what R-agent-65 and R-agent-66 refuse of an agent's tool that names a machine in the same tree are refused when the definition is read.
*Accept:* parity case 160: the open gives each tool the description and the arguments of its machine without the project it fixes, each call runs its machine with the project filled from the toolkit's input, a call that gives the project fails, and the toolkit's hook reads the marked tool's `meta` and `job.tool`. Parity case 161: an agent's model is offered the same, and the agent's hook asks where the tool's `meta` says. `Test_toolkit_tool_that_names_a_machine_is_checked`: each refusal names its place.

**C-toolkit-01** An item of `tools` in a job's answer to an open keeps its kind, its name, its description and, for kind `tool`, the shape of its arguments, and nothing else. An item that kept a field of its writer's could name a location or a job for a reader of the list to run. *Test:* `Test_toolkit_tool_keeps_only_its_four_fields`

**C-toolkit-02** No step compiles the shape of a tool's arguments that a toolkit's job gives: the toolkit keeps it as data, and an agent offers it to its model as data. A shape from outside the definition could cost a step more than it may take, and a step is taken in the controller's process. *Test:* `Test_toolkit_shape_from_a_job_is_not_compiled`

## Interfaces

Uses:

- **Machines.** Values and expressions, jobs, events, hooks, locations, `receive:` and limits. A toolkit adds `args` to what an expression in a tool's job reads.
- **Controller.** Takes a toolkit's step, starts its job, and runs the hooks before and after it.
- **Plugins.** `server.toolkit` of `mcp` answers a request for an MCP server (R-plugin-60).

Used by:

- **Machines.** A toolkit is one of the five types, and supplies the shape of its definitions, the filling-out of its short forms, its check, its step and its manual page.
- **Flow, Statechart.** Either runs a toolkit as a job, by its file or by its location.
- **Agent.** An agent opens a toolkit in its `tools:` and calls its tools for the model (R-agent-59).
