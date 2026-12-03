# The gateway builds itself

The rules of how a gateway is set up were in the command line: reading the token file, making a token for each client when there is no file, opening an OIDC issuer, refusing a serverless host with no tokens, and the lines a gateway says when it starts. Their tests started `corbie start gateway` and matched what it printed. Now `client/gateway` builds a gateway from its settings:

| Name | What it gives |
|---|---|
| `gateway.Settings` | the clients, the token file's text, the OIDC issuer and its claims, the location `--serve` names, and whether the host is serverless |
| `gateway.New` | a `Started`: the handler that answers requests, the lines it says, what it acts as, and its first token |

- The command line opens the clients' configs, checks how the flags are written, reads the token file, calls `New`, prints its lines, and listens.
- A check of how the flags are written stays in the command line, with its words and its exit status: `--oidc-issuer` without `--oidc-audience`, and `--serve` with two `--client`, a `--token-file`, an issuer, or no location.
- The tests of tokens, an issuer and `--serve` call `New` and send requests to its handler.

## Considered options

- The gateway listening for itself. On a serverless host the host calls it for each request, and nothing listens; the command line chooses between the two, as it does for every role.
- The flags' checks in `New`. Their words name the flags, and a mistake in how a command is written ends with status 2 and its usage line, which only the command line prints.
