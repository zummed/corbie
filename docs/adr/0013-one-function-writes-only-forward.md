# One function writes only forward

The controller wrote a signed value only forward in three loops of one shape. Now `store.WriteForward` is that loop, and each caller gives its own `keep`:

1. It reads the value there and its mark.
2. Where `keep` gives true for the value there, it stops.
3. It writes only-if-new where nothing is there, or only-if-unchanged.
4. Where another value was written first, it reads again.

| Caller | `keep` gives true where |
|---|---|
| `forward`, a run's head | the head there is at the step or past it |
| `noteCarried`, how far a step is carried out | the note there is at a later step, or at the step with as many asks |
| `claim`, a key's file | the file names the run, or another run that is live |

- `WriteForward(ctx, s, name, value, keep) (bool, error)` says whether nothing was there and it wrote `value`. `keep` is called only where a value is there.
- `forward` reads the finished head only where `WriteForward` gives true, so a step reads no more than before.
- The caller checks the signature in `keep`, so `store` imports nothing of `identity`.
- `try` and the tree's write each write once and leave the next pass to read again.

## Considered options

- A package under `controller/internal/`. `WriteForward` needs only `Read` and `Write`, and `store` already holds the ways of writing.
- Reading the signed value inside the function. It would need the controller's card and, for a key's file, its keys, and the three values are read in two ways.
