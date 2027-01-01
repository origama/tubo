# ADR 0007: embeddable Go SDK as a public facade

Status: proposed (requires Architecture Guardian acceptance and a Phase Advancement decision before implementation)

## Context

Tubo ships only as the `tubo` binary. All code is under `internal/`, so no external Go module can import it. The composition root lives in `internal/cli` (`App.newUseCases`, `store.Open`, detached start via `os.Executable` + `_run-pipe`). Configuration is read from process environment (`TUBO_HOME`, `TUBO_LOG_*`, `TUBO_RUN_SOURCE`, `TUBO_EXACT_LEASE_TTL`), and errors are prefix strings with CLI hint text.

A host application must be able to embed Tubo as a library, with Tubo remaining host-agnostic.

## Decision

Introduce one public package (`sdk`, import path `github.com/origama/tubo/sdk`) as a thin L4/L5 facade over existing use cases. Everything else stays `internal/`.

1. **One-way dependency.** Host -> Tubo only. Tubo code, docs, types, tests and issues never name or depend on any specific host.
2. **Primitives only.** Public surface exposes Tubo primitives: Service, Pipe, Invite, Access Lease outcome, Session/connection handle, Identity. No host concepts (users, roles, groups).
3. **CLI is the second consumer.** The CLI is rebuilt as a client of the SDK/shared assembly. The API is shaped by two real consumers, not by one host.
4. **No host hooks.** No host-specific callbacks or flags. Extensions are neutral ports defined beside their Tubo consumer (like `openauth`), implementable by any host.
5. **Authorization stays in Tubo.** A host cannot inject an authority or bypass Access Lease enforcement at the receiving boundary. Host policy decides *when* to request an invite/connection only.
6. **Explicit configuration.** `Open(ctx, Config)` takes `Home`, `Network`, `Logger` (`slog`), `Clock`. No environment reads below `cmd/` and the CLI. `store.Open` gains an explicit-home variant.
7. **In-process runtime.** Real `PipeStarter` returning a handle (`Ready`, `Done`, `Stop`). Detached process mode remains a CLI-only adapter.
8. **Typed errors.** Sentinel/typed errors (`errors.Is/As`, stable classes). CLI maps classes to hints.
9. **No leaked internals.** No `*store.Store`, libp2p `host.Host`, `usecase.*` or `domain.*` in public signatures (wrap or alias deliberately).
10. **Isolation.** Multiple `Node`s in one process share no mutable state; separate homes.
11. **Separate state.** Tubo owns its `Home`; host keeps its own store. No shared schema, no cross-transaction. Application metadata lives in host or Descriptors, never in PipeRecord.

## Layering

SDK sits at L4/L5: imports downward only, adds no policy or logic. Add an archcheck rule: `sdk` may import only approved internal packages; no internal package imports `sdk`.

## Acceptance criteria

- External-module test (`tests/external` or `examples/`) builds and runs Journey A with two in-process Nodes on separate homes using only `sdk`.
- `go list -deps` check: no `internal/...` types in exported signatures; `sdk` import edges match rules.
- Grep gate: no host names in repo.
- No `os.Getenv`, `os.Exit`, `os.Std*`, `os.Executable` reachable from `sdk`.
- Two Nodes in one process pass under `-race`.
- `make verify-local` passes; CLI behavior unchanged (characterization tests).
- Docs updated: ARCHITECTURE.md, ACCEPTANCE_MATRIX.md, CHANGELOG.md, VERSIONING.md (public API semver), CLI.md if affected, integration guide.

## Phase Advancement (to be completed by Architecture Guardian)

Answer the five-question critical-path test separately: exit criterion advanced, blocked issue, deferral feasibility, primitive vs parity, deferral safety. If not current-phase critical, file as deferred work with a named consumer (the embedding host) and reconsideration prerequisite.

## Consequences

- Public API carries semver obligations; keep it minimal.
- Some CLI assembly code moves out of `internal/cli`.
- Lower risk of host coupling: host adapts via its own port; Tubo stays replaceable/stubbable.

## Suggested slices

1. Explicit-home/config store open; remove env reads on library paths.
2. Extract composition root from `internal/cli` into shared assembly.
3. In-process `PipeStarter` + handle.
4. Typed errors; CLI hint mapping.
5. `sdk` facade + archcheck rules + external-module test.
6. Docs/versioning.
