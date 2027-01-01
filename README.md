<div align="center">

# hop

**Give your coding agents a server to work on.**

Connect Claude Code, Codex or your own harness to any server, container or computer you own.<br>
Pair once. No accounts, no cloud, no time limits.

[![Release](https://img.shields.io/github/v/release/TheAlphaOnes/hop?color=black)](https://github.com/TheAlphaOnes/hop/releases/latest)
[![License](https://img.shields.io/badge/license-Apache--2.0-black)](LICENSE)
[![skills.sh](https://img.shields.io/badge/skills.sh-hop-black)](https://skills.sh/thealphaones/hop)

[Install](#install) · [Quick start](#quick-start) · [What you can do](#what-you-can-do) · [Access](#access) · [Guide](docs/guide.md)

</div>

---

```console
$ hop run box "npm test"
$ hop agent --here box claude "fix the failing tests"
$ hop fetch box <job>
```

Your agent stays on your laptop, or runs on the server. The work happens on the server either way,
and it goes on when you close the lid.

## Why hop

- **Pair once.** A one-time code connects two computers for good, until you revoke it.
- **Work is never cut off.** Jobs and agents run until they are done. When the connection drops,
  hop comes back and continues the output without losing a byte.
- **You set the trust.** Everything without questions on a server for agents, or a sandbox on a
  machine with other things on it.
- **Fits your tools.** MCP server, agent skill, command line, git remote, and SDKs.
- **One binary.** It connects directly over QUIC, or through the SSH server that you have if you pick that.

## How it works

```mermaid
flowchart LR
    subgraph yours["Your computer"]
        agent["Your agent or harness"] --> hop["hop<br/>MCP, SDK, command line"]
        you["You"] --> hop
    end
    subgraph machine["Your server, container or other computer"]
        gate["Gate<br/>checks rights, writes the log"] --> keeper["Keeper<br/>keeps the work going"]
        keeper --> work["Commands and agents<br/>in a sandbox, or with full access"]
    end
    hop -- "QUIC, or SSH if you pick it" --> gate
```

The machine decides what is allowed, not the computer that asks. When the connection drops, the keeper
goes on, and hop continues where it was. More in [Architecture](docs/architecture.md).

## Install

**Linux, macOS, Termux**

```sh
curl -fsSL https://raw.githubusercontent.com/TheAlphaOnes/hop/master/install.sh | sh
```

**Homebrew**

```sh
brew tap TheAlphaOnes/hop https://github.com/TheAlphaOnes/hop
brew install TheAlphaOnes/hop/hop
```

**Windows**, with [Scoop](https://scoop.sh)

```sh
scoop bucket add hop https://github.com/TheAlphaOnes/hop
scoop install hop/hop
```

**Others:** the image `ghcr.io/thealphaones/hop`, `go install github.com/TheAlphaOnes/hop@latest`, or a file from the
[releases](https://github.com/TheAlphaOnes/hop/releases/latest). There is one for each of 22 systems.

`hop update` gets the next version, and `hop update box` does it on a machine.

**The skill for your agent,** from [skills.sh](https://skills.sh/thealphaones/hop). It teaches Claude Code, Codex, Cursor and
others how to use hop. It doesn't install hop itself:

```sh
npx skills add TheAlphaOnes/hop
```

## Quick start

You need hop only on your own computer. If you can log in to the server with SSH, this does the rest:

```sh
hop add root@203.0.113.5     # installs hop there, pairs it, and asks what agents may do
hop setup                    # lets Claude Code, Codex, Cursor and others use it
```

hop connects over UDP port 4670, so open it in the firewall of the server, or stay on SSH with `hop add --ssh`.

Then ask your agent to *"run the tests on box"*, or do it yourself: `hop run box "npm test"`.

Not sure what to type? Run `hop` alone, and it asks. When something doesn't work, `hop status` says why and what to do.

<details>
<summary><b>Without SSH</b>, for a home computer, Tailscale or a phone</summary>

<br>

Install hop on the machine too, and let it print a code that works once:

```sh
hop share --mode full    # a server for agents: no sandbox, no questions
hop share                # any other machine: asks what agents may do
```

On your computer:

```sh
hop add hop_...
```

</details>

<details>
<summary><b>In a container</b></summary>

<br>

```dockerfile
FROM debian:stable-slim
RUN apt-get update && apt-get install -y curl ca-certificates git \
 && curl -fsSL https://raw.githubusercontent.com/TheAlphaOnes/hop/master/install.sh | sh
CMD ["hop", "serve"]
```

```sh
docker build -t agent-box .
docker run -d --init --name box -p 4670:4670/udp -v hop:/root/.hop agent-box
docker exec box hop share --name box --address <address of the host>
```

Agents get full access in a container by default, because the container is the wall. So don't
mount the Docker socket, or folders of the host that agents must not change.

</details>

## What you can do

**Run commands and jobs**

```sh
hop run box "npm test"              # wait for it
hop run pi,mac "npm test"           # on several machines, or on "all"
hop start box "make release"        # in the background; prints a job id
hop start --restart box "./worker"  # and again when the machine restarts
hop run @linux/arm64 "npm test"     # on the least busy machine that fits, or @any
hop logs -f box <job>               # watch it from anywhere
hop watch                           # what starts, ends or waits for you, on all machines
hop config notify https://ntfy.sh/… # on the machine: tells your phone when a job is over
```

**Hand over whole tasks** to Claude Code or Codex on the machine, each on a git branch of its own

```sh
hop agent -d --here box claude "fix the failing tests"   # takes your folder along, also what is not committed
hop fetch box <job>                                      # gets the work back as a branch
hop fetch --apply box <job>                              # or puts it into your files
hop agent --continue <job> box claude "now update the docs"
hop agent --here --browser box claude "fix the login page, and look at it"   # with a browser on the machine
```

**Move your agent**, with its chat and your folder, and close the laptop

```sh
hop move box "finish the tests"     # Claude Code or Codex goes on there
hop fetch --apply --chat box <job>  # the work and the chat are back
```

**Move code and files**

```sh
hop git                             # once, then git knows hop://
git push hop://box/myapp main
hop copy box:out/report.pdf .
```

**Let your servers work together**, never with more rights than you have

```sh
hop link web db --mode sandbox
hop agent --machines web claude "run the slow tests on db, and fix what fails"
```

**See what it built**, in your own browser

```sh
hop ports box                       # what listens there
hop open box:3000                   # also for a database, or any other port
```

**Work there yourself**, in a real terminal that goes on when you close the window

```sh
hop terminal box
hop terminal --attach <job> box     # go on, also from another computer
```

**Take the way that works.** A machine can have several addresses: the local one at home, Tailscale or a domain
elsewhere. hop takes the one that answers with the right key, and running work goes on when you change the network.

```sh
hop address box --add box.example.com
```

**Build on it.** `hop exec` makes a remote program behave like a local process, so a harness can
start agents on a server as it does at home. Or use the SDK for [TypeScript](sdk/typescript),
[Go](sdk/go) or [Rust](sdk/rust):

```ts
const box = new Hop().machine("box")
const { end, stdout } = await box.run("npm test", { dir: "myapp" })
```

## Access

Only the owner decides, on the machine itself.

| `hop mode` | Agents can | Good for |
|---|---|---|
| `full` | do everything that your user can, without asking | servers and containers for agents |
| `sandbox` | change only one shared folder, and reach only the network that you allow | machines with other things on them |
| `host` | the same, and ask you to approve single commands outside | your own computer |
| `read-only` | look, and read the shared folder | a machine to keep an eye on |

`hop peers` shows who has access, `hop log` what they did, and `hop revoke` ends it.

> [!IMPORTANT]
> With `full`, a tricked agent can do all that you can. Read
> [where the security ends](docs/security.md#where-it-ends) before you use hop on a machine that matters.

## Systems

| | Controls others | Can be controlled |
|---|:---:|:---:|
| Linux, macOS | ✓ | ✓ |
| Windows | ✓ | [in WSL 2](docs/guide.md#windows) |
| Android (Termux) | ✓ | [without a sandbox](docs/guide.md#android) |
| FreeBSD, OpenBSD, NetBSD, DragonFly, illumos | ✓ | – |

## Documentation

| | |
|---|---|
| [Guide](docs/guide.md) | Connecting, access, settings, and notes for each system |
| [Security](docs/security.md) | What hop protects, how, and where that ends |
| [Architecture](docs/architecture.md) | How it works, and why it is built this way |
| [SDKs](docs/sdk.md) | For your own harness |
| [The protocol](spec/README.md) | Open, with a schema and a program that checks your implementation |
| [Agent skill](skills/hop/SKILL.md) | What agents learn about hop. Install it with `npx skills add TheAlphaOnes/hop`, or with `hop skill claude codex` |
| [Roadmap](docs/roadmap.md) and [changes](CHANGELOG.md) | What comes next, and what is new |

## An open protocol

MCP connects agents with tools. hop connects them with machines, and how it does that is
[written down](spec/README.md) for everybody: the messages, a schema, and a kit that checks an implementation.
hop is the first one, and there are two small ones to read, in [Python](spec/examples/gate.py) and in [JavaScript](spec/examples/gate.mjs).

```sh
go run github.com/TheAlphaOnes/hop/spec/conformance@latest -- <your gate>
```

Ideas for the protocol are [welcome](GOVERNANCE.md), also from other tools that do the same.

## Privacy

hop has no account, no telemetry and no server of ours. Your computers talk only to each other. Only the
installer and `hop update` contact GitHub, for the download.

## Contributing

Issues and pull requests are welcome, and [CONTRIBUTING.md](CONTRIBUTING.md) has a list of good ways to begin. You need Go, and nothing else to build it:

```sh
go build -o bin/hop .
go test ./...
```

## License

[Apache-2.0](LICENSE)
