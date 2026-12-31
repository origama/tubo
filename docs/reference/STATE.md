# State and persistence

**Prototype reference contract:** This document describes `prototype-v2-final` persistence. Future code follows [`HIGH_LEVEL_DESIGN.md`](HIGH_LEVEL_DESIGN.md): persistence is adapter behind narrow consumer-defined capabilities, while one embedded transactional SQLite database may remain implementation. Current schema/tables/migrations are not automatic A0–A4 compatibility constraints.

Implementation status: schema version 10 uses pure-Go SQLite in WAL mode. Current tables cover services, pipes, scopes, memberships, verified records, per-scope discovery freshness, authority snapshots, per-scope sync leases, runs, supervisor registrations, sessions, peer aliases, per-run network statistics, observed runtime peers, and migrations. Grant/revocation/redemption tables are added with corresponding features, not as inert placeholders.

## Separation

Tubo uses three storage classes.

### Static configuration

Human-editable YAML contains contexts and operational defaults only. Current implementation writes overlay settings atomically to `config.yaml`; scope/default expansion follows this model:

```yaml
version: 1
current_context: team
current_scope: solar/default
contexts:
  team:
    overlay:
      relays: []
      swarm_key_file: ~/.config/tubo/secrets/swarm.key
    scope:
      cluster: solar
      namespace: default
    authority:
      public_key: "..."
      peers: []
```

It does not contain service definitions, pipe definitions, runs, leases, discovery records, revocations, or redemption state.

Precedence:

```text
CLI flag > environment > context config > default
```

Explicit false/zero values must be representable; do not use merge logic that treats false as unset.

### Transactional state

An embedded database stores mutable metadata:

```text
services
pipes
pipe_bindings
remote_pipe_bindings
exact_lease_cache
runs
sessions
peer_aliases
runtime_stats
runtime_peers
supervisors
membership_grants
publish_grants
forward_grants
access_leases
refresh_leases
discovery_records
scope_freshness
authority_snapshots
scope_sync_leases
revocations
invite_redemptions
schema_migrations
```

SQLite in WAL mode using a pure-Go driver is the preferred first implementation, subject to a small spike for cross-compilation and lock behavior. Write-bearing Store transactions use database-native `BEGIN IMMEDIATE` arbitration, reserving SQLite's one writer before mutation-controlling reads while leaving WAL readers and the configured pool available. A different embedded store requires an ADR demonstrating equal transaction, crash, migration, query, and operational properties.

**Current startup policy (schema 14, P0.3):** `Store.Open` sets and verifies persistent `journal_mode=WAL` once per Store before migration, not on every pooled connection. Foreign keys and `busy_timeout(5000)` remain per connection. Only a typed SQLite `BUSY` primary code during WAL initialization can schedule another attempt (5, 10, 20, 40, 80 ms; no retry scheduled beyond a 250 ms window). Backoff observes cancellation. This is not a wall-clock deadline: a native SQLite call can still wait for its busy timeout. A non-WAL result, another error or exhausted contention fails startup. Migration, writer acquisition and commit are not replayed. A failure at `begin schema migration` is distinct from `enable SQLite WAL`.

Transactions enforce:

- create-if-missing/reuse-if-compatible/conflict;
- one target per pipe;
- no fake success on commit failure;
- atomic invite redemption: insert-first unique-key arbitration on `(jti, pipe_id)` commits one winner; same-client retry is idempotent without changing its stored session, and another client is denied; persistence errors fail closed;
- atomic quota check plus grant insertion;
- monotonic revocation epochs;
- conditional lifecycle updates;
- complete pinned-authority 2.1 discovery snapshots atomically upsert verified records, prune expiry, remove absent records, and commit trusted freshness after writer reservation; no retry/backoff replays a snapshot transaction;
- partial, peer/cache, malformed, 2.0, rollback, same-generation-ambiguous, lease-lost, canceled, or persistence-failed refreshes preserve prior valid records;
- schema migration before runtime start, transactionally; cancellation observed after writer acquisition aborts before migration mutation.

#### Discovery freshness and snapshots

`scope_freshness` is consumer-local observation metadata, never authority. Each scope stores last attempt/success, source, completion, stable error class, bounded next retry, accepted authority generation/high-water, and canonical snapshot digest. A refresh before `next_retry` fails with stable `discovery_retry_after` without opening a fresh authority dial. `authority_snapshots` is separate authority-owned persistent metadata: authority-global generation plus authority mutation high-water, read atomically with authority records. Generic cache expiry cleanup touches only discovered rows; authority snapshot reads prune authority-owned expiry and advance metadata in same transaction.

Only a bounded successful `/tubo/authority/2.1` `records.list` response from pinned scope authority is a complete deletion-capable snapshot. Reconciliation samples expiry and rechecks a lease fence only after its immediate writer reservation, so a waiting stale owner cannot commit. CLI cache-first inventory treats this observation as fresh for strictly less than five minutes; this consumer-side TTL never grants authority or changes record verification. Every record is parsed and verified against pinned authority, scope, owner-derived `pipe_id`, signature, publication grant, expiry, and sequence before one reconciliation transaction begins. Client requires nonzero authority generation, rejects generation/high-water rollback and same-generation changed digest/high-water, then may remove absent discovered-cache records only; local and authority rows are retained. Per-pipe sequence is replay protection only, never scope snapshot ordering. Cache, relay, peer, malformed, partial, and 2.0 responses may only preserve/add verified records and never authorize deletion. Expired records are pruned and never resolve.

#### Periodic sync lease

`scope_sync_leases` has one row per scope: non-secret holder ref/process identity, opaque fencing token, acquisition/renewal times, and expiry. Acquire, renew, and release compare scope plus token and holder identity atomically. An expired lease can transfer after committed expiry; stale PID/token holders cannot renew, release, reconcile, or record refresh failure for a successor. Lease commit precedes a scheduler attempt; storage errors grant no in-memory ownership. Token and process identity never appear in status output.

Membership-backed published and local-pipe runtimes contend locally every bounded interval with bounded jitter. Owner renews before expiry and gives each shared authority-2.1 fetch a 20-second outer deadline; renewal loss/cancellation stops later attempts. Persisted `next_retry` remains final dial suppression. Final reconcile and failure freshness writes recheck current unexpired lease fencing in same transaction. Local authorities do not self-sync or mint membership tokens: authority records remain local source-of-truth.

## Secrets

Private material stays outside the database where practical:

```text
~/.config/tubo/secrets/node.key
~/.config/tubo/secrets/swarm.key
~/.config/tubo/secrets/authorities/<cluster>.key
~/.config/tubo/secrets/pipes/<pipe-id>.key
~/.config/tubo/secrets/exact-authorities/<pipe-id>.key
~/.config/tubo/secrets/namespaces/<scope>/<key-id>.secret
```

Directories use `0700`; files use `0600`. Pipe owner keys and Exact Authority keys share one strict file format: canonical unpadded raw-base64url Ed25519 private key bytes, decoded length exactly 64 bytes, encoded length exactly 86 bytes, with no whitespace, padding, trimming, envelope metadata, or SQLite row. Database references secrets by path/fingerprint, never by bytes in ordinary output.

## Home override

`TUBO_HOME` is the canonical all-in-one override for tests and isolated runs. When set:

```text
$TUBO_HOME/config.yaml
$TUBO_HOME/state.db
$TUBO_HOME/secrets/
$TUBO_HOME/logs/
$TUBO_HOME/run/
```

Without it, the OS user config directory is used. The three-machine harness always sets `TUBO_HOME` to run-specific directories. `config validate` checks the static overlay and secret-file permissions; `config print` masks secret paths.

## Runtime registry

A run row contains:

```text
primary_ref
pid and process identity
source: foreground|detached|systemd|launchd
readiness/control endpoint
log reference
capabilities
aggregate status
authorization status
started/updated timestamps
```

New `runs.process_identity` and `scope_sync_leases.holder_process_identity` values are opaque `v2:` SHA-256 fingerprints, not command lines. New `starting` reservations include the reserving process PID and fingerprint. Old PID-less reservations retain the 30-second stale threshold. For actual processes the input is the PID, kernel process name and start instant (macOS: `kern.proc.pid`; Linux: `/proc` start ticks plus boot ID). Neither arguments nor the environment are inputs. Missing process metadata fails closed; the runtime requires macOS or Linux with these facilities available. A confirmed exit or zombie differs from a lookup error. If identity cannot be established, the CLI preserves the run and does not treat that failure as permission to replace or signal it. This is a local PID-reuse check, not cryptographic proof of executable provenance or a substitute for the sync lease's random fencing token.

Upgrade from v0.13.0 does not rewrite an active registry or change the schema. When reading a legacy `PID:lstart command` row, Tubo captures the current fingerprint and returns it only if the complete old `ps` identity still matches. A mismatch (including changed locale, time zone or truncation) leaves the row unverified; never signal by PID alone. Stop old runs with the matching binary before upgrading where possible. Old binaries do not understand new fingerprints; avoid concurrent lifecycle management by different versions. Existing rows, WAL files and backups can still contain historical command arguments until replaced or removed; protect them as sensitive data. Reading a row is not secure erasure.

Session rows record the observed stream transport (`direct`, `relayed` or `unknown`) at authorized open and application byte counts at close. Initial and current path are identical on the supported path: no mid-session migration. The historical `path_events` table is not evidence of migration. Earlier builds including v0.13.0 wrote `relayed` unconditionally; old rows are not reclassified and do not prove relay traversal. No schema change. Session history returns up to 100 rows per Pipe, newest start first; local run summaries exclude records before the live run's start. There is no persisted active-session count. `runtime_stats` stores per-run libp2p byte/rate/connection snapshots. `runtime_peers` is a replace-on-sample view keyed by run and observed PeerID; rows cascade when a run is deleted and are cleared on orderly stop.

## Supervisor registration

`supervisors` maps a primary ref to an operator-selected manager, exact unit label, and unit path. It is separate from runs so an installed unit may exist while its resource is stopped. A supervisor record is scheduling metadata, never authority or resource identity. Deleting a stale run never deletes a supervisor registration. `launchd` install commits the registry only after exact-label bootstrap; bootout/uninstall waits for matching process identity before registry removal.

## Private overlay and membership updates (development build)

Only absent overlay configuration permits default public bootstrap. Invalid, incomplete or multi-document private configuration fails instead of being treated as missing. Use a regular `config.yaml` (at most 1 MiB), not a symlink. The state home, `secrets`, `logs` and `run` must be actual directories, not symlinks. Namespace creation refuses symlinked or group/world-accessible namespace directories instead of changing their permissions. `join overlay` checks the proposed relay, private swarm key file and mode before replacement; `config validate` performs the same local checks without dialing. `keygen swarm` creates a new `0600` file exclusively and leaves existing parent permissions alone.

Membership changes for an existing Scope must preserve its issuer, including during concurrent upsert. Joining never overwrites an existing namespace secret. Scope creation and joining reject conflicting local ownership. Removing a failed namespace registration must not delete a cluster signing key shared by other namespaces. No schema migration, automatic key rotation or retroactive cleanup is performed.

## Detached startup

1. Reserve the canonical Pipe ref with the live launcher's PID and fingerprint.
2. Spawn the child. Before opening a listener it conditionally transfers the `starting` row from its matching parent to its own PID and fingerprint.
3. The child commits runtime identity and `ready` state. The launcher waits for readiness or actual child exit, with a 15-second readiness budget.
4. Report success only for a matching live child. On cancellation or timeout, kill and wait for that child. Early exit fails immediately; retain diagnostics in the Pipe log.

Cleanup matches the observed ref, PID and start time; a losing cleanup must not delete a replacement run. Canceled starts still attempt cleanup. If interrupted before cleanup, a subsequent start can reclaim a provably stale reservation; live and unverifiable owners remain protected. CLI removal also checks for a new registration in the definition-deletion transaction. Definition-only repository operations retain their independent contract.

## Backups and migrations

- State schema has its own monotonically increasing version.
- Migrations run transactionally and retain a backup before destructive transformations.
- Schema 6 adds `authority_snapshots` and `scope_freshness.snapshot_digest`; schema 5 freshness generation/high-water was locally derived, so migration transactionally clears only that untrusted ordering metadata and completion state while retaining valid cached records.
- Schema 7 adds `scope_sync_leases` without changing cached records or authority snapshot metadata.
- Schema 8 adds transactional `revocations`, one-time `invite_redemptions`, and encrypted-state lease cache rows. Older binaries reject schema 8. No downgrade migration exists; restore pre-upgrade backup before rollback.
- Schema 9/10 adds `current_transport_path` to sessions and a `path_events` table tracking session transport path transitions with epoch, committed byte offsets, and reason. Older binaries reject schema 10. No downgrade migration exists.
- Schema 12 (durable exact remote-Pipe binding): adds `remote_pipe_bindings` (durable accepted relationship: remote PipeID, owner-bound Exact Authority identity, verified owner binding, verified renewal/redemption locator, accepted recipient reference, source, timestamps; no local ingress and no AccessLease) and `exact_lease_cache` (ephemeral short-lived AccessLease cache that fails closed on expiry). The migration drops the old `exact_connections` table: those rows carried no owner binding or accepted recipient identity from which a verifiable durable binding could be reconstructed, so they fail closed (affected consumers must re-accept with a fresh invite). `invite_redemptions` gains an index on `(pipe_id, client_public)` for renewal-by-recipient queries. Older binaries reject schema 12. No downgrade migration exists; restore pre-upgrade backup before rollback.
- Schema 14 (invite family discriminator): `invite_redemptions` gains a
  `kind` column (`'exact'` for Journey A exact redemptions via
  `RedeemInviteAndAccept`, `'scoped'` for legacy share.invite redemptions via
  `RedeemInvite`; pre-14 rows default to `'scoped'`). This makes
  `revoke invite <jti>` deterministic: `ResolveRevokeInvite` resolves an
  exact-redeemed JTI (including obsolete ones whose accepted relationship was
  later replaced) to its exact Pipe for `exact.invite` revocation, and
  classifies everything else as the scoped family for `share.invite`
  revocation in the current Scope. Persistence errors fail closed — the
  command never falls back to scoped on a lookup failure.
- Schema 13 (deterministic epoch-aware accepted relationship): adds
  `accepted_exact_relationships` with `PRIMARY KEY(pipe_id,
  recipient_public)` — exactly one current authoritative authorization
  relationship (originating/current invite JTI, accepted pipe-access epoch,
  accepted/updated times). `invite_redemptions` remains one-time
  anti-replay history; a successful acceptance of a new valid invite for the
  same Pipe+recipient atomically replaces the relationship row (explicit
  re-authorization event), while an idempotent same-recipient retry never
  regresses it and a different recipient fails closed. The migration backfills
  one deterministic row per redeemed (pipe, client) pair from its latest
  redemption at legacy epoch 0; a backfilled relationship is usable while the
  current pipe-access epoch is still 0 and fails closed (stale) once any
  revocation has advanced it. Older binaries reject schema 13. No downgrade
  migration exists; restore pre-upgrade backup before rollback.
  - #76 correction: the schema-13 backfill is a ONE-TIME legacy upgrade
    (runs only for databases at schema < 13). It never re-runs on later
    Store.Open calls: scoped (`kind='scoped'`) redemptions written after
    schema 14 are one-time anti-replay history only and are never promoted
    to accepted exact relationships by a reopen.
- This repository has no migration requirement from previous Tubo formats.
- Import/export is an explicit product feature, not compatibility fallback.

## Owner-bound Exact Authority key state (step 6B1b + 6B2)

Step 6B1b adds filesystem secret state only, not SQLite. Dedicated Exact Authority keys live under `secrets/exact-authorities/<pipe-id>.key`; existing Pipe owner key callers are re-grounded on the same `internal/localkey` primitive. `Load` checks directory and key modes, final symlink status, canonical encoding, exact length, and bounded size without creating entries. `Provision` is trusted-local only and publishes by temp write, file fsync, final no-clobber link, temp removal, directory fsync, then success; concurrent provisioners serialize and losers load the durable committed key. Failed write/fsync/dir-fsync reports failure and no store/table mutation occurs.

Step 6B2 adds SQLite-backed storage for exact authority revocation/epoch state and atomic invite redemption, accessed through narrow consumer-defined interfaces (`exactauthority.RevocationState` and `exactauthority.RedemptionStore`). The adapter `store.ExactAuthorityRevocationState` (in `internal/store`) translates between these interfaces and the existing store methods (`IsRevoked`, `RevocationEpoch`, `RedeemInvite`). The adapter lives in the store package so `internal/exactauthority` never imports `*store.Store`.

`.RedeemInvite` implements the one-winner atomic redemption contract: the first call with a given invite JTI succeeds, subsequent calls with different subjects fail, and same-subject retries are idempotent. Redemption persists the winning client public key, session ID, and pipe ID atomically.

## Durable accepted binding, authoritative relationship, and lease cache

The consumer-side durable record is `remote_pipe_bindings` (relationship +
reachability knowledge; no lease, no ingress). The owner/authority-side
accepted relationship is `accepted_exact_relationships`: **exactly one**
current row per `(pipe_id, recipient_public)` carrying the backing invite JTI
and the accepted pipe-access epoch, resolved deterministically by
`store.AcceptedRelationship` (never a LIMIT guess over redemption history).
`invite_redemptions` is one-time anti-replay evidence only. `RedeemInviteAndAccept`
commits the redemption insert and the relationship upsert atomically. Renewal
compares the current pipe-access epoch with the accepted relationship epoch;
a revocation advances the epoch, previous accepted relationships become
stale, and a fresh share+accept at the new epoch re-authorizes.

## Durable accepted binding and lease-cache persistence (schema 12)

`remote_pipe_bindings` is the consumer-side durable record of a validly
accepted exact remote-Pipe relationship. It holds only long-lived
relationship/reachability information needed to reacquire access:

```text
RemotePipeID      exact Pipe accepted
AuthorityPublic   owner-bound Exact Authority identity (invite issuer)
OwnerBinding      verified owner-signed binding (anchors issuer trust)
Locator           verified renewal/redemption peer address
RecipientPublic   accepted recipient identity reference (possession proof key)
Source            "invite"
CreatedAt/UpdatedAt
```

It deliberately does **not** hold the AccessLease and does **not** reference a
local ingress Pipe: the same accepted remote Pipe stays usable regardless of
which future ingress is attached to it. The recipient key at
`secrets/pipes/connect-<remote-pipe-id>.key` can also be the local Pipe's
owner key, even for a friendly name. `rm` checks the binding in the idle
Pipe deletion transaction and preserves that key. Deleting a local ingress
is not a way to forget an accepted identity or revoke a relationship.
`exact_lease_cache` holds the current
short-lived AccessLease keyed by remote PipeID; expiry fails closed
(`ErrNotFound`) and the row is deleted, so an expired cache simply causes
reacquisition through the durable binding. The cache is never the source of
truth for the relationship.

The one-time `invite_redemptions` table is the authoritative owner/authority
side of the accepted relationship: a row for `(pipe_id, client_public)` is
the evidence that recipient X was validly accepted for Pipe P. Renewal
(`exactauthority.RenewAcceptedAccess`) queries it through the narrow
`exactauthority.AcceptedBindingStore` port (store adapter
`store.ExactAuthorityRevocationState.AcceptedRedemption`), so there is no
second competing source of authority. `AcceptedRedemption` fails closed on
persistence errors, and a missing row never mints a lease.

## L4 consumer-owned persistence ports (step 8A)

Step 8A (issue #59) adds no schema change and no new tables: durable Service/Pipe definition access routes through narrow consumer-owned ports (`usecase.ServiceRepository`, `usecase.PipeRepository`) satisfied by composition-root adapters `store.ServiceRepoAdapter`/`store.PipeRepoAdapter` over the existing `services` and `pipes` tables (same `Store.PutService`/`Service`/`DeleteService` and `PutPipe`/`Pipe`/`DeletePipe` methods; the Pipe port stores the owner-key path and drops the publish-grant argument, which remains a store-level scoped-publishing concern). Durable definitions and transient state stay separate: `runs`/`sessions`/`path_events` tables are never touched by the ports, transient Run/Session writes never mutate definition rows, and Pipe identity (Ref, PipeID, Ingress, Target) survives repository restart. Owner/local keys continue to live under `secrets/pipes/<name>.key` (owner identity) and `secrets/exact-authorities/<pipe-id>.key` (dedicated Exact Authority, provisioned once by ShareExact via `exactauthority.LocalOwnerWorkflow`).
