# hop (Go SDK)

Run commands, coding agents, and long-lived processes on your other computers
from Go, through the [hop](../../README.md) program. No dependencies. Go 1.24 or
newer.

API reference: [pkg.go.dev/github.com/TheAlphaOnes/hop/sdk/go](https://pkg.go.dev/github.com/TheAlphaOnes/hop/sdk/go).

## Install

```sh
go get github.com/TheAlphaOnes/hop/sdk/go
```

## Prerequisite

Install `hop` on both computers and pair them once. The SDK starts `hop` from
`PATH`; a desktop app with a short `PATH` can set `Hop.Program` to the full
path, and `Hop.Home` if hop's files are elsewhere (the default is `$HOP_HOME`
or `~/.hop`). See [Install](../../README.md#install) and
[Quick start](../../README.md#quick-start).

```go
h := &hop.Hop{} // or &hop.Hop{Program: "/usr/local/bin/hop", Home: "..."}
box := h.Machine("box")
```

Pairing from code uses the one-time code from `hop share` on the machine:

```go
machine, err := h.Add(ctx, "hop_...", "box") // "" takes the name from the code
```

`h.Machines(ctx)` lists paired machines, `h.Remove(ctx, name)` ends access, and
`h.Version(ctx)` asks the local `hop` program for its version.

## Quick start

```go
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/TheAlphaOnes/hop/sdk/go"
)

func main() {
	ctx := context.Background()
	box := (&hop.Hop{}).Machine("box")

	r, err := box.Run(ctx, []string{"git", "log", "-1"}, hop.Options{
		Dir:     "app", // a folder in the machine's shared folder
		Timeout: 60 * time.Second,
	})
	if err != nil {
		log.Fatal(err) // a hop or transport error, not a non-zero exit
	}
	fmt.Print(string(r.Stdout))
	if !r.Success() {
		fmt.Fprintf(os.Stderr, "failed: %s (code %d)\n", r.Reason, r.Code)
	}
}
```

- A list of arguments runs directly, with no shell. `hop.Shell("git log | head")`
  runs the text through `/bin/sh -c`.
- `Run` waits for the end and collects output in `Result.Stdout` and
  `Result.Stderr`. A non-zero exit code is not an error: check `r.Success()`,
  which is true only when `r.Reason == "exit"` and `r.Code == 0`. `r.Reason` is
  one of `exit`, `signal`, `stopped`, `timeout`, `output_limit`, `failed`, or
  `lost`; `r.Code` is the exit code or 128 + signal.
- `Options` sets the folder (`Dir`), environment variables (`Env`; sandbox only),
  whether to run outside the sandbox (`Host`), logins (`Logins`), an `Agent`,
  how long the command lives without a connection (`Keep`; a week by default,
  below 0 ends with the connection), a server-side `Timeout` (0 is never), and
  your own session `ID` (16 to 64 hex digits; starting the same ID twice starts
  one program).
- `box.Info(ctx)`, `box.Sessions(ctx)`, `box.List`, `box.ReadFile`,
  `box.WriteFile`, `box.Logs`, `box.Attach`, and `box.Stop` are also available.

## Start a session with streaming and stdin

```go
s, err := box.Start(ctx, []string{"cat"}, hop.Options{
	Stdin:  hop.Pipe,
	Stdout: hop.Pipe,
})
if err != nil {
	log.Fatal(err)
}
defer s.Detach()

go func() {
	s.Stdin.Write([]byte("hello\n"))
	s.Stdin.Close()
}()

if _, err := io.Copy(os.Stdout, s.Stdout); err != nil {
	log.Fatal(err)
}
end, err := s.Wait(ctx)
if err != nil {
	log.Fatal(err)
}
fmt.Println(end.Success())
```

- `Start` returns when the machine has started the command. Like `net.Dialer`,
  the context is only for starting and does not end the session later. If it
  ends before, a command that started anyway is stopped, unless you chose
  `Options.ID` and can find it.
- `hop.Pipe` connects `Stdin`, `Stdout`, or `Stderr` with the session. With
  `Stdin: hop.Pipe`, write to `s.Stdin` and call `Close` to end the input. With
  `Stdout: hop.Pipe`, read `s.Stdout`; with `Stderr: hop.Pipe`, read `s.Stderr`.
  If both are `Pipe`, read them at the same time or use `s.Next(ctx)`, which
  gives `Output{Data, Stderr, Position}` in order. Output that is not `Pipe` goes
  to the writer (or is thrown away if nil) and never holds anything up; `Pipe`
  output must be read or the session never ends.
- `s.Signal(hop.Interrupt)` and `s.Signal(hop.Terminate)` signal the command.
  `s.Stop(ctx)` ends the session and waits until it is over there.
  `s.Detach()` leaves it running for `Keep` and returns when `hop` is gone.
- `s.Wait(ctx)` gives the `End` after all output. When `Wait`'s context ends,
  only `Wait` ends; the session goes on.

## Hand over a task to a coding agent

```go
r, err := box.Run(ctx, nil, hop.Options{
	Dir: "app",
	Agent: &hop.Agent{
		Name:   "claude", // or "codex"
		Task:   "Fix the failing tests and explain the change.",
		Branch: true,
	},
})
if err != nil {
	log.Fatal(err)
}
fmt.Print(string(r.Stdout))
```

The owner prepares the agent once with `hop login claude` on the machine.
`box.Info(ctx).Logins` lists the agents that are ready to work. An `Agent` works
in place of a command, so the command is nil; it runs in the sandbox and never
sees the key. Its output is its answer.

- `Branch: true` needs `Options.Dir`. The work lands on a branch in a worktree
  beside the repository, and the branch name is in `SessionInfo.Branch` from
  `box.Sessions(ctx)`.
- `Continue` is the ID of an earlier session, to go on with its conversation.
  `Model` is what the agent chooses if empty. `Budget` is in US dollars and only
  for `claude`. `JSON` gives the agent's events as JSON lines instead of text.
  `Browser` gives it a browser on the machine, to look at the web app it works on.
  `Machines` lets it work on the machines that its own is linked to with `hop link`.
- `Restart: true` in the options of `Start` lets it go on with its talk after the machine
  restarted. A command starts again, so only for what may run twice.
- Use `box.Start(ctx, nil, hop.Options{Agent: ...})` to stream the agent's
  output while it works.

## Files

```go
files, more, err := box.List(ctx, "") // "" is the shared folder
if err != nil {
	log.Fatal(err)
}
for _, f := range files {
	fmt.Println(f.Name, f.Kind, f.Size, f.Modified)
}
if more {
	// List gives up to 5000 entries; use a command for a larger folder.
}

data, err := box.ReadFile(ctx, "notes.txt") // up to 4 MiB
if err != nil {
	log.Fatal(err)
}
if err := box.WriteFile(ctx, "notes.txt", data); err != nil { // up to 4 MiB, atomic
	log.Fatal(err)
}
```

`File.Kind` is `file`, `folder`, `link`, or `other`. Paths are relative to the
shared folder unless the machine has `full` rights and the path is absolute.

## Continue after a restart

Save `s.ID` and `s.Position()` once you have used the output. `Position` counts
only what you received, so nothing is lost or delivered twice when you attach
with `from`.

```go
id, pos := s.ID, s.Position()
s.Detach()

// Later, in a new process:
logs, err := box.Logs(ctx, id, pos, 0) // all output since pos
if err != nil {
	log.Fatal(err)
}
fmt.Print(string(logs.Stdout))
pos = logs.Position

again, err := box.Attach(ctx, id, pos, hop.Options{Stdout: hop.Pipe, Stderr: hop.Pipe})
if err != nil {
	log.Fatal(err)
}
for {
	o, err := again.Next(ctx)
	if err == io.EOF {
		break
	}
	if err != nil {
		log.Fatal(err)
	}
	if o.Stderr {
		os.Stderr.Write(o.Data)
	} else {
		os.Stdout.Write(o.Data)
	}
}
end, err := again.Wait(ctx)
if err != nil {
	log.Fatal(err)
}
fmt.Println(end.Success())
```

`box.Sessions(ctx)` lists the sessions that this computer started, newest first,
with their `State` (`starting`, `running`, `ended`, or `lost`) and `End`.
`box.Attach(ctx, id, from, hop.Options{Watch: true})` only observes and takes the
session from nobody. `box.Logs(ctx, id, from, max)` reads output without
attaching; `max` 0 means all. Input that was written just before `Detach` can be
lost, because hop does not tell what has arrived; wait for an answer first.

## Approvals

Commands run in the sandbox by default. `Options{Host: true}` runs outside the
sandbox, and the owner approves each command on the machine:

```go
func runOnHost(ctx context.Context, box *hop.Machine, command []string) (hop.Result, error) {
	for {
		r, err := box.Run(ctx, command, hop.Options{Host: true})
		var e *hop.Error
		if !errors.As(err, &e) || e.Code != hop.CodeApprovalRequired {
			return r, err
		}
		fmt.Printf("On that machine, run: hop approve %s\n", e.Approval)
		select {
		case <-ctx.Done():
			return hop.Result{}, ctx.Err()
		case <-time.After(5 * time.Second): // then send the same command again
		}
	}
}
```

`e.Approval` is the ID the owner approves with `hop approve <id>` on the machine
within 10 minutes by default. Each approval is for one run. No SDK function
approves a command or changes rights. With `full` rights, host commands run
without asking; with `sandbox` or `read-only`, they are not allowed. Outside the
sandbox (without `full` rights), commands cannot set `Env` or use `Logins`.

## Errors

- A command that runs and exits non-zero is not an error. `Run` returns a
  `Result` with `Success() == false`, `Reason`, and `Code`.
- `*hop.Error` is returned for everything else. `Code` is one of
  `CodeBadRequest`, `CodeVersion`, `CodeNoAccess`, `CodeForbidden`,
  `CodeApprovalRequired`, `CodeNotFound`, `CodeLimit`, `CodeUnavailable`,
  `CodeInternal`, `CodeUnreachable`, `CodeWrongHostKey`, or `CodeHopFailed`.
  `CodeHopFailed` means `hop` is missing, crashed, or sent something the SDK
  could not read. `Approval` is set when `Code == CodeApprovalRequired`.
- `ErrDetached` is what `Wait` or `Next` returns after `Detach`.
- When a context ends, `Run` stops the command best-effort and returns the
  context's error (`context.Canceled` or `context.DeadlineExceeded`). `Start`
  and `Attach` use the context only for starting; `Wait` and `Next` use their
  own context.

## Tests

```sh
go test ./...
```

With a real machine (needs `sshd` on this computer):

```sh
cd sdk/go && ../testing/machine.sh go test ./...
```
