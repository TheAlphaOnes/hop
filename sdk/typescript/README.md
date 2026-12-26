# hop-client

Run commands on your other computers from Node 22 or newer, through the
[hop](../../README.md) program. No dependencies. It is not on npm yet: run
`pnpm install && pnpm build` here, and `pnpm add <this folder>` in your project.

```ts
import { Hop, HopError } from "hop-client"

const hop = new Hop() // or { program: "/opt/homebrew/bin/hop", home: "..." }
const box = hop.machine("box")

const { end, stdout } = await box.run(["git", "log", "-1"], { dir: "app", timeoutSeconds: 60 })
if (end.reason === "exit" && end.code === 0) console.log(stdout.toString())
```

Desktop apps often have a short `PATH`, so give them the full path of hop. A text
instead of a list goes to `/bin/sh`. Look at `reason` too: a command that ran out
of time can have the code 0. Each request takes an AbortSignal as `signal`; for
`run`, an abort also stops the command.

## Talk to a remote agent as JSON lines

```ts
import { createInterface } from "node:readline"
import { Readable } from "node:stream"

await using agent = await box.start(["my-agent", "--json"], { input: true })
agent.stdin.write(JSON.stringify({ type: "hello" }) + "\n")

for await (const line of createInterface({ input: Readable.fromWeb(agent.stdout) })) {
  const message = JSON.parse(line)
  if (message.type === "done") agent.stdin.end()
}
console.log(await agent.wait())
```

A session has one reader: `stdout` and `stderr`, or the events below. A stream that
you never ask for, such as `stderr` here, is thrown away. If you ask for both, read
both at the same time, because an unread one holds up the other, and `wait()` too.
`wait()` without any reader throws all output away.

## Hand over a whole task

```ts
const job = await box.start({ agent: "claude", task: "Fix the failing tests", branch: true }, { dir: "app", keepSeconds: 86400 })
for await (const event of job) if (event.type === "stdout") process.stdout.write(event.data)
const { branch } = (await box.sessions()).find(s => s.id === job.id)!
console.log(`git fetch hop://box/app ${branch}`)
```

The owner prepares the agent once, with `hop login claude` on the machine. It runs
without questions, in the sandbox, and never sees the key. `continue: job.id` goes on
with the same talk.

## Go on after a restart

```ts
const session = await box.start("make all", { keepSeconds: 3600 })
for await (const event of session) {
  if (event.type === "link") console.log("connection", event.state) // lost, back
  else process.stdout.write(event.data)
  await save({ id: session.id, position: session.position })
}

// Later, in a new process:
const { id, position } = await load()
const again = await box.attach(id, { from: position })
```

`position` counts only what you got, so no output is lost or comes twice. `detach()`
and `await using` leave a session, `stop()` ends it. Input from just before leaving
can be lost, so wait for an answer of the command first.

## Handle an approval

Only the owner can approve a command outside of the sandbox, at the machine.
```ts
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

A `HopError` has a `code` of the [protocol](../../docs/protocol.md), or `hop_failed`
(hop is missing or broke) or `detached` (you left). Tests: `../testing/machine.sh pnpm test`.
