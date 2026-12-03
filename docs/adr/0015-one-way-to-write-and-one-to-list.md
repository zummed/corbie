# One way to write and one way to list

`Store` had `WriteFrom` beside `Write`, for a blob too large to hold, and `First` beside `List`, for the soonest wakes. Each wrapper forwarded all four. Now `Write` takes the value as an `io.Reader`, and `List` takes how many names it gives at most:

| Method | What changed |
|---|---|
| `Write(ctx, name, value io.Reader, how)` | a value from bytes is `bytes.NewReader(data)`; a blob is written with `OnlyIfNew` |
| `List(ctx, under, most)` | `0` gives every name; `n` gives the first `n`, no more than a thousand |

Each store reads a value's first piece, and writes it by whether the value ends there:

| Store | A value that ends within the first piece | A longer value |
|---|---|---|
| bucket | one request, part of 16 MiB | sent in parts, the last request carrying the condition |
| directory, piece of 256 KiB | written again where its temporary file goes | written once, a turn taken for each piece |
| served directory, piece of 256 KiB | sent again where it may be | sent as it is read, again only where none of it was |
| memory | held whole | held whole |

- The first names cost one look in every store: a bucket's `max-keys`, a directory read only as far as it needs, and one request to a served directory.
- The served directory's wire is `/list?under=&most=`, and its server writes every value from the request's body, so a value that replaces another has no largest size.
- A bucket ends an upload in parts with `If-None-Match`, `If-Match` or no condition, as a write of one request. The request that ends it is never sent again: the bucket answers "no such upload" to a second.

## Considered options

- `First` kept as a function over `List`. A function can read a bucket's listing only to its end, which is a look for every thousand names.
- A value that can seek read again from its start. What a store does would depend on the reader's type, and a caller could not tell from the call.
- A helper that wraps bytes as a reader. `bytes.NewReader` is that helper.
