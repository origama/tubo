# Public bootstrap: pre-release and operator checklist

The public client bootstrap and the relay's operational private key have different owners and lifetimes. Neither grants Pipe access. This procedure does not change the running relay, authorize production key creation or publish a release.

## Check the client locally

Run `tubo doctor --bootstrap-only --json` with a build that supports it. This reads the embedded bundle, not the user's database, local overlay or the network. Require one `bootstrap` check and a verified `expires_at`. A warning with a timestamp means 60 days or less remain. No timestamp means verification failed: check the clock, then obtain a verified, current release. Never change the clock to accept expired trust material.

The v0.13.0 bundle expires **2027-02-23 00:00 UTC**, exclusive. Its single-use signing root cannot be reused. New release builds with this gate require **more than 30 days** remaining, so the current bundle stops qualifying at **2027-01-24 00:00 UTC**. Clients already installed do not acquire new roots automatically. This deadline concerns zero-config resolution, not the lifetime of an already-open Session.

For an offline rehearsal, run `go test ./internal/reachability/bundle -run TestOfflineBootstrapRotationOverlap`. Ephemeral test roots and one test PeerID exercise overlapping validity windows, mutual rejection of unpinned roots and old-client expiry at the exact boundary. This neither signs nor deploys a production replacement.

For an independent-update experiment, see the [offline bootstrap rotation lab](../testing/BOOTSTRAP_ROTATION.md). It tests ordinary renewal and key changes with a simulated mirror. It is not part of the shipped client and does not extend the deadlines above.

## Prepare replacement trust material

1. Obtain operator approval and independently confirm the expected relay identity and public addresses. A listening TCP port is not identity evidence. Confirm recovery procedures for the existing host key on isolated infrastructure.
2. Use a new offline, dedicated bootstrap signing root under the approved key-ceremony policy. Do not generate or store private material in the repository, CI, logs, shell history or support artifacts. The release inputs are the pinned public root, its distinct ID and role, and the signed public bundle only. No runtime root download or fallback.
3. Review `internal/reachability/bundle/bootstrap_production.go` and `production_bundle.bin` together. Verify the expected PeerID, addresses, version, signing role and overlapping validity. Update fixture dates and boundary tests with the reviewed material. Run `make verify-local` and `make audit`. Verify the new binary offline before the rollout.
4. With separate authorization, test an authenticated reservation and HTTP sharing on clean isolated clients, old/new in both directions during overlap. Check renewal, restart, denial after revocation and retained relay identity. Distribute verified binaries early and tell owners and recipients to upgrade. An expired previous build is not a safe rollback.

## Pin managed relay identity

For a pre-provisioned managed relay, add `--expect-peer-id <canonical-peer-id>` to its existing `tubo relay` invocation only after verifying the expected identity against an independent record. This option requires an existing matching host key **before** any listener opens. Missing, corrupt or different key: stop rollout, confirm the intended state directory and restore the original key from an authorized protected backup. Do not remove the pin to regain availability. Without the option, fresh private relays retain automatic provisioning. Updating the relay alone does not renew any client bundle.
