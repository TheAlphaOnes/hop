# hop

Lets your coding agents work on your other computers: a Linux server, a
Raspberry Pi, another Mac. Over your SSH, or with nothing but hop. With a sandbox,
approvals and a log.

- **Commands and jobs.** They go on when your laptop sleeps.
- **Whole agents.** Give Claude Code or Codex a task on another computer. They work
  on a branch of their own, without questions, and never see your key.
- **Like a local process.** Also when the connection is lost and comes back. No byte
  is lost.
- **For every agent.** MCP server, command line, and SDKs for
  [TypeScript](sdk/typescript), [Go](sdk/go) and [Rust](sdk/rust).
- **No cloud and no account.** One program, over Tailscale, an IP or a domain.

> Early version. Tested on macOS and Linux, and on Windows for your side. Read
> [where its security ends](docs/security.md#where-it-ends) before you use it.

## Start

Download `hop` for both computers from the
[releases](https://github.com/TheAlphaOnes/hop/releases), name it `hop`, make it executable
(`chmod +x hop`) and put it in your `PATH`. Or build it: `go build -o hop .`

Linux and macOS can control and be controlled. Windows, Android (Termux) and the BSDs can
control others. We test Linux, macOS and Windows; the rest is only built. On Linux, install bubblewrap too on the machine to
control (`sudo apt install bubblewrap`). Without it, hop uses a sandbox of its own that
[fewer programs like](docs/security.md#linux-without-bubblewrap). Ubuntu allows neither
until you add a rule; hop tells you which.

    hop share --direct   # on the machine to control; prints a code
    hop add hop_...      # on the computer with your agent
    hop run box "uname -a"
    claude mcp add --scope user hop -- hop mcp

### Windows

`hop.exe` is for the computer with your agent: all commands, MCP and git work there. It
can't be controlled itself yet, because there is no sandbox that holds. Use WSL 2 for that:
install the Linux `hop` in it and run `hop share --direct`. Agents then work in that Linux.
Other computers have to reach WSL, such as with Tailscale in it. After a restart of
Windows, open WSL once, because nothing in it runs before that.

### Two ways to connect

| | `hop share` | `hop share --direct` |
|---|---|---|
| Needs | SSH on, on both computers | only hop |
| Listens | your SSH server, as before | hop, on port 4670 |
| After a restart | works by itself | works by itself; on a Mac once you log in |
| Take it for | servers, and the internet | your home network, Tailscale |

Rights, sandbox, approvals and log are the same. Both encrypt, and both check the
exact key of the other side. SSH has been attacked for 25 years and hop has not, so
take SSH where strangers can reach the port. The computers must reach each
other: `--direct` does not go through a router by itself, but Tailscale does.

## Use

    hop run box "npm test"              wait for a command
    hop run pi,mac "npm test"           on several at once, or on "all"
    hop start box "make release"        a job that goes on by itself
    hop jobs box                        what runs, and how it ended
    hop logs -f box <job>               watch it, from as many places as you like
    hop stop box <job>

    hop git                             once, then:
    git push hop://box/myapp main       your code there, without a server between
    git fetch hop://box/myapp agent     the work of an agent back

### Hand over a whole task

Once, on the machine. It asks for a key, and the agent never sees it:

    hop login claude                    or codex

Then, from your computer:

    hop agent --dir myapp --branch box claude "fix the failing tests"
    hop agent -d box codex "..."        in the background; prints the id
    hop jobs                            what runs, on all machines
    hop agent --continue <job> box claude "also update the docs"
    git fetch hop://box/myapp hop/...   its work, on a branch of its own

The agent asks no questions, because the sandbox is what holds it: it can change
the shared folder and reach its own model. Nothing else, until you say so:

    hop network github.com '*.npmjs.org'      or "all", or "off"

With `--branch`, several agents can work on one repository at the same time. What
an agent did not commit, hop commits when it ends, also when you stop it.
`--budget 2` ends Claude at two dollars. `--json` is for programs.

### Any other agent

`hop exec` makes a program on the machine feel like a local process. So a harness
that starts agents by itself needs nothing new:

    hop exec --login claude --dir myapp box -- claude -p --input-format stream-json ...

For other programs in your home folder, use `hop allow <program>` on the machine,
and `--env NAME` for a key of its own. An agent that wants to make a sandbox inside,
such as Codex, must be told that it runs in one already. `hop agent` does that.

## Rights

Only the owner sets them, on the machine itself.

| `hop mode` | Agents can |
|---|---|
| `read-only` | see how the machine is doing, and read the shared folder |
| `sandbox` | also run what can change only the shared folder. It reaches only what `hop network` names |
| `host` | also ask for commands outside the sandbox. You approve each one with `hop approve` |

    hop peers                 who has access
    hop mode read-only --for <id>     other rights for one of them
    hop revoke <id>           take access away, and stop what it runs
    hop running               what agents run here now
    hop kill                  stop all of it
    hop log                   what they did

## Settings

    hop config                          all of them, with what they do
    hop config connect direct           `hop share` is then always without SSH
    hop config listen 192.168.1.5:4670  only this network, or another port
    hop config code-minutes 5
    hop config autostart off            don't listen again after a restart
    hop config <setting> --reset
    hop mode --max-hours 4 --max-sessions 2     limits, also --for one computer
    hop address box 192.168.1.9         a machine moved; its key stays the same

## Good to know

- Things in the shared folder can come from an agent. Don't run them outside hop.
- The one-time code is a password until it is used.
- Don't move the `hop` program after pairing over SSH, which starts it by its full path.
- With `--direct` on a Mac, the firewall may ask whether hop may accept connections.
- Turn off Tailscale SSH on the machine. It skips the limits of the key.

## More

[Architecture](docs/architecture.md) · [Security](docs/security.md) ·
[Protocol](docs/protocol.md) · [SDKs](docs/sdk.md) · [Roadmap](docs/roadmap.md)

    go build -o bin/hop .
    go test ./...        # with an SSH server of its own; changes no settings

## License

[Apache-2.0](LICENSE)
