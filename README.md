# hop

Lets your agents work on your other computers, over plain SSH. It works with a
Tailscale name, an IP or a domain.

## Start

Put the `hop` program on both computers. The machine to control needs SSH on,
and on Linux also bubblewrap (`sudo apt install bubblewrap`).

    hop share            # on the machine to control; prints a code
    hop add hop_...      # on the computer with your agent
    hop run box "uname -a"
    claude mcp add --scope user hop -- hop mcp

## Modes

The owner sets the mode on the machine itself with `hop mode`.

| Mode | Agents can |
|---|---|
| `read-only` | see how the machine is doing, and read the shared folder |
| `sandbox` | also run commands that can change only the shared folder; no network unless `--network` |
| `host` | also ask for commands outside the sandbox; the owner approves each one with `hop approve` |

`hop log` shows what agents did. `hop peers` and `hop revoke` manage access.

## How it works

`hop share` adds a line to `~/.ssh/authorized_keys` that lets a one-time key
start `hop gate` and nothing else. `hop add` swaps it for a lasting key with the
same limit. The gate checks the mode, writes the log and runs the command.

## Limits

- A command that you approve in host mode has all the rights of your user.
- Agents can change files in the shared folder. Look at scripts from there
  before you run them yourself.
- The one-time code is a password until it is used.
- Don't move the `hop` program after pairing: SSH starts it by its full path.
- Turn off Tailscale SSH on the machine. It skips the key limits.
- Windows is not supported yet.

## Build and test

    go build -o bin/hop .
    GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o bin/hop-linux-amd64 .
    GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o bin/hop-linux-arm64 .
    go test ./...        # starts its own private SSH server
