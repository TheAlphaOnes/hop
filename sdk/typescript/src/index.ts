import { randomBytes } from "node:crypto"
import { setTimeout as sleep } from "node:timers/promises"
import { ask, Call, withCall, type Frame } from "./call.ts"
import { readEnd, Session } from "./session.ts"
import {
  HopError, type Approval, type AttachOptions, type Command, type FileInfo, type HopOptions, type Logs, type MachineEntry, type MachineInfo,
  type News, type RequestOptions, type RunOptions, type RunResult, type SessionInfo, type StartOptions, type WatchOptions,
} from "./types.ts"

export * from "./types.ts"
export type { Machine, Session }

const stopTime = 5000 // without a connection, giving up must not take for ever

/** Your side of hop. It has no connection of its own: each request starts the hop program once. */
export class Hop {
  #options: HopOptions

  constructor(options: HopOptions = {}) {
    this.#options = { ...options }
  }

  async version({ signal }: RequestOptions = {}): Promise<{ version: string; protocol: number[] }> {
    const { version, protocol } = await ask(this.#options, { op: "version" }, signal)
    return { version, protocol }
  }

  async machines({ signal }: RequestOptions = {}): Promise<MachineEntry[]> {
    return (await ask(this.#options, { op: "machines" }, signal)).machines
  }

  /** Pairs with a machine, with the code from `hop share`. The machine chooses its name if you don't. */
  async add(code: string, { name, signal }: RequestOptions & { name?: string | undefined } = {}): Promise<Machine> {
    return this.machine((await ask(this.#options, { op: "add", code, name }, signal)).name)
  }

  async remove(name: string, { signal }: RequestOptions = {}): Promise<void> {
    await ask(this.#options, { op: "remove", machine: name }, signal)
  }

  /**
   * What starts, ends and waits for a yes on the machines, or on all of them, until you leave the loop. It comes back
   * after a lost connection by itself. An `error` of a machine ends the news of that machine only.
   */
  async *watch({ machines, signal }: WatchOptions = {}): AsyncGenerator<News, void> {
    signal?.throwIfAborted()
    const call = await Call.open(this.#options, { op: "watch", machines })
    const abort = () => void call.leave(signal?.reason, true)
    signal?.addEventListener("abort", abort)
    if (signal?.aborted) abort()
    try {
      for (;;) {
        const frame = await call.next()
        if (frame.ok) return
        const news = readNews(frame)
        if (news) yield news
      }
    } catch (error) {
      // Leaving took the reason away when nobody was waiting for a line.
      signal?.throwIfAborted()
      throw error
    } finally {
      signal?.removeEventListener("abort", abort)
      await call.leave(new HopError("detached", "this program has left the watch"))
    }
  }

  /** Does not connect, and does not check the name. */
  machine(name: string): Machine {
    return new Machine(this.#options, name)
  }
}

class Machine {
  readonly name: string
  #hop: HopOptions

  /** @internal */
  constructor(hop: HopOptions, name: string) {
    this.#hop = hop
    this.name = name
  }

  #ask(request: object, signal?: AbortSignal, each?: (frame: Frame) => void): Promise<any> {
    return ask(this.#hop, { machine: this.name, ...request }, signal, each)
  }

  info({ signal }: RequestOptions = {}): Promise<MachineInfo> {
    return this.#ask({ op: "info" }, signal)
  }

  /** Waits for the end. An exit code that is not 0 is no error. An abort also stops the command on the machine. */
  async run(command: Command, { input, signal, ...options }: RunOptions = {}): Promise<RunResult> {
    const session = await this.start(command, { ...options, signal, input: input !== undefined })
    const output: Record<"stdout" | "stderr", Buffer[]> = { stdout: [], stderr: [] }
    let stopping: Promise<void> | undefined
    // Nobody else knows this session, so nobody else would stop it.
    const abort = () => (stopping = session.stop({ signal: AbortSignal.timeout(stopTime) }).catch(() => {}).then(() => session.detach()))
    signal?.addEventListener("abort", abort)
    if (signal?.aborted) abort()
    try {
      if (input !== undefined) session.stdin.end(input)
      for await (const event of session) if (event.type !== "link") output[event.type].push(event.data)
      const end = await session.wait()
      signal?.throwIfAborted()
      return { end, stdout: Buffer.concat(output.stdout), stderr: Buffer.concat(output.stderr) }
    } catch (error) {
      await stopping
      signal?.throwIfAborted()
      throw error
    } finally {
      signal?.removeEventListener("abort", abort)
    }
  }

  /** Gives a session when the machine has started it. From then on, `signal` does nothing any more. */
  async start(command: Command, options: StartOptions = {}): Promise<Session> {
    const { dir, env, host, logins, input = false, restart, keepSeconds = 7 * 24 * 3600, timeoutSeconds, signal } = options
    const id = options.id ?? randomBytes(16).toString("hex")
    signal?.throwIfAborted()
    const request = {
      op: "start", id, dir, env, host, logins, input, keep: keepSeconds, timeout: timeoutSeconds, restart,
      ...what(command),
    }
    try {
      return await this.#session(request, 0, signal, input ? undefined : "start the session with `input: true` to write to it")
    } catch (error) {
      // The machine may have started it, although the answer never came here.
      // With an `id` of your own, you can find it and decide.
      if (signal?.aborted && !options.id) await this.#giveUp(id)
      throw error
    }
  }

  /** Stops a session that nobody waits for any more. The stop can overtake the start, or get lost, so it asks again for a moment. */
  async #giveUp(id: string): Promise<void> {
    const signal = AbortSignal.timeout(stopTime)
    for (let tries = 0; tries < 4; tries++) {
      if (tries > 0) await sleep(300)
      if (await this.stop(id, { signal }).then(() => true, () => false)) return
    }
  }

  /** Goes on with a session, and takes it from whoever has it now, unless you only `watch`. */
  attach(id: string, { from = 0, watch = false, signal }: AttachOptions = {}): Promise<Session> {
    return this.#session({ op: "attach", session: id, from, watch }, from, signal, watch ? "a session with `watch` has no input" : undefined)
  }

  #session(request: object, from: number, signal: AbortSignal | undefined, noInput: string | undefined): Promise<Session> {
    return withCall(this.#hop, { machine: this.name, ...request }, signal, async call => {
      for (;;) {
        const { session, machine = this.name } = await call.next()
        // A selector as the name chose a machine, which all that follows is for.
        const on = machine === this.name ? this : new Machine(this.#hop, machine)
        if (session) return new Session(call, session, on.name, from, noInput, options => on.stop(session, options))
      }
    })
  }

  /** The sessions of this computer, newest first. */
  async sessions({ signal }: RequestOptions = {}): Promise<SessionInfo[]> {
    return (await this.#ask({ op: "sessions" }, signal)).sessions.map(sessionInfo)
  }

  /** The output so far, or about `max` bytes of it. Takes the session from nobody. `position` is the next `from`. */
  async logs(id: string, { from = 0, max, signal }: RequestOptions & { from?: number | undefined; max?: number | undefined } = {}): Promise<Logs> {
    const stdout: Buffer[] = []
    const stderr: Buffer[] = []
    const { session, pos } = await this.#ask({ op: "logs", session: id, from, max }, signal, ({ out, err }) => {
      if (out) stdout.push(Buffer.from(out, "base64"))
      if (err) stderr.push(Buffer.from(err, "base64"))
    })
    return { session: sessionInfo(session), position: pos, stdout: Buffer.concat(stdout), stderr: Buffer.concat(stderr) }
  }

  /** Ends a session, and resolves when it is over. */
  async stop(id: string, { signal }: RequestOptions = {}): Promise<void> {
    await this.#ask({ op: "stop", session: id }, signal)
  }

  /** A folder in the shared folder. `more` says that some files are left out. */
  async list(path = "", { signal }: RequestOptions = {}): Promise<{ files: FileInfo[]; more: boolean }> {
    const { files, more } = await this.#ask({ op: "list", path }, signal)
    return { files: files.map((f: any) => ({ name: f.name, kind: f.kind, size: f.size, modified: new Date(f.modified) })), more: more ?? false }
  }

  async readFile(path: string, { signal }: RequestOptions = {}): Promise<Buffer> {
    return Buffer.from((await this.#ask({ op: "read", path }, signal)).data, "base64")
  }

  /** Up to 4 MiB. Replaces the file at once, and makes missing folders. */
  async writeFile(path: string, data: string | Uint8Array, { signal }: RequestOptions = {}): Promise<void> {
    await this.#ask({ op: "write", path, data: Buffer.from(data as Uint8Array).toString("base64") }, signal)
  }
}

function what(command: Command): object {
  if (typeof command === "string") return { command: ["/bin/sh", "-c", command] }
  if (!("agent" in command)) return { command }
  const { agent: name, ...rest } = command
  return { agent: { name, ...rest } }
}

function sessionInfo({ id, command, dir, host = false, state, end, started, ended, agent, task, branch, talk, replaces, uses }: any): SessionInfo {
  return { id, command, dir, host, agent, task, branch, talk, replaces, uses, state, end: end && readEnd(end), started: new Date(started), ended: ended && new Date(ended) }
}

/** A line of a watch. What this version does not know gives nothing. */
function readNews({ machine, link, error, event }: Frame): News | undefined {
  if (!machine) return
  if (error) return { machine, type: "error", error: new HopError(error.code, error.message, error.approval) }
  if (link) return link === "lost" || link === "back" ? { machine, type: "link", state: link } : undefined
  switch (event?.type) {
    case "state":
      return { machine, type: event.type, sessions: (event.sessions ?? []).map(sessionInfo), approvals: (event.approvals ?? []).map(approval), overload: event.overload }
    case "overloaded":
      return { machine, type: event.type, overload: event.overload, session: event.session && sessionInfo(event.session) }
    case "relieved":
      return { machine, type: event.type }
    case "started":
    case "ended":
      return { machine, type: event.type, session: sessionInfo(event.session) }
    case "approval":
    case "answered":
      return { machine, type: event.type, approval: approval(event.approval) }
  }
}

function approval({ id, command, expires }: any): Approval {
  return { id, command, expires: new Date(expires) }
}
