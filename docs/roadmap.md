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

## Next

1. **One connection for all, also when direct.** With SSH, requests share one already. Direct ones still make
   a new one each.
2. **A container image and packages** (Homebrew, winget, apt), so that installing is what people know.
3. **Approve from anywhere.** On your phone or Mac, with Touch ID. The agent must
   not be able to press the button.
4. **A way back.** A remote agent uses tools of the harness on your computer,
   such as its MCP server. One channel in the session, only to what you name.
5. **Several addresses for one machine.** The one at home when you are at home, Tailscale when not.

## Then: a harder sandbox

6. Limits for memory and processes (cgroups on Linux)
7. seccomp and Landlock on Linux
8. A second copy of the log on the client, so that nobody can clean it up
9. Files that run later (`.git/hooks`, `.claude`, `.vscode`) can be locked
10. More logins that stay outside, first GitHub

## Then: more power

11. **Pick a machine by what it is.** `hop run --on linux/arm64 "npm test"`, or
    the one with the least load. A test on all systems at once is one command.
12. **Prepared places.** Save a folder with all that is installed, and start each
    task from a copy. Take a snapshot before, and undo after.
13. **Other sandboxes.** The same commands with Docker or a small virtual machine
    in place of bubblewrap, for work that needs containers or a harder wall.
14. **Terminals** (PTY), and watching files, for editors
15. **Move an agent.** Stop it on the laptop, go on with it on the server
16. Wake a machine that sleeps, and start work at a time

## Later

17. **Windows as the machine to control.** The library of the Linux sandbox can do it,
    but with it programs could not open `NUL`, which breaks most shells
18. **Screen control**, through cua-driver, off by default. The
    [plan](architecture.md#screen-control-planned) goes in steps: a virtual desktop on servers and containers,
    watching it in the browser, real desktops on macOS and Linux, then Windows

## Not planned

A cloud service, a relay of ours, own cryptography, a way for agents to change
their rights.
