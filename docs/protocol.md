# Protocol, version 1

Between the hop client and the gate. It runs inside one SSH connection, whose
key may start the gate and nothing else. Both sides send JSON, one object per
line, in UTF-8. Bytes of programs are base64.

A reader ignores fields that it does not know. A line longer than 8 MiB is an
error, and so is a second request in the same connection.

## Request

The client sends one line and keeps its side open.

    {"v":1,"op":"start","command":["npm","test"],"dir":"app"}

| `op` | Does | Fields |
|---|---|---|
| `pair` | Swaps a one-time key for a lasting one. The only `op` for a one-time key | `key`, `client` |
| `unpair` | Ends the access of this client | |
| `info` | System, grant, load | |
| `list`, `read`, `write` | Files in the folders of the grant | `path`, `data` |
| `start` | Starts a session and attaches to it | `command`, `dir`, `env`, `host`, `keep`, `input`, `timeout`, `id` |
| `attach` | Goes on with a session | `session`, `from`, `sent` |
| `sessions` | The sessions of this client | |
| `stop` | Ends a session | `session` |

- `command` is a list of arguments. A shell runs only when the client asks for
  one: `["/bin/sh","-c","..."]`. So hop itself never puts text into a shell.
- `id` is a random name that the client gives a new session. The same `start`
  twice, because the answer was lost, starts one process.
- `keep` lets it live on without a connection. Without it, it ends with it.
- A client sees only its own sessions. Another one is `not_found`.

## Answer

    {"v":1,"session":"9f2c41d07ab35e18"}       first, for start and attach
    {"out":"aGkK","pos":31}                     output, and where the next begins
    {"err":"b2gK","pos":60}
    {"took":128}                                input taken, in bytes since the start
    {"end":{"reason":"exit","code":0},"pos":95} last

or, at any time, as the last line:

    {"error":{"code":"approval_required","message":"...","approval":"5b8e02c1"}}

Codes are for programs and never change their meaning. Messages are for people.

| Code | Meaning | Try again |
|---|---|---|
| `bad_request` | Not understood | no |
| `version` | `supported` has the versions of the gate | with another version |
| `no_access` | Not paired, or revoked | no |
| `forbidden` | The grant does not allow it | no |
| `approval_required` | The owner must allow `approval` | after the owner did |
| `not_found` | No such session or file | no |
| `limit` | Too many sessions, or too large | later |
| `unavailable` | Such as no sandbox on this machine | no |
| `internal` | A bug or a broken machine | perhaps |

`reason` of an end: `exit`, `signal`, `stopped`, `timeout`, `output_limit`,
`lost`, `failed` (it never started).

## While attached

    {"in":"eyJ0eXBlIjoi...","at":128}   input, and where it begins
    {"eof":true,"at":512}               no more input
    {"signal":"interrupt"}              or "terminate"

## After a lost connection

The client sends `attach` with `from`, the last `pos` that it saw. The first
answer has `took`, the input that arrived. The client sends its input again from
there. Input that the keeper has already is dropped by its position, so nothing
runs twice and nothing is missing. The client therefore keeps input until a
`took` covers it.

One client is attached at a time. A new one takes over, because the old one is
most often a dead connection that nobody noticed yet.

## Compatibility

- `v` goes up only when an old reader would do something wrong. New fields and
  new codes do not need it.
- The gate speaks the current version and the one before.
- Client and machine are updated at different times. That is the normal case,
  and the tests run old against new.
