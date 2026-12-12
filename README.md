# ts

`ts` (TrieohStack, a working name) makes and generates Go backends: a CLI in the style of Laravel or create-t3-app, and the kit those backends run on.

It is being built inside TheTree first and will move to its own repository as a plain folder move (TheTree ADR-0025). Until then:

- Nothing in this folder may reach outside it. `just ts-check` (run from TheTree's root) copies `ts/` alone and builds and tests it with `GOWORK=off`.
- The module paths are already the final ones, resolved locally through TheTree's `go.work` and a `replace` in each importer's `go.mod`.

## Modules

| Module | Path | What it is |
| --- | --- | --- |
| `github.com/TrieOH/ts` | `ts/` | The `ts` command (`cmd/ts`): `ts gen` runs sqlc, problemgen, oapi-codegen (as a library), gluegen and strictmount for a backend; `ts new app` makes a repo for backends (a `go.work` using the kit, a justfile, a README) with its first one, `ts new backend` makes one with the parts asked for, `ts add <part>` turns a part on later, and `ts add migration|problem|feature|route` scaffolds into one (`internal/scaffold`, checked end to end by `just ts-smoke`). The generators live in `internal/`, with their shared conventions in `internal/layout`. |
| `github.com/TrieOH/ts/kit` | `ts/kit/` | What a backend imports at runtime: `backend.Run` and its modules, `httpserver`, `database`, `validator`, `authz`, `config`, `jobs`, `email`, `telemetry` and the rest. |

They are separate so a backend's build doesn't pull in the generators' dependencies.

## The contract

[docs/contract.md](docs/contract.md) describes what a backend is: its layout, what is generated and what is written by hand, its parts, and the escape hatches.
