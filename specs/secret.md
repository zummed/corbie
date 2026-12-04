# Secrets

A secret is a value a job must be able to use and must not be able to read. Corbie keeps secrets, gives a job only the ones it names, and lets each one go only to the place it was bound to.

## Where secrets come from

The controller's owner sets a secret at a location. The controller keeps it in the store, sealed so only the controller can read it. No `--at` means `/`, which covers every tree.

```
corbie controller secret set ANTHROPIC_KEY                    every tree
corbie controller secret set ANTHROPIC_KEY --at /work         runs at /work and below
corbie controller secret set BOILER_PASSWORD --at /home/devices/boiler
```

- A run uses the secrets set at its location or above, and the one set nearest its location wins. A run at `/work/agents/support` gets the second `ANTHROPIC_KEY`, and a run at `/home/devices/boiler` gets the first.
- A secret can be set before any tree is submitted at its location.
- The owner sets it again with the same command, removes it with `corbie controller secret remove NAME --at <location>`, and lists the names and locations with `corbie controller secret list`.
- A remove fails when the name is not set at the location given.

A client sets secrets in its own trees, and at a prefix where it could submit one. It sends the controller a message, and the controller keeps the secret exactly as it keeps the owner's.

```
corbie client secret set DB_PASSWORD --at /work/services/lookup
corbie client secret remove DB_PASSWORD --at /work/services/lookup
corbie client secret list
```

1. The client sends the name, the location and the value, sealed to the controller.
2. The controller takes it where the client could submit a tree at the location or above it: a prefix its ceiling's `at:` entries match, with no tree above or below it and no other client's tree at it.
3. The controller keeps it at the location, and the receipt says it was taken or why it was refused. No receipt holds the value.

- A client always names the location. It has no default, since `/` is not a client's.
- Set at the same location under the same name, a later secret replaces an earlier one, whoever set either. Nothing records who set it.
- Where two clients' ceilings match a prefix with no tree, each sets there, and either replaces what the other set. Once one submits a tree there, the other sets nothing at it or below it.
- A remove fails when the name is not set at the location given. Where the client may not set, the refusal says nothing of what is set there.
- `corbie run remove <prefix>` removes every secret and value set at the prefix or under it, with the tree there (see client.md).
- The client's list gives the names and locations at or under the prefixes where it may set. The owner's list gives every one, a client's included.

This gives a client no more than it has. A secret goes only to a job that names it, under every ceiling, and only runs in the client's own trees use one set there. The controller's owner can read any secret, whoever set it, since the controller holds the key that opens it.

A machine only ever holds a secret's name. A file brought in by `include:` is part of the machine that includes it, so its secret names are looked up at that machine's location.

## Getting to a job

A definition names each secret a job uses. An entry that covers secrets by a pattern permits and sends nothing.

1. The controller builds the job with the values of the secrets the job names, and no others.
2. If a layer the controller knows of does not allow one of them, the job is denied before anything is sent, and the refusal names the layer.
3. The controller seals the job to its runner, whose own ceiling is applied when the script acts.

Each attempt at a job is built afresh, so it gets the value current at that time. A job that names a secret not set at its run's location or above fails before anything is sent, naming each such secret and the location:

```
BOILER_PASSWORD is not set at /home/thermostats/kitchen or above
```

## Values

A value is plain text, set at a location as a secret is. It is not a secret and is not masked. It is kept sealed so only the controller can read it, and its name follows the rule for a secret's name.

```
corbie controller value set HUB 192.0.2.8:8123 --at /home
corbie controller value list
```

- An expression reads it as `${values.HUB}`. The nearest one wins, as for a secret.
- A run reads its values once, at its first step. A run keeps those values when a value is set again.
- A value may fill an allow scope, as in `net:${values.HUB}`.
- A job that names a value not set at its run's location or above fails before anything is sent, as for a secret.
- The owner removes it with `corbie controller value remove NAME --at <location>`.
- A client sets, removes and lists values with `corbie client value set|remove|list`, where it sets secrets. Its list gives each value.

## Binding

A secret's permission says where it may go.

```yaml
allow:
  - secret:GITHUB_TOKEN@net:api.github.com       # into a connection to that host
  - secret:HOME_TOKEN@net.unencrypted:192.0.2.8:8123   # to that host, encrypted or not
  - secret:DEPLOY_TOKEN@exec:deploy              # to that program
  - secret:APP_KEY@fs.write:/etc/app/key         # into that file
  - secret:TG_BOT@*                              # anywhere the job may go
```

- The destination is written as another permission, and the secret's entry allows it: the connection, the program or the file needs no entry of its own.
- A secret bound to `*` allows no destination, and goes wherever the job's other entries let the job go.
- A secret's name is always written out. It holds no `@`, `:`, `=`, `*`, `$`, `{`, `}`, slash, backslash or blank, and does not start with `-` or `.`.
- In an entry, a `*` matches any part of a secret's name.
- A secret's destination is a scope like any other and may be filled from the machine's input or a value.

A secret bound to a host goes only over an encrypted connection, and a secret bound to anywhere over either. Many things on an owner's own network take only unencrypted connections: for one of those, `net.unencrypted` in place of `net` lets the secret go to that host over an unencrypted connection too, and to no other host, and anybody on the way there can read it. The host is the one the script names: a secret bound to a name does not go to a connection asked for by address, nor the other way.

Whatever is at the destination is trusted with the secret.

## Handles

A script never has a secret's value. It has a handle, which takes the place of the value and can be put wherever a value goes out: a header, a part of an address, a body, a password, a program's argument or variable, a file.

```js
const gh = secrets.get("GITHUB_TOKEN")

http.get("https://api.github.com/user", {
  headers: { Authorization: secrets.text`Bearer ${gh}` }
})
```

Text and handles are joined into a new handle, which is how a secret is put inside other text, and a handle can be told how its value is to be encoded or escaped. It cannot be turned into a string, compared, measured or read a piece at a time. A library written in script can hold a handle, join it with text and pass it to a plugin, and nothing more.

A plugin can get the real value only together with the way out it asked Corbie for: the connection, program or file it is going into. Corbie checks that every secret in the handle may go to that destination, and if one may not, nothing goes. A plugin that is given a way to connect for a secret cannot use it to connect to an address the secret is not bound to.

A secret may also be used as a key, to sign something or make a keyed hash. What comes out is ordinary data and Corbie cannot say where it then goes, so only a secret bound to anywhere may be used this way.

## Masking

Corbie searches text a plugin gives back to a script for the values of the job's secrets, as they are and in the usual encodings, and replaces each with its name before the script sees it. It does this for every plugin, between plugin and script and on what a plugin emits. A value of one or two characters is not searched for, since it turns up in ordinary text.

- Masking catches accidents, such as a server that echoes a header.
- Masking does not stop a script that sets out to learn a value from a destination it is allowed to connect to.

## Tokens bought with a secret

A token a service issues while a job runs, such as one from a sign-in, is ordinary data to the script. Binding protects the long-lived secret and not what it buys. The token is plain in the script and in anything the script emits or returns, so a library that signs in should not emit it.
