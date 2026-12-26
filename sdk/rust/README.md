# hop for Rust

Runs commands and agents on your other computers. It starts the `hop` program for
each request, which must be installed and [paired](../../README.md) with the machine.
Blocking, without an async runtime. It needs only `serde` and `serde_json`.

## Run a command

```rust,no_run
use hop_client::{Hop, Options};

let machine = Hop::default().machine("box");
let tests = machine.run(["npm", "test"], Options { dir: "app".into(), ..Options::default() })?;
if !tests.end.success() {
    print!("{}", String::from_utf8_lossy(&tests.stderr));
}
machine.run("git log | head", Options::default())?; // a text is for the shell
# Ok::<(), hop_client::Error>(())
```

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

Both outputs come in one stream, in the right order. It is read only when you ask:
while you don't, hop waits and nothing piles up. So read all of it, or drop it,
before you `wait`. Threads can share a session in an `Arc`.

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

The owner prepares the agent once, with `hop login claude` on the machine. It runs
without questions, in the sandbox, and never sees the key. Its branch is in
`machine.sessions()`: `git fetch hop://box/app <branch>` brings its work back.

## Go on after a restart

When your program ends or drops the session, the agent goes on for its `keep`, 10
minutes by default. Save `session.id()` and `session.position()` while you read.

```rust,no_run
# let (id, position) = ("9f2c41d07ab35e18", 128);
let session = hop_client::Hop::default().machine("box").attach(id, position)?;
for line in session.take_output().unwrap().lines() {
    println!("{line:?}, save {}", session.position());
}
# Ok::<(), hop_client::Error>(())
```

To leave with the input open, call `session.detach()` before you drop the `Stdin`.

## Ask the owner

```rust,no_run
use hop_client::{ErrorCode, Hop, Options};

let options = Options { host: true, ..Options::default() }; // outside the sandbox
match Hop::default().machine("box").run(["brew", "install", "jq"], options) {
    Err(error) if *error.code() == ErrorCode::ApprovalRequired => {
        // Send the same again after that. Each approval is for one run.
        println!("Run on that machine: hop approve {}", error.approval().unwrap_or_default());
    }
    other => println!("{:?}", other?.end),
}
# Ok::<(), hop_client::Error>(())
```
