# Offline bootstrap rotation experiment

**Decision under test, not a production trust change.** The [current client](../runbooks/PUBLIC_BOOTSTRAP.md) still embeds a single-use public bootstrap root and signed bundle. Neither this experiment nor publishing files on a website can update that client. The signing key was destroyed. A reviewed client release with new trust material remains necessary. This is evidence for P0.4, not completion of that gate or approval of the A2 rotation lifecycle.

## What requires TUF?

Renewal under an already trusted, retained signer does not require TUF. The existing verifier already accepts a new in-window bundle signed by a pinned key. Delivering a new pin through a verified binary release is also viable. Neither approach alone lets an installed client securely follow signer changes from an untrusted mirror, remember accepted versions and detect stale metadata.

For **independent updates**, the [lab](../../tests/bootstraprotation/) uses `go-tuf/v2` rather than inventing a key-transition and freshness protocol. TUF verifies repository metadata and target bytes; it does not decide which relay is acceptable, prove its availability, or grant Pipe access. No runtime updater, new CLI, remote endpoint or production signer is introduced.

## Run

From the checkout root, first demonstrate what the existing verifier can do without TUF: both authentic bundles verify during overlap, regardless of arrival order. Then run the independent-update lab:

```sh
go test ./internal/reachability/bundle -run TestSamePinRenewalAndOverlap
cd tests/bootstraprotation
go test -count=1 -v ./...
go test -race -count=5 ./...
go vet ./...
go mod verify
GOTOOLCHAIN=go1.27.5 go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 -test ./...
```

A separate `bootstrap-rotation-lab` job in [verify](../../.github/workflows/verify.yml) runs this nested module. The product's `go test ./...` and `make verify-local` do not include it. `go-tuf/v2` v2.6.0 requires Go 1.27. The lab uses 1.27.5; the product remains on 1.26.12. Toolchain/module retrieval and vulnerability scanning may need network access. Tests use an in-memory mirror or an isolated loopback HTTPS server, temporary private directories and ephemeral signing keys. No external service, real relay, OS clock change, private-key file or user installation is involved.

## Trust model tested

- Provision the initial TUF root separately from the mirror. Three ephemeral root keys, threshold two. Keep timestamp, snapshot, targets, Tubo bundle signing and relay identity separate. A complete root key change needs both the old and new thresholds. Replacing only the Tubo signer uses a new root metadata version with the same quorum.
- The experiment places a dedicated Ed25519 public key in a **signed root** extension, `x-tubo-bootstrap-ed25519`. Its hex encoding doubles as the test bundle's key ID. This is an experimental binding, not a TUF standard field or a production format decision. Neither a new bundle nor the targets signer can introduce a trusted Tubo key.
- Use consistent snapshots and a single `bootstrap.bundle` target. Bound transfer, require SHA-256 and the existing 16 KiB bundle limit, stage the target, call Tubo's real `bundle.ParseVerify`, check the expected relay PeerID and only then rename the file. The bundle schema stays v1: a format version is not a release counter.
- Before persisting a replacement root, require a threshold of at least two, at least three distinct root keys, separate Ed25519 keys per role and a distinct, well-formed Tubo pin. A correctly signed root that violates this local policy is rejected. TUF itself checks both signature thresholds on a transition.
- After each accepted role, sync and rename a single file containing the accumulated metadata, then sync the directory. The target is staged separately. The lab uses nonblocking shared/exclusive directory locks for cooperating readers/writers. A busy client reports contention; it does not serve an unchecked file. Missing trust state is not first use. Provisioning is a separate fixture operation.
- After a simulated restart (new updater, same directory), revalidate the chain, target and inner bundle without a network fetch. If the mirror is unreachable before any trust change, a complete current cache can still be used. If accepted metadata has moved forward, an old file left on disk is **not** a fallback unless it still passes every current verification. An interrupted key replacement can require a retry before service resumes.

## CLI integration

Run `go test -count=1 -run '^TestRotatedCLIExactHTTP$' -v .` from `tests/bootstraprotation`. The test executable dispatches the real `cli.App` in subprocesses, including `_run-pipe` via `os.Executable`. Only this executable recognizes the test fixture configuration. The shipping entry point remains embedded-only; it has no mirror URL, test root, automatic updater or new command. The integration does not enable root replacement on existing installations.

Two private installations and a no-PSK Circuit Relay v2 host use explicit loopback-only listeners. Attach the publisher with the original metadata; update both installations through temporary HTTPS mirrors while the publisher stays up. Close the mirrors before checking `doctor --bootstrap-only --json`, `share`, `connect --token-stdin -d` and HTTP. The effective deadline comes from the earliest verified expiry, and the offline diagnostic does not initialize the application database. Restart the recipient without another invite, fetch again, revoke access and require no additional target request. Remove the publisher's **fixture** trust history, require a warning without an expiry and refuse new invites. Cleanup uses `rm --force` on the exact disposable references, waits for child exit and checks redirected race output. These are local tests, not a public deployment or proof of a relay-only traffic path.

## What the experiment establishes and what it does not

Tests cover ordinary renewal, signer-only and full root replacement, insufficient old or new signatures, rollback of a previously seen repository version, missing local root, retired keys, an interrupted update and recovery, a damaged cache, and rejected target bytes, signature, expiry, relay identity and size.

`TestLoopbackTLS` exercises go-tuf's real HTTP fetcher on loopback with a trusted test certificate, request and overall deadlines, refusal of redirects, an oversized chunked response and cancellation. Interruption tests stop after accepting root, timestamp, snapshot or targets. A retry must recover without accepting an older mirror. The contention test uses separate file descriptors, not a distributed filesystem or a power-loss test.

### Offline policy under evaluation

Offline resolution ends at the **earliest** of the verified root, timestamp, snapshot, targets and Tubo bundle expiries. All upper bounds are exclusive. No grace period or local extension. This assumes an accurate clock. With a 24-hour timestamp even a week-long bundle stops working offline after 24 hours. Checking only once a day would leave no margin.

In a second scenario a signed timestamp points to the same snapshot and moves the timestamp deadline to six days from the test start. The mirror has no bundle, snapshot or targets files. The client rechecks cached bytes against current hashes, signer, peer and time; no download or re-signing of the bundle is needed. Tests check use beyond the original deadline, immediately before, at and after the new deadline, and a timestamp outliving the snapshot. This changes **only** the freshness window, never the other expiries. Longer timestamps increase the possible delay before a disconnected client learns of a withdrawal. Six days is an experimental value, not a production interval.

### Not a production approval

Before integration decide outage and stale-trust windows, refresh cadence, custody and recovery, supported library/toolchain, initial provisioning vs lost state and contention handling under real processes. The lab assumes a private, trusted local filesystem. Metadata and target are not one durable transaction, and restoring an older complete directory can also restore older trust. TUF metadata versions alone do not prevent an authorized publisher from reissuing previously valid content in newer metadata. Evaluate a signed application generation if that is required. Review production transport limits, update privacy, publication order, pin retirement and end-to-end recovery separately. Do not use the lab as a production signing tool.
