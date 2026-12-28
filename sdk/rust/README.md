# hop-client

Run commands and coding agents on your other computers with [hop](../../README.md).
The SDK starts the `hop` program for each request, so the machine does the work
and the crate stays small.

- **Blocking and synchronous.** No async runtime and no background event loop.
  Calls return when they have their answer. Threads can share a [`Session`] in
  an `Arc`.
- **Two dependencies.** Only `serde` and `serde_json`.
- **One error type.** [`Error`] has a stable [`ErrorCode`] for programs, a
  message for people, and an approval id when the owner must allow a command.

## Install

```sh
cargo add hop-client --git https://github.com/TheAlphaOnes/hop
```

Or on a local checkout:

```toml
[dependencies]
hop-client = { path = "../hop/sdk/rust" }
```

## Prerequisite

Install `hop` on both computers and pair them once. The SDK starts `hop` from
`PATH`; a desktop app with a short `PATH` can set [`Hop::program`] to the full
path. See [Install hop](../../README.md#install) and the
[quick start](../../README.md#quick-start).

```rust,no_run
use hop_client::Hop;

let hop = Hop::default(); // or Hop { program: "/usr/local/bin/hop".into(), home: None }
for machine in hop.machines()? {
    println!("{} at {}:{}", machine.name, machine.address, machine.port);
}
# Ok::<(), hop_client::Error>(())
```

Pairing from code uses the one-time code from `hop share` on the machine:

```rust,no_run
use hop_client::Hop;

let hop = Hop::default();
let machine = hop.add("hop_...", Some("box"))?;
println!("paired with {}", machine.name());
# Ok::<(), hop_client::Error>(())
```

## Quick start

```rust,no_run
use hop_client::{Hop, Options};

let machine = Hop::default().machine("box");
let tests = machine.run(
    ["npm", "test"],
    Options { dir: "app".into(), ..Options::default() },
)?;
if !tests.end.success() {
    eprint!("{}", String::from_utf8_lossy(&tests.stderr));
}
println!("{}", String::from_utf8_lossy(&tests.stdout));

// A string goes through the shell of the machine.
machine.run("git log | head", Options::default())?;
# Ok::<(), hop_client::Error>(())
```

[`Machine::run`] waits for the program and keeps all output in memory. A
non-zero exit code is not an [`Error`]: check [`End::success`] or
[`End::reason`] and [`End::code`]. `End::reason` says why it ended (`exit`,
`signal`, `stopped`, `timeout`, `output_limit`, `failed`, `lost`), and
`End::code` is the exit code or 128 + signal. Use [`Machine::start`] when you
need to stream output or write input while the program runs.

A list of arguments starts the program directly, with no shell. A string becomes
`["/bin/sh", "-c", text]`. [`Options`] sets the folder in the shared folder
(`dir`), environment variables (`env`; hop logs names, never values), input
(`stdin`), timeout (`timeout`; zero means never), and how long the session lives
without a connection (`keep`; one week by default). `Options::id` is your own 16
to 64 hex digit session id; starting the same id twice starts one program. End
options with `..Options::default()` so new fields do not break your code.

## Talk to an agent with JSON lines

```rust,no_run
use hop_client::{Event, Hop, Input, Options};
use std::{io::Write, time::Duration};

let options = Options { stdin: Input::Open, ..Options::default() };
let session = Hop::default().machine("box").start(["my-agent", "--json"], options)?;
let mut stdin = session.take_stdin().unwrap();
let lines = session.take_output().unwrap().lines();
let reader = std::thread::spawn(move || {
    for line in lines {
        match line {
            Event::Stdout(message) => println!("agent: {message}"),
            Event::Stderr(complaint) => eprintln!("{complaint}"),
            Event::Link(change) => eprintln!("connection: {change:?}"),
        }
    }
});
stdin.write_all(b"{\"prompt\":\"hello\"}\n")?; // a whole line at once
drop(stdin); // no more input
if session.wait_timeout(Duration::from_secs(2)).is_none() {
    session.stop()?;
}
println!("{:?}", session.wait()?);
reader.join().unwrap();
# Ok::<(), Box<dyn std::error::Error>>(())
```

Both outputs come in one stream, in the order in which they happened. It is read
only when you ask: while you do not, hop waits and nothing piles up. So read all
of it, or drop it, before you call [`Session::wait`]. [`Session::wait_timeout`]
returns `None` after the given time; [`Session::wait`] waits for the end. Threads
can share a [`Session`] in an `Arc`.

[`Output`] gives raw bytes; [`Output::lines`] cuts them into lines of text
without their line ends, and never inside a UTF-8 character. [`Event::Link`]
tells you when the connection is lost and back; output is never lost by that,
only late. [`Session::connected`] gives the current state. [`Stdin`] has no
buffer, so write whole messages or wrap it in a
[`BufWriter`](std::io::BufWriter). `take_stdin` and `take_output` each give one
handle and return `None` when it was already taken; `take_output` also returns
`None` after [`Session::wait`] has thrown the output away. [`Input::Data`] sends
bytes and closes the input; [`Input::Open`] lets you write through [`Stdin`];
[`Input::Empty`] is the default.

## Hand over a whole task

```rust,no_run
use hop_client::{Agent, Hop, Options};

let machine = Hop::default().machine("box");
let task = Agent {
    name: "claude".into(),
    task: "Fix the failing tests".into(),
    branch: true,
    ..Agent::default()
};
let done = machine.run(task, Options { dir: "app".into(), ..Options::default() })?;
println!("{}", String::from_utf8_lossy(&done.stdout));
# Ok::<(), hop_client::Error>(())
```

The owner prepares the agent once, with `hop login claude` on the machine. It
runs without questions, in the sandbox, and never sees the key. Its branch is in
[`Machine::sessions`]: `git fetch hop://box/app <branch>` brings its work back.
`Agent::branch` needs `Options::dir`. Set `Agent::json` for the agent's own
JSON-lines events, `Agent::browser` to let it look at the web app it works on, `Agent::machines` to let it use linked machines, `Options::restart` to let it go on after the machine restarted, `Agent::model` and `Agent::budget` (Claude only) to limit it,
and `Agent::continues` to an earlier session id to continue the same
conversation. For a plain command, `Options::logins` gives it the same hidden
login.

## Go on after a restart

When your program ends or drops the session, the agent goes on for its `keep`, a
week by default. Save [`Session::id`] and [`Session::position`] while you read.

```rust,no_run
# let (id, position) = ("9f2c41d07ab35e18", 128);
let session = hop_client::Hop::default().machine("box").attach(id, position)?;
for line in session.take_output().unwrap().lines() {
    println!("{line:?}, save {}", session.position());
}
# Ok::<(), hop_client::Error>(())
```

`position` counts only output that your program got, so nothing is lost or comes
twice when you attach again. [`Machine::attach`] takes the session from any
previous reader; [`Machine::watch`] only observes it. To leave with the input
open, call [`Session::detach`] before you drop the [`Stdin`]. Dropping a
[`Session`] detaches it too. [`Machine::logs`] reads output without attaching.
[`Lines::position`] gives the same position from a reader thread.

## Approvals

Commands run in the sandbox by default. `Options { host: true }` runs outside the
sandbox, and the owner must approve each command on the machine:

```rust,no_run
use hop_client::{ErrorCode, Hop, Options};

let options = Options { host: true, ..Options::default() }; // outside the sandbox
match Hop::default().machine("box").run(["brew", "install", "jq"], options) {
    Err(error) if *error.code() == ErrorCode::ApprovalRequired => {
        // Send the same request again after the owner approves it.
        // Each approval is for one run.
        println!("Run on that machine: hop approve {}", error.approval().unwrap_or_default());
    }
    other => println!("{:?}", other?.end),
}
# Ok::<(), hop_client::Error>(())
```

No SDK function approves a command or changes rights. Only the owner does that,
at the machine. With `full` rights, host commands run without asking; with
`sandbox` or `read-only` rights, they are not allowed. Host commands cannot set
`env` or use `logins`.

## Error handling

Every fallible call returns `Result<T, Error>`. [`Error`] has:

- [`Error::code`]: a stable [`ErrorCode`] for programs. Codes that this version
  does not know stay as [`ErrorCode::Other`]; [`ErrorCode::as_str`] gives the
  protocol word.
- [`Error::message`]: text for people.
- [`Error::approval`]: the id for `hop approve`, when the code is
  [`ErrorCode::ApprovalRequired`].

```rust,no_run
use hop_client::{ErrorCode, Hop, Options};

let result = Hop::default().machine("box").run(["true"], Options::default());
match result {
    Ok(done) => println!("exit: {:?}", done.end),
    Err(error) => match error.code() {
        ErrorCode::HopFailed => eprintln!("hop is missing or broke: {}", error.message()),
        ErrorCode::ApprovalRequired => {
            eprintln!("ask the owner to run: hop approve {}", error.approval().unwrap_or_default());
        }
        ErrorCode::NoAccess => eprintln!("not paired, or access was revoked"),
        ErrorCode::NotFound => eprintln!("no such machine, session or file"),
        ErrorCode::Unreachable => eprintln!("no connection; try again"),
        other => eprintln!("{other}: {}", error.message()),
    },
}
```

`hop_failed` means the local `hop` program is missing, could not start, or broke
(for example, it ended early or sent a broken line); the message includes the end
of hop's error output. `detached` means this program left the session with
[`Session::detach`] or by dropping it. A non-zero exit code from the remote
program is not an error: check [`End::success`] or [`End::reason`]. [`Error`]
implements `std::error::Error`, `Display`, and `Clone`.

## More

- [`Hop::version`], [`Hop::machines`], [`Hop::add`], [`Hop::remove`]: version,
  paired machines, and pairing.
- [`Machine::info`]: system, rights, limits, load, and ready agent logins.
- [`Machine::list`], [`Machine::read_file`], [`Machine::write_file`]: files in
  the shared folder, up to 4 MiB.
- [`Machine::sessions`], [`Machine::logs`], [`Machine::watch`],
  [`Machine::stop`]: manage sessions.
- [`Session::signal`], [`Session::stop`], [`Session::detach`]: control a running
  session.
- [`Hop::program`] and [`Hop::home`]: use a specific `hop` binary or `--home`
  folder.

Tests: `cargo test --offline` runs unit, fake-hop, and doc tests. The real-machine
tests need a local SSH server: run `../testing/machine.sh cargo test --offline`
from this folder.
