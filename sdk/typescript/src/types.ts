export interface HopOptions {
  /** The hop program. Default: `hop` from the PATH. */
  program?: string | undefined
  /** Folder for hop's own files. Default: what hop chooses. */
  home?: string | undefined
}

export interface RequestOptions {
  /** Gives up the request. It then rejects with the reason of the signal. */
  signal?: AbortSignal | undefined
}

/** A list of arguments, a text for `/bin/sh`, or a task for a coding agent. */
export type Command = string | readonly string[] | AgentTask

/**
 * A coding agent that works on the machine by itself, in the sandbox. The owner
 * prepares it there with `hop login`. Its output is its answer, as text.
 */
export interface AgentTask {
  agent: "claude" | "codex" | (string & {})
  /** All that it needs to know. It can't ask. */
  task: string
  model?: string | undefined
  /** Work on a git branch and a copy of its own. Needs `dir`. The name is in `sessions()`. */
  branch?: boolean | undefined
  /** Id of an earlier session of this agent, to go on with its talk in its folder. */
  continue?: string | undefined
  /** Most that it may spend, in US dollars. Only for claude. */
  budget?: number | undefined
  /** Its own events as JSON lines, in place of text. */
  json?: boolean | undefined
  /** A browser on the machine, to look at the web app that it works on. */
  browser?: boolean | undefined
  /** It can work on the machines that its own is linked to (`hop link`). Needs full rights there. */
  machines?: boolean | undefined
  /**
   * A file in the shared folder with a talk of this agent, to go on with it. The machine
   * takes it away when it was used. Not together with `continue`.
   */
  chat?: string | undefined
}

export interface CommandOptions extends RequestOptions {
  /** Folder in the shared folder. */
  dir?: string | undefined
  /** Variables, only in the sandbox. */
  env?: Record<string, string> | undefined
  /** Outside of the sandbox. The owner of the machine approves each command, unless you have full rights. */
  host?: boolean | undefined
  /** Logins of the machine that the command can use without seeing the key, such as `claude`. */
  logins?: readonly string[] | undefined
  /** How long it lives on without a connection. Default: a week. */
  keepSeconds?: number | undefined
  /** Stops it after this time. Default: never. */
  timeoutSeconds?: number | undefined
}

export interface RunOptions extends CommandOptions {
  /** What the command gets as input. Default: nothing. */
  input?: string | Uint8Array | undefined
}

export interface StartOptions extends CommandOptions {
  /** You will write to `session.stdin`. Without it, the input is empty. */
  input?: boolean | undefined
  /**
   * Starts it again when the machine restarts, so only for what may run twice. An agent goes on with its talk.
   * The new session has `replaces`. Not with `input`. Fails with `unavailable` when nothing there could do it.
   */
  restart?: boolean | undefined
  /** 16 to 64 random hex digits. The same start again, with the same id, never starts a second process. */
  id?: string | undefined
}

export interface AttachOptions extends RequestOptions {
  /** A `position` from before. Default: 0, the beginning. */
  from?: number | undefined
  /** Only look: takes the session from nobody, and can't write or send signals. */
  watch?: boolean | undefined
}

export interface End {
  reason: "exit" | "signal" | "stopped" | "timeout" | "output_limit" | "resource_limit" | "failed" | "lost" | (string & {})
  /** The exit code, or 128 + signal. 0 is only success with the reason `exit`, so look at `ok`. */
  code: number
  /** It ended by itself with exit code 0. */
  ok: boolean
  message?: string
}

export type SessionEvent =
  | { type: "stdout" | "stderr"; data: Buffer<ArrayBuffer> }
  | { type: "link"; state: "lost" | "back" }

export interface RunResult {
  end: End
  stdout: Buffer
  stderr: Buffer
}

export interface Logs {
  session: SessionInfo
  /** The `from` to go on with. */
  position: number
  stdout: Buffer
  stderr: Buffer
}

export interface MachineEntry {
  name: string
  address: string
  port: number
  user: string
  /** More addresses of the same machine, as host:port. */
  also?: string[]
  /** When it last answered this computer, as in RFC 3339. */
  seen?: string
}

export interface MachineInfo {
  name: string
  system: string
  arch: string
  hop: string
  mode: string
  network: boolean
  /** What the sandbox can reach without network. */
  hosts?: string[]
  /** Agents that are ready to work. */
  logins?: string[]
  folder: string
  read?: string[]
  /** Why there is no sandbox. */
  sandbox?: string
  sessions: number
  /** 0 is no limit. All but `sessions` are for each session. `memory` and `processes` are missing with an older hop. */
  limits: { sessions: number; seconds: number; output: number; memory?: number; processes?: number }
  load: string
  cores?: number
  /** The load of the last minute for each core: 1 is all in use. */
  busy?: number
  /** Bytes; in a container, its share. */
  memory?: number
  free?: number
  /** What the machine has too little of. */
  overload?: "memory" | "processor" | (string & {})
  /** The requests and features it knows, such as `watch` or `terminal`. Missing with an older hop. */
  can?: string[]
}

export interface SessionInfo {
  id: string
  command: string[]
  dir: string
  host: boolean
  state: "starting" | "running" | "ended" | "lost" | (string & {})
  end: End | undefined
  started: Date
  ended: Date | undefined
  agent: string | undefined
  task: string | undefined
  branch: string | undefined
  /** The id that the agent gave its talk, if it is known. */
  talk: string | undefined
  /** The session whose place it took after a restart of the machine. */
  replaces: string | undefined
  /** What its processes take, while it lives. Memory in bytes, without what programs share. */
  uses: { memory: number; processes: number } | undefined
}

/** What a machine has too little of. */
export interface Overload {
  why: "memory" | "processor" | (string & {})
  /** Bytes. */
  memory?: number
  free?: number
  /** As in `info`. */
  busy?: number
}

export interface WatchOptions extends RequestOptions {
  /** Names of machines. Default: all, also those that are added later. */
  machines?: readonly string[] | undefined
}

/** A command that waits for the owner of the machine, who runs `hop approve <id>` there. */
export interface Approval {
  id: string
  command: string[]
  expires: Date
}

/**
 * One thing that `watch` tells about a machine. `state` comes first, and again after a lost connection: the sessions
 * that live, and what waits. A newer hop can add types, which this version leaves out.
 */
export type News = { machine: string } & (
  | { type: "state"; sessions: SessionInfo[]; approvals: Approval[]; overload: Overload | undefined }
  /** The session is the one of this computer that takes the most, if it has one. */
  | { type: "overloaded"; overload: Overload; session: SessionInfo | undefined }
  | { type: "relieved" }
  | { type: "started" | "ended"; session: SessionInfo }
  | { type: "approval" | "answered"; approval: Approval }
  | { type: "link"; state: "lost" | "back" }
  /** Waiting does not help, and nothing more comes from this machine. */
  | { type: "error"; error: HopError }
)

export interface FileInfo {
  name: string
  kind: "file" | "folder" | "link" | "other" | (string & {})
  size: number
  modified: Date
}

/**
 * Everything that goes wrong with hop. `code` is one of the protocol, or
 * `hop_failed` (hop is missing or broke) or `detached` (you left the session).
 */
export class HopError extends Error {
  override readonly name = "HopError"
  readonly code: string
  /** With the code `approval_required`: what the owner has to approve. */
  readonly approval: string | undefined

  constructor(code: string, message: string, approval?: string) {
    super(message)
    this.code = code
    this.approval = approval
  }
}
