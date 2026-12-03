# The store writes only forward

The controller wrote a signed value only forward in three loops of one shape: read the value and its mark, stop where it is as far on, write only-if-new or only-if-unchanged, and read again where another copy wrote first. Now `store.WriteForward` is that loop, and each caller gives only the test of "as far on":

| Caller | As far on |
|---|---|
| `forward`, a run's head | the head there is at the step or past it |
| `noteCarried`, how far a step is carried out | the note there is at a later step, or at the step with as many asks |
| `claim`, a key's file | the file names the run, or another run that is live |

- `WriteForward(ctx, s, name, value, asFar) (wrote, made bool, err error)`: `asFar` is given the bytes there, and only where a value is there.
- `made` says nothing was there before the write. `forward` reads the finished head only then, so a step reads no more than before.
- The caller checks the signature in `asFar`, so `store` imports nothing of `identity`.
- `try` and the tree's write write once and leave the next pass to read again, and do not use it.

## Considered options

- A package under `controller/internal/`. `WriteForward` needs only `Read` and `Write`, and `store` already holds the ways of writing.
- Reading the signed value inside the function. It would need the controller's card and, for a key's file, its keys, and the three values are read in two ways.
