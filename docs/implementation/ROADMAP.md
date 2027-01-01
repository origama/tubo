# Architecture-driven implementation roadmap

**Canonical roadmap.** Future implementation follows [`../reference/HIGH_LEVEL_DESIGN.md`](../reference/HIGH_LEVEL_DESIGN.md). `prototype-v2-final` is reference evidence, not compatibility target.

## Development policy

- Freeze prototype baseline as historical/reference evidence.
- Land architecture preparation before A0 implementation.
- Stop new feature development against prototype architecture; allow explicitly required security fixes.
- Optional capabilities and prototype-parity work are not silent critical-path items. A capability may be disabled/removed fail-closed, which files explicit deferred debt, continues the phase, and permits later reintroduction behind a named real consumer. Capability negotiation is optional-intersection wire: removing a capability on both sides degrades deterministically to the ordinary supported path.
- Required security fixes and corrections to the current supported path are explicit exceptions and may proceed outside the accepted phase scope.
- After two independent review cycles reach the same phase-blocking conclusion, choose FIX/REDESIGN, DISABLE/DEFER, or DECOMPOSE rather than opening further serialized blocked/split/ordering review rounds.
- Deferred debt records: capability/behavior deferred; current path reachability; consequence; mitigation (quarantine/removal); reconsideration prerequisite (a real consumer, plus the seam and the contract the reintroduction needs) and phase; and retained evidence references.
- No internal backward compatibility with prototype packages required.
- Do not preserve bad abstractions to minimize diff.
- Prefer small coherent A0 PRs. Architecture Guardian decomposes A0 after preparation is accepted.

## Current product priority — usable HTTP sharing with the released CLI (P0)

The first user should be able to share a running HTTP service between two clean macOS/Linux installations, verify the response, reconnect and stop sharing. Use the existing Journey A path from v0.13.0 (`8180899`); no Scope, separate authority, private swarm key or SDK required. This is a product checklist for the supported path, not a new architecture phase or a change to A1's exit criteria.

| Work | Evidence needed before calling it ready |
|---|---|
| P0.4 — Public bootstrap continuity | **Before 2027-02-23 00:00 UTC**, ship and verify updated clients with a new trusted root and signed bundle. Test the validity boundary, relay identity preservation and recovery. Restarting the relay alone cannot update clients. |
| P0.2 — Supported builds | Rebuild with a supported Go patch, review network dependencies separately, verify published artifacts and old/new peer interoperability. |
| P0.3 — Lifecycle | Repeated and interrupted integration runs leave no test daemons. Reconcile stale processes without replacing a live degraded run; characterize multiprocess SQLite startup ([#2](https://github.com/origama/tubo/issues/2)). |
| P0.6 — First use | Follow the [quickstart](../../README.md#minimal-use-case-exact-sharing) without a second start or a blocked terminal. Test with five first-time users; target first response in under two minutes after installation. Keep invites out of logs and add an input option that avoids command-line arguments. |
| P0.1 / P0.5 — Diagnostics | Distinguish listener readiness from successful traffic. Report direct, relayed or unknown from the actual stream, not the bootstrap address. Prove direct and relay-only paths separately and give actionable errors. |
| P0.7 / P0.8 — Reliability | Verify restart, two lease renewals on new requests, revocation and cleanup. Characterize an open stream at expiry separately; do not promise uninterrupted SSH, WebSocket or long inference sessions. Run a longer soak only with explicit operator approval. |

**P0 security hardening (v0.14.0):** offline bundle diagnostics, managed relay identity pinning, supported toolchain, dependency checks, installer verification, release attestations, private process fingerprints, exact invite input via stdin and denial tests through the receiving handler. The release includes a [replacement root and bundle](../runbooks/PUBLIC_BOOTSTRAP.md). [RC qualification](https://github.com/origama/tubo/pull/16#issuecomment-8262210015) does not establish fleet rollout, older database sanitization, five independent first-use trials, independent key recovery or a 24-hour soak on this tag. The v0.13.0 bundle stops qualifying for release on 2027-01-24 UTC; the replacement on 2027-05-29 UTC. P0.4 remains open until verification and rollout.

See [Journey A acceptance](../testing/ARCHITECTURE_ACCEPTANCE.md#journey-a--zero-config-exact-share-a0). Passing an automated test does not establish usability for a first-time user.

## A0 — Layered Architecture Foundation

**Goal:** Make composable authorized connectivity real before adding collaboration features.

**Architectural outcomes**

- Enforce L0–L5 dependency direction with real A0 boundaries.
- Establish pure L0 values/contracts with no I/O.
- Establish explicit `NodeRuntime -> PipeRuntime -> SessionRegistry -> Session` ownership; no globals.
- Define Carrier/Session seam and make L1 Reachability return carriers, not authorization decisions.
- Materialize Pipe Engine for `Ingress -> Pipe -> Target`, Pipe composition, loop/hop handling.
- Define consumer-side/neutral `OpenAuthorizer`-style contract: L2 enforces successful authorization before local target open; L3 implements lease decoding/crypto validation, issuer trust, revocation/epochs, policy, and refresh. L2 must not import concrete L3 authority/revocation implementations.
- Make remote open consume short-lived Access Lease independent of Scope topology.
- Deliver minimal real public foundation for Journey A: signed public bootstrap bundle contract, embedded/preinstalled verification, initial `relay.tubo.click` identity/addresses, version/validity/signature fail-closed semantics, and zero-config reachability resolution.
- Establish durable Service/Pipe definition distinct from PipeRuntime and transient Session; introduce consumer-defined persistence capabilities and remove broad concrete Store runtime coupling on paths moved into A0.
- Introduce L4 use cases so CLI becomes parsing/presentation adapter.
- Define initial lightweight dependency-edge harness only after edges exist.

**Functional proof:** Journey A, zero-config public exact share: clean A attaches HTTP and emits exact invite; clean B connects; traffic succeeds over verified signed-bundle-resolved `relay.tubo.click` reachability with direct path when available and relay fallback otherwise; no Scope, namespace, discovery, membership, user-configured authority, or final hardcoded/temporary provider path; receiver gets successful authorization result before local target open. Journey A requires no resume and no mid-session carrier/Pipe migration: direct-versus-relay is initial path selection only; the direct-when-available policy returns only with the L1 Reachability slice (deferred A0-enabling debt).

**A0 vertical critical path**

1. L0 domain boundary (done: #21/#22, `f2ce40a`).
2. Explicit runtime ownership `NodeRuntime -> PipeRuntime -> SessionRegistry -> Session` (done: #26/#27, `7b6c06f`).
3. Executed fail-closed session-resume quarantine (issue #39) — disables the defective prototype resume surface, removes a live attack surface, and unblocks the vertical path. The quarantine is wire-safe because capability negotiation is optional-intersection and because the post-quarantine binary simply does not advertise/offer/accept resume; mixed peers degrade to the ordinary authorized non-resume `/tubo/tunnel/2.0` tunnel.
4. Neutral Carrier seam minimal (rescoped #28; supersedes closed PR #29) — Session consumes a Carrier contract, not libp2p stream/host/*store.Store concrete types — exit criterion 4, basis for 6/7.
5. Reachability as L1 boundary returning carriers (no policy) + minimal signed public-bootstrap-bundle contract (version/validity/signature fail closed) — exit criteria 3, 6 (done: #44; see ARCHITECTURE_ACCEPTANCE.md evidence). Criterion 6 implemented; criterion 3 implemented with production trust material ratification (issue #45, Step 10A). Journey A production reachability proven end-to-end at step 10B.
6. Consumer-side/neutral open-authorization contract at the receiving boundary + Exact Pipe Authority invite redemption → short-lived exact-Pipe Access Lease; L2 imports no concrete L3 — exit criteria 1, 2. 6A: neutral receiving-boundary OpenAuthorizer seam done (#48). 6B: canonical Scope-independent exact-Pipe Access Lease + Exact Pipe Authority done (#49/#47). The receiving serve path injects the concrete `ExactOpenAuthorizer` (composition-root adapter in `internal/runtime`) behind the neutral openauth seam; the prototype Scope-token adapter is quarantined (`newScopeTokenOpenAuthorizer` panics). The concrete adapter validates 16 fail-closed cases (canonical AccessLease + possession proof), returns only generic "authorization denied", and the authorization timer still terminates Session+Carrier+target on lease expiry. The store adapter (`store.ExactAuthorityRevocationState`) provides revocation/epoch/redemption persistence without `*store.Store` in `internal/exactauthority`. Pipe Engine (step 7) may proceed.
7. Pipe Engine (`Ingress → Pipe → Target`) composition, Pipe-to-Pipe, loop/hop rules — exit criterion 7 (done: #57; see ARCHITECTURE_ACCEPTANCE.md evidence).
8. Durable Service/Pipe definition distinct from PipeRuntime/Session + narrow persistence ports + L4 use cases + thin CLI — exit criteria 8, 9, 10. 8A (usecase boundary + narrow ports + durable/runtime separation, issue #59) done via PR62 (`7722fa6`); 8B (thin CLI + Scope-less exact runtime path + local Journey A proof, issue #61) done via PR63 (`75f44051`).
9. Real `go list -deps` L0-L5 dependency-edge harness — exit criterion 11 (done: #64, this PR).
10. Journey A zero-config exact-share proof + acceptance-matrix reconciliation — exit criterion 12 + epic #18 DoD.
10b+. Durable accepted remote-Pipe binding (Journey A extension): one-time
     invite is bootstrap only; acceptance persists a durable recipient-bound
     binding; ongoing opens reacquire fresh short-lived AccessLeases via
     `/tubo/exact-renewal/1` post-acceptance renewal (no invite, no long-lived
     bearer grant). Revocation invalidates further issuance. Deferred to the
     future accept/get-pipes/attach UX redesign: final inventory, `attach
     <ingress> to <target>`, send/recv, and discovery changes.
     10A. Production trust material ratification (issue #45) — COMPLETE via PR #66, merge `6dd60e1c7113da726b6c39567b72da454a919e3a`: embedded signed bootstrap bundle for `relay.tubo.click` (PeerID `12D3KooWM2hGwzrJYGyjUwtzrzLZuPWAmjiG8JeNM5YYJNPeHLME`, multiaddrs `/dns4/relay.tubo.click/tcp/4001` + `/ip4/172.232.189.160/tcp/4001`), pinned `tubo-bootstrap-root-2026-01` root (SINGLE-USE: private key generated outside the repository, signed the bundle, permanently deleted — no re-signing under this root), bundle validity to 2027-02-23, 12 trust-material tests, `defaultBootstrap()` replaced with `bundle.ParseVerify(now)` path. No blank fallback/hardcoded provider remains.
     Relay upgrade prerequisite — COMPLETE via PR #67, merge `277e4366de4feb58e473308b0967d9bea9164dab`: relay `--swarm-key` now optional; deployed `relay.tubo.click` runs A0-compatible code with NO swarm PSK (public no-PSK relay) while preserving the same PeerID (key file preserved), so the existing signed bundle stays valid — no re-signing required.
     10B. Distributed Journey A proof — COMPLETE via PR #70, merge `c031185c1cd45bf4e58fdbad16f64df2fd76999b`: full clean distributed proof executed on exact merged main (machines A=oripi, B=macb, R=relay.tubo.click): real HTTP small/sequential/7 MiB hash-verified traffic through REAL relay traversal (path=relayed on both endpoints, byte symmetry, relay-side sockets), tampered-invite negative, zero-Scope/discovery/membership, Journey-D stable PipeID. Proof summary + evidence reference: `docs/testing/A0_STEP10B_EVIDENCE.md` (primary evidence root `/tmp/a0-10b-final/evidence`). Criteria 1-12 marked COMPLETE in `docs/testing/ARCHITECTURE_ACCEPTANCE.md` and `docs/testing/ACCEPTANCE_MATRIX.md`.

Resume/carrier-replacement correctness, epoch, and no-replay hardening are deferred post-A0 resilient-Session debt (#32, children #34-#37), not on the A0 path.

**Non-goals:** no mid-session resume or carrier/Pipe migration in Journey A; otherwise Scoped collaboration, catalog, A2A/MCP semantics, broad migration/compatibility layer, package-per-layer tree, advanced gossip, peer sync, discovery-key rotation, operator/private provider substitution, trust-root or bundle/key rotation lifecycle, full prototype feature parity.

**Dependencies:** approved HLD/architecture prep; embedded/preinstalled public trust material for minimal signed bundle. Public infrastructure remains reachability-only.

**Exit criteria**

1. No remote Pipe open path bypasses successful `OpenAuthorizer`-style result before local target open.
2. Exact Pipe Authority redemption and Scope-less share produce same lease contract consumed through L2 contract; L2 imports no concrete L3 authority/revocation implementation.
3. Minimal signed bundle verifies embedded/preinstalled trust, identity/address, version, validity, and signature fail closed; zero-config Journey A resolves initial `relay.tubo.click` reachability without final hardcoded/temporary-provider path.
4. Session code depends on Carrier contract, not concrete libp2p stream/host/store on A0 path.
5. Runtime registry/stream dispatch ownership is explicit and no mutable package-global dispatch state remains on A0 path.
6. Reachability can be tested as carrier provider without policy decision.
7. Pipe Engine composes local Service/Pipe targets and enforces loop/hop rules.
8. Durable Service/Pipe definition remains distinct from PipeRuntime and transient Session; A0 establishes persistence/ownership basis for later persistent-connectivity recovery.
9. CLI invokes use cases, not storage/runtime/control-plane choreography.
10. Persistence consumers use narrow ports where moved; persistence failure fails closed.
11. `go list -deps`-based architecture harness proves documented edges.
12. Unit/component, in-process, local CLI, and distributed proof cover Journey A; architecture review confirms no shortcut.

## A1 — Scoped Collaboration

**Goal:** Add Scope coordination/security without redesigning A0 connectivity.

**Architectural outcomes:** Scope Authority, membership/policy, scoped publishing/discovery, lease issuance, refresh, revocation, recovery. Reuse A0 Carrier, Session, Pipe Engine, and exact lease contract.

**Functional proof:** Journey B: members join, publish/discover, receive Scope Authority exact-Pipe lease, connect using public reachability-only infrastructure.

**Non-goals:** private-provider replacement, catalog metadata, A2A integration, Session redesign for Scope.

**Dependencies:** A0 exit criteria; threat analysis for membership/revocation/discovery.

**Exit criteria:** Scope is optional to connectivity; scoped discovery returns validated PipeRecord only; revocation/refresh freshness guarantees documented and tested; L1/L2 changes independently justified.

## Future integration — embed Tubo in Go clients (deferred)

**First consumer:** an existing Go client should accept an exact invite once, then open an authorized connection to that Pipe inside its own process. No installed `tubo` binary, subprocess, daemon or application-side TCP proxy should be required. This is a future API, not available in v0.13.0 and not a prerequisite for P0 or A1.

- **E0 — Instance lifecycle.** Reuse L4 use cases with explicit per-instance storage, identity, logging and cancellation. The host application owns signals. Closing one instance must release its hosts, Sessions and storage without affecting a second instance.
- **E1 — Client first.** A small public Go package outside `internal/` should expose durable acceptance and context-aware dialing as `net.Conn`, usable with `http.Transport.DialContext` for a specific destination. Never silently fall back to ordinary network dialing. Reuse the CLI's binding, renewal and receiving-boundary Access Lease checks; no separate security or wire protocol.
- **E2 — Later consumers.** Consider embedded publishing and `net.Listener` only after a real server integration needs them. Keep libp2p, SQLite and internal runtime types private.

**First proof:** a separate Go module talks to a CLI publisher, reopens after lease expiry and client restart without the invite, and is denied after revocation. Test two independent clients in one process and deterministic shutdown. Revisit scheduling after the CLI product milestone; do not move A1–A4 gates for this track.

## A2 — Private Infrastructure

**Goal:** Make public/private/bootstrap/relay providers replaceable.

**Architectural outcomes:** generalize A0 signed public foundation with operator/private provider adapters, public/private/hybrid composition, richer provider substitution, private bootstrap, trust-root and bundle/key-rotation lifecycle, and justified provider policy behind L1.

**Functional proof:** Journey C: scoped collaboration works over operator-controlled relay/bootstrap; above L1 unchanged in substance.

**Non-goals:** Scope/policy rewrite, catalog, A2A, arbitrary infrastructure plugin framework.

**Dependencies:** A0 minimal signed public-bundle proof, A1 scoped proof, bootstrap trust threat analysis.

**Exit criteria:** provider substitution/private bootstrap/hybrid composition verified; public infrastructure remains reachability-only; A2 rotation lifecycle and richer provider policy have explicit trust decisions; upper layers remain unchanged in substance.

## A3 — Resource and Capability Catalog

**Goal:** Add discoverable higher-level descriptors and catalog/search.

**Architectural outcomes:** Descriptor model and catalog capability above PipeRecord. Application metadata remains outside network PipeRecord.

**Functional proof:** discover capability descriptor, obtain Pipe reference, resolve, lease, Session.

**Non-goals:** A2A protocol integration, changing Session/transport semantics, generic metadata framework.

**Dependencies:** A0/A1 stable Pipe/discovery/authorization.

**Exit criteria:** descriptor validation/discovery has privacy and authority rules; PipeRecord remains bounded connectivity metadata; search path completes without L2 change.

## A4 — A2A and Agent Discovery

**Goal:** Build AgentDescriptor, capability/skill discovery, A2A integration above stable primitives.

**Architectural outcomes:** A2A/MCP live as L5 product/application capability consumers, not Service kinds.

**Functional proof:** Journey E: search AgentDescriptor/capability, resolve Pipe, obtain lease, Session, A2A use.

**Non-goals:** Session, Carrier, reachability, or authorization model rewrite for A2A.

**Dependencies:** A3 catalog/descriptors, A0–A2 connectivity/security foundation.

**Exit criteria:** A2A serves as architecture fitness test: no transport semantic change; descriptor-to-Pipe-to-lease flow tested end-to-end; capability metadata remains separate from PipeRecord.
