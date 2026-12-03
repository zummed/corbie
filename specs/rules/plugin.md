# Plugins: rules

The detailed rules behind the [Plugins overview](../plugin.md). Requirements are `R-plugin-nn`, constraints `C-plugin-nn`. A "stand-in plugin" is one built for the tests as an extension, on the public package alone.

## Three layers

**R-plugin-01** A script can do nothing outside itself except by calling a plugin.
*Accept:* in a job whose every layer is `all`, nothing a script has apart from plugins and the libraries over them reads a file, opens a connection, starts a program or reads a variable of the runner's.

**R-plugin-02** A plugin never opens anything by itself, except that `time` reads the runner's zone files. It asks Corbie for a way to connect, a path, a program or a variable.
*Accept:* for each plugin that comes with Corbie, every call that goes outside the script is refused in a job no layer allows anything, and nothing happens outside the job: a stand-in server sees no connection, no file is made, no program starts.

**R-plugin-03** At a way out, Corbie checks the job's permissions, notes what was used, puts secrets in where they are bound to go, and hands the thing over or refuses. This is the same for every plugin and no plugin does any of it.
*Accept:* a stand-in plugin asks for a way to connect and sends a handle through it, and does nothing else. Its connection is refused when no layer allows the host, is in the job's list of what was used when it is allowed, and carries the secret only to a host the secret is bound to.

**R-plugin-04** A library written in script needs no trust: it can do only what the job is permitted.
*Accept:* a library file makes a web request to a host the job is not allowed. The job ends denied, with the refusal the same request made from the script itself gets.

**R-plugin-06** Plugins and the libraries that come with a binary share one set of names, which a script loads by bare name (see Runner, R-runner-42). Two of them under one name stop the binary as it starts.
*Accept:* a binary built with an extension whose library is called `http` stops at once when started, and says which name is taken twice.

## The ways out

**R-plugin-07** Connect gives a plugin a way to open connections, not one open connection, either plain or carrying named secrets. Each address opened through it is checked against `net` and against each secret's destination, like the first.
*Accept:* a job allows `net:a.example` and `net:c.example`. A stand-in plugin opens `a.example`, then `b.example`, then `c.example` through one way to connect: the first and third open, the second is refused, naming `net:b.example`. Asked for with a handle, the way to connect gives the secret's value only for a host the secret is bound to (R-secret-40).

**R-plugin-09** Path gives a plugin a file's real location, to read or to write, checked against `fs.read` or `fs.write`.
*Accept:* a stand-in plugin asks to read `/srv/reports/latest`, a link to `/srv/reports/2026/q3.csv`, in a job allowed `fs.read:/srv/reports/**`. It is given `/srv/reports/2026/q3.csv`. Asked to write the same file, it is refused.

**R-plugin-10** Program gives a plugin a started program, given its arguments, variables and files, checked against `exec`; the program has the variables it was given and, the runner's search path apart, no others of the runner's.
*Accept:* a stand-in plugin starts an allowed program with two arguments, one variable and one file, on a runner started with `RUNNER_ONLY` set. The program receives exactly those, and `RUNNER_ONLY` is not among its variables. Starting a program the job is not allowed is refused, and nothing starts.

**R-plugin-11** Variable gives a plugin the value of one of the runner's variables, checked against `env`.
*Accept:* a stand-in plugin asks for `HOME` in a job allowed `env:HOME` and gets the runner's value. Asked for `PATH`, it is refused.

**R-plugin-12** The job's own channel is its result, what it emits, its blobs and the machines it defines; it is checked against nothing, every job has it, and nothing leaves a job except by these ways.
*Accept:* in a job no layer allows anything, the `blobs` and `machines` plugins work, and `emit` and the script's return value reach the record and the result. The public package gives a plugin a way to connect, a path, a program, a variable, the trees the job names and the job's own channel, and no other means of reaching outside the job.

**R-plugin-14** A plugin that wraps someone else's library turns off whatever that library would find by itself: the computer's variables, files in the user's home, and its own lookups.
*Accept:* the runner has proxy variables set, and its user's home holds settings, known hosts and keys for the programs the wrapped libraries imitate. Requests through `http`, `websocket` and `llm` go straight to their hosts. `ssh` signs in with nothing but what the script gave and trusts no host the script did not name. Each name a script gives is given to Corbie's check as it was written.

**C-plugin-02** The code of a plugin that comes with Corbie uses files, connections, programs and variables only through what Corbie hands it. A check over what each one is built from fails the build when one uses the operating system's own means, builds a web client of its own, or works out for itself the connection a web address is opened over. Whether a plugin's reach is checked can then be answered without reading the plugin. *Test:* `Test_plugin_bundled_reach_only_through_ways_out`

**C-plugin-37** What the public package itself uses of the operating system's means to open a file, a connection or a program is listed, and a use that is not listed fails the build. The package is the one place every check is made, so a new way out is one a reader has looked at. *Test:* `Test_plugin_package_reach_is_listed`

**C-plugin-04** A connection opened for one destination is never used for a request to another, and none is kept from one job to the next. A connection is the outcome of one check and may be signed in. Used again, it carries a request past the check that request should have had. *Test:* `Test_plugin_connection_not_reused_across_destinations`

**C-plugin-05** A name is handed to Corbie unresolved. No library a plugin wraps looks a name up first. A lookup the library makes never passes the check, and it tells the outside the name. *Test:* `Test_plugin_wrapped_library_makes_no_lookup`

**R-plugin-63** The plugin `trees` builds a tree for a job that submits it: `trees.build(tree, { files })` takes the output of a job with `command: export`, puts `files` over the tree's, a file given as null removed, and gives `{ problems, tree }`: what is wrong with each file that has a problem, as its path and the text, or with no problem the tree written out, as a blob. It needs no permission. A first argument that is no export's output, a path outside the tree and a file to remove that the tree lacks are `bad_input`.
*Accept:* `Test_plugin_job_exports_builds_and_submits_a_tree`, and the example of the page `trees`.

**C-plugin-36** A tree a script builds is read, filled out and checked in the job's process, under the job's time and memory limits, and the runner reads no definition. What reading a tree costs then falls on that job alone. *Test:* `Test_plugin_job_exports_builds_and_submits_a_tree`

## One shape

**R-plugin-15** A call is `module.call(first, options)`: the one obvious thing first, then named options, and an option the plugin does not know is refused.
*Accept:* every call on the page of every plugin that comes with Corbie takes one first value and, where it takes more, one map of named options after it. `http.get(url, { hedaers: {} })` fails as bad input, naming `hedaers`, and no request is sent; the same holds for an unknown option on every call of every plugin that comes with Corbie.

**R-plugin-17** Calls wait for their answer.
*Accept:* `const page = http.get(input.url)` gives the answer itself, and `page.body` is there on the next line. No call takes a callback or returns something to be waited on.

**R-plugin-18** What goes into a call and comes out of it is plain data: text, numbers, lists, maps, bytes, handles to secrets, references to blobs; and bytes are one type everywhere.
*Accept:* the result of a web request, returned as the job's output, arrives in the result with every value in it intact. Bytes read from a file are given as they are to `crypto` for a hash, to `compress`, to `http` as a body, to `net` to write and to `blobs`, and each takes them; bytes that any of these hand back are the same type.

**C-plugin-33** In a text given to a script, each byte sequence that is not UTF-8 is given as U+FFFD. Given as it is, the script reads U+FFFD but hands a plugin or its result the bytes it did not read, so two texts it compares as equal hash differently, and a result holding them cannot be sent. *Test:* `Test_plugin_text_given_to_a_script_is_utf8`

**C-plugin-34** A plugin that writes a script's map out writes its keys in the order the script wrote them: `yaml.write`, the attributes of `xml.write`, the entries of `compress.archive`, and the `query:`, `form:`, `upload:` and `json:` of `http`. A format or a service that reads one entry or field before the others, as an EPUB reads `mimetype` first, cannot be written in any other order. *Test:* `Test_plugin_map_written_out_in_its_order`

**R-plugin-20** Something that stays open, such as a connection, is an object with its calls and a `close`.
*Accept:* a raw connection and a `websocket` connection each have `close`. After `close`, the other end sees the connection closed and a further call on the object fails.

**R-plugin-21** An error is one shape, with a short code from a short list: not found, refused by the other side, timed out, not permitted, bad input, and failed for anything else.
*Accept:* reading a file that is not there gives not found; a server that turns a connection away gives refused by the other side, and one that cuts an `http` answer short gives failed; a server that never answers gives timed out; a file the runner's user may not read gives not permitted; an unknown option gives bad input. Every error any plugin that comes with Corbie throws has the same fields and one of the six codes.

**C-plugin-06** Every call that waits on the outside has a time by which it gives up, a default where the script gives none, and then fails as timed out. A script has one thread, so a wait with no end holds the job to its time limit and leaves nothing to say what it was waiting for. *Test:* `Test_plugin_every_wait_has_a_deadline`

**C-plugin-07** What a script left open is closed by its plugin when the job ends, so nothing a job opens outlives the job. A script that throws never calls its `close`. *Test:* `Test_plugin_left_open_closed_at_job_end`

## What comes with Corbie

**R-plugin-25** The plugins that come with Corbie are `http`, `net`, `fs`, `exec`, `env`, `crypto`, `compress`, `html`, `xml`, `yaml`, `time`, `websocket`, `ssh`, `blobs`, `secrets`, `machines`, `llm` and `mcp`, and no others. Databases, message queues and mail are not among them.
*Accept:* the list of plugins the binary as it comes prints in its manual is exactly these eighteen.

**R-plugin-26** Each gives a script what the overview's table says, and needs the kind its page names and nothing else: `http`, `net`, `websocket` and `ssh` need `net` for the host; `fs` needs `fs.read` or `fs.write` at the path's real location, and a path with no leading `/` is in the job's scratch directory; `exec` needs `exec` for the program; `env` needs `env` for the name; `mcp` needs `net` for the host it connects to, or `exec` for the program it starts; `crypto`, `compress`, `html`, `xml`, `yaml`, `time`, `blobs`, `secrets` and `machines` need no permission.
*Accept:* for each of the first eight and `mcp`, a call with the one entry its page names passes against a stand-in (a request with a header and a body arrives at a server as written and its status, headers and body are read; a line and ten bytes go out and come back on a raw connection; a file is written, read back, listed and removed; `echo hello` gives `hello` and how it ended; `HOME` is read; a message of text and one of bytes go each way on a `websocket`; a command runs on another computer; a stand-in MCP server, over the web and as a program, lists its tools and answers a call) and the same call without the entry ends the job denied. For the other nine, in a job no layer allows anything: a hash and a keyed hash of `abc` equal the known answers, sixteen random bytes come twice and differ, a signature checks as good and as bad once a byte changes, what was encrypted decrypts to the same bytes; bytes packed and unpacked are the same, and bytes packed by the usual tool outside Corbie unpack; `html.parse("<title>T</title>").find("title").text` gives `T` and an `xml` document gives an element's text and an attribute; a `yaml` document gives its data, and data written as YAML reads back the same; a date and time of day in New York give an instant, and the instant gives them back; a blob is made from bytes, read back whole and in part, and is in the run's record; `secrets.get("K")` gives a handle; a flow is defined and a job in the parent names it and runs it. In a job allowed `fs.write:**` and denied `fs.write:locked`, writing `out/x` or `locked/x` and moving a file to `out/a.txt` fail not found and make no directory, `fs.mkdir("locked")` is refused, and `fs.mkdir("out")` makes `out`. *Test:* `Test_plugin_refused_without_permission`

**R-plugin-30** `http` gives a script uploads, redirects it follows or not, and large bodies into blobs.
*Accept:* A form with one field and one file, given as bytes and again as a blob, arrives at the server as an upload with the field, the file's name and every byte. A server answers with a redirect: told to follow, the script gets the answer at the place redirected to; told not to, it gets the redirect itself, with its status and the place it points to. An answer larger than the job's memory limit is received into a blob, the script gets the reference, and the blob holds every byte.

**R-plugin-32** A `net` connection is plain or encrypted.
*Accept:* a script opens a plain connection to one port and an encrypted one to another. On the encrypted one the server's certificate is checked against the name asked for, and a server showing a certificate for another name is turned down.

**R-plugin-41** A `websocket` connection is kept alive while the script works.
*Accept:* the server asks every second whether the client is still there, and sends three messages, while the script spends ten seconds in other calls. Afterwards the connection is open and the script reads the three messages in order.

**R-plugin-42** `ssh` has no kind of its own: what it signs in with is a secret bound to that computer.
*Accept:* against a stand-in server, a script allowed `net:build.example` and `secret:BUILD_KEY@net:build.example` runs a command and gets what it printed and how it ended. Without either entry the job ends denied, the refusal naming the missing one.

**R-plugin-55** `mcp` speaks MCP of 2026-07-28 and, to a server that does not, the earlier version the server has, and the script sees no difference.
*Accept:* over the web, and again as a program, the same script lists the same tools and gets the same result from the same call from a stand-in server of 2026-07-28 and from one of 2025-11-25.

**R-plugin-56** A call the server answers by asking for input returns the server's requests and its state, and a later call with the responses and that state carries the call on, in the same job or another.
*Accept:* a stand-in server asks for a confirmation before deleting. One job's call returns `{ requests, state }`; a second job, with a new connection, calls again with a response and the state, and gets the tool's result.

**R-plugin-60** `server.toolkit(request)` answers a request to open the server with `{ instructions, tools }`, and a request to call a tool, or to resume or cancel a call, with `{ result }`, `{ working, state }` or `{ requests, state }`. A call that a server on the web answers with a task gives `{ working, state }`, and a resume with that state carries it on, in the same job or another. The plugin waits in the job for the task of a server it started as a program.
*Accept:* against a stand-in server over the web, an open gives the server's instructions and its tools. A call to a tool that exports as a task gives `{ working, state }`; the third resume, each in a job with a new connection, gives the tool's result. A task that asks for a confirmation gives `{ requests, state }`, and a resume with the response gives the result. After a cancel, a resume fails. Started as a program, the same server's export gives its result from the one call.

**R-plugin-61** For a server that declares the Skills extension, `server.toolkit` lists each skill in an open as a toolkit, of kind `toolkit`, with the name and the description of its frontmatter. A request with `toolkit: [<skill>]` is for that skill: an open gives the text of its `SKILL.md` as the instructions and the one tool `read`, and a call of `read` gives the file at `path`, which the skill's list of files names. The plugin checks each file's SHA-256 against the digest in that list and fails where they differ. A path the list does not name, any other tool, a resume, a cancel, a skill the server does not list and a skill with no list of files are each refused as bad input.
*Accept:* `Test_plugin_server_skills_are_toolkits`: against the stand-in, the open ends with the toolkit `code-review`, the open of it gives its `SKILL.md` and `read` with the one path, `read` gives the checklist, each refusal is bad input, and a checklist that differs from its digest fails naming both digests. `Test_plugin_agent_opens_a_skill_of_an_mcp_server`: an agent's model opens the skill from the server's list and reads its checklist.

**R-plugin-57** `mcp` signs in to a server with a header the script gives, or with a client's credentials, a secret or a key, given as handles. Each address the sign-in connects to is checked like the server's.
*Accept:* a stand-in server takes a bearer token in a header. A second takes only a token from a stand-in sign-in server: given a client id and a secret bound to the sign-in server, the plugin gets a token and the call succeeds; with `net` for the sign-in server's host missing, the call is refused, naming it.

**R-plugin-59** `time.clock(ms, { zone })` gives `{ date, time }`, the date (`YYYY-MM-DD`) and time of day (`HH:MM:SS`) an instant has in the zone, for an instant in the years 0000 to 9999 there. `time.instant({ date, time }, { zone })` gives that instant in ms; `time` is `HH:MM` or `HH:MM:SS`. Both take the zone names timers take and use their rule for a time skipped or shown twice (C-statechart-08, C-statechart-15). Without a zone both are UTC. A date or time the calendar does not have, an instant outside those years, a clock with another field, an unknown zone, and `Local` are bad input.
*Accept:* the page's examples. In London, New York and Sydney, on the days the clock skips a time and shows it twice, a timer at that time and `time.instant` give the same moment. A clock given back to `time.instant` is the instant to the second. 2026-02-30, 24:00, a clock with a third field, an instant in the year 10000, an unknown zone and `Local` are each `bad_input`.

**C-plugin-09** `http` follows redirects itself, one at a time, and takes each secret's value afresh for each place it is redirected to, so a request carrying a secret is followed only to a host the secret is also bound to. The server would otherwise choose where the secret goes next. *Test:* `Test_plugin_http_secret_not_carried_to_another_host`

**C-plugin-10** `http` follows a redirect only to another web address, and twenty at most. A redirect to another kind of address asks for something no web request was allowed, and two servers can redirect to each other for ever. *Test:* `Test_plugin_http_redirect_kinds_and_limit`

**C-plugin-11** A host that has not answered an `http` request in ten seconds fails as timed out, unless the script gives another time, and the limit covers the whole of the request, the body included. A request with no limit of its own waits until the job's, and a server that sends its headers at once and its body a byte a minute would hold the job. *Test:* `Test_plugin_http_default_time_limit`

**C-plugin-13** Where a script gives `http`, `net`, `websocket` or `mcp` the certificates to trust, only those are trusted, at every place an `http` call is redirected to, the name on a certificate is still checked, and a certificate that cannot be read is refused, not passed over. A redirect that fell back to the computer's own certificates would undo the script's choice, and a call that went ahead trusting fewer certificates than were written would hide the mistake. *Test:* `Test_plugin_http_given_certificates_every_hop`

**C-plugin-17** A body on a request that only fetches (`GET`, `HEAD`) is refused. Servers and what runs in front of them drop it or turn the request away, and nothing tells the script. *Test:* `Test_plugin_http_no_body_on_fetch`

**C-plugin-18** An address that holds a user name or a password is refused, and neither the refusal nor any later error repeats the address. A login in an address shows in every error and in the record. *Test:* `Test_plugin_http_address_with_login_refused`

**C-plugin-19** `http` sends a script's headers as written, with a secret or without. A header dropped or changed out of sight gives the script an answer to a request it did not make. *Test:* `Test_plugin_http_headers_sent_as_written`

**C-plugin-20** A body that has to be held whole, to be handed to the script, has a largest size, and one past it fails with the advice to send it into a blob. A body going into a blob is passed on as it arrives, whatever its size. A job has only its own memory, and one large answer held whole takes all of it. *Test:* `Test_plugin_http_held_body_bounded`

**C-plugin-21** In an upload, a line break or a quote in a field's name or a file's name is escaped, and one in a part's type is refused. Written as given, it would start a header of its own inside the upload. *Test:* `Test_plugin_http_upload_names_escaped`

**C-plugin-22** A `net` connection is not turned from plain to encrypted while bytes that arrived in the clear are still unread. They would be taken for part of the protected conversation. *Test:* `Test_plugin_net_no_encrypting_over_unread_bytes`

**C-plugin-23** A read on a `net` connection that runs out of time ends the wait and not the connection, and loses nothing that had arrived. A script that looks in on a quiet connection must not have to open it again. *Test:* `Test_plugin_net_read_time_limit_keeps_connection`

**C-plugin-24** Removing a link with `fs` removes the link and not what it points to. Removing through a link takes away a directory nobody named. *Test:* `Test_plugin_fs_remove_link_not_target`

**C-plugin-25** Writing over a file with `fs` leaves the file's mode as it was. A file only its owner could read would otherwise become readable by everyone. *Test:* `Test_plugin_fs_write_keeps_mode`

**C-plugin-26** Removing a directory and all inside it checks `fs.write` for every entry, and removes nothing if one is refused. Removing a parent must not reach past a deny inside it. *Test:* `Test_plugin_fs_remove_checks_every_entry`

**C-plugin-32** A listing leaves out every entry a deny entry names, and lists an entry that is only not allowed. Listing a directory must not show a name inside it that a deny keeps from the job. *Test:* `Test_plugin_fs_list_leaves_out_what_is_denied`

**C-plugin-28** A program named by a path with no leading `/` is found from the job's scratch directory and never from the root of the disk. A path joined to an empty directory name becomes a path from the root, and `bin/x` then means `/bin/x`. *Test:* `Test_plugin_exec_relative_program_from_scratch`

**C-plugin-29** `ssh` checks the other computer's key against one the script gives; a call that gives none fails, except one that states outright that the key is not to be checked, and when the key shown is not the one given, the failure shows the fingerprint of the key that was shown. Trusting whatever key is shown first hands the sign-in to whoever answers, and the reader needs the fingerprint to tell a changed key from a wrong computer. *Test:* `Test_plugin_ssh_host_key_given_or_waived_outright`

**C-plugin-31** `ssh` takes a key or a password only as a handle, and refuses one given as plain text; a password is offered both as a password and as the answer to a question the server asks. A sign-in written into a script is in the record for every reader of it, and many servers take a password only the second way. *Test:* `Test_plugin_ssh_sign_in_as_handle_both_ways`

## Extensions

**R-plugin-48** An extension is a Go module compiled into the binary. It can offer any of: plugins, libraries written in script, a machine type, a model service.
*Accept:* for each of the four, a binary is built with an extension that offers that one thing, and the thing is used by the ordinary path: a script calls the plugin, a script loads the library by its bare name, a definition of the type runs, and an agent names the service.

**R-plugin-49** Every plugin that comes with Corbie is built the same way, through the same public package, and uses nothing an extension could not.
*Accept:* a check over Corbie's source finds that each plugin that comes with Corbie uses the public package and no part of Corbie outside it, but for `machine.Zone` and `machine.At`, which `time` uses. The check fails when one does.

**R-plugin-50** A binary with extensions is built with Go from Corbie's source plus the modules wanted, and each extension carries its pages of the manual.
*Accept:* a Go build that names Corbie and one extension kept in a repository of its own gives a binary; its `corbie version` lists the extension, `corbie manual` lists the extension's pages, and `corbie manual <page>` prints one.

**R-plugin-52** Runners need not all be alike: a job that calls a plugin its runner does not have fails, saying which, and tags are how such a job is sent to a runner that has it. Corbie does no matching of its own between jobs and what runners hold.
*Accept:* of two runners, the one whose binary has `pg` is enrolled with the tag `pg`. A job tagged `pg` always goes to it and runs. A job with no tag may go to either, and on the other fails with an error that names `pg`.

**R-plugin-54** An extension cannot add a kind of permission.
*Accept:* the public package gives an extension no way to name another kind, and in a binary with extensions an entry of a kind not in R-permission-01 is still refused.

## Interfaces

- **Permissions** check every way out but the job's own channel, and note what was used. Plugins make no check and add no kind.
- **Secrets** go into a way out where they are bound to go, and what a plugin hands back as text is masked on its way to the script.
- **Runner** runs the script, gives it `require`, `emit` and its scratch directory, starts and stops what a job starts, puts the exec wrapper in front of every program (C-runner-49), and fails a job that calls a plugin its binary does not have.
- **Machines** fill out, check and store a definition the `machines` plugin is given, and give the `time` plugin the zone names and the rule timers use.
- **Blobs** are made and read by the `blobs` plugin, in the job's own run's record, and are where `http` sends a large body.
- **Models** are the `llm` plugin and the model services behind it.
- **Agent** uses the bundled libraries: the standard turn and the tools for blobs.
- **Controller** sends a tagged job to a runner with that tag.
- **Store**, **Roles** and **Machines** take a kind of store, a serverless host and a machine type from an extension.
- **Client** lists a binary's extensions with `corbie version`.
- **Manual** holds each plugin's and each library's page, makes the list of plugins from what the binary holds, and runs every page's examples as tests.
