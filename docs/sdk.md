# SDKs

For TypeScript, Go and Rust, in `sdk/`. Each starts `hop api` and speaks
[its protocol](protocol.md#for-programs-hop-api). None opens a connection or
touches a key. So what can go wrong with security is in one place, and an update
of hop is enough to fix it.

## Rules for each SDK

1. **No dependencies**, except `serde` for Rust. Tests may have some.
2. The program is `hop` from the `PATH`, or a given path. `home` becomes `--home`.
   No shell starts it.
3. **One error type** with `code`, `message` and `approval`. Codes that the SDK
   does not know stay as they are. When hop is missing or breaks, the code is
   `hop_failed`, with the end of its error output in the message.
4. Unknown fields and lines without known fields are ignored.
5. Output is bytes. Text is only a convenience, and is never cut inside a
   character.
6. **Nobody waits for ever.** Input waits when the program does not read (the
   pipe of `hop api` is full), and output that nobody reads makes hop wait, not
   grow. An ended or broken `hop api` ends every call that waits for it.
7. No SDK function approves a command or changes rights.
8. No zombie: each process of `hop api` is waited for.
9. Lines can be long: up to 8 MiB.

## What each SDK has

The names follow the language: `readFile`, `ReadFile`, `read_file`.

| | |
|---|---|
| `Hop(options)` | `program`, `home` |
| `hop.version()` | version of hop, versions of the protocol |
| `hop.machines()` | list |
| `hop.add(code, name?)`, `hop.remove(name)` | pairing |
| `hop.machine(name)` | does not connect |
| `machine.info()` | |
| `machine.run(command, options)` | waits, gives `end`, `stdout`, `stderr`. Is no error when the exit code is not 0 |
| `machine.start(command, options)` | gives a session when the machine has started it |
| `machine.attach(id, from?, watch?)` | gives a session |
| `machine.sessions()`, `machine.logs(id, from?, max?)`, `machine.stop(id)` | |
| `machine.list(path)`, `machine.readFile(path)`, `machine.writeFile(path, data)` | |
| `session.id`, `session.position` | save both to go on after a restart of your program |
| `session` output | standard output and error, as the language likes it |
| `session` link | tells when the connection is lost and back |
| `session` input | write, and close the input |
| `session.signal("interrupt" or "terminate")` | |
| `session.wait()` | the end |
| `session.stop()` | ends it, through a request of its own, so it also works when input waits |
| `session.detach()` | leaves; the session goes on for its `keep` |

A `command` is a list of arguments, or a text for the shell, which the SDK turns
into `["/bin/sh","-c",text]`, or a task for an agent. Options are those of `start` in the protocol.
`run` keeps the session for 120 seconds without a connection by default, `start`
for 600. Times are seconds in the protocol, and what is usual in the language.

`session.position` is the position after the last output that the program
**got** from the SDK, not that the SDK has read. So nothing is lost when the
program stops in between.

## Tests

`sdk/testing/machine.sh` runs a command with a private SSH server and a paired
machine called `box`. See there for the variables. Each SDK proves with it, at
least:

- `run`: bytes of both outputs, exit code, `dir`, `env`, arguments with spaces,
  quotes, `$`, an empty one, and text in other alphabets
- 5 MB through `cat` come back the same
- a program that never reads its input, and gets 5 MB: `wait` still gives its end
- write, read and list a file; a missing one is `not_found`
- a session that is left, and found again with its `id` and `position` by another
  `Hop`, without a byte lost or twice
- `signal`, `stop`, `timeout`
- `approval_required` with its id; an unknown machine is `not_found`
- an agent: its arguments, a hidden key, `continue`, and no login is `forbidden`
- hop missing: `hop_failed`
