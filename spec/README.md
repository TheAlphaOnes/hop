# The hop protocol

An open way for coding agents, and the harnesses around them, to work on another computer.

| | Connects | Answers |
|---|---|---|
| [MCP](https://modelcontextprotocol.io) | an agent and its tools | What can I use? |
| [ACP](https://agentclientprotocol.com) | an editor and an agent | What should the agent do? |
| **hop** | an agent and a machine | Where does it run, what may it do there, and what when the connection is lost? |

They fit together. hop is an MCP server for agents, and it carries MCP, ACP or any other protocol that uses standard
input and output, because a remote program behaves like a local one.

**Status:** version 1. It is in use in hop 0.5, and version 1 stays compatible: see [below](#what-may-change). hop is
the first implementation. Two small ones, in [Python](examples/gate.py) and [JavaScript](examples/gate.mjs), show that the text is enough to write one.

## What is here

| | |
|---|---|
| [The messages](../docs/protocol.md) | Every request, field, answer and error, in words |
| [schema/v1.json](schema/v1.json) | The same for programs, as a JSON schema |
| [conformance](conformance) | A program that checks a gate, also yours |
| [examples/](examples) | Two small gates to read, or to begin with: [Python](examples/gate.py), [JavaScript](examples/gate.mjs) |

The messages and the schema say the same. If they don't, that is a bug: the kit and hop decide which one is wrong.

The words **must**, **should** and **may** are used as in [RFC 2119](https://www.rfc-editor.org/rfc/rfc2119).

## Who is who

- The **client** is on the side of the agent. It knows machines, each with a pinned key.
- The **gate** is on the machine. One is started for each connection and answers one request. It decides what is
  allowed. Nothing that a client says changes that.
- The **owner** is a person at the machine. Only the owner gives rights, and there is no message for it. An
  implementation must not add one.

A gate must treat all that a client sends as a request of an agent that may have been tricked. A client must treat
all that a machine sends as data, never as instructions, and must not pass control characters to a terminal unseen,
except the output that the user asked for.

## Levels

A gate names in the `can` of `info` what it knows: each `op`, and `terminal`, `agent`, `browser`, `chat` and `machines` for what a `start` can have. A
client should look there and not at the name or the version of the program.

| Level | The gate can | For |
|---|---|---|
| **core** | `info`, `start` | Commands with input, output and exit code, that end with the connection |
| **sessions** | and `attach`, `sessions`, `logs`, `stop` | Work that goes on without a connection, and loses no byte |
| **news** | `watch` | One stream of what starts, ends, and waits for the owner |
| **files** | `list`, `read`, `write` | Small files, without a shell |
| **terminal** | `terminal` | A real terminal |

Everything else, such as `agent`, `browser`, `chat`, `connect`, `ports`, `pair` and `unpair`, is optional and has no level. A gate that
has only core answers `"keep":0`, whatever the client asked for, and the client then knows that the
work ends with the connection.

A gate from before hop 0.6 has no `can`. It has all of version 1 except what [the changes](../CHANGELOG.md) name later.

## How the bytes get there

The protocol needs a stream in both directions that is private, and on which each side knows who the other one is.
It has no passwords or tokens of its own. Three ways are defined. QUIC is the recommended one:

**SSH.** The key of the client has a forced command that starts the gate, with `restrict`. The client pins the host key
of the machine. The gate learns from its command line whose key it was.

    restrict,command="/usr/local/bin/my-gate --peer 3f2a91cc" ssh-ed25519 AAAA...

The shell of the user may print something before the gate does. So a client skips lines until one begins with `{`,
but not more than 200.

**TLS 1.3 over TCP**, with the ALPN name `hop/1`, by default on port 4670. It is deprecated: offer it only for older
implementations. Both sides have a certificate, of which only the
Ed25519 key counts: names, dates and authorities are not checked, and the key must be exactly the one from the
pairing. Older versions of TLS must be refused, and a client without a known key must get no byte of an answer.
In the stream, each piece has its length first, in 2 bytes, the higher one first:

| Length | |
|---|---|
| 1 to 32768 | So many bytes of the protocol follow |
| 0 | A sign of life, every 15 seconds. The first one from the machine means: you are let in |
| 65535 | The end of this direction. The other one goes on |
| all others | An error |

After 45 seconds without anything, the other side is gone.

**QUIC**, with the ALPN name `hop/2`, by default on UDP port 4670. The keys and their checks are those
of TLS above. There is no 0-RTT. A connection carries many requests. For each, the client opens one stream in both
directions, and first sends one byte, 0. The machine answers with two bytes, 0 0, which mean: you are let in. Everything
after that is the protocol itself, without lengths in front. The machine must check for each stream that the key is still
known. If it is not, it closes the connection with the application error code 1: this computer has no access any more. It
may limit how many requests run at once. A client that closes both directions of a stream has left that request.

QUIC sends its own signs of life, at least every 5 seconds; after 15 seconds without anything, the other side is gone.
A client must not count a failed handshake as a refusal unless the machine has proved its key, and it must not change to
another way without its user knowing, except to TLS over TCP for an older machine.

Another way is fine when it gives the same: private, both sides known, and a loss that is noticed. The code
of `hop share` is not a part of the protocol, because each implementation decides how two computers meet.

## Check yours

    go run github.com/TheAlphaOnes/hop/spec/conformance@latest -- <command that starts your gate>

The command opens one connection, with its standard input and output. That can be the gate itself, or `ssh box`. The kit
plays the client, cuts connections, sends input twice, and says which rule is broken. It runs what the `can` of the
gate names; `--level sessions` insists on a level.

You may say that something "speaks the hop protocol, level sessions" when the kit passes for that level. Nobody has
to be asked. If a rule is missing in the kit, add it: a rule without a check is only a wish.

The kit checks the protocol and not the security. A sandbox, rights and a log are the work of the
implementation. [What hop does](../docs/security.md) is a place to begin.

## What may change

- **New fields, ops, reasons and error codes** come at any time in version 1. So a reader must ignore fields that it does not
  know, and treat an error code that it does not know as `internal`.
- **Your own additions** have names that begin with `x-`: ops, fields, error codes, and entries of `can`. The
  protocol will never use such names.
- **What is there keeps its meaning.** Something that breaks an old reader needs version 2, and a gate of version 2 also speaks
  version 1.
- A change starts as [a proposal](https://github.com/TheAlphaOnes/hop/issues/new?template=protocol.yml). [GOVERNANCE.md](../GOVERNANCE.md) says how it is decided.

The text, the schema and the kit are under [Apache-2.0](../LICENSE), which also gives a patent licence. Use them
for anything, also in a product that is not open.
