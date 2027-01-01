# Changes

Versions follow [semantic versioning](https://semver.org). Until 1.0, a minor version may change commands; what
changed is here. Computers with different versions of hop work together, see
[compatibility](docs/protocol.md#compatibility).

## Unreleased

- **QUIC is the way to a machine.** `hop share` lets computers in directly, over UDP port 4670, and no longer over SSH. For
  SSH, say `hop share --ssh`. Machines that are paired stay as they are. `hop config connect ssh` brings the old default
  back. Open UDP 4670 in a firewall, and publish it from a container: `-p 4670:4670/udp`.
- `hop add root@server` uses SSH only to install and pair. After that, hop connects directly. `--ssh` stays on SSH.
- All requests to a machine share one connection, so small ones are quicker on a long way.
- Computers with hop 0.7 still get in over TCP, and a new hop reaches machines that have it. TCP goes away in a later version.
- `hop share` warns when strangers can reach the address of the machine.
- `hop serve`, `hop share` and `hop status` say when UDP does not work on a machine.
- No advice from the QUIC library about small UDP buffers on a command's error output. It is off unless
  `QUIC_GO_DISABLE_RECEIVE_BUFFER_WARNING=false` is set.
- Only a machine that has proved its key can say that it doesn't accept this computer any more. Before, anything that
  answered at its address could cause that message.
- The agent skill works for people who find it on [skills.sh](https://skills.sh/thealphaones/hop) before they have hop: it
  tells the agent to ask, and how to install hop.

## 0.7.0

### New

- `hop agent --browser`: Claude Code or Codex on a machine can open the web app that it works on, click, type and take
  pictures. Also in the MCP server and the SDKs. The machine needs `agent-browser` and Chrome, see
  [the guide](docs/guide.md#a-browser-for-the-agent).
- `hop move box`: Claude Code or Codex goes on on a machine with the chat of this folder and the project as it is.
  `hop fetch --chat` brings the chat back, to go on with it here. Also in the MCP server, see
  [the guide](docs/guide.md#move-an-agent-with-its-chat).
- One agent can't take a server down so easily any more. A session that takes more than 90% of the memory is ended, and says
  so. `hop mode --max-memory 4G` and `--max-processes` set other limits, and `--max-memory off` takes it away. On Linux,
  the kernel ends work of hop before SSH or a database when no memory is left.
- `hop watch`, `hop status` and a notice on your phone say when a machine is overloaded, and which job takes the most.
  `hop jobs` shows the memory of each job, and `@any` takes an overloaded machine last. Also in the protocol and the SDKs.
- `hop link web db`: one machine works on another without your computer in between, and never with more rights than yours.
  `hop agent --machines` gives the agent there hop as a tool, so it can hand work on. See
  [the guide](docs/guide.md#work-from-machine-to-machine).
- `hop start --restart` and `hop agent --restart`: when the machine restarts, the job starts again, and an agent goes on with
  its conversation. Only with the rights that you have then. Also in the MCP server and the SDKs. See
  [the guide](docs/guide.md#jobs-that-survive-a-restart).
- `hop status` says when an offline machine was last seen. `hop list --json` and the SDKs have it as `seen`.

### Fixed

- `hop watch` and the `watch` of the SDKs told nothing of a job that ended while the connection was lost, so a sidebar could
  show it as running. Now the end comes as soon as the machine is back. Both computers need this version to hear how it ended.
- A job that a shutdown of the machine ended is `lost`, not `stopped`.
- TypeScript SDK: `session.stdout.pipeThrough(new TextDecoderStream())` passes the type check with new versions of `@types/node`.
- Rust SDK: `Session::wait` could say "hop ended too early" for a program that ended well.
- `go build ./...` and `go vet ./...` work on Windows, and on all systems that hop can't control.
- The TypeScript SDK on npm and the Rust crate have the same version as hop.

## 0.6.1

### New

- `hop setup zed`. Settings with comments are no trouble any more, for no agent, and the comments stay.
- A second small gate to read, in [JavaScript](spec/examples/gate.mjs).
- FreeBSD, OpenBSD, NetBSD, DragonFly and illumos are tested now, in virtual machines each month. They can control others.
- On Windows, `hop update` says what to run when Scoop or winget installed hop.

### Fixed

- From Windows to its own WSL, large transfers without SSH could stop for 47 seconds, because Windows gets stuck passing
  them on. `hop share` in WSL now gives the address of WSL first, and 127.0.0.1 only for when that one is gone.
- The README of `hop-machines` on npm has links that work there, and starts with what you need to use it.

## 0.6.0

### New

- **The protocol is open for others:** [spec/](spec/README.md) says what an implementation needs, with a JSON schema, a kit that
  checks a gate, and a second, small gate in Python. [GOVERNANCE.md](GOVERNANCE.md) says how it changes.
- `info` says what a machine can, in `can`, so that a client need not look at its version.
- Homebrew and Scoop.
- `hop watch` tells what starts and ends on your machines, what waits for a yes and which are offline, also for
  programs with `--json` and `hop api`.
- Where you start something, `@any`, `@linux`, `@darwin`, `@arm64` or `@linux/arm64` can stand for a machine: hop takes
  the least busy one that fits.
- A machine can have several addresses, and hop takes one that works: at home the local one, elsewhere that of
  Tailscale. A running session goes on through the other one. `hop address box` shows them, and `--add`, `--first`
  and `--remove` change them.
- `hop share` puts both the Tailscale name and the local IP into the code, and `--address` takes several with commas.

### Better

- Without SSH, one address can't take all places of those who did not prove who they are, and `hop log` counts who was refused.

### Fixed

- Without SSH, hop could hang for ever when the network died while it sent something. Now it connects again.
- SDKs for TypeScript and Go: a start that was given up at a bad moment could leave its command running.
- `hop jobs` no longer shows steps of hop itself for a moment, such as sending your files.

## 0.5.0

### New

- `hop add root@server` installs hop on a server and pairs it, with the SSH login that you have.
- `hop status` shows whether all works, and how to fix what doesn't. With a name it fails when that machine is offline.
- `hop setup` lets Claude Code, Codex, OpenCode, Gemini CLI, Cursor, Windsurf and GitHub Copilot use your machines.
- `--here` for `run`, `start`, `exec` and `agent` takes the project of your folder along, also what is not committed.
  `hop fetch` gets the work of an agent back as a branch, and `hop fetch --apply` puts it into your files.
- `hop terminal box` is a real terminal on a machine. It goes on without you, and `--attach` comes back to it.
- `hop ports` shows what listens on a machine, and `hop open box` lets you pick.
- A container image, `ghcr.io/thealphaones/hop`, for each release.
- `hop open box:3000` shows a web app of a machine in your browser, or gives you any other port.
- `hop config notify` tells you on your phone, in Slack or in Discord when a job or an agent is over.
- `hop update` gets the newest hop, here or on a machine.
- `hop approve --deny` refuses a command, and the agent hears it.
- `hop log` has `-n`, `-f` and `--json`. `hop audit` is another name for it.
- `--json` for `status`, `share`, `add`, `peers`, `running`, `approve`, `log`, `mode` and `config`.

### Better

- Requests over SSH share one connection, so small ones are about three times faster.
- A lost SSH connection shows after 15 seconds and not 30.

### Fixed

- On Android, hop finds the programs of Termux first, and shows the storage that matters.
- An agent that is not installed is told at once, and not in the output of its job.
- The help showed wrong names for some values, such as `--for hop peers`.

## 0.4.0

- Mode `full`: a yes at pairing, and then no questions. No time limits.
- `hop` alone asks what you want to do.
- The skill for agents, `hop copy`, `hop files`, `hop rename`, and JSON for lists.
