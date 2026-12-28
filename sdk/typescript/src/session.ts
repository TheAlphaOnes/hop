import { Writable } from "node:stream"
import { ReadableStream } from "node:stream/web"
import type { Call, RawEnd } from "./call.ts"
import { HopError, type End, type RequestOptions, type SessionEvent } from "./types.ts"

const taken = "this output has another reader, or was thrown away because nobody asked for it in time"
const inputPiece = 64 << 10 // of bytes in one line

export function readEnd(end: RawEnd): End {
  return { ...end, ok: end.reason === "exit" && end.code === 0 }
}

/**
 * A command on a machine. It has one reader: either `for await (const event of
 * session)`, or `stdout` and `stderr`. hop waits while that reader is slow.
 *
 * Of the two streams, one that you never ask for is thrown away. If you ask for
 * both, read both at the same time: they come in their real order, so an unread
 * one holds up the other.
 */
export class Session implements AsyncIterable<SessionEvent>, AsyncDisposable {
  readonly id: string
  /** The machine that runs it, also when a selector such as `@linux` chose it. */
  readonly machine: string
  /** The input. A write waits while the command doesn't read. After the end, writes only fail through their callback. */
  readonly stdin: Writable
  #stop: (options?: RequestOptions) => Promise<void>
  #call: Call
  #position: number
  #queue: { event: SessionEvent; position: number }[] = []
  #wanted = new Set<string>()
  #reading = false
  #over = false
  #error: unknown
  #ended = Promise.withResolvers<End>()
  #changed = Promise.withResolvers<void>()
  #stdout: ReadableStream<Uint8Array<ArrayBuffer>> | undefined
  #stderr: ReadableStream<Uint8Array<ArrayBuffer>> | undefined

  /** @internal */
  constructor(call: Call, id: string, machine: string, position: number, noInput: string | undefined, stop: (options?: RequestOptions) => Promise<void>) {
    this.#stop = stop
    this.#call = call
    this.id = id
    this.machine = machine
    this.#position = position
    this.#ended.promise.catch(() => {}) // not everybody calls wait
    const send = (data: Buffer, done: (error?: Error | null) => void): void => {
      call.send({ in: data.subarray(0, inputPiece).toString("base64") }, error => {
        if (error) this.stdin.destroy() // quietly, because the end tells why
        if (error || data.length <= inputPiece) done(error)
        else send(data.subarray(inputPiece), done)
      })
    }
    this.stdin = new Writable({
      write: (data: Buffer, _, done) => (noInput ? done(new Error(noInput)) : send(data, done)),
      final: done => (noInput ? done() : call.send({ eof: true }, () => done())),
    })
    void call.exited.then(() => this.#change())
    void this.#pump()
  }

  /** The position after the last output that you got. Save it with `id` to go on later. */
  get position(): number {
    return this.#position
  }

  get stdout(): ReadableStream<Uint8Array<ArrayBuffer>> {
    return (this.#stdout ??= this.#stream("stdout"))
  }

  get stderr(): ReadableStream<Uint8Array<ArrayBuffer>> {
    return (this.#stderr ??= this.#stream("stderr"))
  }

  /** All output, and the state of the connection. You can leave the loop and go on with a new one. */
  async *[Symbol.asyncIterator](): AsyncGenerator<SessionEvent, void> {
    if (this.#reading || this.#wanted.size > 0) throw new Error(taken)
    this.#wanted = new Set(["stdout", "stderr", "link"])
    this.#reading = true
    try {
      for (let event; (event = await this.#take()); ) yield event
    } finally {
      this.#reading = false
      this.#wanted.clear()
    }
  }

  /** The end. Output comes before it, so read that too; if nobody has begun to, it is thrown away. */
  wait(): Promise<End> {
    // Later, because the reader is often started right after this.
    setImmediate(() => {
      if (this.#wanted.size === 0) this.#reading = true
      this.#change()
    })
    return this.#ended.promise
  }

  /** Goes the same way as input, so it waits behind input that the command doesn't read. `stop` does not. */
  sendSignal(name: "interrupt" | "terminate"): void {
    this.#call.send({ signal: name })
  }

  /** Ends the command, and resolves when it is over. */
  stop(options?: RequestOptions): Promise<void> {
    return this.#stop(options)
  }

  /** Leaves. The command goes on for its `keepSeconds`. Input that is still on its way can be lost. */
  async detach(): Promise<void> {
    const left = new HopError("detached", "this program has left the session")
    if (!this.#over) this.#queue = []
    this.#finish(left)
    await this.#call.leave(left)
  }

  [Symbol.asyncDispose](): Promise<void> {
    return this.detach()
  }

  async #pump(): Promise<void> {
    try {
      while (!this.#over) {
        const { out, err, link, pos = this.#position, end } = await this.#call.next()
        if (this.#over) return
        if (end) return this.#finish(undefined, readEnd(end))
        if (out) this.#queue.push({ event: { type: "stdout", data: Buffer.from(out, "base64") }, position: pos })
        if (err) this.#queue.push({ event: { type: "stderr", data: Buffer.from(err, "base64") }, position: pos })
        if (link) this.#queue.push({ event: { type: "link", state: link }, position: 0 })
        this.#change()
        // While this waits, hop does too. When hop is gone, only a full pipe is left, and the end is in it.
        while (this.#queue.length > 0 && !this.#call.gone && !this.#over) await this.#changed.promise
      }
    } catch (error) {
      this.#finish(error)
    }
  }

  #finish(error: unknown, end?: End): void {
    if (this.#over) return
    this.#over = true
    this.#error = error
    if (end) this.#ended.resolve(end)
    else this.#ended.reject(error)
    this.stdin.destroy()
    this.#change()
  }

  /** Throws away what nobody wants, and wakes up everybody who waits. */
  #change(): void {
    while (this.#reading && this.#queue[0] && !this.#wanted.has(this.#queue[0].event.type)) this.#shift()
    this.#changed.resolve()
    this.#changed = Promise.withResolvers()
  }

  #shift(): SessionEvent | undefined {
    const first = this.#queue.shift()
    if (first?.position) this.#position = first.position
    return first?.event
  }

  /** The next event, of one type if given. Undefined after the end. */
  async #take(type?: string): Promise<SessionEvent | undefined> {
    for (;;) {
      const next = this.#queue[0]?.event
      if (next && (!type || next.type === type)) {
        this.#shift()
        this.#change()
        return next
      }
      if (!next && this.#over) {
        if (this.#error) throw this.#error
        return undefined
      }
      await this.#changed.promise
    }
  }

  #stream(type: "stdout" | "stderr"): ReadableStream<Uint8Array<ArrayBuffer>> {
    if (this.#reading) throw new Error(taken)
    this.#wanted.add(type)
    return new ReadableStream<Uint8Array<ArrayBuffer>>({
      pull: async controller => {
        this.#reading = true
        this.#change()
        const event = await this.#take(type)
        if (event && event.type !== "link") controller.enqueue(event.data)
        else controller.close()
      },
      cancel: () => {
        this.#reading = true
        this.#wanted.delete(type)
        this.#change()
      },
    }, { highWaterMark: 0 }) // so that `position` counts nothing that you don't have
  }
}
