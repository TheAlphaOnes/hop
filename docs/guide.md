# Guide

What the [README](../README.md) leaves out. `hop <command> --help` has all flags.

- [Connecting](#connecting)
- [Access](#access)
- [Agents on the machine](#agents-on-the-machine)
- [A real terminal](#a-real-terminal)
- [For harnesses and scripts](#for-harnesses-and-scripts)
- [Git](#git)
- [Web apps and other ports](#web-apps-and-other-ports)
- [Settings](#settings)
- [When something doesn't work](#when-something-doesnt-work)
- [Notes for each system](#notes-for-each-system)

## Connecting

`hop add root@server` uses your SSH login once: it installs hop there if it is missing, runs `hop share`, and
pairs. From then on your computer talks to hop itself, with a key of its own, so UDP port 4670 must get through. With
`--ssh`, it stays on SSH, and its key can only start hop. Names from `~/.ssh/config` work too; behind a jump host, take `--ssh`. In a script, give `--name` and `--mode`, and have a key that needs no password.

Everything else pairs with a code from `hop share` on the machine:

| | Direct: `hop share` | SSH: `hop share --ssh` |
|---|---|---|
| Needs | only hop | an SSH server |
| Listens | hop, with QUIC on UDP port 4670 | your SSH server, as before |
| Best for | containers, Tailscale, home networks | servers on the open internet, and networks that stop UDP |

hop never changes the way by itself: to change it, pair again. `hop share` without options asks in a terminal. Both ways encrypt, and check the exact key of the other side.
Take SSH where strangers can reach the port, because it has decades of scrutiny and hop has not. hop
doesn't go through a router by itself; [Tailscale](https://tailscale.com) does.

- The code is a password until it is used. It works once, for 10 minutes. The connection that it makes doesn't expire.
- hop comes back by itself after a restart, on a Mac once you log in. In a container, the container
  starts it. The volume for `/root/.hop` keeps the pairing when you make the container again.
- With SSH, don't move the `hop` program after pairing. Turn off Tailscale SSH on the
  machine, because it skips the limits of the key.

When something changes:

```sh
hop rename box build-server          # another name
hop address box 192.168.1.9          # the machine moved; its key stays the same
hop update box                       # the newest hop there; needs full access
hop remove box                       # end it from your side
```

### Several addresses

At home you may reach a machine at `192.168.1.5`, and elsewhere at its Tailscale name. Give hop both, and each
connection takes one that works. A session goes on through the other one, and nothing is lost.

```sh
hop address box                          # which ones it has, which answer, and which is used
hop address box --add box.tail1.ts.net   # one more, tried after the others
hop address box --add 192.168.1.5 --first
hop address box --remove 192.168.1.5
hop address box 192.168.1.9              # this one only, in place of all
```

- All of them are the same machine with the same key, and the same way in: SSH or direct. Another computer that
  has one of the addresses, as happens in other networks, is passed over and gets nothing.
- hop tries the first, and after a quarter of a second also the next. It remembers for a minute which one worked.
- `hop share` puts the Tailscale name and the local IP into the code, so a paired computer has both. With
  `--address a,b` or `hop config address`, only what you name goes in.
- `hop add root@server` keeps the address that you logged in with. Add others with `--add`.
- With SSH, hop asks a server at each address for its key, without logging in. OpenSSH 9.8 and later turns away
  for a short time whoever does that too often, so don't run `hop address box` in a loop. A name from
  `~/.ssh/config` works as the first address.

## Access

`hop mode` changes it for all computers, `--for <id>` for one of them, and `hop share --mode` for the one that you
pair. The default is `full` in a container and `sandbox` elsewhere, or `read-only` where no sandbox works.

```sh
hop network github.com '*.npmjs.org'   # what the sandbox can reach; or all, or off
hop allow <program>                    # let the sandbox use a program from your home folder
hop approve                            # commands that wait for your yes, in the mode host
hop approve --deny <id>                # no, and the agent hears it
hop peers                              # who has access
hop revoke <id>                        # take it away, and stop what it runs
hop running                            # what runs here now
hop kill                               # stop all of it
hop log -n 20                          # what agents did here; -f stays and shows what comes
```

Time, output and jobs have no limit unless you set one, such as `hop mode --max-hours 4 --max-sessions 2`. hop
only stops a command whose output is about to fill the disk. When a connection is lost, a command that
you wait for lives on for a week (`--keep`), and a job until it is done.

### Jobs that survive a restart

When a machine restarts, what ran there is gone. A job that may run twice can start again by itself:

```sh
hop start --restart box "npm run worker"
hop agent -d --restart --here box claude "port the tests"   # goes on with its conversation
```

- It is a new job with a new id. `hop jobs` says at the old one under which id it goes on.
- The rights of that moment count. After `hop revoke`, nothing starts again.
- A job that ended by itself, or that you stopped, stays ended. One that was lost 5 times within an hour does too.
- On Linux with systemd, it starts with the machine if your user may linger, else when you log in; on a Mac, when you log in.
  In a container, it starts with `hop serve`. Where nothing would do it, hop says so at once.
- `hop config autostart off` on the machine turns it off.
- hop keeps the command and its variables on the machine until the job ends, in a file that only your user can read.

Files in the shared folder can come from an agent. On a machine that you want to protect, don't run them outside of hop.

## Agents on the machine

With full access, `hop agent` can use the login that Claude Code or Codex already has there. In the sandbox, run
`hop login claude` (or `codex`) on the machine once. hop adds the key to requests outside of the
sandbox, so the agent never sees it.

```sh
hop agent --dir myapp --branch box claude "fix the failing tests"
hop agent -d box codex "update the docs"                  # in the background
hop agent --continue <job> box claude "now the README"    # the same conversation
hop jobs --json                                           # state and branch of each
```

To hear when something is over, set this on the machine, with a topic of [ntfy](https://ntfy.sh) for your phone, or a webhook of
Slack or Discord:

```sh
hop config notify https://ntfy.sh/<a long secret name>
hop config notify-after 300              # only for what took five minutes or more; 60 seconds by default
```

You get the name of the machine, how it ended and the id of the job, but not what ran, because a command can have a secret in
it. In the mode `host`, you also hear when a command waits for your yes.

`--branch` gives an agent a branch and a working copy of its own, so several can work on one repository. What it did not commit,
hop commits at the end. `--budget 2` stops Claude at two dollars.

### Move an agent, with its chat

You work with Claude Code or Codex in a folder, and want to close the laptop:

```sh
hop move box                             # the newest chat of this folder goes on there
hop move box "finish the tests, then the docs"
hop logs -f box <job>
hop fetch --apply --chat box <job>       # the work and the chat are back
```

The project goes along as with `--here`, also what is not committed, so the folder must be in a git repository. The agent
works there by itself, on a branch of its own, and is told that the older paths and running programs are not there. Your
chat and your files here stay as they are. End the agent here before, or both go on.

`--chat` of `hop fetch` puts the chat where the agent on your computer finds it, and prints the command to go on with it.
One that went on here in the meantime is not replaced. `hop move --chat <id>` takes another chat than the newest one, and `--agent`
says which one if you used both in this folder.

A chat holds all that the agent read, perhaps also secrets. Move it only to a machine that you trust with them.

### A browser for the agent

An agent that works on a web app can look at it: open the page, click, type and take a picture.

```sh
hop agent --here --browser box claude "make the login page work on a phone, and look at it"
```

The machine needs [agent-browser](https://github.com/vercel-labs/agent-browser) and Chrome, once:

```sh
npm install -g agent-browser
agent-browser install --with-deps
hop allow agent-browser                  # only for the sandbox
```

Pictures that the agent takes without a name are in `.agent-browser/tmp/screenshots` of the shared folder, or of the home
folder with full access. The browser belongs to the session of the agent, so it ends with it, and two agents never share one. In the sandbox it reaches
the app that the agent starts, and of the internet only what `hop network` allows. An app that another job
started is out of its reach there; with full access it is not. The sandbox of a Mac has no browser yet.

To see the app yourself, use `hop open`. To give the browser of a machine to the agent on *your* computer, where the
machine has full access: `claude mcp add box-browser -- hop exec box -- agent-browser mcp`.

### Work from machine to machine

An agent on one server can use another one, without your computer in between:

```sh
hop link web db --mode sandbox           # web can work on db now, in the sandbox there
hop agent --machines web claude "run the slow tests on db, and fix what fails"
hop link --remove web db
```

- It needs full rights on both, because a sandbox can't keep the key. Without them, the owner of `db` runs `hop share --mode sandbox`
  there, and the owner of `web` runs `hop add` with the code.
- On `db`, `web` never gets more rights than your computer has, also when you change them later. When you remove `db` here, `web` loses it too.
- The two must reach each other. If they can't, give `db` an address that works from `web`: `hop address db --add 10.0.0.5`.
- `hop peers` on `db` shows who linked whom.

### When an agent takes too much

One session can have 90% of the memory of a machine. One that wants more is ended, so that you can still reach the machine.
A machine with swap can use that first, as without hop. With a limit that you set yourself, a session gets no swap where the kernel holds it.
To change that, run on the machine:

```sh
hop mode --max-memory 4G                 # for each session; also 50%, or off
hop mode --max-processes 5000            # none by default
hop mode --for <id> --max-memory 2G      # only for one computer, with its id from hop peers
```

`hop jobs box` shows how much each job takes. `hop watch` and `hop status` say when a machine has too little memory or far too much
work, and with `hop config notify` you hear on your phone when the memory runs out because of a job.

## Git

To work on the project of the folder that you are in, also with what you have not committed, add `--here` to
`run`, `start`, `exec` or `agent`. Your repository stays as it is. An agent gets a branch of its own, and
`hop fetch` brings it back.

```sh
hop run --here box "npm test"
hop agent --here box claude "fix the tests"
hop fetch box <job>                      # its branch is now here
hop fetch --apply box <job>              # its changes are in your files, not committed; all of them or none
```

Files that git ignores, such as `.env`, don't go along. Untracked files that it does not ignore do, so a secret
that is not ignored is sent too. Submodules and the content of git-lfs files don't go along. The copy is in `here/`
in the shared folder, and what git ignores there, such as `node_modules`, stays for the next time.

```sh
hop git                                  # once on your computer
git push hop://box/myapp main            # makes the repository there if it is missing
git clone hop://box/myapp
git fetch hop://box/myapp hop/6eb601e6440d   # what an agent did on its branch
```

`myapp` is a folder in the shared folder. A push also updates the files there, and git refuses it when somebody changed them in between.

## Web apps and other ports

```sh
hop ports box                                  # what listens there: port, address, program
hop open box                                   # asks which one
hop open box:3000                              # opens http://localhost:3000 here
hop open --no-browser --port 15432 box:5432    # a database, on another port here
```

The program on the machine can listen on `localhost` only, so nobody else reaches it. It needs full access, or
`hop network all`. A server in a sandbox on Linux has a network of its own, which `hop open` can't reach
unless the sandbox has the whole network.

`hop ports` needs the same rights. It shows TCP only. On a Mac it shows the programs of your user only, and on Linux
the program of another user has no name. Android does not let apps see this.

## A real terminal

```sh
hop terminal box                  # your login shell there: vim, top, sudo, tab, colors and ctrl+c work
hop terminal box -- claude        # one program in place of the shell
hop terminal --attach <job> box   # back to one, after the window was closed
hop exec --tty box -- vim x       # the same for scripts
```

Leave as usual, such as with `exit`. To leave and keep it running, press enter, then `~.`, as in ssh; `~~` types one
`~`. It then lives on for a week without you. In a sandbox the shell is bash or sh of the system, and the built-in
sandbox of Linux has no terminals: install bubblewrap for them.

## For harnesses and scripts

`hop exec` passes input, output, signals and the exit code through, also over a lost connection:

```sh
hop exec --dir myapp box -- claude -p --input-format stream-json --output-format stream-json --verbose
```

Flags go before the name of the machine. All that lists or shows something has `--json`, also `hop status` and
`hop share`. `hop status box` fails when the machine does not answer. hop asks questions only in a terminal,
and only when you leave something out. For more, take an [SDK](sdk.md).

## Let hop choose the machine

Where `run`, `start`, `exec`, `agent` or `terminal` take a machine, `@any` takes the least busy one. `@linux`,
`@darwin`, `@arm64` and `@linux/arm64` take the least busy of those that fit. Read-only and offline machines are left
out. hop says which one it chose, and you go on with its name:

    $ hop start @linux "make release"
    on box
    9f2c41d07ab35e18
    $ hop logs -f box 9f2c41d07ab35e18

`hop run pi,@linux "uname -a"` works too.

## What happens on your machines

`hop watch` tells what starts and ends on all your machines, which commands wait for a yes, and which machines are
offline, one line for each, until you press ctrl+c:

    14:02:11  box  started  9f2c41d07ab35e18  sh: "npm test"
    14:02:19  box  ended    9f2c41d07ab35e18  exit code: 0  sh: "npm test"
    14:03:00  pi   offline

When a machine comes back, you also see what ended while it was away. `hop status` says when an offline one was last seen.

`hop watch box,pi` takes some of them, and `--json` prints lines for programs, such as the sidebar of a harness. It
tells only of what this computer started. An agent that waits for one job uses `wait_for_job` or `hop logs -f` instead.

## Settings

```sh
hop config                           # all of them, with what they do
hop config connect ssh               # make --ssh the default of hop share
hop config listen 192.168.1.5:4670   # only one network, or another port
hop config autostart off             # don't listen again after a restart
```

## When something doesn't work

Begin with `hop status`, on both computers. It looks at the connections, the sandbox, git and your agents, and says what
to do.

| You see | Do |
|---|---|
| no answer from the machine | See that it is on, and in the same network or Tailscale. `hop status` on it says whether hop listens |
| it doesn't accept this computer | Its owner revoked the access. Pair again |
| it has another key | It was set up again, or somebody is in between. Pair again only if you know why |
| `nothing listens on port 3000 there` | Start the web app first, for example with `hop start box "npm run dev"` |
| claude is not on this machine | Install it there. In a sandbox, also run `hop allow claude` there |
| your agent has no hop tools | `hop setup`, then start the agent again |
| `hop: command not found` | Add the folder that the installer named to your `PATH` |

**Remove hop:** `hop revoke` each computer from `hop peers`, then `hop serve --stop`, and delete the program, `git-remote-hop` beside
it, and `~/.hop`. Your shared folder stays.

### QUIC

The direct way uses QUIC, on UDP. All requests to a machine share one connection, so those after the first are quicker: on
a line with 50 ms there and back, a small one took 131 ms instead of 198. A process `hop hold` keeps the connection, and
ends after a minute without a request. On Windows each request connects by itself, and a client there that is killed is
noticed only within 20 seconds.

A machine with hop 0.7 or older knows only TCP. For those, hop also tries TCP a quarter of a second later, and `hop serve`
still listens on it. Both go away in a later version, so update your machines: `hop update box`. To look for a mistake,
`HOP_TRANSPORT=quic` or `tcp` takes only one of them.

`hop serve` and `hop share` say when UDP does not work on the machine, and so does `hop status` there. A firewall in between
shows only on the other side, where nothing answers over UDP.

## Notes for each system

### Linux

For the sandbox, install bubblewrap: `sudo apt install bubblewrap`. Without it, hop uses a built-in sandbox that
[fewer programs work in](security.md#linux-without-bubblewrap). Ubuntu needs a rule for either one; hop tells
you which. The mode `full` needs neither.

### macOS

The firewall may ask whether hop may accept connections when you share directly.

### Windows

`hop.exe` controls other machines. To let agents work on Windows, install the Linux version in WSL 2
and run `hop share` there. Other computers must be able to reach WSL, for example with
Tailscale in it. Open WSL once after a restart.

The same Windows can use that WSL without anything else. Leave out `--address 127.0.0.1`: hop finds the address of WSL
by itself. Large transfers through 127.0.0.1 [get stuck in Windows](https://github.com/TheAlphaOnes/hop/issues/7) at times,
so hop uses it only when the other address is gone. For a machine from before, run on Windows
`hop address <machine> --first --add <address>`, with what `hostname -I` prints in WSL.

### Android

In Termux, share with `hop share --mode full`. Android has no sandbox for hop, so agents get
everything that Termux can do. Termux must keep running; `termux-wake-lock` helps.
