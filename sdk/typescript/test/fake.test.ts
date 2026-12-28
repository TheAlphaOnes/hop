// What a broken or strange hop does to the SDK, with test/fake-hop.mjs.
import assert from "node:assert/strict"
import { execFile, spawnSync } from "node:child_process"
import { mkdtempSync, readFileSync, rmSync } from "node:fs"
import { tmpdir } from "node:os"
import { join } from "node:path"
import { after, test } from "node:test"
import { setTimeout as sleep } from "node:timers/promises"
import { fileURLToPath } from "node:url"
import { promisify } from "node:util"
import { Hop, HopError, type News, type Session } from "../src/index.ts"

const program = fileURLToPath(new URL("fake-hop.mjs", import.meta.url))
const box = (how: string) => new Hop({ program, home: how }).machine("box")
const failed = (code: string, message: RegExp) => (error: unknown) => {
  assert.ok(error instanceof HopError, String(error))
  assert.equal(error.code, code)
  assert.match(error.message, message)
  return true
}
const text = async (stream: AsyncIterable<Uint8Array>) => {
  const all = []
  for await (const data of stream) all.push(data)
  return Buffer.concat(all).toString()
}

after(() => assert.equal(spawnSync("pgrep", ["-P", String(process.pid)]).stdout.toString(), "", "processes are left"))

test("the stop of an aborted start overtakes it", async t => {
  const dir = mkdtempSync(join(tmpdir(), "hop-ts"))
  t.after(() => rmSync(dir, { recursive: true }))
  await assert.rejects(box(`overtaken:${dir}/stops`).start("true", { signal: AbortSignal.timeout(300) }), { name: "TimeoutError" })
  const [first, second, ...more] = readFileSync(`${dir}/stops`, "utf8").trim().split("\n")
  assert.match(first!, /^[0-9a-f]{32}$/)
  assert.equal(second, first)
  assert.deepEqual(more, [])
})

test("hop is missing", async () => {
  await assert.rejects(new Hop({ program: "/no/such/hop" }).version(), failed("hop_failed", /can't start \/no\/such\/hop.*#install/))
  await assert.rejects(new Hop({ program: "/no/such/hop" }).machine("box").run("true"), failed("hop_failed", /ENOENT/))
})

test("a line that is not JSON", async () => {
  const session = await box("not-json").start("x")
  await assert.rejects(session.wait(), failed("hop_failed", /not valid JSON/))
  const other = await box("not-json").start("x")
  await assert.rejects(text(other.stdout), failed("hop_failed", /not valid JSON/))
})

test("unknown fields, lines, reasons and codes", async () => {
  const { end, stdout } = await box("unknown").run("x")
  assert.equal(stdout.toString(), "a")
  assert.equal(end.reason, "new_reason")
  assert.equal(end.code, 7)
  await assert.rejects(box("unknown-code").info(), failed("brand_new", /something new/))
})

test("hop crashes in the middle", async () => {
  const session = await box("crash").start("x", { input: true })
  const got: string[] = []
  await assert.rejects(async () => {
    for await (const event of session) if (event.type !== "link") got.push(event.data.toString())
  }, failed("hop_failed", /exit code 2.*panic: ü broke$/s))
  assert.deepEqual(got, ["before"])
  assert.equal(session.position, 6)
  await assert.rejects(session.wait(), failed("hop_failed", /exit code 2/))
  // Input after the end neither waits nor crashes the program.
  assert.ok(await new Promise(done => session.stdin.write("x", done)))
  session.sendSignal("interrupt")
  await session.detach()

  // Nobody looks at these, and that is no unhandled rejection.
  const unread = await box("crash").start("x")
  void unread.stdout
  await box("crash").start("x")
  await sleep(200)

  await assert.rejects(box("silent-exit").info(), failed("hop_failed", /without an answer/))
  await assert.rejects(box("crash").run("x", { input: Buffer.alloc(5 << 20) }), failed("hop_failed", /exit code 2/))
})

test("a character cut in two", async () => {
  const session = await box("cut").start("x")
  const links: string[] = []
  const data: Buffer[] = []
  for await (const event of session) event.type === "link" ? links.push(event.state) : data.push(event.data)
  assert.deepEqual(links, ["lost"])
  assert.equal(data.length, 15)
  assert.equal(Buffer.concat(data).toString(), "grüße, 世界")
  assert.equal((await session.wait()).message, "schön")

  let all = ""
  for await (const part of (await box("cut").start("x")).stdout.pipeThrough(new TextDecoderStream())) all += part
  assert.equal(all, "grüße, 世界")
  await assert.rejects(box("cut-error").info(), failed("internal", /^größer 世界$/))
})

test("long lines", async () => {
  assert.equal((await box("long").readFile("x")).length, 5 << 20)
  await assert.rejects(box("too-long").info(), failed("hop_failed", /too long/))
})

test("approval", async () => {
  await assert.rejects(box("approval").start("x", { host: true }), error => error instanceof HopError && error.approval === "5b8e02c1")
})

test("requests have the fields of the protocol", async () => {
  const hop = new Hop({ program, home: "echo" })
  assert.deepEqual(JSON.parse((await hop.add("hop_code", { name: "pi" })).name), { v: 1, op: "add", code: "hop_code", name: "pi" })
})

test("one stream alone, and both", async () => {
  const one = await box("both").start("x")
  assert.equal((await text(one.stdout)).length, 1_000_000)
  assert.throws(() => one.stderr, /thrown away/)
  assert.equal((await one.wait()).code, 0)

  const two = await box("both").start("x")
  const [out, err, end] = await Promise.all([text(two.stdout), text(two.stderr), two.wait()])
  assert.equal(out, "o".repeat(1_000_000))
  assert.equal(err, "e".repeat(1_000_000))
  assert.equal(end.code, 0)

  const closed = await box("both").start("x")
  const { stdout, stderr } = closed
  await stderr.cancel()
  assert.equal((await text(stdout)).length, 1_000_000)
})

test("wait with a reader, without one, and after one", async () => {
  const none = await box("both").start("x")
  assert.equal((await none.wait()).reason, "exit")

  const early = await box("both").start("x")
  const end = early.wait()
  let count = 0
  for await (const _ of early) count++
  assert.equal(count, 200)
  assert.equal((await end).code, 0)

  const some = await box("both").start("x")
  for await (const _ of some) if (some.position === 3) break
  for await (const _ of some) if (some.position === 5) break
  assert.equal(some.position, 5)
  assert.equal((await some.wait()).code, 0)
})

test("a slow reader holds up hop", async () => {
  const session = await box("both").start("x")
  for await (const _ of session) break
  await sleep(300)
  assert.equal(session.position, 1)
  let over = false
  session.wait().then(() => (over = true), () => {})
  const reader = session.stdout.getReader()
  await reader.read()
  await sleep(200)
  assert.equal(over, false)
  await session.detach()
  await assert.rejects(reader.read(), failed("detached", /left/))
  await assert.rejects(session.wait(), failed("detached", /left/))
})

test("the end comes while input waits", async () => {
  const session = await box("ends-early").start("x", { input: true })
  const written = new Promise(done => session.stdin.write(Buffer.alloc(5 << 20), done))
  assert.equal((await session.wait()).code, 0)
  assert.ok((await written) instanceof Error)
})

test("input that was not asked for", async () => {
  const session = await box("both").start("x")
  const error = await new Promise(done => session.stdin.on("error", done).write("x"))
  assert.match(String(error), /input: true/)
  await session.detach()
})

test("a session names the one whose place it took", async () => {
  const [session] = await box("sessions").sessions()
  assert.equal(session!.replaces, "a".repeat(16))
  assert.equal(session!.talk, "t")
})

test("a hop that does not listen is ended", async () => {
  const session: Session = await box("deaf").start("x", { input: true })
  session.stdin.write(Buffer.alloc(5 << 20))
  const begin = Date.now()
  await session[Symbol.asyncDispose]()
  assert.ok(Date.now() - begin < 5000)
})

test("abort", async () => {
  await assert.rejects(box("not-json").info({ signal: AbortSignal.abort() }), { name: "AbortError" })
  const reason = new Error("enough")
  const control = new AbortController()
  const answer = box("slow").info({ signal: control.signal })
  setTimeout(() => control.abort(reason), 300)
  await assert.rejects(answer, reason)
})

test("nothing keeps the program alive", async () => {
  const script = `
    import { Hop } from ${JSON.stringify(new URL("../src/index.ts", import.meta.url).href)}
    const box = home => new Hop({ program: ${JSON.stringify(program)}, home }).machine("box")
    await box("long").readFile("x")
    await (await box("both").start("x")).wait()
    await (await box("both").start("x", { input: true })).detach()
    console.log(Date.now())`
  const { stdout } = await promisify(execFile)(process.execPath, ["--input-type=module", "-e", script])
  assert.ok(Date.now() - Number(stdout) < 500)
})

test("news, also what this version does not know, and errors of one machine or of all", async () => {
  const got: News[] = []
  await assert.rejects(async () => {
    for await (const news of new Hop({ program, home: "news" }).watch()) got.push(news)
  }, failed("no_access", /all are gone/))
  assert.deepEqual(got.map(news => `${news.machine} ${news.type}`), ["box state", "box link", "pi error", "box approval"])
  assert.equal(got[3]?.type === "approval" && got[3].approval.expires.getTime(), Date.parse("2026-12-27T14:00:00Z"))
})

test("leaving a watch, or an abort, ends hop", async () => {
  const hop = new Hop({ program, home: "watching" })
  for await (const news of hop.watch()) {
    assert.equal(news.type, "state")
    break
  }
  const controller = new AbortController()
  await assert.rejects(async () => {
    for await (const _ of hop.watch({ signal: controller.signal })) controller.abort(new Error("enough"))
  }, /enough/)
})

test("a session knows the machine that a selector chose", async () => {
  const session = await new Hop({ program, home: "chosen" }).machine("@any").start("x")
  assert.equal(session.machine, "pi")
  await session.wait()
  await session.stop()
})
