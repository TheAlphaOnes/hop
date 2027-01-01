# Architecture

## The idea

A coding harness starts agents as child processes and talks to them through
standard input and output. hop makes that work when the agent, or the command,
is on another computer of the same owner:

- it feels like a local process (`hop exec box -- claude --print ...`),
- it survives a lost connection, a sleeping laptop and a restart of the harness,
- it can do only what the owner of that computer allowed.

hop is not a new network protocol. SSH, or TLS where there is no SSH, carries the
bytes, proves who is who and encrypts. MCP talks to agents. hop adds the part that both lack: **what an agent
may do on the machine, and work that goes on without a connection.** That part is [open for other implementations](../spec/README.md).

### What it is not

- Not a VPN, not a relay, not a cloud service. It never needs a server of ours.
- Not a terminal multiplexer with panes and tabs. A terminal of hop goes on without you, and tmux works in it.
- Not a fleet manager. It is for the computers of one owner, not for thousands.
- Not a container platform. The sandbox limits an agent; it does not hold
  a determined attacker with a kernel exploit.

## Parts

    your computer                          the other computer
    ─────────────                          ──────────────────
    harness ── SDK ──── hop api ──┐
    harness ── stdio ── hop exec ─┤
    agent ──── MCP ──── hop mcp ──┼─ ssh ── sshd ── hop gate ── keeper ── sandbox ── command
    git ─────────────── hop:// ───┤                 (policy)    (one per     (bwrap,
    you ─────────────── hop run ──┘                              session)     Seatbelt)
                                                               │
                                                             proxy ── the model, named hosts

All are the same program.

| Part | Does | Trusts |
|---|---|---|
| **client** (`run`, `exec`, `watch`, `mcp`, `api`) | Finds the machine, speaks the protocol, connects again after a loss | The pinned key of the machine. Never what comes back: that is data |
| **gate** | Starts for each connection. Checks the peer, the grant and the approval, writes the log | sshd, for which key was used. Nothing that the client says |
| **keeper** | One per session. Owns the process, its output on disk and its limits. Lives on without a connection | The gate, as the same user, through a socket in a private folder |
| **proxy** | In the keeper. The only way out of a sandbox without network. Knows the hosts of the grant, and adds the key of the owner to requests for the model | Nothing that comes from the sandbox |
| **sandbox** | Limits what the command can read, write and reach | The kernel |
| **policy** | Grants, approvals and pairings, in one file with a lock | The user account of the owner. Agents in the sandbox can't reach it |

### Without SSH

`hop share --direct` puts `hop serve` in the place of sshd, and nothing else changes:

    client ── TLS 1.3 ── hop serve ── hop gate ── keeper ── sandbox ── command

`hop serve` only finds out whose key it is and starts a gate, one process for each
connection. The gate trusts it as it trusts sshd. Certificates are made on the spot
and only carry a key, so there are no authorities, names or dates to check. In the
TLS stream, each piece has its length (2 bytes). Length 0 is a sign of life, so that
both sides notice within 45 seconds that the other is gone, and 65535 is the end of
one direction.

`hop serve` also listens on UDP, on the same port, for the same thing over QUIC (`hop/2`, [quic-go](https://github.com/quic-go/quic-go)).
Both sides show the same keys, and the same gate, rights and log come after it. 0-RTT is off, so nothing can be sent twice.

One connection carries many requests, each on its own stream with a gate of its own, so a lost packet of one holds up no
other. Each `hop` is a process that soon ends, so on your computer **`hop hold`** keeps the connection, as `ssh` does with
ControlMaster. The first request starts it, the others reach it at a socket in `~/.hop/quic`, and it leaves after a minute
without a request. It decides nothing and only passes bytes on. What follows from that:

- A `hop` that is killed closes the socket, so the machine hears it at once.
- A connection that gives no answer within 3 seconds, such as after a sleep, is replaced. Nothing of a request was sent
  before the answer, so none runs twice.
- `hop serve` asks for each stream whether the key is still known, and ends the whole connection if not. It allows 64
  requests at once on a connection, and one counts until its gate has ended.
- Without `hop hold`, a `hop` connects by itself: on Windows, for a pairing, after a lost connection, and when the path of
  `~/.hop` is too long for a socket.

The client uses TCP unless `HOP_TRANSPORT` says otherwise: `auto` tries QUIC and, after 250 ms, TCP beside it, with a
connection for each request; `quic` uses only QUIC. TCP stays the default until the proposal for QUIC
([#24](https://github.com/TheAlphaOnes/hop/issues/24)) is decided. Signs of life go every 5 seconds, and 15 seconds of silence are the end. A refused TCP does not end the try over QUIC.

`hop serve` starts the gate with the first byte of a request, so a try that lost the race costs no process.

```mermaid
flowchart LR
    client["hop, one for each request"] -- "TCP 4670, TLS 1.3, hop/1 (default)" --> serve["hop serve<br/>finds out whose key it is"]
    client -. "socket, HOP_TRANSPORT=quic" .-> hold["hop hold<br/>keeps one connection"]
    hold -. "UDP 4670, QUIC, hop/2, a stream for each request" .-> serve
    serve --> gate["hop gate<br/>decides on rights"] --> keeper["keeper"]
```

**Planned**, in the drawing "Simple Connection": QUIC is the way for every machine, over the normal network or Tailscale.
SSH stays for who picks it with `hop share --ssh`; hop never switches to it by itself. The TCP way and `HOP_TRANSPORT` go away, after one release in which older hops still get in.

After a restart, launchd (macOS) or systemd (Linux) starts `hop serve` for your user,
because of a file that `hop share --direct` leaves there and `hop serve --stop` takes
away. A Mac does that when you log in. Linux does it at the start, if systemd lets your
user linger; hop asks for that, and tells you when it is not allowed. Without systemd, or
with another `--home`, you start `hop serve` yourself.

### Why there is no daemon

The first plan had a service, `hopd`. A keeper per session is better:

- Nothing to install. Two commands stay two commands.
- A crash ends one session and not all of them.
- hop can be updated while sessions run.
- There is no program that listens all the time, unless you choose `--direct`. That
  one holds no sessions, so they survive its end too.

The price: work does not go on by itself after a restart of the machine. A session is
then marked as lost. That is honest, because the process is gone too.

A job with `--restart` is the exception. The gate saves its request beside the session, and leaves a file for systemd or
launchd that runs `hop again` once at the start; `hop serve` does the same, for containers. That makes each request
once more, as if the client had sent it: the rights are not saved, so only those of now count. The new id comes from the old
one, so two that do this at the same time start one job. Then it ends, so there is still no daemon. The code is in `internal/machine/again.go`.

A screen needs no daemon of ours either. See [below](#screen-control-planned).

## Where the code is

    main.go               starts internal/cli, nothing else
    internal/
      cli/                the commands, and what people see
      api/                the way in for the SDKs (hop api)
      mcpserver/          the way in for agents (hop mcp)
      client/             your side: machines and their addresses, connections, connecting again, choosing one
      machine/            the controlled side: pairing, rights, approvals, the gate and its news (watch)
      session/            the keeper, and what stays of a session on disk
      sandbox/            bubblewrap, Seatbelt, the built-in one for Linux, and the proxy
      agents/             how to start Claude Code and Codex, their keys, and what hop setup changes
      direct/             the connection without SSH
      procs/              finding and ending processes, their ports and the load, for each system
      audit/              the log
      notify/             tells the owner that a job is over
      keys/               keys and pairing codes
      proto/              what both sides say to each other
      store/              files in ~/.hop
    e2e/                  tests of the whole program
    spec/                 the protocol for others: schema, kit, and two small gates in Python and JavaScript
    sdk/                  TypeScript, Go and Rust
    skills/               what agents should know about hop; a part of the program

What is higher in the list may use what is lower, never the other way around. The
side of the agent (`client`, `api`, `mcpserver`) never uses the controlled side
(`machine`, `session`, `sandbox`). `internal/structure_test.go` checks both. So Windows
gets only the first side: `cli/controlled.go` has the commands of the other one.

## One primitive: the session

A session is a command with its input, its output on disk, limits and an end.

- **Remote job**: a session that nobody writes to.
- **Headless agent** (`hop agent`): a session that the machine starts from a task. The
  machine knows the options of each agent, so its log says what was asked.
- **Remote agent** (`hop exec`): a session whose input and output are the protocol of the
  agent (stream-json, `codex app-server`, ACP). hop does not read it.
- **Terminal** (`hop terminal`): a session with a pseudo-terminal, whose size follows your window. One window has it at a
  time; a newer one takes it over, and the older one is told. Coming back shows only the end of the output.
- **Quick command** (`hop run`): a session that ends with the command here. When only the
  connection is lost, it goes on and the client comes back.

So there is one place that starts programs, one that stops them, one that
limits them and one that logs them.

    starting ──> running ──> ended (exit code | stopped | timed out | over a limit)
                    │
                    └──────> lost  (the machine restarted, or the keeper died)
                                 └──> a new session, if it was started with --restart

### Connecting again without losing a byte

The keeper writes each piece of output to disk before it sends it, with its
position. A client that comes back says the last position that it saw. Input has
positions too: the keeper says how much it took, and the client sends the rest
again. So a harness sees one unbroken process. Details: [protocol.md](protocol.md).

A watch has no positions. The state that begins it has the time of the machine, and after a loss the client gives that back
and gets what ended since. It tells only what it did not tell before, so a sidebar never shows a job as running that is over.

### Taking the project along

`--here` needs no protocol of its own. The client makes a commit of the folder as it is, without touching its branch
or index, and pushes it with git over hop to a folder of its own on the machine. What git ignores stays at home. The work
of an agent is a branch there, `hop fetch` gets it, and `--apply` merges it into your files. The client remembers in
`refs/hop/applied` what it applied, so that a second time brings only what is new. The sessions that hop needs for its own
steps are forgotten as soon as the client saw their end, so `hop jobs` shows only your work.

### From machine to machine

`hop link web db` needs nothing new between the machines. The client starts `hop share --link` on db and `hop add` on web, each in a
session, and adds the addresses of db that it knows. After that, web is a paired computer of db like any other, with a key of its own.

What is new is one field on db: `under`, the computer in whose session the code was made. The gate cuts the rights of web down to
those of that computer for each request, and so on up to the first one. To revoke one takes away all under it. The code is in
`internal/machine/under.go`.

An agent with `agent.machines` gets `hop mcp` of its own machine. `HOP_DEPTH` in its session counts the machines on the way, and a gate
refuses the fifth.

### No time limits on work

Only getting in has a time: a code, a handshake, an approval. A paired computer stays
paired, and what it starts runs until it is done or somebody stops it. The keeper checks the
free space of the disk while it writes output, and ends a command only before the disk is
full. What has ended stays for 30 days, big outputs for at least one.

### When a machine has too much to do

With full rights, nothing but hop stands between an agent and a server without memory. There is still no daemon: each keeper
looks after its own session, and reads the state of the machine once a second, which is a few small files.

    keeper ── before the start: the kernel should end this work first, if it must (oom_score_adj)
      ├── root on Linux: a cgroup for the session, and the kernel holds the limits
      ├── all others: adds up its processes, but only when the machine is so full that it could be this session
      └── the machine has little memory left, and no session takes more: one notice to the owner

A session over its limit ends with `resource_limit`, and the rest of the machine goes on. In a container, hop counts with the share of
the container and not with the memory of the computer. The gate tells the same to everybody who watches (`overloaded`, `relieved`), and
names only sessions of the one who asks. `@any` takes an overloaded machine last. The code is in `internal/procs` (`usage`, `group`)
and `internal/session/guard.go`.

## Grants

The owner gives each paired computer a grant. A new one gets the default:
`full` in a container, otherwise the sandbox where it works, and read-only where not. A code
of `hop share --mode` gives its computer another mode.

| Field | Meaning |
|---|---|
| `mode` | `read-only`, `sandbox`, `host` or `full` |
| `network` | off or on, only for the sandbox |
| `hosts` | What the sandbox can reach without network, from `hop network` |
| `logins` | Agents that can use a key of the owner, from `hop login` |
| `read` | Folders with programs that the sandbox may start, from `hop allow` |
| `limits` | Sessions at once, and for each: time, output, memory and processes. Only the memory has one that the owner did not set: 90% |

A harness and a phone can so have different rights on the same machine. The
shared folder is one for the machine. More about all this: [security.md](security.md).

## Screen control (planned)

An agent can test an app with a window, or use a program that has no command line, on a machine that you own.

**A screen is a session.** [cua-driver](https://github.com/trycua/cua/tree/main/libs/cua-driver) sees, clicks and
types, and it speaks MCP through standard input and output. hop carries such programs already. So there is no new
service, no new port and no second place that decides on rights:

    agent ── hop mcp ── SSH or TLS ── hop gate ── keeper ── cua-driver ── apps on a virtual or a real desktop
    you ──── hop open ─────────────── hop gate ── the picture of that desktop, to watch

This was tried on 2026-12-27 with the hop of that day and cua-driver 0.87.0, in a Debian container with Xvfb. Through
`hop exec`, a test program read a window, typed into its field and pressed OK, and the app got the text. Each
step took 8 to 19 ms on one computer. `hop open box:5900` reached the VNC server of the same desktop. An earlier plan had a
helper of ours in the desktop session. It is not needed.

What is left to build:

- **`hop screen box`** starts it, and the tools of the screen appear in `hop mcp`. The machine knows how to start
  it, as with `agent`, so the client can't choose the program.
- **hop fetches cua-driver** in a fixed version and checks its checksum. It sends usage data unless one turns that
  off. hop sets that in the session, because the variables of a container don't reach it.
- **A virtual desktop** when there is none: Xvfb, a small window manager and x11vnc, from the packages of the system. Servers and
  containers come first. Most agents of hop work there, and nothing of yours is on that screen.
- **Rights.** A field of its own in the grant: `off`, `view` or `control`. In `full` mode a client can start a screen
  anyway, so the field is for the other modes. Control reaches as far as `full`, because an agent can click in a terminal.
- **Stop and log.** `hop stop`, `hop kill` and `hop revoke` end it, as any session. The log tells that a screen was
  started, by whom and until when. It does not tell each click, because hop doesn't read what a session says.

Real desktops come after that:

- On a Mac, `cua-driver mcp` talks to its own app in the desktop session, and the owner has to allow Accessibility and
  Screen Recording there once. This way is in its docs. We have not tried it through hop.
- A sign on the screen while an agent works, and a key that stops it, need code for each desktop. Not solved.
- GNOME and KDE let cua-driver do less in the background than macOS and Windows do.
- On Windows, hop can't be controlled at all yet.

For web apps none of this is needed: `hop agent --browser` gives the agent a browser without a window, as below.

## Moving an agent

`hop move` is `--here` with one more file. Claude Code and Codex keep each talk in a file of JSON lines, and can go on with it on
another computer. The client finds the newest one of the folder, asks the machine if its `can` has `chat`, pushes the project, and writes
the file to `.hop-chats/<job>/` in the shared folder. `agent.chat` of the `start` names it:

    chat file ── .hop-chats/<job>/ ── keeper ── wrapper ── agent, on a branch of its own

The gate knows how each agent wants it, so a harness does not have to: Claude Code reads the file, makes a talk of its own from it, and
the copy is deleted. Codex finds a talk only in its own folder, so the file moves there. The id is in the record of the session as
`talk`. `hop fetch --chat` asks for that file, through a normal session, and `internal/agents/chats.go` puts it in its place here.
hop never reads what is said in a chat, and there is no new right: who may start an agent may give it a chat.

Not planned: an agent that goes on in both places as one, and a chat of one agent for the other.

## A browser for agents

An agent on a server that builds a web app has to see it. `agent.browser` of a `start` adds one MCP server to Claude Code or
Codex, `agent-browser mcp`, which starts a Chrome without a window. All of it are processes of the session of the agent:

    keeper ── agent ── agent-browser ── Chrome ── the app on localhost, or a website through the proxy of hop

So there is no new service, port or right. The gate looks for the programs before it starts, and gives each session a
browser of its own. Chrome builds a sandbox for its pages, which is not possible inside that of hop, so there it is off and
the walls of hop hold it. `hop` does not install the browser, because that is for the owner to decide.

Not planned: tabs that a person and an agent share. `hop open` shows a person the same app in their own browser, and to
show more is the work of a harness.

Looked at and not chosen: robotgo is a library for input and pictures, with a different part for
each Linux desktop, and does not read what is in a window. RustDesk is made for people and is under AGPL.
VNC alone sees only pixels, so here it is only for watching.

## SDKs

They start `hop api` and speak JSON lines with it, the same frames as between
client and gate. None has SSH, keys or connecting again in it. So three
languages can't have three different security holes, and an update of hop fixes
all of them. Rules and tests: [sdk.md](sdk.md).

## Decisions

| Decision | Instead of | Because |
|---|---|---|
| Use the `ssh` of the system first | An SSH library | Its keys, updates and 25 years of attacks |
| TLS 1.3 of Go for `--direct` | An SSH library, WireGuard, own cryptography | It is in Go already, small to use, and well tested. Go has it on Windows too |
| quic-go for QUIC, chosen by the client | Own QUIC, a C or C++ library | Go's own `crypto/tls` has only the handshake of QUIC. quic-go is pure Go, so one static file for each system stays |
| Forced command per key, with SSH | A port of our own | Nothing new listens. A stolen key opens only the gate |
| JSON lines | gRPC, protobuf | One can read it, and every language has it. Base64 costs a third on data, which text can bear |
| Keeper per session | A daemon | See above |
| bubblewrap and Seatbelt | Docker | Starts in milliseconds and needs no root and no daemon. Apple doesn't support own Seatbelt profiles, so hop proves that they hold |
| A Go library for Linux without bubblewrap | Walls of our own, or no sandbox there | One download is enough on most systems. It only steps in when bubblewrap can't, because it is young |
| SDKs start `hop api` | The protocol in each language | See above. Costs a process for each request |
| A token, and an address of hop for the model | Opening TLS with a certificate of our own, as others do | Claude Code and Codex let one set the address. So hop never reads other traffic, and no program has to trust a new certificate |
| creack/pty for terminals | Our own calls to each system | Small, widely used, no C. The rest of a terminal is a normal session |
| Git for sending a project | rsync, archives | Only sends what changed, knows what to leave out, and brings work back as a branch |
| JSON files for the state | A database | Small, one writer at a time, and one can read them |
| Go | Rust | One static file for each system, and quick to build. KrakenCode only starts the program, so its language does not matter |
| cua-driver in a normal session, for screens (planned) | A helper of ours in the desktop, robotgo, VNC | It reads windows and not only pixels, on three systems. A session has rights, log, stop and connecting again already |
| No relay | A server for hard networks | Tailscale solves it. A relay would be a target, and a bill |
