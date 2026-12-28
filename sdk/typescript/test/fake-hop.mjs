#!/usr/bin/env node
// Behaves like a hop that is broken in some way. The way is the --home.
import { appendFileSync, readFileSync } from "node:fs"
import { createInterface } from "node:readline"
import { setTimeout as sleep } from "node:timers/promises"

const [how, file] = process.argv[3].split(":")
const say = text => new Promise(done => process.stdout.write(text, done))
const line = value => say(JSON.stringify(value) + "\n")
const out = (text, pos) => ({ out: Buffer.from(text).toString("base64"), pos })
const input = createInterface({ input: process.stdin })[Symbol.asyncIterator]()
const request = JSON.parse((await input.next()).value)
const session = { v: 1, session: "00112233445566aa" }

switch (how) {
  case "not-json":
    await line(session)
    await say("panic: oh no\n")
    await sleep(60_000)
    break
  case "unknown":
    await say('{"news":1}\n5\nnull\n"text"\n[]\n{}\n')
    await line({ ...session, color: "red" })
    await line({ ...out("a", 1), extra: { deep: [1] } })
    await line({ took: 5 })
    await line({ out: "", pos: 3 })
    await line({ end: { reason: "new_reason", code: 7, more: true }, pos: 1 })
    break
  case "unknown-code":
    await line({ error: { code: "brand_new", message: "something new", help: "x" } })
    break
  case "crash":
    await line(session)
    await line(out("before", 6))
    await say('{"out":"aGF')
    await new Promise(done => process.stderr.write("x".repeat(9000) + " panic: ü broke\n", done))
    process.exit(2)
  case "overtaken": // the first stop comes before the machine knows the session
    if (request.op !== "stop") {
      await sleep(60_000)
      break
    }
    appendFileSync(file, request.session + "\n")
    await line(readFileSync(file, "utf8").split("\n").length > 2 ? { ok: {} } : { error: { code: "not_found", message: "no session" } })
    break
  case "silent-exit":
    break
  case "cut": {
    // An error with letters of two bytes, and output, byte by byte.
    await line(session)
    for (const byte of Buffer.from(JSON.stringify({ link: "lost", note: "äöü" }) + "\n")) await say(Buffer.from([byte]))
    const text = Buffer.from("grüße, 世界")
    for (let i = 0; i < text.length; i++) await line({ out: text.subarray(i, i + 1).toString("base64"), pos: i + 1 })
    await line({ end: { reason: "exit", code: 0, message: "schön" } })
    break
  }
  case "cut-error":
    for (const byte of Buffer.from(JSON.stringify({ error: { code: "internal", message: "größer 世界" } }) + "\n")) await say(Buffer.from([byte]))
    break
  case "long":
    await line({ ok: { data: Buffer.alloc(5 << 20, "x").toString("base64") } })
    break
  case "too-long":
    for (let i = 0; i < 10; i++) await say("x".repeat(1 << 20))
    await sleep(60_000)
    break
  case "slow":
    await sleep(60_000)
    break
  case "deaf": // reads no input, and doesn't care about its end or a polite signal
    process.on("SIGTERM", () => {})
    process.stdin.pause()
    await line(session)
    await sleep(60_000)
    break
  case "ends-early": // the session ends while input is on its way
    await line(session)
    await input.next()
    await line({ end: { reason: "exit", code: 0 } })
    break
  case "both":
    await line(session)
    for (let i = 1; i <= 200; i++) {
      const data = Buffer.alloc(10_000, i % 2 ? "o" : "e").toString("base64")
      await line({ [i % 2 ? "out" : "err"]: data, pos: i })
    }
    await line({ end: { reason: "exit", code: 0 } })
    break
  case "approval":
    await line({ error: { code: "approval_required", message: "needs approval", approval: "5b8e02c1" } })
    break
  case "chosen": // a selector became a machine, and stop must go there
    if (request.op === "stop") await line(request.machine === "pi" ? { ok: {} } : { error: { code: "not_found", message: request.machine } })
    else {
      await line({ ...session, machine: "pi" })
      await line({ end: { reason: "exit", code: 0 } })
    }
    break
  case "news":
    await line({ machine: "box", event: { type: "weather" } })
    await line({ machine: "box", event: { type: "state", sessions: [], approvals: [], new: 1 } })
    await line({ machine: "box", link: "shaky" })
    await line({ machine: "box", link: "lost" })
    await line({ machine: "pi", error: { code: "no_access", message: "revoked" } })
    await line({ machine: "box", event: { type: "approval", approval: { id: "5b8e02c1", command: ["x"], expires: "2026-12-27T14:00:00Z" } } })
    await line({ error: { code: "no_access", message: "all are gone" } })
    break
  case "watching": // goes on until its input closes
    await line({ machine: "box", event: { type: "state", sessions: [], approvals: [] } })
    for await (const _ of { [Symbol.asyncIterator]: () => input }) continue
    await line({ ok: {} })
    break
  case "sessions": // a job after a restart of the machine
    await line({ ok: { sessions: [{ id: "b".repeat(16), command: ["true"], dir: "/", state: "running", started: "2026-12-28T10:00:00Z", talk: "t", replaces: "a".repeat(16) }] } })
    break
  case "echo": // tells what it was asked
    await line({ ok: { name: JSON.stringify(request) } })
    break
}
process.exit()
