# Working on hop

You don't need to ask before a small fix. For something bigger, open an issue first, so that nobody works in vain.

## Good ways to begin

- [Issues for a first change](https://github.com/TheAlphaOnes/hop/labels/good%20first%20issue).
- **A system that we don't test:** say whether hop works on yours, with the output of `hop status`.
- **An agent that `hop setup` doesn't know:** each one is a few lines in `internal/agents`.
- **A gate or a client in your language:** [the protocol](spec/README.md) has a kit that tells what is missing.
- **A rule of the protocol without a check:** add it to `spec/conformance`.

## Build and test

    go build -o bin/hop .
    go vet ./... && go test ./...

The tests start an SSH server of their own on a free port, with keys in a
temporary folder. They change no settings of your computer. Set
`HOP_TEST_SANDBOX=1` to make a missing sandbox a failure and not a skip, and
`HOP_TEST_VIA=direct` to run them all without SSH.

On a Mac, also run them with `TMPDIR=/tmp`. With the usual long path, hop can't share SSH connections, so
the tests would not see that part.

On Windows, run `go vet ./... && go test ./internal/...`. The controlled side and `e2e` are only for Linux and macOS, so
their files begin with `//go:build linux || darwin`; test those in WSL. `scripts/test-windows.ps1` tests `hop.exe` against WSL.

SDKs, each in its folder, with a machine to talk to:

    cd sdk/go && ../testing/machine.sh go test -race ./...

## Rules

- **Security first.** Read [docs/security.md](docs/security.md). A change to the
  gate, the keeper, the sandbox or the pairing needs a test that tries to break
  the rule, and fails without the change.
- The docs say what the code does. Change both together.
- A change of the protocol must work between an old and a new hop, and needs the text, `spec/schema/v1.json` and a check in
  `spec/conformance`. [GOVERNANCE.md](GOVERNANCE.md) has the steps.
- Few dependencies. Each new one needs a reason.
- Each thing has one home. [Where the code is](docs/architecture.md#where-the-code-is)
  says which. Rules are in `machine`, not in `cli`.
- Small code. A comment says why, not what.
- A new part gets a plan and a drawing first. Agents follow [AGENTS.md](AGENTS.md).

Found a hole? [SECURITY.md](SECURITY.md), not an issue.

What you contribute is under the [Apache License 2.0](LICENSE), like the rest.
