# SDKs

The TypeScript, Go and Rust SDKs let your own program use hop: run commands and
agents on your other computers, keep sessions alive across disconnects, move
files, and resume after a restart. They live in [`sdk/`](../sdk/README.md).

## How they work

Each SDK is a thin client over `hop api`. Every request starts one `hop api`
process on your computer, sends one JSON request line, reads JSON lines back,
and waits for the process to exit. The protocol is in
[protocol.md](protocol.md#for-programs-hop-api).

hop does the rest: SSH, keys, reconnection, session positions, approvals and
sandboxing. The SDKs open no connections and hold no keys or secrets. Keys and
paired machines stay in hop's home (`~/.hop`, or the `home` you pass). `hop`
must be installed on the computer running your program and paired with the
machine (`hop add`). The SDK runs `hop` from `PATH` by default, or the program
path you give it; `home` becomes `--home`. No shell starts it.

No SDK function approves a command or changes rights. Only the machine's owner
does that, at the machine (`hop approve`, `hop mode`, `hop revoke`). A call that
needs approval fails with `approval_required` and an `approval` id; after the
owner approves, send the same request again.

## Install and use

The TypeScript SDK is on npm. The Rust crate and the Go module come straight from
this repository.

| Language | Package | Requirements | Install |
|---|---|---|---|
| TypeScript | npm `hop-machines` | Node 22 or newer, ESM, no runtime dependencies | `npm install hop-machines` |
| Go | module `github.com/TheAlphaOnes/hop/sdk/go` | Go 1.24, no dependencies | `go get github.com/TheAlphaOnes/hop/sdk/go@master` |
| Rust | crate `hop-client` | Rust 1.88, edition 2024, `serde` and `serde_json` only | `cargo add hop-client --git https://github.com/TheAlphaOnes/hop` |

Language guides:

- [TypeScript SDK](../sdk/typescript/README.md)
- [Go SDK](../sdk/go/README.md)
- [Rust SDK](../sdk/rust/README.md)

## Shared design rules

1. **No runtime dependencies**, except `serde` and `serde_json` for Rust. Tests
   may have more.
2. **One process per request.** Each request starts `hop api`; the program is
   `hop` from `PATH` or the path you give, and `home` becomes `--home`. No shell
   starts it. Every `hop api` process is waited for, so no zombies.
3. **One error type.** `HopError` (TypeScript), `*hop.Error` (Go) and
   `hop_client::Error` (Rust) carry `code`, `message` and `approval`. Unknown
   codes stay as they are. When hop is missing or breaks, the code is
   `hop_failed`, the message ends with the end of hop's error output, and it
   includes an install hint. Leaving a session gives `detached` (Go:
   `ErrDetached`).
4. **Unknown fields and lines are ignored.** New fields, lines, end reasons and
   error codes from a newer hop do not break an older SDK.
5. **Output is bytes.** Text is a convenience, and is never cut inside a
   character.
6. **Nobody waits forever.** Input waits when the program does not read (the
   pipe of `hop api` is full), and output that nobody reads makes hop wait, not
   grow. An ended or broken `hop api` ends every call that waits for it.
7. **No SDK function approves a command or changes rights.** Only the owner does
   that, at the machine.
8. **Lines can be long:** up to 8 MiB.
9. **`add` returns a `Machine`.** Pairing gives you a ready `Machine`;
   `machine(name)` does not connect or check the name.
10. **`run` returns `end`, `stdout` and `stderr`.** A non-zero exit code is not
    an error. `End` has `reason`, `code`, `message` and an explicit success
    check: `end.ok` (TypeScript), `end.Success()` (Go), `end.success()` (Rust).
    Success means `reason == "exit"` and `code == 0`; a timeout or stop can
    carry code 0 or a meaningless code, so do not test `code` alone.
11. **Cancellation stops the command on the machine.** In TypeScript,
    `AbortSignal` (`signal`) cancels a request; aborting `run` stops the command
    on the machine, and aborting `start` before the session starts stops a
    command that started anyway unless you chose the `id`. In Go,
    `context.Context` does the same for `Run`; for `Start` and `Attach` it only
    covers starting the session (if it ends before the session starts, a command
    that started anyway is stopped unless you chose the `id`). Rust has no
    cancellation token; use `Options.timeout` to stop a command after a duration
    and `wait_timeout` to bound waiting.
12. **Sessions survive disconnects.** A session lives on for its `keep` (default
    a week) without a connection, and can be reattached by `id` and `position`.
    `position` counts only output the program got, so nothing is lost or
    duplicated. `logs` reads output without taking the session; `watch` attaches
    read-only without taking it over.

## Language naming and idioms

The names follow the language: `readFile`, `ReadFile`, `read_file`.

### Client, machines and files

| Operation | TypeScript | Go | Rust |
|---|---|---|---|
| Client | `new Hop({ program, home })` | `&hop.Hop{Program, Home}` | `Hop { program, home }` or `Hop::default()` |
| Version | `hop.version()` | `hop.Version(ctx)` | `hop.version()` |
| Machines | `hop.machines()` | `hop.Machines(ctx)` | `hop.machines()` |
| Pair | `hop.add(code, { name })` returns `Machine` | `hop.Add(ctx, code, name)` returns `(*Machine, error)` | `hop.add(code, Some(name))` returns `Result<Machine, Error>` |
| Unpair | `hop.remove(name)` | `hop.Remove(ctx, name)` | `hop.remove(name)` |
| News | `hop.watch({ machines, signal })` | `hop.Watch(ctx, machines...)` | `hop.watch(&[machines])` |
| Machine handle | `hop.machine(name)` | `hop.Machine(name)` | `hop.machine(name)` |
| Info | `machine.info()` | `machine.Info(ctx)` | `machine.info()` |
| Run | `machine.run(command, options)` | `machine.Run(ctx, command, options)` | `machine.run(command, options)` |
| Start | `machine.start(command, options)` | `machine.Start(ctx, command, options)` | `machine.start(command, options)` |
| Attach | `machine.attach(id, { from, watch })` | `machine.Attach(ctx, id, from, Options{Watch: ...})` | `machine.attach(id, from)` or `machine.watch(id, from)` |
| Sessions | `machine.sessions()` | `machine.Sessions(ctx)` | `machine.sessions()` |
| Logs | `machine.logs(id, { from, max })` | `machine.Logs(ctx, id, from, max)` | `machine.logs(id, from, max)` |
| Stop | `machine.stop(id)` | `machine.Stop(ctx, id)` | `machine.stop(id)` |
| List | `machine.list(path)` | `machine.List(ctx, path)` | `machine.list(path)` |
| Read file | `machine.readFile(path)` | `machine.ReadFile(ctx, path)` | `machine.read_file(path)` |
| Write file | `machine.writeFile(path, data)` | `machine.WriteFile(ctx, path, data)` | `machine.write_file(path, data)` |

### Sessions, commands and errors

| Operation | TypeScript | Go | Rust |
|---|---|---|---|
| Command | `string` (shell), `string[]`, or `AgentTask` | `[]string`, `hop.Shell(text)`, or `Options.Agent` | `&str` (shell), `[T; N]`/`Vec<T>`, or `Agent` |
| Options | `StartOptions`, `RunOptions`, `AttachOptions` | `hop.Options` | `Options` |
| Output | `for await (const event of session)`, `session.stdout`, `session.stderr` | `Options.Stdout`/`Stderr` (`io.Writer`), or `Pipe` + `session.Next(ctx)` / `session.Stdout`/`Stderr` | `session.take_output()` iterator, `.lines()` |
| Input | `session.stdin` (`Writable`, `.end()`) | `Options.Stdin` (`io.Reader`), or `Pipe` + `session.Stdin` (`io.WriteCloser`) | `Options.stdin` (`Input::Empty` / `Data` / `Open`), `session.take_stdin()` |
| Link | `{ type: "link", state: "lost" \| "back" }` | `Options.OnLink(func(connected bool))` | `Event::Link(Link::Lost \| Link::Back)`, `session.connected()` |
| Signal | `session.sendSignal("interrupt" \| "terminate")` | `session.Signal(hop.Interrupt \| hop.Terminate)` | `session.signal(Signal::Interrupt \| Signal::Terminate)` |
| Wait | `session.wait()` | `session.Wait(ctx)` | `session.wait()` or `session.wait_timeout(d)` |
| Stop session | `session.stop()` | `session.Stop(ctx)` | `session.stop()` |
| Detach | `session.detach()` or `await using` | `session.Detach()` | `session.detach()` or drop |
| Position | `session.position` | `session.Position()` | `session.position()` |
| ID | `session.id` | `session.ID` | `session.id()` |
| End success | `end.ok` | `end.Success()` | `end.success()` |
| Error | `HopError` (`code`, `message`, `approval`) | `*hop.Error` (`Code`, `Message`, `Approval`) | `hop_client::Error` (`code()`, `message()`, `approval()`) |
| Error codes | strings | `hop.Code...` constants | `ErrorCode` enum |
| Cancellation | `AbortSignal` (`signal`) | `context.Context` | `Options.timeout`, `wait_timeout` |

## Features

- **Pairing and machines:** `version`, `machines` (with `seen`, when each last answered), `add` (returns a `Machine`),
  `remove`, and `machine` (does not connect).
- **Commands and sessions:** `run` waits for the end and collects output;
  `start` returns a session once the machine has started it; `attach` resumes by
  `id` and `position`; `sessions`, `logs` and `stop` manage them.
- **Live control:** `signal` (`interrupt` or `terminate`), `stop` (works even
  when input is blocked), `detach` (leave the session running for its `keep`),
  and `wait`.
- **Reconnect:** `link` events report `lost` and `back`; output is not lost, only
  late. Save `id` and `position` to resume after a restart.
- **Restart of the machine:** `restart` in the options of `start` (`Restart` in Go) starts the command again after it, so only
  for what may run twice; an agent goes on with its talk. The new session has `replaces`. Without somebody who would start it, `unavailable`.
- **Files:** `list`, `readFile` and `writeFile` in the shared folder, up to
  4 MiB. Writes replace the file at once and create missing folders. Paths are
  relative to the shared folder unless the machine has `full` rights and the
  path is absolute. `list` returns up to 5000 entries and sets `more` when some
  are left out.
- **Agents:** pass an agent task (`claude` or `codex`) with `task`, `model`,
  `branch`, `continue`, `budget`, `json`, `browser` and `machines`. The owner prepares the agent once
  with `hop login` on the machine; it runs in the sandbox and never sees the
  key.
- **Approvals:** a command outside the sandbox fails with `approval_required`
  and an `approval` id. The owner runs `hop approve <id>` on the machine, then
  you send the same request again. Each approval is for one run.
- **Host commands:** `host: true` runs outside the sandbox. The owner approves
  each command unless the machine has `full` rights. Outside the sandbox
  (without `full` rights), `env` and `logins` are refused.
- **Errors:** one error type with `code`, `message` and `approval`;
  `hop_failed` when hop is missing or breaks, with an install hint.

## News from all machines

`watch` is on the client, not on one machine. It tells what starts, ends and waits for a yes, on the named machines or
on all of them, for the sidebar of a program. To wait for one job, use its session. Leaving ends the `hop api` process.

```ts
for await (const news of hop.watch()) if (news.type === "ended") console.log(news.machine, news.session.id)
```

```go
for news, err := range h.Watch(ctx) {
	if err != nil {
		return err
	}
	if news.Type == "ended" {
		fmt.Println(news.Machine, news.Session.ID)
	}
}
```

```rust
for news in hop.watch(&[])? {
    if let News::Ended { machine, session } = news? {
        println!("{machine} {}", session.id);
    }
}
```

The first news of a machine is its state, and again after a lost connection, between a `link` back and what follows.
After that state comes what ended while the connection was lost, as usual `ended` news.
An error of one machine is news of type `error` (`News::Error` in Rust) and ends only that one. An error that ends the
watch is thrown (TypeScript) or is the last item (Go, Rust). Types of news that the SDK does not know are left out.
In Rust, `next` waits, and dropping the watch ends it. Fields: [protocol.md](protocol.md#watch).

## Let hop choose the machine

`machine("@linux")` or another selector (see the [guide](guide.md#let-hop-choose-the-machine)) starts on the least busy
machine that fits. The session says which one it became, `session.machine` (TypeScript), `session.Machine` (Go) or
`session.machine()` (Rust), and its `stop` goes there. Use `machine(session.machine)` for all else, and to send a start
again with the same `id`. Only `start` and `run` take a selector. If you give up a `start` with a selector before the
session is there, the SDK does not know where it went, so it can't stop it there.

## Details worth knowing

- **Commands** are a list of arguments (no shell sees them), a text for
  `/bin/sh -c`, or an agent task. Go takes `[]string` and has `hop.Shell(text)`;
  Rust takes `&str` for the shell, arrays or vectors for arguments, and `Agent`.
- **Options** are `dir`, `env`, `host`, `logins`, `keep`, `timeout`,
  `input`/`stdin`, `id` and `watch`. Times are seconds in the protocol and
  language-idiomatic in the SDKs: TypeScript takes whole seconds as numbers
  (`keepSeconds`, `timeoutSeconds`); Go takes `Keep`/`Timeout` (`time.Duration`);
  Rust takes `keep: Option<Duration>` and `timeout: Duration`. Go and Rust round
  up to whole seconds. The default `keep` is a week and the default `timeout` is
  never. A zero `keep` ends the session with the connection in TypeScript and
  Rust (`Some(Duration::ZERO)`); in Go, `Keep` below 0 does that, and 0 means
  the default week. A zero `timeout` means never in all three.
- **Agents** use the protocol field names in TypeScript (`agent`, `task`,
  `continue`, ...); Go uses `Options.Agent` (`hop.Agent{Name, Task, Continue,
  ...}`) and Rust uses `Agent` (`name`, `task`, `continues`, ...).
- **`position`** is the position after the last output the program **got**, not
  what the SDK has read. Save `id` and `position` to resume after a restart;
  `logs` returns the `position` for the next `from`.
- **`watch`** attaches read-only: it takes the session from nobody, has no
  input, and signals from it are ignored.
- **`stop`** uses its own request, so it works when input waits. **`signal`**
  goes the same way as input, so it waits behind input the program does not
  read.
- **`detach`** leaves the session running for its `keep`; input still on its way
  can be lost, so wait for an answer first. In TypeScript, `await using` needs
  Node 24 or newer; `detach()` works on Node 22. In Rust, dropping a session
  detaches it, and dropping `Stdin` closes input.
- **Output reading:** TypeScript sessions have one reader (the async iterator,
  or `stdout` and `stderr`); a stream you never ask for is thrown away, and if
  you ask for both, read both at the same time. In Go, non-`Pipe` writers never
  hold anything up; `Pipe` output must be read or the session never ends; with
  both pipes, read them concurrently or use `Next`. In Rust, output is read only
  when asked; while nobody reads, hop waits; read or drop output before `wait`.
- **`id`** is 16 to 64 random hex digits. Starting the same command twice with
  the same `id` starts one process.

## Tests

`sdk/testing/machine.sh <cmd>` runs a command with a private SSH server on this
computer and a paired machine called `box`. It builds `hop` if `HOP_BIN` is not
set, and exports `HOP_BIN`, `HOP_HOME`, `HOP_TARGET`, `HOP_FOLDER`, `HOP_PORT`
and `HOP_SSHD_PID`. See the script for details.

```sh
cd sdk/typescript && ../testing/machine.sh pnpm test
cd sdk/go && ../testing/machine.sh go test ./...
cd sdk/rust && ../testing/machine.sh cargo test --offline
```

Each SDK proves with it, at least:

- `run`: bytes of both outputs, exit code, `dir`, `env`, arguments with spaces,
  quotes, `$`, an empty one, and text in other alphabets
- 5 MB through `cat` come back the same
- a program that never reads its input, and gets 5 MB: `wait` still gives its end
- write, read and list a file; a missing one is `not_found`
- a session that is left, and found again with its `id` and `position` by
  another `Hop`, without a byte lost or twice
- `signal`, `stop`, `timeout`
- `approval_required` with its id; an unknown machine is `not_found`
- an agent: its arguments, a hidden key, `continue`, and no login is `forbidden`
- hop missing: `hop_failed` (with an install hint in the message)
- no `hop api` process is left behind

## More

- [SDK index](../sdk/README.md)
- [TypeScript SDK](../sdk/typescript/README.md)
- [Go SDK](../sdk/go/README.md)
- [Rust SDK](../sdk/rust/README.md)
- [Protocol, including `hop api`](protocol.md#for-programs-hop-api)
- [Security](security.md)
