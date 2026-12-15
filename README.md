# ts

`ts` (TrieohStack, a working name) makes and generates Go backends: a CLI in the style of Laravel or create-t3-app, and the kit those backends run on.

It was built inside TheTree and moved here as a folder move (TheTree ADR-0025). TheTree's Backends are its first users.

## Install

```sh
go install github.com/TrieOH/ts/cmd/ts@latest
```

Or run a pinned version without installing: `go run github.com/TrieOH/ts/cmd/ts@v0.1.0 gen`. `ts help` lists the commands.

## Using it

Run `ts` with nothing else for a menu of what it can do. Every command asks for what it's missing, like `npm create vite` does: arrow keys to move, space to toggle, Enter to pick, Esc to go back, Ctrl+C to stop with nothing written. Arguments and flags fill in the answers' defaults, so `ts add route widgets GET` asks only for the path and what follows it.

`-y` takes the arguments, flags and defaults without asking, and fails when something required is missing. Scripts and CI use it: without a terminal, ts needs it. `--verbose` shows the tools' own output instead of spinners.

## Working on ts

The repo's `go.work` uses this checkout's kit, so a change to the kit and to the CLI builds together. Releases tag the kit first (`kit/vX.Y.Z`), then point `go.mod` at it and tag the CLI (`vX.Y.Z`): `go install` refuses a module whose `go.mod` has a `replace`.

## Modules

| Module | Path | What it is |
| --- | --- | --- |
| `github.com/TrieOH/ts` | `.` | The `ts` command (`cmd/ts`): `ts gen` runs sqlc, problemgen, oapi-codegen (as a library), gluegen and strictmount for a backend; `ts new app` makes a repo for backends (a `go.work` using the kit, a justfile, a README) with its first one, `ts new backend` makes one with the parts asked for, `ts add <part>` turns a part on later, and `ts add migration|problem|feature|route` scaffolds into one (`internal/scaffold`, checked end to end by `go test -tags smoke ./internal/smoke/`, and against every operation of a TheTree checkout by `THETREE=../thetree go test ./cmd/ts -run Parity`). The generators live in `internal/`, with their shared conventions in `internal/layout`. |
| `github.com/TrieOH/ts/kit` | `kit/` | What a backend imports at runtime: `backend.Run` and its modules, `httpserver`, `database`, `validator`, `authz`, `config`, `jobs`, `email`, `telemetry` and the rest. |

They are separate so a backend's build doesn't pull in the generators' dependencies.

## The contract

[docs/contract.md](docs/contract.md) describes what a backend is: its layout, what is generated and what is written by hand, its parts, and the escape hatches.
