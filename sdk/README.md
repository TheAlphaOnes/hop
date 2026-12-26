# hop SDKs

Build your own harness or app on top of hop in TypeScript, Go or Rust. Each SDK
starts `hop api` once per request, so SSH, keys, reconnection, approvals and
sandboxing stay in hop. The SDKs open no connections and hold no secrets.

Install [`hop`](../README.md#install) on the computer running your program and
pair it with the machine (`hop add`). For the full design, shared rules and
naming table, see [docs/sdk.md](../docs/sdk.md). For the wire protocol, see
[docs/protocol.md](../docs/protocol.md).

## Compare

| | TypeScript | Go | Rust |
|---|---|---|---|
| Package | npm `hop-client` | module `github.com/TheAlphaOnes/hop/sdk/go` | crate `hop-client` |
| Requirements | Node 22 or newer, ESM | Go 1.24 | Rust 1.88, edition 2024 |
| Dependencies | none | none | `serde`, `serde_json` |
| Style | async/await, `AbortSignal` | blocking calls with `context.Context` | blocking, no async runtime |
| Status | source-ready; npm package being prepared | source-ready; module proxy after push | source-ready; crates.io package being prepared |

## TypeScript

```sh
npm install hop-client   # once published on npm
# from this checkout: cd sdk/typescript && pnpm install && pnpm build
```

```ts
import { Hop } from "hop-client"

const box = new Hop().machine("box")
const { end, stdout } = await box.run("npm test", { dir: "myapp" })
console.log(end.ok, stdout.toString())
```

[TypeScript SDK README](typescript/README.md)

## Go

```sh
go get github.com/TheAlphaOnes/hop/sdk/go   # after the module is pushed
```

```go
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/TheAlphaOnes/hop/sdk/go"
)

func main() {
	box := (&hop.Hop{}).Machine("box")
	r, err := box.Run(context.Background(), []string{"npm", "test"}, hop.Options{Dir: "myapp"})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(r.Success(), string(r.Stdout))
}
```

[Go SDK README](go/README.md)

## Rust

```sh
cargo add hop-client   # once published on crates.io
# from this checkout: hop-client = { path = ".../sdk/rust" }
```

```rust
use hop_client::{Hop, Options};

fn main() -> Result<(), hop_client::Error> {
    let machine = Hop::default().machine("box");
    let done = machine.run(["npm", "test"], Options { dir: "myapp".into(), ..Options::default() })?;
    println!("{} {}", done.end.success(), String::from_utf8_lossy(&done.stdout));
    Ok(())
}
```

[Rust SDK README](rust/README.md)

## What they share

- `run` waits and returns `end`, `stdout` and `stderr`; a non-zero exit code is
  not an error. Check `end.ok` / `end.Success()` / `end.success()`.
- `start` returns a session; `attach` resumes it by `id` and `position`;
  `sessions`, `logs` and `stop` manage it. Sessions survive disconnects for
  `keep` (a week by default).
- `list`, `readFile` and `writeFile` move files in the shared folder, up to
  4 MiB.
- Agents (`claude` or `codex`) run in the sandbox and never see the key.
- One error type with `code`, `message` and `approval`; `hop_failed` when hop is
  missing or breaks, with an install hint.
- No SDK function approves a command or changes rights. Only the owner does
  that, at the machine.
