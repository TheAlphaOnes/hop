# Rules for agents that work on hop

People: read [CONTRIBUTING.md](CONTRIBUTING.md). Its rules count here too.

## Plan and draw first

- Before you build an app, a feature or a change of how parts work together, plan it and draw its
  architecture in the drawing area of KrakenCode (`app_draw`). Read the drawings that exist first.
- Show the parts, what they say to each other, who decides on rights, and what is not built yet.
- Keep it true. When the code changes the design, change the drawing, `docs/architecture.md` and the
  diagram in the README in the same commit.
- Drawings are in `.kraken/drawings`. Change them with the tool, never by hand. Without the tool, use a
  Mermaid diagram in `docs/`.
- A small fix that changes no part needs no drawing.

## Run long work in the background

- What takes more than about a minute goes to the background: full test suites, builds for all systems,
  downloads, waiting for CI. Go on with other work, and look at the result when it is done.
- Run parts that don't need each other at the same time.
- Never call something done while its check still runs. Say what is still open.
