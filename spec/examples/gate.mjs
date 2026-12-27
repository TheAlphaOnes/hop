#!/usr/bin/env node
// A gate for the hop protocol in one file: level core, with nothing but Node.js.
//
// It shows how little a machine has to speak, so that hop and its SDKs can use it.
// It has NO sandbox, NO rights and NO log: who may start it can do all that its
// user can. Let SSH decide who that is, with a line in authorized_keys such as
//
//   restrict,command="/usr/bin/node /opt/gate.mjs" ssh-ed25519 AAAA...
//
// Check it, or yours:  go run ./spec/conformance -- node spec/examples/gate.mjs
import { spawn } from "node:child_process"
import { randomBytes } from "node:crypto"
import { arch, constants, hostname, platform } from "node:os"
import { createInterface } from "node:readline"

const PIECE = 32 * 1024 // bytes of output in one line, before base64

class Problem extends Error {
  constructor(code, message, more) {
    super(message)
    this.answer = { code, message, ...more }
  }
}

/** Writes one line. False means: wait before you write more. */
const say = line => process.stdout.write(JSON.stringify(line) + "\n")

function info() {
  const arches = { x64: "amd64", ia32: "386" }
  say({ ok: { name: hostname() || "machine", system: platform(), arch: arches[arch()] ?? arch(), mode: "full", can: ["info", "start"] } })
}

async function start(request, lines) {
  const { command, input: wantsInput = false } = request
  if (!Array.isArray(command) || !command[0] || !command.every(a => typeof a === "string")) throw new Problem("bad_request", "there is no command")
  if (request.terminal || request.agent) throw new Problem("unavailable", "this gate only starts commands")

  // Detached, so that it has a process group, and all that it starts can be ended.
  const program = spawn(command[0], command.slice(1), {
    cwd: request.dir || undefined, env: { ...process.env, ...request.env }, detached: true,
    stdio: [wantsInput ? "pipe" : "ignore", "pipe", "pipe"],
  })
  await new Promise((resolve, reject) => {
    program.once("spawn", resolve)
    program.once("error", e => reject(new Problem("not_found", e.message)))
  })
  // keep is 0 whatever the client asked for: this one ends with the connection.
  say({ v: 1, session: request.id || randomBytes(8).toString("hex"), took: 0, keep: 0 })

  let position = 0
  for (const [kind, pipe] of [["out", program.stdout], ["err", program.stderr]]) {
    pipe.on("data", data => {
      for (let at = 0; at < data.length; at += PIECE) {
        const piece = data.subarray(at, at + PIECE)
        position += piece.length
        if (say({ [kind]: piece.toString("base64"), pos: position })) continue
        pipe.pause()
        process.stdout.once("drain", () => pipe.resume())
      }
    })
  }
  const ended = new Promise(resolve => {
    program.once("exit", () => kill(program, "SIGKILL")) // what it left behind would hold its output open
    program.once("close", (code, signal) => resolve(signal ? { reason: "signal", code: 128 + constants.signals[signal] } : { reason: "exit", code }))
  })
  listen(program, lines).finally(() => kill(program, "SIGKILL"))
  const end = await ended
  say({ end, pos: position })
}

function kill(program, signal) {
  try {
    process.kill(-program.pid, signal)
  } catch {
    // it is over
  }
}

/** Reads what the client says, until it is gone. */
async function listen(program, lines) {
  let got = 0 // of the input
  let took = 0 // of that, what the program has
  program.stdin?.on("error", () => {}) // it does not read any more
  for (;;) {
    const { value, done } = await lines.next()
    if (done) return
    const frame = JSON.parse(value)
    if (frame.signal) kill(program, { interrupt: "SIGINT", terminate: "SIGTERM" }[frame.signal])
    if (!program.stdin?.writable) continue
    if (frame.in) {
      const piece = Buffer.from(frame.in, "base64").subarray(Math.max(got - frame.at, 0)) // some may come twice
      got += piece.length
      program.stdin.write(piece, error => {
        if (!error) say({ took: (took += piece.length) })
      })
    }
    if (frame.eof) program.stdin.end()
  }
}

async function main() {
  const lines = createInterface({ input: process.stdin })[Symbol.asyncIterator]()
  try {
    let request
    try {
      request = JSON.parse((await lines.next()).value)
    } catch {
      // the same as one without what it needs
    }
    if (request?.v === undefined || request.op === undefined) throw new Problem("bad_request", "this is not a request of the hop protocol")
    if (request.v !== 1) throw new Problem("version", "this gate speaks version 1", { supported: [1] })
    if (request.op === "info") info()
    else if (request.op === "start") await start(request, lines)
    else throw new Problem("bad_request", "unknown request")
  } catch (error) {
    if (!(error instanceof Problem)) throw error
    say({ error: error.answer })
  }
  process.stdout.write("", () => process.exit(0)) // when all is written, also while input is open
}

await main()
