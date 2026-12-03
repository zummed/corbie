# A served directory has one computer

A served directory could have members: copies of the directory on several computers, kept in step with Raft, so the store kept running while one was off. They were a third of the store's code and a fifth of its rules, and the directory, the server, the served client and the command line each checked for them. A bucket is the store that outlives a computer. Now a served directory is one computer that serves its directory, and `corbie init store` takes no `--card`, `--admit`, `--join`, `--remove` or `--alone`.

## Considered options

- Members kept, behind one module that the server and the command line use. It keeps Raft, a log, a second card kind and the controller's private key copied to every member, for what a bucket gives.
