# ADR 0007: embeddable Go SDK as a public facade

Status: accepted as a scoped exception (see Phase Advancement). Implemented on `feat/embeddable-sdk`.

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

## Phase Advancement

The SDK is **not** current-phase critical and is **not** an A0 exit criterion. It is recorded as an explicit exception, not as advancement of A0:

1. *Exit criterion advanced:* none. A0 Journey A needs no SDK (ROADMAP states "no SDK required").
2. *Blocked critical issue:* none.
3. *Deferral feasible?* Yes. Tubo remains usable through the CLI.
4. *Primitive vs parity:* optional capability. It adds no runtime kind, wire format, state schema or authorization path.
5. *Deferral unsafe?* No.

It proceeds because it is strictly additive and low-risk: it moves composition and validation out of `internal/cli` without changing behavior (`make verify-local` and the Journey A durable integration script pass unchanged), adds an explicit-home store opener, and adds archcheck rules (R23-R27) that tighten rather than loosen layering. A real consumer (an external embedding host, unnamed here) exists.

No wire, state, CLI or protocol change. Deferred debt: none created. If the SDK must be dropped, delete `sdk/`, `internal/app/run.go` and the R23-R27 rules; the CLI keeps working on `internal/app`.

## Implemented

- `internal/app`: shared composition root (`Assembly`), in-process `PipeRun` (ready/done/stop, no signals, no re-exec), error-class taxonomy, endpoint validation shared with the CLI.
- `sdk`: `Open`, `Node.Attach`, `Published.Share/RevokeAccess/Stop`, `Node.Accept`, `Node.Connect` (loopback-only listener, reserved until `Close`), typed errors (`ErrDenied`, `ErrUnreachable`, ...), `PrivateOverlay`.
- `sdk/sdktest`: in-process private relay for embedder tests.
- Per-`Network` runtime knobs (`LeaseTTL`, `Source`, `NoSignals`) and a context logger replace process-environment reads on library paths.
- archcheck: zones `public-facade`, rules R23-R27.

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
