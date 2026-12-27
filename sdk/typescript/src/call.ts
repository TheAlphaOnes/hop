import { spawn, type ChildProcessWithoutNullStreams } from "node:child_process"
import { once } from "node:events"
import { HopError, type HopOptions } from "./types.ts"

/** How a session ended, as hop says it. */
export interface RawEnd {
  reason: string
  code: number
  message?: string
}

/** One line from hop. */
export interface Frame {
  session?: string
  out?: string
  err?: string
  pos?: number
  link?: "lost" | "back"
  end?: RawEnd
  ok?: any
  error?: { code: string; message: string; approval?: string }
  /** Of news, or the machine that a selector chose. An error with it ends that machine only, and is not the last line. */
  machine?: string
  event?: any
}

const maxLine = 8 << 20

async function* lines(input: AsyncIterable<Buffer>): AsyncGenerator<string> {
  let parts: Buffer[] = []
  let size = 0
  for await (let chunk of input) {
    for (let at; (at = chunk.indexOf(10)) >= 0; chunk = chunk.subarray(at + 1)) {
      // Decoded only as a whole, so a character is never cut in two.
      yield Buffer.concat([...parts, chunk.subarray(0, at)]).toString()
      parts = []
      size = 0
    }
    parts.push(chunk)
    size += chunk.length
    if (size > maxLine) throw new Error("it sent a line that is too long")
  }
}

/** One process of `hop api`, which is one request. */
export class Call {
  /** The process is gone. What it said before can still be in the pipe. */
  gone = false
  readonly exited: Promise<void>
  /** It is gone, and its output was read. */
  readonly closed: Promise<void>
  #child: ChildProcessWithoutNullStreams
  #frames = this.#read()
  #complaints: Buffer = Buffer.alloc(0)
  #left: { reason: unknown } | undefined
  #closing: Promise<void> | undefined

  static async open({ program = "hop", home }: HopOptions, request: object): Promise<Call> {
    try {
      const child = spawn(program, home === undefined ? ["api"] : ["--home", home, "api"])
      await once(child, "spawn")
      return new Call(child, request)
    } catch (error) {
      throw new HopError("hop_failed", `can't start ${program}: ${(error as Error).message}. To install it: https://github.com/TheAlphaOnes/hop#install`)
    }
  }

  private constructor(child: ChildProcessWithoutNullStreams, request: object) {
    this.#child = child
    // A broken pipe shows as the end of the output, which says more.
    for (const part of [child, child.stdin, child.stderr]) part.on("error", () => {})
    child.stderr.on("data", (data: Buffer) => {
      this.#complaints = Buffer.concat([this.#complaints, data]).subarray(-4096)
    })
    this.exited = new Promise(resolve => child.once("exit", () => resolve()))
    void this.exited.then(() => (this.gone = true))
    this.closed = new Promise(resolve => child.once("close", () => resolve()))
    this.send({ v: 1, ...request })
  }

  send(message: object, done?: (error?: Error | null) => void): void {
    this.#child.stdin.write(JSON.stringify(message) + "\n", done)
  }

  /** The next line. The last one comes when the process is gone; an error is thrown. */
  async next(): Promise<Frame> {
    const { value, done } = await this.#frames.next()
    if (done) throw new HopError("hop_failed", "hop has nothing more to say")
    return value
  }

  async *#read(): AsyncGenerator<Frame, void> {
    let last: Frame | undefined
    let broken = ""
    try {
      for await (const line of lines(this.#child.stdout)) {
        const frame: Frame | null = JSON.parse(line)
        if (typeof frame !== "object" || !frame) continue
        if (frame.end || frame.ok || (frame.error && !frame.machine)) {
          last = frame
          break
        }
        yield frame
      }
    } catch (error) {
      broken = (error as Error).message
    }
    await this.#close(broken !== "")
    if (this.#left) throw this.#left.reason
    if (last?.error) throw new HopError(last.error.code, last.error.message, last.error.approval)
    if (last) return yield last
    const said = this.#complaints.toString().replace(/^\uFFFD+/, "").trim()
    const status = this.#child.signalCode ?? `exit code ${this.#child.exitCode}`
    throw new HopError("hop_failed", `hop failed: ${broken || "it stopped without an answer"} (${status})${said && ": " + said}`)
  }

  /** Leaves. Whoever waits for a line gets the reason. */
  async leave(reason: unknown, now = false): Promise<void> {
    this.#left ??= { reason }
    // While input waits, hop does not see that its input is closed.
    const closed = this.#close(now || this.#child.stdin.writableLength > 0)
    // And while nobody reads its output, it can't end.
    while (await this.next().catch(() => undefined)) continue
    await closed
  }

  /** hop leaves when its input is closed. If it doesn't, it gets a signal. */
  #close(now: boolean): Promise<void> {
    const child = this.#child
    child.stdin.destroy()
    if (now) child.kill()
    return (this.#closing ??= (async () => {
      const soon = setTimeout(() => child.kill(), 1000)
      const late = setTimeout(() => {
        child.kill("SIGKILL")
        child.stdout.destroy()
        child.stderr.destroy()
      }, 4000)
      await this.closed
      clearTimeout(soon)
      clearTimeout(late)
    })())
  }
}

/** Runs `work` on a new call, which ends when the signal says so. */
export async function withCall<T>(hop: HopOptions, request: object, signal: AbortSignal | undefined, work: (call: Call) => Promise<T>): Promise<T> {
  signal?.throwIfAborted()
  const call = await Call.open(hop, request)
  const abort = () => void call.leave(signal?.reason, true)
  signal?.addEventListener("abort", abort)
  if (signal?.aborted) abort()
  try {
    return await work(call)
  } finally {
    signal?.removeEventListener("abort", abort)
  }
}

/** A request with one answer. Output before it goes to `each`. */
export function ask(hop: HopOptions, request: object, signal?: AbortSignal, each?: (frame: Frame) => void): Promise<any> {
  return withCall(hop, request, signal, async call => {
    for (;;) {
      const frame = await call.next()
      if (frame.ok) return frame.ok
      each?.(frame)
    }
  })
}
