# hop-machines

Run commands, coding agents and long-lived processes on your servers, containers
and other computers from Node.js, through [hop](https://github.com/TheAlphaOnes/hop).
Commands go on when the connection breaks, and no output is lost. No dependencies.

## Install

```sh
npm install hop-machines
```

It needs Node.js 22 or newer and the `hop` program:

```sh
curl -fsSL https://raw.githubusercontent.com/TheAlphaOnes/hop/master/install.sh | sh
hop add root@203.0.113.5     # installs hop there and pairs it, through SSH
```

For Homebrew, Windows and machines without SSH, see
[Install](https://github.com/TheAlphaOnes/hop#install) and
[Quick start](https://github.com/TheAlphaOnes/hop#quick-start). `hop` must be on
`PATH`, or pass its full path as `program`. Desktop apps often have a short
`PATH`.

## Quick start

```ts
import { Hop } from "hop-machines"

const hop = new Hop() // or { program: "/opt/homebrew/bin/hop", home: "..." }
const box = hop.machine("box")

const { end, stdout, stderr } = await box.run(["git", "log", "-1"], { dir: "app", timeoutSeconds: 60 })
if (end.ok) console.log(stdout.toString())
else console.error(`failed: ${end.reason} (code ${end.code})`, stderr.toString())
```

- A list of arguments runs directly. A string runs through `/bin/sh -c`.
- `dir` is a folder in the machine's shared folder.
- `run()` waits for the end. A non-zero exit code is not an error: check
  `end.ok`, which is true only when `end.reason === "exit"` and `end.code === 0`.
  A timeout can have `code: 0`, so check `end.reason` too.
- Request methods take an `AbortSignal` as `signal`. For `run()`, an abort also
  stops the command on the machine.
- `box.info()`, `box.list()`, `box.readFile()`, `box.writeFile()`,
  `box.sessions()`, `box.logs()`, and `box.stop()` are also available.
  `hop.machines()`, `hop.add(code)`, and `hop.remove(name)` manage machines.
  `hop.add(code)` returns the paired `Machine`.

## Stream output and talk to a child process

```ts
import { createInterface } from "node:readline"
import { Readable } from "node:stream"

const agent = await box.start(["my-agent", "--json"], { input: true })
try {
  agent.stdin.write(JSON.stringify({ type: "hello" }) + "\n")
  for await (const line of createInterface({ input: Readable.fromWeb(agent.stdout) })) {
    const message = JSON.parse(line)
    if (message.type === "done") agent.stdin.end()
  }
  console.log(await agent.wait())
} finally {
  await agent.detach()
}
```

A session has one reader: either `for await (const event of session)` (stdout,
stderr, and connection events in order), or `session.stdout` and
`session.stderr` as web streams. A stream that you never ask for, such as
`stderr` here, is thrown away. If you ask for both, read both at the same time:
an unread one holds up the other and `wait()`. `wait()` without any reader
throws all output away.

`session.stdin` is writable only when the session was started with
`{ input: true }`. Use `session.sendSignal("interrupt" | "terminate")` to signal
the command, `session.stop()` to end it, and `session.detach()` to leave it
running for `keepSeconds` (one week by default). `Session` also implements
`Symbol.asyncDispose`, so `await using` works on Node 24 and newer.

## Hand over a task to a coding agent

```ts
const job = await box.start(
  { agent: "claude", task: "Fix the failing tests", branch: true },
  { dir: "app", keepSeconds: 86400 },
)
for await (const event of job) {
  if (event.type === "stdout") process.stdout.write(event.data)
}
const { branch } = (await box.sessions()).find(s => s.id === job.id)!
console.log(`git fetch hop://box/app ${branch}`)
```

The owner prepares the agent once with `hop login claude` on the machine. It
runs without questions, in the sandbox, and never sees the key.

- `branch: true` needs `dir`. The work lands on a `hop/...` branch in a worktree
  beside the repository, and the branch name is in `sessions()`.
- `continue: job.id` continues the same conversation in its folder and branch.
- `browser: true` gives it a browser on the machine, to look at the web app it
  works on.
- `restart: true` in the options of `start` lets it go on with its talk after the machine
  restarted. A command starts again, so only for what may run twice.
- `machines: true` lets it work on the machines that its own is linked to with
  `hop link`.
- Other `AgentTask` fields: `model`, `budget` (US dollars, Claude only), and
  `json` (the agent's events as JSON lines instead of text). `agent` can be
  `"claude"`, `"codex"`, or another name the machine knows.
- `box.run(task)` works too when you only need the final output.

## Continue after a restart

```ts
const session = await box.start("make all", { keepSeconds: 3600 })
for await (const event of session) {
  if (event.type === "link") console.log("connection", event.state) // "lost" or "back"
  else process.stdout.write(event.data)
  await save({ id: session.id, position: session.position })
}

// Later, in a new process:
const { id, position } = await load()
const again = await box.attach(id, { from: position })
for await (const event of again) {
  if (event.type !== "link") process.stdout.write(event.data)
}
console.log(await again.wait())
```

`position` counts only what you received, so nothing is lost or delivered twice
when you attach with `from`. `detach()` leaves the session running for
`keepSeconds`; `stop()` ends it. Input that was still on its way when you left
can be lost, so wait for the command to answer before leaving.

`box.attach(id, { watch: true })` only observes and takes the session from
nobody. `box.logs(id, { from, max })` reads output without attaching.

## Approvals

Only the owner can approve a command outside the sandbox, at the machine.
`host: true` runs outside the sandbox; with `mode full` it runs without asking.

```ts
import { HopError } from "hop-machines"

async function runOnHost(command: string[]) {
  for (;;) {
    try {
      return await box.run(command, { host: true })
    } catch (error) {
      if (!(error instanceof HopError) || error.code !== "approval_required") throw error
      console.log(`On that machine, run: hop approve ${error.approval}`)
      await new Promise(done => setTimeout(done, 5000)) // then the same command again
    }
  }
}
```

Each approval is for one run. Send the same request again after the owner
approves it.

## Errors

- A command that runs and exits non-zero is not an error. `run()` resolves with
  `end.ok === false`, `end.reason`, and `end.code`. `end.ok` is true only when
  `end.reason === "exit"` and `end.code === 0`.
- `HopError` is thrown for everything else:
  - `error.code` is a protocol code such as `not_found`, `forbidden`, `limit`,
    `bad_request`, `unavailable`, `internal`, `approval_required`, `no_access`,
    `version`, `unreachable`, or `wrong_host_key`. See
    [the protocol](https://github.com/TheAlphaOnes/hop/blob/master/docs/protocol.md#answer).
  - `error.code === "hop_failed"` means `hop` is missing, crashed, or sent
    something the SDK could not read.
  - `error.code === "detached"` means this program left the session, for example
    through `detach()`.
  - `error.approval` is set when `error.code === "approval_required"`.
- Passing `signal` rejects with the signal's reason (`AbortError`, or
  `TimeoutError` for `AbortSignal.timeout`) when aborted.

## Work on it

In [this folder](https://github.com/TheAlphaOnes/hop/tree/master/sdk/typescript)
of the repository:

```sh
pnpm install
pnpm build
pnpm test
```

With a real machine (needs `sshd` on this computer):

```sh
../testing/machine.sh pnpm test
```
