# Public bootstrap: pre-release and operator checklist

The public client bootstrap and the relay's operational private key have different owners and lifetimes. Neither grants Pipe access. This procedure does not change the running relay, authorize production key creation or publish a release.

## Check the client locally

Run `tubo doctor --bootstrap-only --json` with a build that supports it. This reads the embedded bundle, not the user's database, local overlay or the network. Require one `bootstrap` check and a verified `expires_at`. A warning with a timestamp means 60 days or less remain. No timestamp means verification failed: check the clock, then obtain a verified, current release. Never change the clock to accept expired trust material.

New release builds require **more than 30 days** remaining. All boundaries below are at 00:00 UTC. The two bundles overlap for 55 days, but each executable trusts only its own pin.

| Distribution | Root | Valid from | Stops qualifying for release | Expires (exclusive) |
|---|---|---|---|---|
| v0.13.0 | `tubo-bootstrap-root-2026-01` (single use) | 2026-08-27 | 2027-01-24 | 2027-02-23 |
| v0.14.0, v0.14.0-rc.1 and v0.15.0-rc.1 (CLI and SDK) | `tubo-bootstrap-root-2026-02` | 2026-12-30 | 2027-05-29 | 2027-06-28 |

Expiry affects zero-config resolution, not the lifetime of an already-open Session. Existing installations do not update automatically. Ship and verify both ends before the old bundle expires. The replacement's Ed25519 public key fingerprint (SHA-256 of DER SubjectPublicKeyInfo) is `b745746a6463d88855bee9dee4da25d5a6f30323c4e4a64cda531825e444a432`. The signed bundle SHA-256 is `86e21ad08d55b392db8e2d8b3d7f70b3ebb6f05240de3de8f6864d87c9147083`. Compare with the independently retained operator record.

For an offline rehearsal, run `go test ./internal/reachability/bundle -run TestOfflineBootstrapRotationOverlap`. Ephemeral test roots and one test PeerID exercise overlapping validity windows, mutual rejection of unpinned roots and old-client expiry at the exact boundary. This neither signs nor deploys a production replacement.

For an independent-update experiment, see the [offline bootstrap rotation lab](../testing/BOOTSTRAP_ROTATION.md). It tests ordinary renewal and key changes with a simulated mirror. It is not part of the shipped client and does not extend the deadlines above.

## Prepare replacement trust material

1. Obtain operator approval and independently confirm the expected relay identity and public addresses. A listening TCP port is not identity evidence. Confirm recovery procedures for the existing host key on isolated infrastructure.
2. The `-01` private key was destroyed. For `-02` renewals, verify the encrypted backup on a separate physical medium and check the recovered public fingerprint against an independent record. Keep the passphrase separate. Prefer an isolated offline signing environment; an encrypted file or two copies on one disk do not establish offline custody or independent recovery. If compromise is suspected, stop signing and replace the pin with a new root and unique ID through a trusted distribution. Never use private material in the repository, CI, logs, shell history or support artifacts. Release inputs: pinned public key, ID, role and signed public bundle only. No runtime download or fallback.
3. Review `internal/reachability/bundle/bootstrap_production.go` and `production_bundle.bin` together. Verify the expected PeerID, addresses, version, signing role and overlapping validity. Update fixture dates and boundary tests with the reviewed material. Run `make verify-local` and `make audit`. Verify the new binary offline before the rollout.
4. With separate authorization, test an authenticated reservation and HTTP sharing on clean isolated clients, old/new in both directions during overlap. Check renewal, restart, denial after revocation and retained relay identity. Distribute verified binaries early and tell owners and recipients to upgrade. An expired previous build is not a safe rollback.

## Pin managed relay identity

For a pre-provisioned managed relay, add `--expect-peer-id <canonical-peer-id>` to its existing `tubo relay` invocation only after verifying the expected identity against an independent record. This option requires an existing matching host key **before** any listener opens. Missing, corrupt or different key: stop rollout, confirm the intended state directory and restore the original key from an authorized protected backup. Do not remove the pin to regain availability. Without the option, fresh private relays retain automatic provisioning. Updating the relay alone does not renew any client bundle.
