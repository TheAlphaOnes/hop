// Against the real hop: ../testing/machine.sh pnpm test
import assert from "node:assert/strict"
import { spawnSync } from "node:child_process"
import { randomBytes } from "node:crypto"
import { existsSync } from "node:fs"
import { after, describe, test } from "node:test"
import { setTimeout as sleep } from "node:timers/promises"
import { Hop, HopError, type Session, type SessionEvent } from "../src/index.ts"

const { HOP_BIN: program, HOP_HOME: home, HOP_TARGET = "", HOP_FOLDER, HOP_SSHD_PID = "" } = process.env
const hop = new Hop({ program, home })
const box = hop.machine("box")
const code = (code: string) => (error: unknown) => error instanceof HopError && error.code === code

/** Reads until the end, or until `stop` says so. Gives both outputs as one text. */
async function read(session: Session, stop: (all: string, event: SessionEvent) => unknown = () => false): Promise<string> {
  let all = ""
  for await (const event of session) {
    if (event.type !== "link") all += event.data.toString("latin1")
    if (stop(all, event)) break
  }
  return all
}

describe("with a machine", { skip: !home && "run it with ../testing/machine.sh" }, () => {
  after(() => assert.equal(spawnSync("pgrep", ["-P", String(process.pid)]).stdout.toString(), "", "processes are left"))

  test("version, machines, info", async () => {
    assert.deepEqual((await hop.version()).protocol, [1])
    assert.deepEqual((await hop.machines()).map(m => [m.name, m.address]), [["box", "127.0.0.1"]])
    const info = await box.info()
    assert.ok(Date.now() - Date.parse((await hop.machines())[0]!.seen!) < 60_000)
    assert.equal(info.mode, "sandbox")
    assert.equal(info.folder, HOP_FOLDER)
    assert.ok(info.cores! > 0 && info.busy! >= 0 && info.can!.includes("watch"))
  })

  test("run", async () => {
    await box.writeFile("sub/x", "")
    const args = ["a b", `'"`, "$HOME `id` \\", "", "grüße 世界 🙂", "*", "a\nb"]
    const { end, stdout, stderr } = await box.run(
      ["/bin/sh", "-c", `printf '%s|' "$@"; printf '\\377\\000' >&2; exit 3`, "sh", ...args])
    assert.deepEqual(end, { reason: "exit", code: 3, ok: false })
    assert.equal(stdout.toString(), args.join("|") + "|")
    assert.deepEqual([...stderr], [255, 0])

    const second = await box.run(`echo "$NAME" && pwd`, { dir: "sub", env: { NAME: "it's $5 ü" } })
    assert.equal(second.stdout.toString(), `it's $5 ü\n${HOP_FOLDER}/sub\n`)
    assert.equal((await box.run("cat")).stdout.length, 0) // no input is an empty one
  })

  test("5 MB through cat", async () => {
    const input = randomBytes(5_000_000)
    const { end, stdout } = await box.run(["cat"], { input })
    assert.equal(end.code, 0)
    assert.ok(stdout.equals(input))
  })

  test("5 MB for a program that does not read", async () => {
    const { end } = await box.run("sleep 0.5; exit 4", { input: Buffer.alloc(5_000_000) })
    assert.equal(end.code, 4)

    const session = await box.start(["sleep", "60"], { input: true })
    session.stdin.write(Buffer.alloc(5_000_000))
    await sleep(300)
    await session.stop()
    assert.equal((await session.wait()).reason, "stopped")

    const left = await box.start(["sleep", "60"], { input: true })
    left.stdin.write(Buffer.alloc(5_000_000))
    await sleep(300)
    await left.detach()
    await left.stop()
  })

  test("files", async () => {
    const data = randomBytes(4 << 20)
    await box.writeFile("new/dir/ü.bin", data)
    assert.ok((await box.readFile("new/dir/ü.bin")).equals(data))
    await box.writeFile("new/empty", "")
    assert.equal((await box.readFile("new/empty")).length, 0)
    const { files, more } = await box.list("new")
    assert.deepEqual(files.map(f => [f.name, f.kind]), [["dir", "folder"], ["empty", "file"]])
    assert.ok(Math.abs(Date.now() - files[1]!.modified.getTime()) < 60_000)
    assert.equal(more, false)
    await assert.rejects(box.readFile("nothing"), code("not_found"))
    await assert.rejects(box.writeFile("big", Buffer.alloc(5 << 20)), code("limit"))
  })

  test("a command as a child process", async () => {
    const session = await box.start(`while read -r line; do echo "got $line"; echo "log" >&2; done`, { input: true })
    session.stdin.write("one\n")
    const lines = session.stdout.pipeThrough(new TextDecoderStream()).getReader()
    assert.equal((await lines.read()).value, "got one\n")
    session.stdin.write("zwei ü\n")
    assert.equal((await lines.read()).value, "got zwei ü\n")
    session.stdin.end()
    assert.equal((await lines.read()).done, true)
    assert.deepEqual(await session.wait(), { reason: "exit", code: 0, ok: true })
  })

  test("leave a session, and go on with another Hop", async () => {
    // More than 300 kB. A piece has at most 32, so there are always more than the 7 that this waits for.
    const script = `i=0; while [ $i -lt 3000 ]; do echo out $i ${"-".repeat(50)}; echo err $i ${"-".repeat(50)} >&2; i=$((i+1)); done; read -r x; echo $x`
    const { stdout, stderr } = await box.run(script, { input: "end\n" })

    const session = await box.start(script, { input: true })
    const parts: SessionEvent[] = []
    for await (const event of session) {
      parts.push(event)
      if (parts.length === 5) await sleep(200) // hop has much more by now, but that does not count
      if (parts.length === 7) break
    }
    const { id, position } = session
    await session.detach()
    assert.equal(session.position, position)

    const again = await new Hop({ program, home }).machine("box").attach(id, { from: position })
    again.stdin.end("end\n")
    for await (const event of again) parts.push(event)
    assert.equal((await again.wait()).code, 0)
    const all = (type: string) => Buffer.concat(parts.flatMap(e => (e.type === type && e.type !== "link" ? [e.data] : [])))
    assert.equal(all("stdout").toString(), stdout.toString())
    assert.equal(all("stderr").toString(), stderr.toString())
    // Once more after the end, only the rest.
    assert.equal(await read(await box.attach(id, { from: again.position })), "")
  })

  test("a lost connection", async () => {
    const session = await box.start("read -r a; echo $a; read -r b; echo $b", { input: true })
    session.stdin.write("one\n")
    const links: string[] = []
    const all = await read(session, (_, event) => {
      if (event.type === "stdout" && links.length === 0) {
        spawnSync("pkill", ["-P", HOP_SSHD_PID])
        session.stdin.write("two\n")
      }
      if (event.type === "link") links.push(event.state)
    })
    assert.equal(all, "one\ntwo\n")
    assert.deepEqual(links, ["lost", "back"])
  })

  test("signals, stop and timeout", async () => {
    const trap = `trap 'echo int; exit 5' INT; trap 'echo term; exit 6' TERM; echo ready; while :; do sleep 0.05; done`
    for (const [name, said, exit] of [["interrupt", "int", 5], ["terminate", "term", 6]] as const) {
      const session = await box.start(trap)
      const all = await read(session, (all, event) => all === "ready\n" && event.type === "stdout" && session.sendSignal(name))
      assert.ok(all.includes(`${said}\n`), all) // the shell may complain before or after
      assert.deepEqual(await session.wait(), { reason: "exit", code: exit, ok: false })
    }
    const session = await box.start(["sleep", "60"])
    await session.stop()
    assert.equal((await session.wait()).reason, "stopped")
    assert.equal((await box.run(["sleep", "60"], { timeoutSeconds: 1 })).end.reason, "timeout")
  })

  test("sessions, logs and watch", async () => {
    const session = await box.start("echo hi; echo oops >&2; read -r x; echo $x", { input: true })
    const watcher = await box.attach(session.id, { watch: true })
    assert.equal((await read(watcher, all => all.length === 8)).length, 8)
    const info = (await box.sessions()).find(s => s.id === session.id)!
    assert.equal(info.state, "running")
    assert.equal(info.end, undefined)
    const logs = await box.logs(session.id)
    assert.equal(logs.stdout.toString(), "hi\n")
    assert.equal(logs.stderr.toString(), "oops\n")
    assert.equal(logs.position, watcher.position)
    session.stdin.end("bye\n")
    assert.equal((await session.wait()).code, 0)
    assert.equal(await read(watcher), "bye\n")
    const rest = await box.logs(session.id, { from: logs.position })
    assert.equal(rest.stdout.toString(), "bye\n")
    assert.equal(rest.session.end?.code, 0)
    assert.ok(rest.session.ended! >= rest.session.started)
  })

  test("the same start twice", async () => {
    const id = randomBytes(16).toString("hex")
    const first = await box.start("echo x >> twice; sleep 60", { id })
    await sleep(200)
    await first.detach()
    const second = await box.start("echo x >> twice; sleep 60", { id })
    assert.equal(second.id, id)
    assert.equal((await box.readFile("twice")).toString(), "x\n")
    await second.stop()
    await second[Symbol.asyncDispose]()
  })

  test("abort stops the command", async () => {
    const reason = new Error("enough")
    const control = new AbortController()
    const answer = box.run("echo $$ > pid; sleep 60", { signal: control.signal })
    while (!existsSync(`${HOP_FOLDER}/pid`)) await sleep(20)
    control.abort(reason)
    await assert.rejects(answer, reason)
    assert.ok((await box.sessions()).every(s => s.state === "ended"))
    await assert.rejects(box.start("sleep 60", { signal: AbortSignal.timeout(30) }), { name: "TimeoutError" })
    await assert.rejects(box.run("sleep 60", { signal: AbortSignal.timeout(150) }), { name: "TimeoutError" })
    assert.ok((await box.sessions()).every(s => s.state === "ended"))
  })

  test("errors", async () => {
    await assert.rejects(hop.machine("nothing").info(), code("not_found"))
    await assert.rejects(hop.machine("nothing").run("true"), code("not_found"))
    await assert.rejects(box.attach("0".repeat(32)), code("not_found"))
    await assert.rejects(box.run("true", { host: true }), code("forbidden"))
    await assert.rejects(new Hop({ program: "/no/hop" }).version(), code("hop_failed"))
  })

  test("an agent", async () => {
    assert.deepEqual((await box.info()).logins, ["claude"])
    const task = { agent: "claude", task: "say 'hi' $x", model: "m1", budget: 0.5, json: true }
    const { end, stdout } = await box.run(task)
    assert.equal(end.code, 0)
    assert.match(stdout.toString(), /--model m1 --max-budget-usd 0.5 --output-format stream-json .* -- say 'hi' \$x\nkey hidden\n$/)
    const [last] = await box.sessions()
    assert.deepEqual([last!.agent, last!.task, last!.branch], ["claude", task.task, undefined])
    assert.match((await box.run({ agent: "claude", task: "more", continue: last!.id })).stdout.toString(), /--resume/)
    assert.equal((await box.run("echo ${ANTHROPIC_API_KEY:+key}", { logins: ["claude"] })).stdout.toString(), "key\n")
    await assert.rejects(box.run({ agent: "claude", task: "x", branch: true }), code("bad_request"))
    await assert.rejects(box.run({ agent: "codex", task: "x" }), code("forbidden"))
  })

  test("approval", async () => {
    spawnSync(program!, ["--home", HOP_TARGET, "mode", "host"])
    const ask = () => box.start(["/bin/pwd"], { host: true }).then(() => assert.fail(), (error: HopError) => error)
    const error = await ask()
    assert.equal(error.code, "approval_required")
    assert.match(error.approval!, /^[0-9a-f]{8}$/)
    assert.equal((await ask()).approval, error.approval)
    spawnSync(program!, ["--home", HOP_TARGET, "mode", "sandbox"])
  })

  // Nothing would start hop again on the machine of these tests, so it says no. That shows that it was asked.
  test("restart", async () => {
    await assert.rejects(box.start("true", { restart: true }), code("unavailable"))
    await assert.rejects(box.start("cat", { restart: true, input: true }), code("bad_request"))
  })

  test("watch", async () => {
    const seen: string[] = []
    let id = ""
    for await (const news of hop.watch({ machines: ["box"] })) {
      if (news.type === "state") id = (await box.start("exit 3")).id
      else if ((news.type === "started" || news.type === "ended") && news.session.id === id) seen.push(news.type)
      if (seen.at(-1) === "ended") break
    }
    assert.deepEqual(seen, ["started", "ended"])
    await assert.rejects(hop.watch({ machines: ["nothing"] }).next(), code("not_found"))
  })

  test("remove", async () => {
    await hop.remove("box")
    assert.deepEqual(await hop.machines(), [])
    await assert.rejects(hop.add("nonsense"), HopError)
  })
})
