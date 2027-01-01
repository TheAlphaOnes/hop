# Security

hop lets programs that can be tricked work on computers that matter. This page
says what it protects, how, and where that ends.

## Who could attack

| | Who | Wants |
|---|---|---|
| **A** | An agent that was tricked, by a web page or a file. It holds a valid key and can ask the gate for anything | Out of the sandbox, more rights, your keys, to stay, to hide |
| **B** | A machine that was taken over. It answers the client with anything | Your computer, your terminal, your agent |
| **C** | Somebody in the network, or another user of the machine | To listen, to pretend, to get in |

A is the normal case. We take for granted that it happens.

Not covered: somebody who has your user account or root on one of the computers,
and holes in the kernel, in OpenSSH or in the sandbox of the system.

## What holds them

| Rule | Against | Where |
|---|---|---|
| A key can start the gate and nothing else | A | `restrict,command=` in `authorized_keys` |
| When the machine refuses the key, ssh may try your own keys. It then gets the harmless command `exit 1` | A | `client`: `dial` |
| The machine checks the rights, not the client | A | `machine`: `gate` |
| No record, no action. The keeper writes how it ended | A | `audit` |
| A watch tells only of the sessions and approvals of the computer that asks, and ends when that computer is revoked | A | `machine`: `watch` |
| A machine that was linked with `hop link` never has more rights than the computer that linked it, and loses them with it. The gate works that out for each request | A | `machine`: `GrantOf` |
| A job that starts again after a restart of the machine is a new request: the gate looks at the pairing and the rights of now, not those of the first start. What the owner approves each time never starts again | A | `machine`: `StartAgain` |
| Only the owner approves and changes rights. MCP, `hop api` and the SDKs can't | A | `docs/protocol.md` |
| An approval is for one computer, these arguments, this folder, with or without input and terminal, once, for 10 minutes | A | `machine`: `Approval.same` |
| Commands are lists of arguments and never go through a shell of hop. None begins with a dash | A | `machine`: `begin` |
| Variables never reach what makes the sandbox. `LD_*` and `DYLD_*` are refused | A | `sandbox`: `CheckEnv`, `bubblewrap` |
| A sandbox without network has one way out, a proxy of hop. It lets through the hosts that the owner named, and checks the address behind the name, so a name can't lead to your home network | A | `sandbox`: `reach` |
| Agents get a token in place of your key. hop swaps it outside of the sandbox, only for the address of the model and only for the requests that an agent needs | A | `sandbox`: `model` |
| Files only through `os.Root`, also when an agent swaps a link | A | `machine`: `files` |
| The sandbox must prove that it holds, once for each version of the system | A | `sandbox`: `Prove` |
| Taking rights away stops what runs | A | `machine`: `Revoke`, `hop mode` |
| Lines, waiting input, connections and approvals have a limit. Time, output and sessions have one when the owner sets it, and output never fills the disk | A, B | `hop mode`, `session`: `diskIsFull` |
| The key of the machine is in the pairing code and pinned | B, C | `StrictHostKeyChecking=yes` |
| Of several addresses, one counts only when the other side proves that key, because another computer can have the same address in another network. It gets no request and no login | C | `client`: `probe`, `direct`: `Connect` |
| `hop fetch` takes one branch. The names of it and of its folder are checked before git gets them, and `--apply` can't write outside of the repository | B | `client`: `FetchWork`, `git apply` |
| News of a machine is passed on only with well-formed ids, so none can put a command into the line that a person is asked to run | B | `client`: `trusted` |
| Text from a machine can't control the terminal, except in `hop terminal` and with `--raw` | B | `proto`: `Printable`, `cli`: `safeWriter` |
| One-time codes work once, for 10 minutes. The gate checks the time too | C | `machine`: `pair` |
| With SSH, nothing new listens in the network | C | |
| With the direct way, which is the usual one, hop listens, on TCP and, for QUIC, on UDP. TLS 1.3 only, and both sides prove an exact key from the pairing. Who has none gets the TLS handshake, which shows the public key of the machine, and then nothing, and at most 128 of them can try at once on each of TCP and UDP, 32 from one address, for 10 seconds each. The log counts them. A connection over QUIC can carry many requests: the key is checked again for each, each has a gate of its own, and 64 can run at once | C | `machine`: `ServeDirect`, `strangers` |
| Each direct connection gets a gate of its own, without the variables of the owner's terminal | A, C | `machine`: `receive` |

## The sandbox

| | Linux (bubblewrap) | macOS (Seatbelt) |
|---|---|---|
| Can write | the shared folder, a private `/tmp` | the shared folder, a private temporary folder |
| Can read | system programs, folders of `hop allow` | the same |
| Home folder, keys, hop's files | not there | refused |
| Other processes | not there | can't be stopped. **Their arguments and variables can be read** |
| Network | off, hosts by name, or on | the same |
| The key of an agent | not there | not there |
| New user namespaces | off, where bubblewrap can (0.8 and later) | - |

### Linux without bubblewrap

hop then makes the walls with [a library](https://github.com/greatliontech/sandbox) that is
part of the program, and also has to prove that it holds. The table above counts for it
too, but bubblewrap is the better choice:

- It is young and little used. bubblewrap has carried Flatpak for years.
- A command can make user namespaces of its own, a common way to reach bugs in the kernel.
- `/dev` has only `null`, `zero`, `full`, `random` and `urandom`. What needs `/dev/stdout`,
  `/dev/shm` or a terminal fails, and so do debuggers.
- Your user looks like root in there. It has none of root's rights.

The library could also work on systems that allow no namespaces, with Landlock. hop refuses
that. A command could still talk to systemd or Docker over their Unix sockets, and so start
programs outside of the sandbox.

### Terminals

`hop terminal` and `hop exec --tty` give the command a terminal of its own, which the keeper makes for this session
and gives to nothing else. With bubblewrap, hop then leaves out `--new-session`, which would take that terminal
away. The option guards against `TIOCSTI`, by which a program types into the terminal that started it. Here that
terminal is the one of the session, and nothing outside reads from it, so it could only type to itself. Seatbelt
allows the device of this one terminal, `/dev/tty`, and reading the list of names in `/dev`. The built-in Linux
sandbox has no terminals.

## Where it ends

Please read this before you give an agent rights.

- **A terminal shows what the machine sends.** `hop terminal` passes all of it on, as `ssh` does, because
  programs need that. A machine that was taken over can then write to your terminal what it likes, and some
  terminals answer it with input. Use it for machines that you trust. `hop logs` stays filtered.
- **Full mode has no walls.** Agents, and whoever tricks them, can do all that your user can:
  read every key and file, change hop's log and rules, and stay after you revoke them.
  Give it only on a machine or in a container that you could throw away, with no
  secrets but those that the agents need. As root it is the whole machine.
- **A container is only a wall if you leave it one.** hop gives full rights in a container by
  default. With the Docker socket, `--privileged` or folders of the host in it, that
  reaches the host. Use `hop share --mode sandbox` or `read-only` then.
- **A computer that is paired stays paired.** Access has no end by itself. Look at
  `hop peers` now and then, and `hop revoke` what you don't use.
- **Host mode is trust.** One approved command has all rights of your user. It
  could change hop's rules, its log and your `authorized_keys`.
- **An approval is for the command, not for the files that it uses.** hop warns
  when the shared folder is involved, because agents can change files there.
- **The shared folder is not safe for you.** An agent can leave a git hook or a
  script there. Don't run things from it outside of hop. Use `hop run` for that.
- **An agent can spend with your login.** It can't take the key away, but it can use
  it as long as it runs. Set a limit at the provider. `hop logout` ends it at once.
- **An allowed host is a way out.** An agent that may reach github.com can send your
  files there. A site behind a large network, such as a CDN, can also be a way to
  others there. Name few hosts. hop checks names, and does not look into TLS.
- **A login is a way out too.** What a model gets, its provider gets. And a request
  can ask the provider to open an address for it, such as a picture or a web search.
  So data can leave through the model, also with the network off.
- **A browser reads what others wrote.** With `hop agent --browser`, a web page can try to trick the agent, and in the
  sandbox Chrome runs without its own inner sandbox. The walls of hop still hold both: a page that breaks out of Chrome
  is where the agent is, and gets what the agent has. With full rights that is all of your user. Keep Chrome new.
- **A chat can have secrets in it.** `hop move` sends all of it: what you wrote, and each file and output that the agent saw.
  Other agents in the same shared folder can read it there. `hop fetch --chat` brings a chat back that the machine wrote,
  so it can say things that never happened, or have orders for your agent in it. hop checks only its name and its form, and never
  replaces a chat of yours that went another way. Take none from a machine that you don't trust.
- **`hop network all` is all of it:** the internet, your home network, and services
  that listen on the machine itself. An agent with network can send away all
  that it can read. On Linux that includes abstract Unix sockets.
- **Apple calls custom sandbox profiles unsupported.** They work on macOS 26,
  and Claude Code and Codex use them too. hop tests that they hold, and has no
  sandbox when they don't. For the strongest limits, use a Linux machine.
- **On a Mac, a sandboxed command can read the variables of your other programs.**
  macOS has no rule against it. So an API key in the environment of a server that
  you run there is not safe from agents, and neither is the token of another session.
  Use a user of its own for hop on a Mac that has such secrets, or a Linux machine.
- **macOS can't end every process for sure.** One that hides on purpose can live
  on after its command, but only inside the sandbox.
- **Keys of `hop login` are in a file** that only your user can read, not in the
  keychain, because hop works without anybody at the machine. A command that you
  approve outside of the sandbox can read it.
- **A job with `--restart` leaves something behind**: a file with its command and variables, for your user only, until it ends, and one
  that lets systemd or launchd run `hop again`. `hop config autostart off` forbids both.
- **An agent can still make the machine slow.** A session that takes more than 90% of the memory is ended, and `hop mode --max-memory`
  and `--max-processes` set other limits. As root on Linux, the kernel holds them (cgroups), and a limit that the owner set includes swap. For other users, in most containers and
  on macOS, hop looks once a second, and what grows faster than that, such as a fork bomb, can win. Limits are for each session,
  not for all together, and not for what a command hands to a service, such as Docker. On Linux, when all memory is
  gone, the kernel ends the work of hop first, before SSH or a database. Processors have no limit.
  This is against accidents: with full rights, an agent could also change the limits.
- **With SSH, your shell starts first.** sshd starts the gate with your login shell, so
  what is in a file like `~/.zshenv` runs with each connection.
- **A link is a key on another server.** After `hop link web db`, whoever takes over web has the rights of the link on db.
  Give it `--mode sandbox` when that is enough. The link can never do more than the computer that made it, but if that has
  full rights on db, an agent with a link in full mode could also change the rules there. `hop link --remove`, or `hop revoke` on db, ends it.
  hop stops work that came through more than 3 machines. That is against accidents: with full rights, a program can lie about it.
- **The direct way is new.** The encryption is Go's own TLS, but the code around it has not
  had the years and the eyes that OpenSSH had. Strangers can also keep it busy, so that
  you don't get in. Use it at home or in Tailscale, and `hop share --ssh` on the open internet.
  `hop config listen` binds it to one address.
- **Requests share an SSH connection** for a minute after the last one. Whoever is your user on
  your own computer can use it, as they can use the key. The rights are checked for each request, so `hop revoke`
  counts at once.
- **`hop add root@server` uses your own SSH login once,** and trusts the server as your ssh does. It runs the
  installer from GitHub there. To read it first, install hop there yourself; then nothing is downloaded.
- **`hop open` brings a port to your computer.** Every program and every user on your computer can reach it
  as long as it runs. On the machine, only full rights or the whole network allow it, and the same for the list of
  ports, `hop ports`.
- **A notice goes through a service of others,** if you set `hop config notify`. It has the name of the machine, the id of
  the job and how it ended, and never the command or the task.
- **Several addresses mean more knocking.** hop connects to each, so a computer that has one of them in
  another network learns that somebody looks for an SSH server or hop there, and no more: hop checks its key before
  it shows its own. To find the address for SSH, hop ends the connection before it logs in.
  OpenSSH counts that, and turns away for a while a computer that does it often, also its real logins. So hop
  asks rarely, and remembers the answer for a minute.
- **Tailscale SSH skips `authorized_keys`.** hop doesn't work with it, and warns.
- **The log is on the machine.** Who gets out of the sandbox can change it.

## Standards that we follow

| | For |
|---|---|
| [OWASP Top 10 for Agentic Applications](https://genai.owasp.org/) | Goals, tools, identity, supply chain and code of agents: least rights, a person approves, instant stop |
| [MCP security best practices](https://modelcontextprotocol.io/specification/latest/basic/security_best_practices) | The MCP server: local only, checks its input, a session id is no login |
| [OpenSSF OSPS Baseline](https://baseline.openssf.org/), level 1 | The project |
| [SLSA](https://slsa.dev/), build level 2 | Releases: built in public, with a signed origin |

## Report a hole

See [SECURITY.md](../SECURITY.md). Please not in a public issue.
