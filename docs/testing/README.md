# Testing

See [CLI release evidence](CLI_RELEASE.md) for the executable command inventory, local behavioral tests, simulated launchd boundary and remaining release gates. `make contract` includes public command discovery and error checks; `make integration` also runs an isolated authority, viewer and nonmember recipient.

Testing is layered:

```text
unit -> integration -> Docker actors -> real three-machine gate
```

Unit and integration tests provide determinism and negative coverage. Docker validates process/config isolation. The three-machine gate validates real relay/NAT and distributed lifecycle behavior.

`go test ./internal/node -run '^TestTransportPath'` checks unknown inputs and both ends of real TCP and Circuit Relay v2 streams on loopback. `tests/integration/private-http.sh` requests an ephemeral port, checks that readiness alone reports no Session, then correlates the first HTTP request by Session ID, path and reciprocal byte counts at both endpoints. Either direct or relayed is valid in that integration. `journey-a-durable.sh` verifies that retained history is not reported as traffic after restart. These local tests do not prove distributed traversal.

`private-http.sh` also runs `concurrent-lifecycle.py` on a second exact pair in the same two homes. It holds the second listener port to force a detached bind failure, starts that definition in the foreground, kills and reaps only its own child, then races five detached starts with `ps`/`inspect` and HTTP on the unaffected first pair. It checks a single successful PID, concurrent stop and reads, restart, HTTP on both pairs and database integrity. The shell waits for all four Pipe processes to exit. This does not test system services or public infrastructure.

`make integration` builds private binaries per run and uses isolated `TUBO_HOME` directories. Both Journey A scripts stop detached Pipes by their local refs and wait for process exit, including after restarts. On early exit, INT or TERM, the shared cleanup checks for remaining test processes before deleting state. If it cannot confirm shutdown, the test fails and retains the private directory for recovery; do not publish it or its credentials.

`make contract` includes [offline installer failure cases](INSTALLER.md). `make audit` is a separate network-dependent CI check using a pinned `govulncheck` against `./cmd/tubo`; it does not install a tool into `PATH`. Review imported but uncalled advisories separately. Local authority and carrier test hosts bind to TCP loopback rather than choosing an arbitrary VPN or LAN interface.

`go test ./internal/store -run 'TestConcurrentProcessOpen|TestEnableWAL|TestWALAndConnectionSettings' -count=10` repeats the [shared-home startup checks](ARCHITECTURE_ACCEPTANCE.md#p03--shared-home-startup-2). Each 20-process batch uses a temporary home and a 30-second process timeout. No running Tubo installation is needed.

### P0 development verification — 2026-12-28

Local Darwin/arm64, Go 1.26.12, working tree based on `8180899`: `make verify-local`, `go vet ./...`, `go mod verify`, `make audit` and workflow lint passed. `govulncheck` v1.11.0 also reported no findings on the final `CGO_ENABLED=0` Darwin and Linux arm64/amd64 binaries. Only the native Darwin/arm64 executable was run. A scan is a point-in-time check against known advisories, not proof of absence of vulnerabilities.

Isolated local HTTP interoperability passed with the publisher and recipient alternating between builds from tag `v0.13.0` and the P0 working tree. An isolated relay restarted with its matching PeerID pin, and refused pinned startup without the key. In both directions, verified the fixture response, restarted the recipient after the shortened lease expired without another invite, denied a new request after Pipe revocation, checked fixture logs for the invite and stopped test processes. This is not a distributed relay-only test, a production trust rotation, or evidence of a published attestation.

Canonical behavior matrix: [`ACCEPTANCE_MATRIX.md`](ACCEPTANCE_MATRIX.md).
