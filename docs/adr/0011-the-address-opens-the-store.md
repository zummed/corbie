# The address opens the store

The address alone says which kind a store is, but `store.Open` refused a served directory, the command line chose between `store.Open` and `store.OpenServed` itself, code outside `store` told the kinds apart with `IsServed`, `IsDirectory` and tests of `"s3://"` and `"memory:"`, and `store.Check` worded its errors by a type switch on the adapters. Now:

| Name | What it gives |
|---|---|
| `store.Proof` | what a party proves to a served directory: its name and certificate, and the controller's key the server proves |
| `store.Open` | the store an address names, of any kind; a served directory with a `Proof` |
| `store.KindOf` | the kind of store an address names |

- The command line keeps the party's rules about a served directory: it needs an identity, and a controller uses its directory directly.
- Each adapter words its own error for a store with no `version`.

## Considered options

- One opener per kind, chosen by the caller. A new kind would be added at each caller.
- `store.Open` reading the party's identity. `store` imports no `identity`; the command line builds the `Proof`.
