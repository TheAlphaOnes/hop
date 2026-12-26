# Guide

What the [README](../README.md) leaves out. `hop <command> --help` has all flags.

- [Connecting](#connecting)
- [Access](#access)
- [Agents on the machine](#agents-on-the-machine)
- [For harnesses and scripts](#for-harnesses-and-scripts)
- [Settings](#settings)
- [Notes for each system](#notes-for-each-system)

## Connecting

| | Direct: `hop share --direct` | SSH: `hop share --direct=false` |
|---|---|---|
| Needs | only hop | an SSH server |
| Listens | hop, on port 4670 | your SSH server, as before |
| Best for | containers, Tailscale, home networks | servers on the open internet |

`hop share` without options asks in a terminal. Both ways encrypt, and check the exact key of the other side.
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
hop remove box                       # end it from your side
```

## Access

`hop mode` changes it for all computers, `--for <id>` for one of them, and `hop share --mode` for the one that you
pair. The default is `full` in a container and `sandbox` elsewhere, or `read-only` where no sandbox works.

```sh
hop network github.com '*.npmjs.org'   # what the sandbox can reach; or all, or off
hop allow <program>                    # let the sandbox use a program from your home folder
hop approve                            # commands that wait for your yes, in the mode host
hop peers                              # who has access
hop revoke <id>                        # take it away, and stop what it runs
hop running                            # what runs here now
hop kill                               # stop all of it
hop log                                # what agents did here
```

Time, output and jobs have no limit unless you set one, such as `hop mode --max-hours 4 --max-sessions 2`. hop
only stops a command whose output is about to fill the disk. When a connection is lost, a command that
you wait for lives on for a week (`--keep`), and a job until it is done.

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

`--branch` gives an agent a branch and a working copy of its own, so several can work on one repository. What it did not commit,
hop commits at the end. `--budget 2` stops Claude at two dollars.

## For harnesses and scripts

`hop exec` passes input, output, signals and the exit code through, also over a lost connection:

```sh
hop exec --dir myapp box -- claude -p --input-format stream-json --output-format stream-json --verbose
```

Flags go before the name of the machine. `list`, `info`, `jobs` and `files` have `--json`. hop asks questions only in a terminal,
and only when you leave something out. For more, take an [SDK](sdk.md).

## Settings

```sh
hop config                           # all of them, with what they do
hop config connect direct            # make --direct the default
hop config listen 192.168.1.5:4670   # only one network, or another port
hop config autostart off             # don't listen again after a restart
```

## Notes for each system

### Linux

For the sandbox, install bubblewrap: `sudo apt install bubblewrap`. Without it, hop uses a built-in sandbox that
[fewer programs work in](security.md#linux-without-bubblewrap). Ubuntu needs a rule for either one; hop tells
you which. The mode `full` needs neither.

### macOS

The firewall may ask whether hop may accept connections when you share directly.

### Windows

`hop.exe` controls other machines. To let agents work on Windows, install the Linux version in WSL 2
and run `hop share --direct` there. Other computers must be able to reach WSL, for example with
Tailscale in it. Open WSL once after a restart.

### Android

In Termux, share with `hop share --direct --mode full`. Android has no sandbox for hop, so agents get
everything that Termux can do. Termux must keep running; `termux-wake-lock` helps.
