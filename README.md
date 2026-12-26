# hop

[![Test](https://github.com/TheAlphaOnes/hop/actions/workflows/test.yml/badge.svg)](https://github.com/TheAlphaOnes/hop/actions/workflows/test.yml)
[![License](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)

**Give your coding agents a server to work on.**

hop connects Claude Code, Codex, or your own harness to your servers, containers and
other computers. Pair a machine once with a one-time code. From then on, your agents run
commands, start long jobs and hand over whole tasks there as if it were local.

```console
server$ hop share --direct
  hop add hop_eyJ...

laptop$ hop add hop_eyJ...
Connected to box.

laptop$ hop run box "npm test"
laptop$ hop agent --dir myapp --branch box claude "fix the failing tests"
```

- **Pair once.** The code expires, the connection doesn't. No accounts, no cloud, no relay.
- **Work is never cut off.** No time limits. Commands and agents keep running when your
  laptop sleeps or the network drops, and hop picks up the output where it stopped.
- **You choose the trust.** Full access for a machine that belongs to your agents, or a
  sandbox for one that doesn't.
- **Works with your tools.** MCP server, command line, git remote, and SDKs for
  [TypeScript](sdk/typescript), [Go](sdk/go) and [Rust](sdk/rust).
- **One binary.** Nothing else to install for a direct connection. Or use the SSH you have.

> [!NOTE]
> hop is young. Read [where its security ends](docs/security.md#where-it-ends) before you
> put it on a machine that matters.

## Install

On both computers:

```sh
curl -fsSL https://raw.githubusercontent.com/TheAlphaOnes/hop/master/install.sh | sh
```

The script checks the checksum of the download. You can also take a binary from the
[releases](https://github.com/TheAlphaOnes/hop/releases), or build it with Go:
`go install github.com/TheAlphaOnes/hop@latest`

| System | Can control others | Can be controlled |
|---|:---:|:---:|
| Linux, macOS | ✓ | ✓ |
| Windows | ✓ | in [WSL 2](#windows) |
| Android (Termux) | ✓ | ✓, without a sandbox |
| FreeBSD, OpenBSD, NetBSD, DragonFly, illumos | ✓ (built, not tested) | – |

## Quick start

Run `hop` on both computers and answer its questions. It connects them, and offers to add
itself to Claude Code and Codex. Or do the same with commands:

**1. On the server,** print a one-time code:

```sh
hop share --direct --mode full    # a server that is all for agents: no sandbox, no questions
hop share --direct                # any other: agents stay in a sandbox
```

**2. On your computer,** paste the line that it prints:

```sh
hop add hop_...              # asks how to call the machine
hop run box "uname -a"
```

**3. Connect your agent:**

```sh
claude mcp add --scope user hop -- hop mcp    # Claude Code
codex mcp add hop -- hop mcp                  # Codex
hop skill claude codex                        # teach them to use hop well
```

Now ask it to *"run the tests on box"*. The [skill](skills/hop/SKILL.md) works for other agents
too: `hop skill` prints it, and `npx skills add TheAlphaOnes/hop` installs it.

### In a container

Install hop in the image and let it listen:

```dockerfile
FROM debian:stable-slim
RUN apt-get update && apt-get install -y curl ca-certificates git \
 && curl -fsSL https://raw.githubusercontent.com/TheAlphaOnes/hop/master/install.sh | sh
CMD ["hop", "serve"]
```

```sh
docker build -t agent-box .
docker run -d --init --name box -p 4670:4670 -v hop:/root/.hop agent-box
docker exec box hop share --direct --name box --address <address of the host>
```

In a container, agents get full access by default, because the container is the wall. The
volume keeps the pairing when you make the container again. Don't mount the Docker socket
or folders of the host that agents must not change.

## Use

### Interactive

Run `hop` alone, choose a machine, and type:

```console
$ hop
hop 0.4.0

  1   box     root@10.0.0.4
  2   phone   u0_a1@100.64.0.7

  jobs     what runs on them
  agents   let Claude Code or Codex use them
  add      connect a machine
  share    let another computer work on this one
  help     all commands
  quit

> 1

box, linux/amd64, full. Type a command, :help or :back.

box hop-workspace $ cd myapp
box myapp $ npm test
box myapp $ :agent claude fix the failing tests
```

`hop shell box` goes there directly. On a machine that others control, `this` shows who has
access and what runs, and lets you change or stop it.

### Commands and jobs

```sh
hop run box "npm test"            # wait for it
hop run pi,mac "npm test"         # on several machines, or on "all"
hop start box "make release"      # in the background; prints a job id
hop logs -f box <job>             # watch it
hop jobs                          # everything, on all machines; --json for programs
hop stop box <job>
```

### Hand over a whole task

```sh
hop agent --dir myapp --branch box claude "fix the failing tests"
hop agent -d box codex "update the docs"                # in the background
hop agent --continue <job> box claude "now the README"  # same conversation
```

`--branch` gives each agent its own git branch and working copy, so several can work on one
repository. `--budget 2` stops Claude at two dollars.

With full access, agents can use the login that they already have on the machine. In the sandbox,
run `hop login claude` (or `codex`) there once: hop adds the key to requests outside
of the sandbox, so the agent never sees it.

### Copy files

```sh
hop copy data.csv box:data/
hop copy box:out/report.pdf .
```

### Move code with git

```sh
hop git                                # once
git push hop://box/myapp main          # no server in between
git fetch hop://box/myapp hop/...      # the work of an agent
```

### Build it into your harness

`hop exec` makes a remote program behave like a local process, with its input, output,
signals and exit code. It survives a lost connection without losing a byte:

```sh
hop exec --dir myapp box -- claude -p --input-format stream-json --output-format stream-json --verbose
```

Or use an SDK:

```ts
const box = new Hop().machine("box")
const { end, stdout } = await box.run("npm test", { dir: "myapp" })
```

See the [SDK guide](docs/sdk.md) and the [protocol](docs/protocol.md).

## Access

Only the owner sets it, on the machine itself: with `hop mode` for all computers, with
`--for <id>` for one, or with `hop share --mode` for the one that you pair.

| Mode | Agents can | For |
|---|---|---|
| `full` | do everything that your user can, without being asked | servers and containers for agents |
| `sandbox` | run commands that change only the shared folder, with the network that you allow | machines with other things on them |
| `host` | the same, and ask you to approve single commands outside | your own computer |
| `read-only` | look, and read the shared folder | |

The default is `full` in a container and `sandbox` elsewhere, or `read-only` where no sandbox works.

```sh
hop network github.com '*.npmjs.org'   # what the sandbox can reach; or all, or off
hop allow <program>                    # let the sandbox use a program from your home folder
hop peers                              # who has access
hop revoke <id>                        # take it away, and stop what it runs
hop running                            # what runs here now
hop kill                               # stop all of it
hop log                                # what agents did here
```

There are no limits on time, output or jobs unless you set them, such as
`hop mode --max-hours 4 --max-sessions 2`. hop only stops a command whose output is about
to fill the disk.

## Connect

| | `hop share --direct` | `hop share --direct=false` |
|---|---|---|
| Needs | only hop | an SSH server |
| Listens | hop, on port 4670 | your SSH server, as before |
| Best for | containers, Tailscale, home networks | servers on the open internet |

Both encrypt, and both check the exact key of the other side. Direct connections use TLS 1.3. We
recommend SSH where strangers can reach the port, because it has decades of scrutiny and hop
has not. hop doesn't go through a router by itself;
[Tailscale](https://tailscale.com) does.

hop comes back by itself after a restart, on a Mac once you log in. In a container, the
container starts it.

```sh
hop config                           # all settings, with what they do
hop config connect direct            # make --direct the default
hop config listen 192.168.1.5:4670   # only one network, or another port
hop rename box build-server          # call it something else
hop address box 192.168.1.9          # the machine has a new address
```

## Notes for each system

### Linux

For the sandbox, install bubblewrap: `sudo apt install bubblewrap`. Without it, hop uses a
built-in sandbox that [fewer programs work in](docs/security.md#linux-without-bubblewrap).
Ubuntu needs a rule for either one; hop tells you which. Mode `full` needs neither.

### macOS

The firewall may ask whether hop may accept connections when you use `--direct`.

### Windows

`hop.exe` controls other machines. To let agents work on Windows, install the Linux
version in WSL 2 and run `hop share --direct` there. Other computers must be able to reach
WSL, for example with Tailscale in it. Open WSL once after a restart.

### Android

In Termux, share with `hop share --direct --mode full`. There is no sandbox on Android, so
agents get everything that Termux can do. Termux must keep running; `termux-wake-lock` helps.

## Good to know

- Treat the one-time code like a password until it is used.
- Files in the shared folder can come from an agent. Don't run them outside hop on a machine
  that you want to protect.
- With SSH, don't move the `hop` program after pairing, and turn off Tailscale SSH on the
  machine: it skips the limits of the key.

## Documentation

[Architecture](docs/architecture.md) · [Security](docs/security.md) ·
[Protocol](docs/protocol.md) · [SDKs](docs/sdk.md) · [Roadmap](docs/roadmap.md)

## Development

```sh
go build -o bin/hop .
go test ./...                # uses an SSH server of its own and changes no settings
scripts/test-container.sh    # needs Docker
```

Issues and pull requests are welcome.

## License

[Apache-2.0](LICENSE)
