# Corbie

Corbie runs machines, whose jobs run on runners, and keeps everything in one store. This file gives each word one meaning; the specs give the behaviour.

## Machines

**Machine**:
A YAML definition of type **flow**, **statechart**, **agent**, **decision** or **toolkit**. A `.yaml` file in a **tree** is a machine when it names its type, in itself or in a file it includes, and is not under a directory whose name starts with `.`.

**Definition**:
The text of a **machine** as one version of its file. A **run** keeps the definition it started with.

**Flow**:
A **machine** made of **stages**, each run once. A stage that reads another's output runs after it; stages that do not depend on each other run at the same time.

**Stage**:
One named part of a **flow**: a **job**, and when it runs.

**Statechart**:
A **machine** that is always in one **state** and moves between states when **events** arrive.

**State**:
One state of a **statechart**: the rules for the **events** it takes, and optionally **jobs** that start when it is entered and are cancelled when it is left.

**Agent**:
A **machine** whose **tools** a model picks, turn by turn, until it answers without asking for one.

**Decision**:
A **machine** that puts named questions with fixed answers to a model, and gives the probability of each answer.

**Toolkit**:
A **machine** that holds **tools** and the `instructions:` given with them, which a model opens. It answers a request to open it, which gives the instructions and its list of tools and toolkits, or to call one tool.

**Tool**:
Something a model calls: a **job** written in place with a **description** and the shape of its arguments, or a **machine**. An **agent**'s `tools:` and a **toolkit**'s list hold tools and toolkits.

**Description**:
The `description:` of a **machine** or a **tool**: what it is for.

**Job**:
The work a **stage**, a **state**, a **tool** or a **hook** asks for: a **script**, a **machine**, a **send**, or a **command** it runs.

**Script**:
A JavaScript **job**, which a **runner** executes with the **permissions** the job was given.

**Send**:
A **job** that delivers an **event** to an **address** and returns nothing.

**Command**:
One of Corbie's commands, as the command line runs it. A **job** with `command:` runs export, submit, ls or show, which the **controller** carries out as the **client** of the **run**'s **tree**.

**Hook**:
A named item of a definition's `hooks:`: a `before:` **job** that must return `{ ok: true }` before another job starts, and an `after:` job that runs when another job is done. It applies to the jobs of its **machine** and of the machines below it.

**Event**:
A named value sent to a **run**, or sent up to it by one of its **jobs**. A **statechart** acts on it by the rules of its **state**, and a **flow** gives the events its **stages**' jobs send up to later stages. An event sent to a flow's or an agent's **location** starts a new run, with its data as the input.

**Emit**:
An **event** a **script** sends to its **machine** while it runs, with `emit(name, value)`.

**Ticket**:
A random value that gives the right to answer one question of a **run**, once. Any **client** that holds it may answer.

## Trees and locations

**Tree**:
A **directory** a **client** submitted at a prefix. It belongs to that client.

**Location**:
Where a **machine** lives: its file's path under its **tree**'s prefix, without `.yaml`.

**Address**:
Where a **send** or a call goes: a **location**, and a key or a **run**'s ID to pick one run there. `/home/thermostats#kitchen` is the run with key `kitchen` at `/home/thermostats`.

**Lifetime**:
How **runs** start at a **location**: `singleton` (the submit starts the one run), `keyed` (one run per key) or `transient` (a new run for each start, the default).

## Runs

**Run**:
One execution of a **machine**, which a **client** starts, lists and shows. In the store a run is its **head** and its **record**.
_Avoid_: instance, execution

**Child**:
A **run** started by a **job** that names a **machine** by its file (`machine:`). The run whose job started it is its parent.

**Step**:
One change to a **run**, written to its **record** before the **controller** acts on it: what arrived, the state after, and the **jobs** it asks for. A flow of three **stages** takes several steps.

**Record**:
A **run**'s history, as entries each written once and never changed: its **steps**, what its **jobs** wrote while they ran, and its **blobs**.

**Blob**:
Bytes with a media type, stored encrypted in the **store** and passed by a reference that holds the key.

## Processes and the store

The **store** holds an **inbox** for each process. A process tells another something only by writing a **message** into that process's inbox.

**Store**:
The **directory** or S3 bucket every process reads and writes.

**Inbox**:
A directory of the **store** where one process's **messages** are written.

**Message**:
A file one process writes into another's **inbox**: a start, an **event**, a **job**, a job's result. It is signed by its sender and sealed to its receiver.

**Controller**:
The process that runs **machines**. It reads the starts, events and job results in its **inbox**, writes each **run**'s next **step**, and writes the jobs it asks for into a **runner**'s inbox.

**Runner**:
The process that executes **scripts**. It takes **jobs** from its **inbox** and writes each result into the **controller**'s inbox.

**Client**:
The process that submits **trees**, starts **runs** and reads what happened to them. The command line, an application using Corbie as a library and the gateway are clients.

**Card**:
One line of text that holds a process's name, its kind and its two public keys, signed by itself.

**Ceiling**:
The most a **controller** lets the runs in one **client**'s **trees** be allowed, or the most a **runner** lets one controller's **jobs** do on its **computer**.

**Permission**:
An entry of an `allow:` or a `deny:` list: one thing a **job** may or may not do.

**Secret**:
A value a **job** may use and may not read. A **script** gets it as a handle that works only at the destination it was bound to.

**Value**:
Plain text set at a **location**, as a **secret** is, which a **run** may read.

**Plugin**:
The code in the binary through which a **script** does anything outside itself.

## Words only the code uses

A page of the manual does not use these words; it says what happens instead.

**Head**:
A **run**'s small signed summary in the **store**: its status, its last **step**, its **location**, its parent and what it waits for.

**Party**:
A **controller**, a **runner** or a **client**, when what is said holds for all three.

**Pass**:
One round of a process: it reads its **inbox** and its due **wakes**, handles each, and stops. On a serverless host each call is one pass; on a **computer**, `corbie start` runs passes in a loop.

**Wake**:
Something due at a time: a timer, a timeout, a **job**'s result falling due, the next attempt at a job.

**Fact**:
Something the **controller** read from the **store** for a **step**, which the step is worked out from. A fact the step lacks is read, and the step worked out again.

**Mark**:
The file a **runner** writes only-if-new to take a **job**, so the job runs once.

**Receipt**:
The **controller**'s answer to a **client**'s **message**: that it was taken, or why it was refused.

**Operation**:
One thing a **client** does through its Go package: a start, a submit, a cancel, a send, a reply, a setting of a **secret** or a **value**, or a read of **runs**. One that sends a **message** gives the **receipt** that answers it.
_Avoid_: act

## Words for the computer

**Computer**:
A physical or virtual computer a process runs on.
_Avoid_: machine

**Directory**:
A directory of files.
_Avoid_: folder
