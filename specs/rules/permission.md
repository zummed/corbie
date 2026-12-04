# Permissions: rules

The detailed rules behind the [Permissions overview](../permission.md). Requirements are `R-permission-nn`, constraints `C-permission-nn`.

## Writing one

**R-permission-01** A permission is written `kind:scope`, and the kinds are `fs.read`, `fs.write`, `net`, `exec`, `env`, `secret`, `send`, `at` and `runs` and no others. An entry of any other kind is refused where it is written, and so is an `at:` or a `runs:` entry in a runner's ceiling.
*Accept:* a definition with `allow: [ssh:build.example]` fails its check, and the report names the entry; setting a ceiling to the same entry is refused by the command. `at:/home` passes in a definition's lists, in a start's list and in a client's ceiling, and is refused in a runner's ceiling; `at:home` is refused everywhere (`Test_permission_where_locations_are_written`, `Test_permission_only_a_clients_ceiling_takes_at`).

**R-permission-02** Each kind allows what the overview's table says and takes the scope it gives: `fs.read` reading files at a path, `fs.write` writing files at a path, `net` connecting to a host, with a port if it matters and every port if none, `exec` starting a program by its name or its path, `env` reading a variable of the runner's by name, `send` sending to or calling a location, `at` submitting a tree at a prefix and setting secrets and values at or under it (R-secret-64).
*Accept:* a job allowed only `fs.read:/srv/reports/**` reads `/srv/reports/q3.csv`, is refused `/srv/other/a`, and is refused writing `/srv/reports/q3.csv`. One allowed only `fs.write:/srv/out/**` writes `/srv/out/a.md` and is refused reading it. One allowed only `net:api.github.com:443` connects to that host on port 443 and is refused port 8443 and `example.com`; one allowed `net:api.github.com` connects on ports 22, 443 and 8443. One allowed only `exec:git` starts `git` and is refused `curl`; one allowed only `exec:/opt/tools/deploy` starts that file and is refused `/opt/tools/other`. One allowed only `env:HOME` reads `HOME` and is refused `PATH`. A run allowed only `send:/work/services/lookup` calls that location and is refused a send to `/work/services/other`. A client whose ceiling holds `at:/home` submits a tree at `/home` and is refused one at `/work`.

**R-permission-09** A scope is a path, a host, a name or a location, and each of the four is matched the same way wherever it appears.
*Accept:* for the path `/srv/*/log`, the host `*.example.com` and the name `APP_*`, the values matched are the same whether the scope is written in a definition's allow list, in a deny list, in a start's list, in either ceiling, or after the `@` of a secret's entry. In a tree at `/home`, `thermostats/*` matches the same locations in a `send:` entry and in a `receive:` entry, and so does `/home/thermostats/*` in a client's ceiling.

**R-permission-10** Any scope may use `*` for a part. A `*` matches any run of characters inside one part and never crosses into the next: a part of a path lies between two `/`, a part of a host between two `.`, and a name is one part. A location's parts lie between two `/`, as a path's do. In a path and a location, `**` matches any number of parts. A host of `*` alone matches every host, name or address.
*Accept:* `fs.read:/srv/*/log` passes `/srv/a/log` and refuses `/srv/a/b/log`; `fs.read:/srv/**` passes both; `send:/home/thermostats/*` passes `/home/thermostats/kitchen` and refuses `/home/thermostats/a/b`; `send:/work/**` passes `/work/a/b`; `at:/home` passes `/home` and refuses `/home2` and `/home/a`; `net:*.example.com` passes `api.example.com` and refuses `example.com` and `a.b.example.com`; `net:*` passes `a.b.example.com` and `10.0.0.5`; `net:10.*.*.*` passes `10.0.0.5` and refuses `10.0.0.5.example.com`, and `net:10.*.*.6` refuses `10.0.0.5`; `env:AWS_*` passes `AWS_REGION`.

**R-permission-11** A path is checked where it really points, after links are followed.
*Accept:* `/srv/reports/latest` is a link to `/etc/passwd`. A job allowed `fs.read:/srv/reports/**` is refused when it reads `/srv/reports/latest`, and the refusal names `/etc/passwd`. A job allowed `fs.read:/etc/passwd` reads it through the link.

**R-permission-12** A path scope with no leading `/` names a place in the job's scratch directory, as a path a script writes with no leading `/` does (see Runner), and the scratch directory needs an entry like any other directory.
*Accept:* a job allowed only `fs.write:out/**` writes `out/a.txt`, which lands in its scratch directory; writing `/tmp/a.txt` is refused, and so is writing `other/a.txt`. A job allowed nothing is refused a write into its own scratch directory.

**R-permission-13** The groups are `network` (`net`), `disk` (`fs.read` and `fs.write`), `exec` (`exec`) and `env` (`env`), and a group allows every scope of its kinds; `send` and `at` are in no group; `all` allows everything, secrets, `send` and `at` included, and means the same in every layer.
*Accept:* a job allowed `network` connects to any host on any port; one allowed `disk` reads and writes any path; one allowed `exec` starts any program; one allowed `env` reads any variable. Under a ceiling of all four groups, a job whose definition names `secret:K@*` has the sending of `K` refused by the ceiling; under a ceiling of `all` it sends `K`. Written in a definition, a start's list, a parent's job, the client's ceiling or the runner's ceiling, `all` passes the same calls: any read, write, connection, program, variable, and any secret to any destination. No group but `all` passes a send to a location or a submit at a prefix.

**R-permission-61** A location in a definition is read from the tree's prefix by default, and in full when it starts with `/`; `../` is refused. In a ceiling and a start's list a location starts with `/`.
*Accept:* in a tree at `/home`, `send:thermostats/*` passes a send to `/home/thermostats/kitchen` and refuses one to `/work/thermostats/kitchen`, and `send:/work/**` passes a send to `/work/a`. `send:../work/a` fails the definition's check. `--ceiling send:thermostats/*` is refused by the command, and `--ceiling send:/home/thermostats/*` is taken.

**C-permission-01** The fixed leading part of a path scope is resolved through links as the value is, and the part with `*` in it is not. A scope with no `*` matches its last name in its real directory as well, as a link that is removed or moved is checked. A scope written through a link otherwise never matches the real location of anything under it, a link that a `*` happens to match must not carry the scope somewhere else, and no entry would allow removing a link. *Test:* `Test_permission_scope_leading_part_resolved` and `Test_plugin_fs_link_allowed_by_its_own_path`

**C-permission-02** Every kind that names a path resolves it the same one way: `fs.read`, `fs.write`, `exec` by path, and a secret's file or program destination. Two ways of resolving disagree at the edges, and a path then passes one check and not the other. *Test:* `Test_permission_one_path_rule_for_every_kind`

**C-permission-03** The characters `*` and the like in a directory's real name are taken as they are when a scope is resolved. A directory called `x*` would otherwise widen the scope it is part of. *Test:* `Test_permission_resolved_name_is_not_a_pattern`

**C-permission-25** A link to a place that does not exist is followed to that place. Writing the link makes the file there, so the check is made there. *Test:* `Test_permission_dangling_link_followed`

**C-permission-05** A host is matched in one spelling: lower case, no trailing dot, an IPv4 address written inside an IPv6 one taken as the IPv4 address, and an address's zone dropped. Another spelling of a denied host otherwise slips past the deny. *Test:* `Test_permission_host_one_spelling_before_match`

**C-permission-06** A host name with characters other than letters, digits, `.`, `-` and `_` is refused before anything is looked up. What is not a host name must not be handed to a resolver. *Test:* `Test_permission_odd_host_name_refused_before_lookup`

**C-permission-07** A host scope written as a whole address, with a scheme or a path, is refused where it is written, with the advice to write the host alone. Matched as a host it matches nothing, and the entry silently allows nothing. *Test:* `Test_permission_host_scope_not_an_address`

**C-permission-32** A host scope written as an IPv4 address, whole or with `*` for parts of it, that does not have four parts is refused where it is written, with the four-part form, `net:10.*.*.*`. Matched part by part it matches nothing, and a `deny:` entry of `net:10.*` silently denies nothing. *Test:* `Test_permission_address_scope_has_four_parts`

**C-permission-09** A program's name and a program's path never pass for each other: `exec:git` does not allow `/tmp/x/git`, and `exec:/usr/bin/git` does not allow the bare name `git`. A file with an allowed program's name could otherwise be started from anywhere. *Test:* `Test_permission_program_name_is_not_a_path`

**C-permission-26** On Windows a path scope has a drive or a share. One with a leading `/` and no drive matches nothing: a definition written for Linux allows less on Windows, never more. *Test:* `Test_permission_windows_path_has_a_drive`

**C-permission-27** On Windows a path and a program's name match in any case, and a program's name matches with or without `.exe` or `.com`. Windows opens and starts the same file by every one of those spellings, so a deny entry written one way would let the others through. *Test:* `Test_permission_windows_name_in_any_case`

**C-permission-30** A location is matched as a name in the store, never as a path on the disk: no link is followed, and case counts on every system. Two spellings a disk takes for one place are two locations, and a location matched through the disk would match differently on each computer. *Test:* `Test_permission_location_is_not_a_path`

**C-permission-31** No part of a location, or of a pattern of locations, is empty, `.`, `..` or `+` or holds `#`, where it is written, when it is read from a prefix and when it is sent to; a location itself (a tree's prefix, a location sent to, one a secret or value is set at) holds no `*`. `..` would let a location read from one tree's prefix name another tree's, `+` names a location's own entries in the store and `#` separates a key from its location, a prefix holding `*` would make every location read from it a pattern over other trees, and a secret or value set at a location holding `*` would never apply. *Test:* `Test_permission_location_climbs_nowhere`

**C-permission-33** A pattern of paths or locations is matched in one pass over the value's parts, going back only to the last `**` seen, so the work grows with the pattern's parts times the value's. A pattern comes from a definition and from a request to the gateway, and trying every split for each `**` took seconds for a pattern of twelve. *Test:* `Test_permission_pattern_matched_in_one_pass`

**C-permission-10** Everything is allowed in one way, by `all` in a list. No flag or setting does the same. A second way is a second place to look when asking what a job may do. *Test:* `Test_permission_all_only_in_a_list`

## Layers

**R-permission-16** A definition gives each script it runs its permissions: the lists written for the whole definition, and with them the lists written for that job.
*Accept:* a definition allows `net:a.example` for the whole and one of its two jobs allows `fs.read:/srv/**` besides. That job connects to `a.example` and reads `/srv/x`. The other job connects and is refused the read.

**R-permission-17** A start may carry a list of its own, which narrows the root and everything below it. A start that carries none adds no layer.
*Accept:* a definition allows `network`, `fs.read:/srv/**` and `exec:git`. Started with `allow: [network, fs.read:/srv/reports/**]`, its job reads `/srv/reports/a`, is refused `/srv/other/a`, and is refused `git`, each refusal naming the start. A job of a child machine three levels down is held to the same list. Started with no list, the job reads `/srv/other/a` and starts `git`.

**R-permission-18** A parent may narrow a child with a list on the job that starts it, and so may every parent above. A job that carries none adds no layer: a child the definition names runs with what its own definition says.
*Accept:* a parent's job `{ machine: ./child.yaml, allow: [fs.read:/srv/reports/2026/**] }` starts a child whose own definition allows `fs.read:/srv/**`. The child's job reads `/srv/reports/2026/a` and is refused `/srv/reports/2025/a`, the refusal naming the parent's job. A grandchild is held to that list and to its own parent's. With no list on the parent's job, the child's job reads `/srv/reports/2025/a`, and it does so too when the parent's definition allows only `env:HOME` for the whole.

**R-permission-22** Every layer is the same thing, a list to allow and a list to deny, and that holds for a definition, a start, a parent's job, the ceiling of the client that owns the run's tree and the runner's ceiling; the ceilings are given with trust (see Identity, R-identity-24).
*Accept:* the lists `allow: [disk]`, `deny: [fs.read:/srv/private/**]` are written in turn as the definition's, the start's, the parent job's, the client's ceiling and the runner's ceiling, with every other layer `all`. In each case reading `/srv/a` passes and reading `/srv/private/a` is refused by that layer.

**R-permission-23** In a layer, what the deny list matches is refused whatever the allow list says, what the allow list matches passes, and anything neither list matches is refused; neither the order of entries nor how exact an entry is changes that.
*Accept:* a layer with `allow: [fs.read:/srv/private/key]`, `deny: [fs.read:/srv/**]` refuses reading `/srv/private/key`, with the two lists written in either order. A layer with `allow: [fs.read:/srv/**]` and no deny passes reading `/srv/a` and refuses reading `/etc/hosts` and connecting anywhere.

**R-permission-25** A job may do something only if every layer passes it, so a layer can narrow what is above it and can never widen it.
*Accept:* the definition's job allows `network`, `fs.read:/srv/**`, `exec:git`; the start `network`, `fs.read:/srv/reports/**`; the client's ceiling `network`, `disk`; the runner's ceiling `disk`, `exec`. The job reads `/srv/reports/a`. Reading `/srv/a` is refused by the start, a connection by the runner's ceiling, and `git` by the start and the client's ceiling. A child's definition allows `all` under a parent's job that allows `fs.read:/srv/**`: the child's job is refused a write to `/srv/a` by the parent's layer.

**R-permission-27** The scope of a definition's allow entry may be filled from the machine's input or from a value set at the run's location; an input can choose a place within a limit and never move the limit, since every layer above still applies.
*Accept:* a job allows `fs.read:${input.dir}/**` and the machine is started with `dir: /srv/reports`: the job reads `/srv/reports/a` and is refused `/srv/other/a`. A job allows `net:${values.HUB}` and `HUB` is set to `hub.local` at the run's location: the job connects to `hub.local` and is refused `other.local`. With the start narrowed to `fs.read:/srv/reports/**` and `dir: /etc`, the job is refused reading `/etc/hosts`, the refusal naming the start.

**R-permission-28** A filled scope reads nothing but the input of the machine whose definition holds the entry and the values at its location; an expression anywhere else in a permission is refused when the definition is checked.
*Accept:* `fs.read:${stages.a.output.dir}/**` in a flow, `fs.read:${args.dir}/**` in an agent's tool and `deny: ["fs.read:${input.dir}/**"]` each fail the check, the report naming the entry; so does an expression in a start's list or a ceiling. `fs.read:${input.dir}/**` in an agent's tool passes and is filled from the agent's input, and `net:${values.HUB}` passes and is filled from the value.

**C-permission-12** A job carries its layers apart, each under its name, and the runner adds its own. Nothing is merged or narrowed before the script runs. A merged list cannot say which layer refused, and narrowing one list of patterns by another is where mistakes are made. *Test:* `Test_permission_layers_travel_apart`

**C-permission-23** A machine made while running is always narrowed by the lists on the job that starts it, and with none it is allowed nothing. A script or a model wrote it, and a job allowed nothing could otherwise write a definition that allows everything and have it run. *Test:* `Test_permission_made_machine_gets_only_its_jobs_list` and `Test_permission_definition_stored_as_a_blob_is_checked_and_narrowed`

**C-permission-13** A deny entry that cannot be read refuses everything in its layer. It could have been meant to deny anything. *Test:* `Test_permission_unreadable_deny_refuses_all`

**C-permission-14** A scope is not filled from an input or a value that is missing, empty, not text or a number, or itself holds `${`, a `*` or a `..` part. The job fails before anything is sent, naming the entry. An empty value turns `${input.dir}/**` into `/**`, the whole disk, a value holding an expression would be read a second time, and a `*` or a `..` would widen the scope the definition wrote: with `dir` of `..`, `fs.read:/srv/${input.dir}/**` is `/**`. *Test:* `Test_permission_filled_scope_refuses_missing_empty_nontext_nested`

## Where a run's authority comes from

**R-permission-62** A run's authority comes from its location: its file's `allow:` and `hooks:`, the ceiling of the client that owns its tree, and the secrets and values set at its location or above, the nearest winning. A start's list, a parent's job list and the runner's ceiling narrow it.
*Accept:* `/work/services/lookup` allows `net:db.internal:5432`, the work client's ceiling holds `network`, and `DB_PASSWORD` is set at `/work`. A run of it started by the work client and one called from `/shop/helper` each connect to `db.internal:5432` with the same `DB_PASSWORD`, and each is refused a connection the work client's ceiling does not allow, whatever the shop client's ceiling holds.

**R-permission-63** A sender or a caller adds nothing to a run's authority and takes nothing from it; the input it gives may fill an allow scope, within the receiver's own patterns and every ceiling.
*Accept:* a caller whose own layers allow `all` calls a location whose file allows `fs.read:${input.dir}/**`, with `dir: /srv/reports`: the called run reads `/srv/reports/a` and is refused `/etc/hosts`. A caller allowed only `send:` entries calls the same location, and the called run reads `/srv/reports/a`.

**R-permission-64** A child started by `machine:` runs at its parent's location. A machine made while running runs at the location of the job that starts it, and addresses no other run (R-machine-163).
*Accept:* a child of `/home/devices/boiler` reads the secrets set at `/home/devices`.

**R-permission-65** A tree belongs to the client that first submitted it: only that client submits there and cancels the runs at its locations, it and the clients a file's `read:` lists read them, and a client submits trees only at prefixes its ceiling's `at:` entries match.
*Accept:* the work client, with `at:/work` in its ceiling, submits a tree at `/work`. The shop client's submit at `/work` is refused, naming the work client, and its cancel of a run at `/work/services/lookup` is refused. The work client's submit at `/shop` is refused, naming its ceiling and the line `at:/shop`.

**R-permission-72** A job runs a command only where every layer of the job holds the permission the command needs: its definition's lists, the lists the run was started under and its tree client's ceiling. `export` and `submit` need `at:<prefix>`, and `ls` and `show` need `runs:<prefix>`, which matches the runs at the prefix and under it; an `at:` entry is a `runs:` entry for its prefix. The runner's ceiling takes no part and holds neither kind. The job acts as the client that owns its run's tree: a tree another client owns is `denied`, and a run outside that client's trees is refused in the words the client is given, also one whose file's `read:` lists the client. A job that is refused names the command, the layer and the line that allows it. The input a `before` hook gives the job is checked as the job's own is, and one that is refused is `denied`.
*Accept:* `Test_controller_command_needs_every_layer`, `Test_controller_hook_cannot_move_a_command`, `Test_controller_job_reads_only_runs_in_its_clients_trees`, `Test_permission_runs_matches_at_and_under_a_prefix` and `Test_permission_job_lists_and_shows_runs`.

## Sending and calling

**R-permission-66** A send or a call needs a `send:` entry that matches the receiver's location in every layer of the sender, the ceiling of the client that owns its tree included and the runner's ceiling not. A ceiling's `at:` entry is a `send:` entry for every location at or under its prefix. A send the sender's layers refuse is `denied`.
*Accept:* a flow at `/shop/helper` whose call job allows `send:/work/services/lookup`, under a shop client's ceiling without it, fails `denied`, the refusal naming the ceiling and the line `send:/work/services/lookup`. With the line added to the ceiling the call is made, though no runner's ceiling holds a `send:` entry. Under a ceiling of `at:/work` alone, a chart at `/work/a` sends to `/work/b/c`, and its send to `/shop/a` is `denied`. *Test:* `Test_permission_at_entry_allows_sends_under_its_prefix`

**R-permission-67** The receiver's `receive:` says who may send to it or call it. With none, it accepts every location of its own tree and the client that owns the tree. A written list replaces that whole; a mapping gives each event its own list, and an event it does not name, and a call, are accepted from no other sender. An entry is a location, read as in a definition, or `client:<name>`, and matches the sender's location or the client that sent, never a run's ID. A send or a call the receiver refuses is not delivered (R-controller-121).
*Accept:* `/work/services/lookup` writes `receive: [agents/*, /shop/helper]`. A call from `/work/agents/support` and one from `/shop/helper` are taken; a call from `/shop/other` is refused, and its call job fails while the lookup is unchanged. A chart with `receive: { set: [thermostats/*], stop: [client:panel] }` takes `set` from `/home/thermostats/kitchen` and `stop` from the client `panel`, and `stop` from `/home/thermostats/kitchen` is noted as undelivered in that run's record, which goes on. Parity case 124.

**R-permission-68** The client that owns a tree sends to and calls the runs at its locations with no `send:` entry, whatever their `receive:` says. A parent run and its children send to each other with no `send:` or `receive:` entry.
*Accept:* the work client, with no `send:` entry in its ceiling, sends to a chart at `/work/a` whose `receive:` lists only `client:panel`, and the event is delivered. A child sends to its parent, whose `receive:` lists nobody, and its parent sends back, with no `send:` entry in either's layers.

## Reading

**R-permission-70** A file's `read:` lists clients that read the runs at its location, and the runs below them, as the tree's client does (R-run-32), and each run's head lists them. A listed client submits nothing in the tree and cancels nothing, and sends as `receive:` and its ceiling allow. A run keeps the list it started with.
*Accept:* `Test_client_read_lists_clients_that_read_the_records`: a chart at a file with `read: [client:wall]` starts a child flow whose script logs a marker. `wall` lists the run and its child, is shown the child's emit, reads the ticket and answers it, and its cancel is refused, naming the tree's client; the run ends `done` with the answer in its output. A client the list does not name lists neither run, is shown the run's status with no output, and is told the record is not its own.

## Checking

**R-permission-30** The check is made at the moment a script acts, and not before.
*Accept:* a job no layer allows anything runs a script that only computes, and ends done. A script that emits and then reads a file it is not allowed has its emit in the record and then ends denied. A job whose definition allows something its ceilings do not is sent and runs until the script tries that thing.

**R-permission-31** The check is made in one place, by Corbie, and never by a plugin: when a plugin asks for a way to connect, a path, a program or a variable, Corbie checks every layer, notes what was used, and hands the thing over or refuses, so the same thing tried through any plugin gets the same answer.
*Accept:* with no entry for `host.example`, a script tries to connect to it through `http`, `net`, `websocket` and `ssh` in four jobs: all four are refused, and each refusal has the same three parts and names the same line, `net:host.example`. A job allowed `fs.read:/srv/a` and `env:HOME` reads both and tries to start `git`: its result lists the two as used, and the refusal for `exec:git` is its failure.

**R-permission-33** A connection is checked by the name asked for and again by the address the name resolves to, and only an address that was checked is connected to. In each layer a deny that matches either refuses it, and an allow that matches either passes it.
*Accept:* a layer allows `net:*.internal.example` and denies `net:169.254.169.254`. A connection to `meta.internal.example`, which resolves to `169.254.169.254`, is refused. A layer that allows only `net:10.0.0.5` passes a connection asked for by a name that resolves to `10.0.0.5`. A name resolves to two addresses, one of which a layer denies: the job is never connected to the denied one, whatever order the addresses come in.

**R-permission-35** Where a service hands out further addresses, each is checked the same way as the first.
*Accept:* a job allowed `net:a.example` asks for a page at `a.example`, which answers with a redirect to `b.example`. Following it is refused, and the refusal names `net:b.example`.

**C-permission-15** No name is looked up for a connection no list could allow, and a denied name is refused before it is looked up. A lookup is itself a message that leaves the runner, and it carries the name. *Test:* `Test_permission_no_lookup_before_check`

**C-permission-16** A name that passes only because one of its addresses is allowed is connected to at that address and no other. Allowing one address must not open every address the name has. *Test:* `Test_permission_address_allow_reaches_only_that_address`

**C-permission-17** Every address a name resolves to is checked, and the name is not looked up a second time between the check and the connection. A name can resolve differently the second time. *Test:* `Test_permission_connects_only_to_what_was_checked`

**C-permission-24** A host scope written as an address, whole or with `*` for parts of it, matches an address and never a name. `*` alone is not written as an address. `10.x.example.com` has the parts of `10.*.*.*`, and a name that passes is connected to at whatever it resolves to. *Test:* `Test_permission_address_scope_matches_only_an_address`

## Refusals

**R-permission-36** A refused call stops the job with the status denied. Nothing in the script after the call runs, and the script cannot catch the refusal and carry on.
*Accept:* a script wraps a read it is not allowed in `try` and `catch` and emits afterwards. The emit is never written, and the job's result is denied.

**R-permission-37** Every refusal says three things: what was tried, as the kind and the value that was checked; which layer refused it, every one where more than one does; and what would fix it, down to the line to add and where, or the command to run, naming the deny entry where one is what refused.
*Accept:* a job reads `/srv/reports/latest`, a link to `/etc/passwd`, without leave: the refusal says `fs.read:/etc/passwd`. A refused send says the location in full, as `send:/home/thermostats/kitchen`, a line that pastes into a definition and a ceiling alike. The same read is refused in five jobs, each by a different one of the five kinds of layer (the job in its definition, the start, a parent's job and which, the ceiling of the client that owns the tree, the runner's ceiling), and each refusal names that layer; in a sixth job the start and the client's ceiling both refuse, and the refusal names both. A read refused by a job's definition gives the line `fs.read:/srv/a` and names the job whose list it goes in, and pasting the line there and starting again, the read passes. A read refused by a definition's `deny: [fs.read:/srv/**]` names that entry.

**R-permission-40** The fix for a ceiling names the command and the one line, and never shows the rest of the ceiling.
*Accept:* a client's ceiling holds ten entries and none for `net:b.example`. The refusal of a connection there holds the command that sets that client's ceiling and the entry `net:b.example`, and none of the ten. The same holds for the runner's ceiling.

**R-permission-41** A denial passes up through parent machines unchanged.
*Accept:* a job three machines down is refused, and no machine has a rule for the failure. The root fails as denied, and its refusal is word for word the one the runner wrote. `Test_permission_a_hooks_denial_passes_up`: a `before` hook and an `after` hook whose scripts read a file without leave each fail their job as denied, with `fs.read:` and the file as what was refused, `the hook "look" in the definition of "f"` as the layer, and the fix that adds the line to that hook's allow list.

## Asking

**R-permission-42** A definition may list in `approve:` permissions a job may use only after a yes. Before a job in that machine starts, the permissions the job declares, its scopes filled, are read against the list, and a job that declares one of them is marked for approval: it starts only after a `before` hook. A job declares a listed permission when one of its allow entries has the same kind and a scope that matches a value the listed scope matches, or is a group containing it, or is `all`; a listed group means every scope of its kinds.
*Accept:* a machine lists `fs.write:/srv/out/**` and has a hook whose `when:` is `${job.approve}`. A job that allows `fs.write:/srv/out/a.md` is held for the hook, and so is one that allows `fs.write:/srv/**`, one that allows `disk`, and one that allows `all`. A job that allows only `fs.read:/srv/**` starts with no hook run for it. A machine lists `exec`, and a job that allows `exec:git` is held. A machine lists `net:*.internal`: a job that allows `net:db.*` is held, and one that allows only `net:api.github.com` starts with no hook run for it.

**R-permission-44** The list applies to every job in the machine that writes it and in every machine below it, and a job marked this way is marked exactly as one with `approve: true` is (see Machines, R-machine-91).
*Accept:* a root lists `exec:deploy`. A job two machines down that allows `exec:deploy` is held for the root's hook, as a job with `approve: true` in the same step is (parity case 145).

**R-permission-46** Whether a job is marked depends on what it declares alone, before anything is sent for it.
*Accept:* a job that allows `network` is held although its script never connects, and while it is held no runner's inbox holds it. A job that declares nothing listed is not marked, and when its script tries the listed thing it is refused at the act like anything else it did not declare.

**R-permission-47** Approval only ever holds: an approved job gets exactly what its layers already allowed, no hook gives a job what a layer refuses, and a job never stops halfway to wait for a person.
*Accept:* a machine lists `fs.write:/srv/out/**`, a job allows it, and the runner's ceiling does not. The job is held, the hook says yes, the job is sent, and its write is refused by the runner's ceiling. A running job that tries something no layer allows is refused at once and ends denied; no hook runs for that, and it is never seen waiting.

**R-permission-69** A run started by a send or a call takes only its own file's hooks: when it marks a job and has no `before` hook of its own, it is refused as it starts. A call and a `job: { send }` are jobs, so the sender's `approve: [send:…]` marks them. Each declares only `send:` to the location it names, and none of the other entries of its definition's `allow:`. A statechart's send action is never held.
*Accept:* parity cases 127 and 128. A called location with no hook whose job is marked for approval is refused as it starts, and the call job fails, though its caller has a hook (`Test_controller_called_run_takes_only_its_own_files_hooks`). `Test_controller_approve_send_holds_a_call` and `Test_controller_approve_send_holds_a_send_job`. A flow lists `approve: [send:/work/**]`, and its job `{ call: /work/services/lookup }` is held for its hook; a statechart with the same list sends to `/work/a` with no hook run. A flow allows `send:lookup` and `send:other` and lists `approve: [send:lookup]`: its call to `lookup` is held and its call to `other` starts (`Test_controller_approve_send_holds_only_a_call_to_a_listed_location`). With `allow: [send:room]` and `approve: [send:room]`, a send job to a client declares nothing and is not held (`Test_controller_approve_send_holds_no_send_job_without_a_location`).

## What a job used

**R-permission-50** Every job's result lists the permissions the job used, however the job ended: what was used and nothing else, not what was allowed and never tried, and not what was refused. A run's list holds `send:` and the location for each send and call it made.
*Accept:* a script reads `/srv/a`, connects to `api.github.com` on port 443, is refused a program and then throws. Its result is an error, and it lists an `fs.read` entry for `/srv/a` and a `net` entry for that host, and no `exec` entry. A job allowed `disk` and `network` that reads one file has a list holding the one read and no `net` entry. A read of a missing file and a start of a missing program, each allowed, are listed though both fail (`Test_permission_used_lists_allowed_call_that_failed`). `Test_permission_a_send_is_among_what_a_run_used`: a run that made a send action, two send jobs or a call lists `send:` and each location in full, and one whose send job a hook refused lists nothing.

**R-permission-52** What a job used can be written into the definition in place of something looser.
*Accept:* a job with `allow: [all, secret:K@*]` ends done. The entries its result lists are pasted in place of both, and the job started again with the same input ends done with the same output. A job that lists a directory, with `deep` and without, gives the same listing again.

## A job allowed nothing

**R-permission-53** A job with no permissions still has its input and its result, plain computation, making and reading blobs in its own run's record, what it emits, and defining machines.
*Accept:* a job no layer allows anything reads `input`, calls `emit`, `log` and `progress`, makes a hash, packs and unpacks bytes, reads a page and a document as trees, makes a blob, reads it back, reads a blob given in its input, defines a machine, and returns the blob's reference and the machine. It ends done with that output, the emits are in the record, and the blob is in its run's record.

**R-permission-56** A job with no permissions has nothing else.
*Accept:* five jobs no layer allows anything each try one thing: read a file, connect, start a program, read a variable, send a secret. Each ends denied.

## What Corbie does not defend against

**R-permission-58** A job cannot listen for connections.
*Accept:* no call on any plugin's page waits for a connection to come in, and the public package gives an extension's plugin no way out that accepts one.

**R-permission-60** Corbie says what it does not defend against: the manual states each of the six. A program a job starts does its own reading, writing and connecting as the runner's user, and the permissions govern the start and nothing after. A job that may read the runner's own files can read the runner's key, and with it every job sent to that runner. A script allowed to connect to a secret's destination can learn the secret from the other side. A plugin is trusted, and only review keeps one from opening something by itself. Whether a connection is encrypted is the plugin's word where a service's own protocol does it. Jobs on one runner are not kept apart, and jobs that must be are sent to different runners.
*Accept:* the manual's pages on permissions hold a sentence for each of the six.

## Interfaces

- **Machines** supply each job's lists, the filling of scopes from input and values, the `approve:` list, the hooks that run for a job, and each file's `receive:` and `read:`; what happens to a marked job from then on is R-machine-91 to R-machine-115. Permissions tell them which entries are names and may hold no expression, and read and match the locations in addresses and `receive:` (`ReadLocation`, `MatchLocation`).
- **Controller** builds a job's layers from the definition, the start, each parent's job and the ceiling of the client that owns the run's tree, sends them apart and by name, and holds the jobs that declare a listed permission. It checks `send:` against the sender's layers for a send action and for send and call jobs, with the tree's prefix and never the runner's ceiling, checks the receiver's `receive:`, and checks `at:` against the client's ceiling at a submit.
- **Identity** is where a ceiling is given with trust and changed: a client's by the controller's owner, a controller's by the runner's owner; a party with no ceiling may do nothing outside the job (R-identity-24). A client's ceiling carries its `at:` entries and is checked as one (`CheckCeiling`).
- **Runner** adds its own ceiling to the layers a job carries, gives the job its scratch directory, writes the refusal or the list of what was used into the job's result, keeps nothing from a job on any ground but these layers, and stops what a job started when it ends (R-runner-19).
- **Plugins** act outside only through the ways out, and each way out is where a check is made and a use is noted (R-plugin-02); what a script leaves open is closed at the job's end (C-plugin-07).
- **Secrets** supply the values that may fill a scope, and use the `secret` kind and its rule for a secret's name: its destination, which values a job is sent (R-secret-14), that being allowed a secret is not being sent it, and the check that every secret in a handle may go where it is going.
- **Client** carries a start's narrowing list, and shows a run's `denied` with its refusal and the permissions a finished run used. It shows a client a run whose head lists it as it shows one of its own.
- **Runs** seal a record's entries to the controller, the tree's client and the clients `read:` lists (R-run-32).
- **Store** checks each part of a location or a pattern (`CheckLocationParts`), so a pattern matches no location the store refuses.
- **Manual** carries the statements of what is not defended, and each plugin's page says which kinds its calls need.
