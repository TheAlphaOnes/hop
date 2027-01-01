# Roadmap

In this order. Each step is useful alone. The first user is a coding harness, so
what a remote agent needs comes first.

## Done

- Pairing with a code. SSH over Tailscale, an IP or a domain
- Sandbox on Linux and macOS, approvals, log, rights for each computer
- Sessions that go on without a connection, and lose no byte
- Agents as remote processes: `hop exec`
- MCP server, `hop api`, SDKs for TypeScript, Go and Rust
- One command on many machines, watching from several places, git over hop

- Headless agents: Claude Code and Codex, each on a branch of its own, with a budget,
  and going on with an earlier talk
- Logins that the agent can use and not see
- Network by name
- Without SSH: `hop share --direct`, also after a restart. Settings with `hop config`
- A built-in sandbox for Linux without bubblewrap
- Windows for the computer with your agent
- Full rights for servers and containers, without questions and time limits
- Android (Termux) as a machine to control
- `hop add root@server` installs and pairs in one step
- `hop status`, which finds what is wrong, and `hop setup` for seven agents
- `hop open box:3000`: a port of the machine in your browser
- Requests over SSH share one connection
- A notice when a job is over, with ntfy, Slack or Discord
- Sending the project: `--here` takes a folder along with what is not committed, and `hop fetch` brings the result back
- Terminals: `hop terminal box`, which goes on without you
- `hop ports`, and `hop open box`, which lets you pick
- A container image, made from each release
- Release 0.5.0: `hop add root@server`, `hop status`, `hop setup`, `hop update`, notices,
  sending a project (`--here`, `hop fetch`), terminals, ports, and the container image
- Homebrew and Scoop, and the TypeScript SDK on npm
- [The protocol](../spec/README.md) for others: schema, a kit that checks a gate, and two small gates in Python and JavaScript
- News from all machines: `hop watch`, and `watch` in `hop api` and the SDKs, for the sidebar of a harness
- Several addresses for one machine, and the one that works: at home, Tailscale, a domain
- A machine picked by itself: `hop run @linux/arm64 "npm test"`, the least busy one that fits
- A browser for the agent on a machine, to look at the web app that it works on: `hop agent --browser`
- Moving an agent with its chat, its code and what is not committed, to a machine and back: `hop move`, `hop fetch --chat`
- An overloaded machine says so and names the session, and no session gets all of the memory: `hop watch`, `hop mode --max-memory`
- Jobs that start again after a restart of the machine, and agents that go on with their talk: `hop start --restart`
- Work from machine to machine, with rights that can only get smaller on the way: `hop link`, `hop agent --machines`

## Next: a machine that feels like your own

hop is the layer below. The pictures, the sidebar and the phone app belong to a harness such as KrakenCode. The measure is
what the best remote-machine tools do, but for
every agent and every program, without an account.

1. **A screen** on servers and containers: [plan](architecture.md#screen-control-planned).
2. **QUIC as the way to every machine**, with one connection for all requests, and SSH only for who picks it:
   [plan](architecture.md).
3. **More packages**: winget (sent, waits for Microsoft) and apt.

## Then

4. **A way back.** A remote agent uses tools of the harness on your computer,
   such as its MCP server. One channel in the session, only to what you name.
5. **Windows as the machine to control.** The library of the Linux sandbox can do it,
   but with it programs could not open `NUL`, which breaks most shells
6. **Prepared places.** Save a folder with all that is installed, and start each
   task from a copy. Take a snapshot before, and undo after.
7. **A screen on real desktops**: macOS, then Linux
8. More logins that stay outside, first GitHub

## Later

Servers and containers with full rights don't need these, so they wait.

9. **Approve from anywhere.** On your phone or Mac, with Touch ID. The agent must
    not be able to press the button.
10. seccomp and Landlock on Linux, from bubblewrap or a library and not our own
11. A second copy of the log on the client, so that nobody can clean it up
12. Files that run later (`.git/hooks`, `.claude`, `.vscode`) can be locked
13. **Other sandboxes.** The same commands with Docker or a small virtual machine
    in place of bubblewrap, for work that needs containers or a harder wall.
14. Watching files, for editors
15. Wake a machine that sleeps, and start work at a time

## Not planned

A cloud service, a relay of ours, own cryptography, a way for agents to change
their rights.
