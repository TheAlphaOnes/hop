# Protocol, version 1

This page has the messages. [What an implementation needs](../spec/README.md), how the bytes get there, the schema and a
program that checks an implementation are in `spec/`.

Between the hop client and the gate. It runs inside one SSH connection, or
one to `hop serve`, whose key may start the gate and nothing else. Programs speak nearly the same with
`hop api`, see [below](#for-programs-hop-api).

Both sides send JSON, one object per line, in UTF-8. Bytes of programs are
base64. A reader ignores fields that it does not know. A line longer than 8 MiB
is an error. Each connection has one request.

## Request

The client sends one line and keeps its side open.

    {"v":1,"op":"start","command":["npm","test"],"dir":"app"}

| `op` | Does | Fields |
|---|---|---|
| `pair` | Swaps a one-time key for a lasting one. The only `op` for a one-time key | `key`, `client` |
| `unpair` | Ends the access of this client, and its sessions | |
| `info` | System, rights, limits, load | |
| `list`, `read`, `write` | Files in the shared folder, up to 4 MiB | `path`, `data` |
| `start` | Starts a session and attaches to it | see below |
| `attach` | Goes on with a session | `session`, `from`, `watch`, or `tail` in place of `from`: only about the last so many bytes |
| `sessions` | The sessions of this client, newest first | |
| `logs` | The output so far. Takes the session from nobody | `session`, `from`, `max` |
| `stop` | Ends a session, and answers when it is over | `session` |
| `ports` | The TCP ports that listen. Same rights as `connect` | |
| `watch` | Tells what happens to the sessions and approvals of this client, until it leaves. Being paired is enough | `since`: see [below](#watch) |
| `connect` | Joins the connection with a port of the machine itself. Full rights or the whole network | `port` |

Fields of `start`:

| Field | Meaning |
|---|---|
| `agent` | A task for a coding agent, in place of `command`: see below |
| `logins` | Logins of the machine that the command can use without seeing the key: `["claude"]` |
| `command` | List of arguments. A shell runs only when asked for: `["/bin/sh","-c","..."]`. So hop never puts text into a shell |
| `dir` | Folder in the shared folder. Without it, the shared folder. For `host`, the home folder. With full rights, it can be any absolute path |
| `env` | Variables, in the sandbox or with full rights. Their names are logged, their values never |
| `host` | Outside the sandbox. The owner approves each one, except with full rights, where all runs there |
| `input` | The client will send input. Without it, the input is empty |
| `keep` | Seconds that it lives on without a connection. 0: it ends with the connection |
| `timeout` | Seconds until it is stopped. 0: never. The owner can set a limit that is shorter |
| `aside` | A step of a client itself, such as sending files. The session is forgotten once a client saw its end; the log keeps it |
| `depth` | Through how many machines this work came already. 0 when it began on the computer of the client. A gate with `machines` in `can` refuses more than 3 with `forbidden`, so that agents can't give each other work in a circle. A session with full rights gets the next number as `HOP_DEPTH`, and hop there sends it on |
| `restart` | Start it again after a restart of the machine. Only without `input` and `terminal`, with a `keep`, and not for `host` in the mode `host`; else `bad_request` or `forbidden`. `unavailable` when nothing on the machine would do it. See [below](#after-a-restart-of-the-machine) |
| `terminal` | `{"cols":120,"rows":40,"name":"xterm-256color"}`: a terminal in place of pipes, with `input`. 1 to 1000 columns and rows, the name is `TERM` there. Without `command`, the machine starts its shell: the login shell with full rights or `host`, else one of the sandbox |
| `id` | 16 to 64 hex digits, random, chosen by the client. The same `start` twice, because the answer was lost, starts one process. The same `id` for something else is an error |

Fields of `agent`. The machine knows how to start it, and uses the sandbox, except with full rights:

| Field | Meaning |
|---|---|
| `name` | `claude` or `codex` |
| `task` | What to do |
| `model` | |
| `branch` | true: a git branch `hop/...` and a worktree beside the repository in `dir`. What is not committed at the end is committed then |
| `continue` | An earlier session of the same agent that ended. Goes on with its talk, its folder and its branch |
| `budget` | US dollars, only for `claude` |
| `json` | true: the events of the agent as JSON lines, in place of text |
| `browser` | true: a browser for the agent, in the same session and behind the same walls. Only if `can` has `browser`: an older gate would start the agent without it |
| `machines` | true: the agent gets hop itself as an MCP server, for the machines that its own machine is [linked to](guide.md#work-from-machine-to-machine). Only with full rights, and only if `can` has `machines` |
| `chat` | A file in the shared folder with a talk of this agent, under the name that the agent gave it. It goes on with that talk, and the gate moves the file away or deletes it. Not together with `continue`. Only if `can` has `chat` |

It uses the login with its name, unless `env` brings a key. With full rights and without such a
login, it uses the one that the agent has on the machine.

A client sees only its own sessions. For it, those of others are `not_found`.

## Answer

`start` and `attach`:

    {"v":1,"session":"9f2c41d07ab35e18","took":0,"keep":604800}   first
    {"out":"aGkK","pos":8}                       output, and the position after it
    {"err":"b2gK","pos":16}
    {"took":128}                                 input taken, in bytes since the start
    {"end":{"reason":"exit","code":0},"pos":16}  last

A session with a terminal has `"terminal":true` in the first answer, all its output is in `out`, and `eof` does not
close it. A gate that is too old leaves `terminal` out: the client then stops the session, and says to update.

A position is only for sending back: `from` must be 0 or a `pos` that came
before. It is not a count of bytes.

| `reason` | `code` | |
|---|---|---|
| `exit` | exit code | |
| `signal` | 128 + signal | Ended by a signal from elsewhere |
| `stopped` | | By a client, the owner, or because nobody was connected any more |
| `timeout`, `output_limit` | | Over a limit of the owner, or its output almost filled the disk |
| `resource_limit` | | It took more memory or processes than the owner allows |
| `failed` | -1 | It never started |
| `lost` | -1, or that of the program | The machine restarted or shut down, or hop was killed there |

`message` in an end is for people, and can be missing.

All others: `logs` first sends output as above. Then one last line.

    {"ok":{...}}

| `op` | In `ok` |
|---|---|
| `info` | `name`, `system`, `arch`, `can` (each `op` that this gate knows, and `agent`, `browser`, `chat`, `machines`, `restart` and `terminal` if a `start` can have them), `hop`, `mode`, `network`, `hosts`, `logins`, `folder`, `read`, `sandbox` (why there is none), `sessions`, `limits` (`sessions`, `seconds`, `output`, `memory`, `processes`; 0 is no limit), `load`, `cores`, `busy`, `memory`, `free`, `overload` |
| `list` | `files`: `name`, `kind` (`file`, `folder`, `link`, `other`), `size`, `modified`. `more` if some are left out |
| `read` | `data` |
| `sessions` | `sessions`: `id`, `command`, `dir`, `host`, `terminal`, `state` (`starting`, `running`, `ended`, `lost`), `end`, `started`, `ended`, `aside`, and for agents `agent`, `task`, `branch` and `talk`, the id that the agent gave its talk, if it is known. `replaces` is the session whose place it took after a restart. One that lives can have `uses`: the `memory` of its processes in bytes and how many `processes` there are |
| `logs` | `session` as above, and `pos` for the next `from` |
| `ports` | `ports`: `port`, `address`, `program`, `pid`, sorted by port, one for each. `program` and `pid` are left out when they are not known. The port of `hop serve` is not in it. A gate that is too old answers `bad_request`, `unknown request` |
| `connect` | nothing. After this line, the connection is one to `port` on the machine itself, byte for byte in both directions |

`info` with `quick` leaves out `load`, which takes a moment to find out. `cores` is the number of processors, and
`busy` the load of the last minute divided by them: 1 is full. It is left out when the machine can't know it. `memory` and `free`
are bytes; in a container, those of its share. `overload` is `memory` or `processor` when the machine has too little of it.
All of these are there with `quick` too. A gate that is too old has none of them.

An error can come at any time, as the last line:

    {"error":{"code":"approval_required","message":"...","approval":"5b8e02c1"}}

Codes are for programs and never change their meaning. Messages are for people.

| Code | Meaning | Try again |
|---|---|---|
| `bad_request` | Not understood | no |
| `version` | `supported` has the versions of the gate | after an update |
| `no_access` | Not paired, or revoked | no |
| `forbidden` | The rights don't allow it | no |
| `approval_required` | The owner must allow `approval` | the same request, after the owner did |
| `not_found` | No such session, machine or file | no |
| `limit` | Too many sessions, or too large | later |
| `unavailable` | Such as no sandbox on this machine | no |
| `internal` | A bug or a broken machine | perhaps |
| `taken_over` | Another client attached to this session | no, or the two push each other out |
| `unreachable` | Only from the client: no connection | later |
| `wrong_host_key` | Only from the client: another machine answers | no |

## Watch

    {"v":1,"op":"watch"}

The gate answers with news, one per line, until the client leaves. The first is the state:

    {"v":1,"event":{"type":"state","time":"2026-12-27T14:02:11.52Z","sessions":[...],"approvals":[{"id":"5b8e02c1","command":["..."],"expires":"2026-12-27T14:10:00Z"}]}}
    {"event":{"type":"started","session":{...}}}
    {"event":{"type":"ended","session":{...}}}
    {"event":{"type":"approval","approval":{...}}}
    {"event":{"type":"answered","approval":{...}}}
    {"event":{"type":"overloaded","overload":{"why":"memory","memory":4123168604,"free":301989888,"busy":0.7},"session":{...}}}
    {"event":{"type":"relieved"}}

| `type` | Says |
|---|---|
| `state` | The sessions that live now, newest first, and the commands that wait for a yes. Both are always arrays |
| `started` | A session began. One that is over already gives `started`, and then `ended` |
| `ended` | A session is `ended` or `lost`. `end` is missing when the machine forgot it at once, as one with `keep` 0 |
| `approval` | A command waits for the owner |
| `answered` | It no longer waits: yes, no, or too late |
| `overloaded` | The machine has too little `memory`, or its `processor` has far too much to do. `session` is the one of this client that takes the most; it is missing when there is none, and does not mean that it is the cause. A `state` has `overload` too when it is so |
| `relieved` | It is no longer overloaded |

A `session` is as in `sessions`. The gate looks once a second, so news is that late at most. It tells only of the
sessions and approvals of this client, never of the steps of hop itself (`aside`), and nothing of what jobs write
or of the values of variables. It loads the rights at each look: after `hop revoke`, the watch ends with `no_access`.
A reader ignores a `type` that it does not know.

A client that lost its connection asks again with `since`, the `time` of the last `state` that it got from this machine:

    {"v":1,"op":"watch","since":"2026-12-27T14:02:11.52Z"}

The `state` then has `ended` too: the sessions that ended after that, newest first, and all that were `lost`, because nobody
knows when that was. So it can have some that the client knows about, by their `id`. `time` is the clock of the machine, so a
client only gives it back, and never compares it with its own. A gate that is too old has no `time` and ignores `since`: what
lived before and is not in `sessions` has ended, but how is only in `sessions` of the `op` with that name.

The client sends `{}` every 15 seconds. The watch ends when its input ends, or after 60 seconds without a line.

A gate that is too old answers `bad_request`, `unknown request`.

## While attached

    {"in":"eyJ0eXBlIjoi...","at":128}   input, and where it begins
    {"eof":true,"at":512}               no more input
    {"signal":"interrupt"}              or "terminate"; in a terminal, to the program in front
    {"size":{"cols":100,"rows":30}}     the terminal has a new size; needs no `at`
    {}                                  every 15 seconds, to show life

After 60 seconds without a line, the machine takes the connection for dead.

The client sends at most 1 MiB beyond the last `took`. A program that does not
read holds `took` back, so it can't fill the memory of the machine.

One client is attached at a time. A new one takes over, because the old one is
most often a dead connection that nobody noticed yet. If it is not, it gets `taken_over`. With `watch`, a client
only looks, takes over nothing, and what it sends is ignored.

## After a lost connection

The client sends `attach` with `from`, the last `pos` that it saw. The first
answer has `took`, the input that arrived. The client sends its input again from
there, so it keeps input until a `took` covers it. Input that arrived already is
dropped by its position, so nothing comes twice and nothing is missing.

A session that has ended is replayed from the disk. How long it stays is up to the machine. hop keeps it for 30 days, or
until 500 newer ones of this client have ended; one with a big output can go after a day. One with `keep` 0 is
deleted at once.

## After a restart of the machine

A `start` with `restart` is made once more when the session was `lost`: the same request, for the same client, with the rights
that this client has then. So one that was revoked gets nothing, and one that got fewer rights keeps to those. An agent does
not begin again: it goes on with its talk, in its folder, and is told that the machine restarted.

The new session has an `id` of its own, and `replaces` with that of the old one. The `message` in the `end` of the old one names
the new one, or says why there is none. A session that ended in any other way, also with an error, does not start again.
One that was lost 5 times within an hour does not either, because it may be the cause.

## Compatibility

- `v` goes up only when an old reader would do something wrong. New fields and
  new codes do not need it.
- From version 2 on, the gate also speaks the version before.
- Client and machine are updated at different times. That is the normal case.

## For programs: `hop api`

Programs and the SDKs start `hop api` on their own computer. Each process has
one request, and speaks the protocol above through standard input and output.
hop does the rest: the machine, SSH, connecting again, and the positions of input.

The differences:

- The request has `machine`, the name from `hop list`.
- `watch` can have `machine`, or `machines` (`["box","pi"]`), or neither, for all machines, also those that are
  added later. hop connects to each, and comes back after a loss. Each line has the name of its machine:

      {"machine":"box","event":{"type":"state","sessions":[],"approvals":[]}}
      {"machine":"box","link":"lost"}             not reachable, told once, also when it never answered
      {"machine":"box","link":"back"}             right before the `state` that follows a loss
      {"machine":"box","event":{"type":"ended","session":{...}}}
      {"machine":"box","error":{"code":"no_access","message":"..."}}

  hop does what `since` is for: after a loss, right after the `state`, it tells what began and ended in between as usual
  news. So a program that only looks at `ended` misses none.

  An `error` with a `machine` is not the last line: it ends the news of that machine only, because waiting does not
  help (`no_access`, `wrong_host_key`, a machine that is too old). A name that does not exist fails at once with
  `not_found`. When all named machines ended with an error, the watch ends with the last one, without `machine`.
  When the program closes its input, the last line is `{"ok":{}}`.
- More `op`: `version` (`version`, `protocol`), `machines` (`machines`: `name`,
  `address`, `port`, `user`, `via`, and `also`: more addresses of the same machine as `host:port`, if it has any, and `seen`: when it last answered this computer), `add` (`code`, `name`; gives `name`) and `remove`
  (`machine`). They need no `machine` except the last. `pair` and `unpair` don't
  exist here.
- Input has no `at`, and no `took` comes back. When the program on the machine
  does not read, hop stops reading, and the pipe is full. One line has at most
  1 MiB of input.
- `{"link":"lost"}` and `{"link":"back"}` tell about the connection. Between
  them nothing is lost, only late.
- The first answer has `session`, but no `took` and no `keep`.
- `machine` of `start` can be a selector: `@any`, `@linux`, `@darwin`, `@arm64` or `@linux/arm64`. hop asks all
  machines, and takes the least busy one that fits and is not read-only. The first answer then has `machine`, the name:
  use it for all that follows. No machine fits: `not_found`, which says why for each. The same `id` starts one process
  only on one machine, so send a `start` again with the name, not with the selector. An error after the choice, such as
  `approval_required`, begins its message with `on <name>:`.
- A terminal tab: send `start` with `terminal`, show the bytes of `out` as they are, send keys as `in` (ctrl+c is the
  byte 3) and `size` when the tab changes. The first answer has `terminal`. With `attach`, send `terminal` too, so that
  hop says when the session has none, and the size is told at once.
- Closing the input of `hop api` means: this program leaves. hop delivers the
  input that it has already, for at most a second, and ends. The session goes on
  for its `keep`. So a program keeps the pipe open, also after `eof`.
- The exit code is 0 whenever the last line was sent. Without a last line, hop
  itself failed.

There is no `op` that approves a command or changes rights, and there will be
none. Only the owner does that, at the machine.
