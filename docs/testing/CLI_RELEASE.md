# CLI release evidence — P0

Status: **local qualification, not production release approval**. Target: exact HTTP sharing on macOS and Linux. Public release `v0.13.0` does not include these changes. This checklist does not advance A1 or claim a complete scoped product.

## Reproduce without touching an installation

From the checkout run `make verify-local`, `go vet ./...`, `go mod verify` and `make audit`. The tests build disposable binaries, use private state and loopback fixtures, and never require a real service manager. The advisory scan uses the Go vulnerability database. Run on macOS and Linux. Do not point test tools at an existing installation. Do not enable shell tracing or retain credentials.

`tests/contracts/cli-public.py` walks the help menu, compares `help <path>` with `<path> --help`, rejects an unknown flag for each command, checks malformed and duplicate input for each advertised command flag, verifies obsolete flags fail, and fails if the public inventory changes. These are parser checks, not proof of every valid combination. There are 37 executable public paths and 11 groups. The current help lists 82 active command/option pairs (the same spelling on two commands counts twice) and four obsolete pairs. Global flags are separate. Neither parser checks nor the hidden `_run-pipe` entry count as end-user behavioral coverage.

| Public commands | Behavioral evidence | What it proves |
|---|---|---|
| `version`, `keygen swarm`, `join overlay`, `config validate`, `config print`, `get overlays` | `tests/contracts/cli.sh`, `cli-public.py`, `internal/cli/overlay_test.go`, `tests/integration/cli-runtime.py` | Version and protocol, private no-clobber key creation, valid and rejected overlay inputs, preserved state, masked output and missing-config guidance. |
| `service create`, `pipe create`, `get services`, `get pipes`, `rm` | CLI contracts, `tests/integration/cli-scope.sh`, `cli-runtime.py`, `TestStaleCleanupIsStandalone` | Definition create/reuse/conflict, local inventory, real scoped publication, refresh/cache, protected live Pipe, `rm --force` with confirmed consumer exit and standalone stale cleanup. |
| `peers alias`, `get peers`, `doctor` | CLI contracts and `cli-runtime.py`, `internal/cli/doctor_bootstrap_test.go` | Offline bootstrap, warnings, peer alias readback including a real fixture relay. Health checks are not proof of end-to-end traffic. |
| `attach`, `share`, `accept`, `connect`, `revoke` | `tests/integration/private-http.sh`, `journey-a-durable.sh`, `cli-runtime.py`, `cli-scope.sh` | One-shot and accept/remote paths, real HTTP, TCP and Unix socket byte exchange, malformed invites, pre-redemption denial, renewal, owner access epoch and scoped publish grant denial. Individual live-session revocation returns unsupported, not success. |
| `relay`, `start`, `stop`, `restart`, `ps`, `inspect` | Both HTTP scripts and `concurrent-lifecycle.py` | Real loopback relay, correlated session and byte counts, distinct ready vs used state, startup failures, crash recovery, competing starts, restart without re-redemption, scoped teardown. |
| `top`, `logs`, `watch pipes` | `cli-runtime.py`, `cli-scope.sh` | Runtime metrics, real log tail and follow during HTTP traffic, local and verified remote added events, interruptible streaming output. |
| `scope create`, `scope invite`, `scope join`, `scope use`, `get scopes`, `authority start` | `cli-scope.sh`, `internal/cli/scope_join_stdin_test.go` | Local authority, viewer joining via stdin, current Scope selection, pinned namespace and issuer, discovery and denied viewer revocation. A separate nonmember reaches the scoped publication over exact TCP and is denied after revocation by ref and ID. Not scoped-lease remote-open qualification. |
| `supervise install`, `supervise status`, `supervise uninstall` | `TestSuperviseLifecycle` | CLI dispatch against **simulated** launchctl with temporary HOME/PATH on Darwin; unsupported-platform behavior on Linux. No real launchd service or reboot/relogin proof ([#4](https://github.com/origama/tubo/issues/4)). |

The durable HTTP test also removes a live recipient ingress, waits past lease expiry, reconnects through the same accepted binding without an invite, sends HTTP traffic on a freshly allocated listener and verifies renewal denial after revocation. The scope of this test is local; it does not extend previous distributed soak evidence to a different build.

`TestFollowDoesNotSkipAppendsWhilePrintingTail` appends during initial terminal output. `TestInvalidOptionsBeforeState` places a file at the state path so invalid requests must fail before opening state. Relay tests exercise explicit loopback TCP (including private transport), QUIC, occupied ports and invalid advertised addresses. A valid advertised address is not evidence of public reachability.

### Boundaries of the CLI evidence

- Use `--token-stdin` for real invitations. The legacy `--token` and positional revocation paths can be exercised with a synthetic invite in an in-memory `App.Run` argument slice, not a process argument. This does not make real argv secret.
- `pipe create` policy readback is not a scoped lease test. For a manual local ingress, use the accepted remote Pipe ID. A friendly name or a discovered record alone cannot establish a remote binding. A Scope invitation can be minted for another namespace in the same cluster even when that namespace is not currently served. Match `authority start --scope` and `scope invite` explicitly.
- In a fake launchd test, the only directory on PATH must contain the fake `launchctl`; both HOME and TUBO_HOME must be disposable. Include bootstrap rejection, degraded state and failed bootout followed by retry. Never exercise real login services as part of local qualification.

The shortened-lease HTTP test upgrades a request to the fixture's byte echo endpoint. One stream must echo then terminate at the short lease fence. A separate request must obtain fresh access. This is not a production-duration soak, live session renewal, or a WebSocket implementation test.

## Remaining release gates

1. Follow [public bootstrap continuity](../runbooks/PUBLIC_BOOTSTRAP.md). Rehearse locally with `go test ./internal/reachability/bundle -run TestOfflineBootstrapRotationOverlap`; this uses ephemeral test roots only. A production replacement requires operator approval, reviewed public inputs, maintained relay identity and deployed client verification.
2. On the exact release candidate, verify all four macOS/Linux ARM64/AMD64 archives, checksums, provenance and old/new compatibility. A local dry run does not publish or attest releases.
3. Run the [isolated distributed gate](../runbooks/THREE_MACHINE_E2E.md) with approval. Record separate observed direct and relay-only paths, negative authorization, renewals and cleanup. A connected relay, advertised address or successful HTTP request alone cannot prove the path.
4. Ask five first-time users to follow the quickstart unassisted: install, attach, share privately, connect, fetch, stop. Start timing after installation. Record anonymized elapsed time to first response (target under two minutes), retries, confusing steps, stop outcome and build ID. Never collect invites, keys, command histories or service data. Report each attempt, including failures; automated runs are not participants.
5. Obtain separate approval for a 24-hour soak. Record request and renewal failures, active stream expiry, process/resource trends, revocation and residual state. Do not claim a passed gate without retained sanitized evidence.
