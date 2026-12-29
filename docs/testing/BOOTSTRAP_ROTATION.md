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

This is an opt-in nested test module, **not** run by the product's `go test ./...` or `make verify-local`. `go-tuf/v2` v2.6.0 requires Go 1.27. The lab uses 1.27.5; the product remains on 1.26.12. Toolchain/module retrieval and vulnerability scanning may need network access. The tests themselves use only an in-memory mirror, temporary private directories and fresh test keys. No external service, real relay, OS clock change, private-key file or user installation is involved.

## Trust model tested

- Provision the initial TUF root separately from the mirror. Three ephemeral root keys, threshold two. Keep timestamp, snapshot, targets, Tubo bundle signing and relay identity separate. A complete root key change needs both the old and new thresholds. Replacing only the Tubo signer uses a new root metadata version with the same quorum.
- The experiment places a dedicated Ed25519 public key in a **signed root** extension, `x-tubo-bootstrap-ed25519`. Its hex encoding doubles as the test bundle's key ID. This is an experimental binding, not a TUF standard field or a production format decision. Neither a new bundle nor the targets signer can introduce a trusted Tubo key.
- Use consistent snapshots and a single `bootstrap.bundle` target. Bound transfer, require SHA-256 and the existing 16 KiB bundle limit, stage the target, call Tubo's real `bundle.ParseVerify`, check the expected relay PeerID and only then rename the file. The bundle schema stays v1: a format version is not a release counter.
- Persist verified TUF roles individually. After a simulated restart (new updater, same directory), revalidate the chain, target and inner bundle without a network fetch. If the mirror is unreachable before any trust change, a complete current cache can still be used. If accepted metadata has moved forward, an old file left on disk is **not** a fallback. An interrupted key replacement can require a retry before service resumes.

## What the experiment establishes and what it does not

Tests cover ordinary renewal, signer-only and full root replacement, insufficient old or new signatures, rollback of a previously seen repository version, missing local root, retired keys, an interrupted update and recovery, a damaged cache, and rejected target bytes, signature, expiry, relay identity and size.

**Availability trade-off:** with the lab's strict policy, a 24-hour timestamp stops offline resolution after its expiry even if the inner bundle is valid for a week. A short-lived timestamp needs reliable refresh and a publication schedule with margin. A check every 24 hours for a 24-hour validity window is insufficient. The timestamp is a separate signed artifact; refreshing it need not rotate the root or re-sign the bundle. No production interval is selected here.

Before runtime integration, decide the acceptable outage and stale-trust windows, root custody and recovery, supported library/toolchain, initial provisioning vs lost state, and how authenticated metadata advances across concurrent processes. The lab assumes a trusted local directory and a single writer. Per-file rename is not a durable multi-file transaction or protection against local state rollback. TUF metadata versions alone do not prevent an authorized publisher from reissuing previously valid content in newer metadata. Evaluate a signed application generation if that is required. Review bounded HTTPS retrieval, update privacy and cancellation, repository publication order, pin retirement and end-to-end recovery separately. Do not use the lab as a production signing tool.
