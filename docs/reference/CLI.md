# CLI contract

Normative human CLI contract for Tubo. The command surface, parsing rules,
help text, output discipline, and JSON shapes described here are the current
post-A0 behavior and the compatibility target for scripts and future
releases. The CLI is a thin L5 parsing/presentation adapter over L4 use
cases; it owns no connectivity, authorization, or runtime semantics.

## Mental model

Tubo's CLI is organized into three command families plus infrastructure:

**Workflows** — ergonomic presets, not resource kinds:

| Command | Purpose |
| --- | --- |
| `tubo attach <target> --name <name>` | create/reuse a Service and its Pipe for a local endpoint, then run it |
| `tubo accept (--token-stdin\|--token <invite>)` | redeem a one-time invite once and persist the durable remote-Pipe binding (no Pipe/ingress created) |
| `tubo connect (--token-stdin\|--token <invite>\|--remote <pipe-id>) --local <host:port>` | accept a token (bootstrap) or reuse an accepted binding (renewal), then run a local ingress Pipe |
| `tubo share <pipe-ref>` | mint a one-time invite for an owned, running Pipe |

**Generic resource operations** — apply to resource refs consistently:

| Command | Purpose |
| --- | --- |
| `tubo get <collection>` | compact inventory tables (`pipes`, `services`, `scopes`, `peers`, `overlays`) |
| `tubo inspect <resource>` | labeled detail for one resource |
| `tubo start <pipe-ref>` | start a Pipe runtime (foreground, or `-d` detached; `--json` requires `-d`) |
| `tubo stop <ref>` | stop a running runtime |
| `tubo restart <pipe-ref>` | restart a Pipe runtime detached |
| `tubo rm <ref>` | remove a Service or Pipe (with `--force` for a running Pipe) |
| `tubo rm --stale` | clean stopped or stale unsupervised run records, not definitions; do not combine with a ref or `--force` |
| `tubo logs <ref>` | show runtime logs (`--tail N`, 0–10000; `-f`/`--follow` and `--json` are mutually exclusive) |
| `tubo ps` | compact lifecycle/runtime overview |
| `tubo top` | live runtime and network metrics (`--once`, `--interval`) |
| `tubo watch pipes` | stream verified Pipe projection events |
| `tubo doctor [--bootstrap-only]` | local health checks; `--bootstrap-only` verifies the embedded bundle offline, without opening or migrating local state |

**Resource-specific administration** — subcommand trees:

| Command | Purpose |
| --- | --- |
| `tubo service create <name> --target <url>` | define a local Service |
| `tubo pipe create <name> --ingress tubo --scope <cluster/namespace> --target <ref>` | define a scoped publication |
| `tubo pipe create <name> --ingress local://host:port --target pipe/<id>` | define a local ingress; not a Service passthrough or a way to obtain access |
| `tubo scope create\|invite\|join\|use ...` | Scope administration |
| `tubo peers alias <peer-id> --name <label> [--note <text>]` | label a peer |
| `tubo config validate\|print` | configuration checks |
| `tubo supervise install\|status\|uninstall <ref>` | launchd supervision (macOS only); authority install requires `--scope cluster/namespace`, Pipe install rejects it |

**Infrastructure** — deliberately distinct verbs, not resource operations:

| Command | Purpose |
| --- | --- |
| `tubo join overlay --relay <multiaddr> --swarm-key <file>` | configure overlay reachability |
| `tubo relay --listen <addr> --public-addr <addr> [--expect-peer-id <id>] [--swarm-key <file>]` | run a relay in the foreground; pin the canonical PeerID on managed relays to require an existing matching key before listening, never auto-provision a replacement |
| `tubo authority start <cluster> --scope <scope>` | run a Scope authority in the foreground |
| `tubo revoke invite --token-stdin` | revoke an exact invite using the full token from stdin, before or after redemption; no fallback to a scoped JTI |
| `tubo revoke <type> <id>` | revoke invites, Pipe access or scoped publish grants. `revoke invite` accepts a JTI or the full exact invite token and resolves the invite family deterministically: an invite redeemed through the exact path revokes as `exact.invite` under its exact Pipe ID (obsolete exact invites included), and a full token argument revokes the still-UNREDEEMED exact invite by its decoded JTI and Pipe audience; any other invite revokes as the legacy scoped `share.invite` in the current Scope. `pipe-access` revocation advances the exact epoch: a fresh share+accept at the new epoch re-authorizes |
| `tubo keygen swarm --out <file>` | create a private swarm key in a new file; never overwrite or follow an existing output symlink |
| `tubo version` | version information |

### Endpoint input and private infrastructure (development build)

- `attach` and `service create` accept `http://host:port`, `https://host:port`, `tcp://host:port` or `unix:///absolute/path`. Specify a nonzero port even for HTTP(S). A byte tunnel shares the whole endpoint: URL credentials, non-root paths, queries and fragments are rejected. These checks apply to new inputs, not old definitions.
- `connect --local` and `pipe create --ingress local://…` require a host and port. Zero selects an ephemeral port. Prefer `127.0.0.1:0`; wildcard addresses expose the listener beyond loopback. Validation is syntactic, not a DNS lookup or bind test. An occupied listener can still fail after acceptance; free the port and start the saved Pipe, not another redemption.
- `join overlay` validates the relay address, key format, private permissions and reachability mode before replacing the overlay. `config validate` is offline, not proof of relay availability. No overlay is required for public exact sharing. `scope use` requires overlay configuration. `scope join --token-stdin` reads one private membership invite with the same framing as `accept`; `--token` remains visible in argv. A join cannot replace an owned Scope, an existing issuer or a namespace secret. Only trust invites received through an authenticated channel.
- `relay --listen` binds the specified transport, without an additional wildcard QUIC listener. `--public-addr` is the advertised host and transport with a nonzero port (no wildcard, circuit or `/p2p` suffix). Syntax checks cannot prove reachability. Omit `--swarm-key` for a public relay; an explicitly empty key path fails. For an overlay, `--force-reachability private` (default) requests private reachability, while `public` leaves detection to libp2p; neither forces a particular session path or removes the swarm key.
- `relay` and `authority start` are foreground commands. They do not implement JSON snapshots: use `inspect relay/default --json` or `inspect authority/<cluster> --json` from a second terminal. Previously ignored `--json` is now rejected instead of silently blocking.
- `revoke pipe-access` and `revoke pipe-publish` require the local publishing Pipe's ref or ID. `pipe-access` fences exact access under the Pipe ID, even on a scoped publication. `pipe-publish` fences a stale publish grant at restart, requires a co-located Scope authority and does not take a running publisher offline. Remote publisher revocation returns `unsupported`. `revoke session` returns `unsupported`: a persisted row cannot terminate an already established stream. To remove exact access, revoke Pipe access on the publisher; to also end live streams, stop that Pipe. This affects **all** its recipients.

## Command grammar

* **Resource refs** are `<kind>/<name>`: `pipe/origin`, `service/echo`,
  `scope/<cluster>/<namespace>`, `overlay/default`, `session/<id>`,
  `peer/<peer-id>`, `relay/default`, `authority/<cluster>`.
* **Command paths are contiguous and flags come after the leaf.** The
  command/subcommand path must be a contiguous prefix of the invocation;
  command-local flags may only follow the resolved leaf:

  ```
  tubo get pipes --wide --json      # ok
  tubo get --wide pipes             # fails: flag before subcommand
  tubo scope --json create solar/default   # fails: flag before subcommand
  ```

  Misplaced flags fail clearly (`get: flag --wide before subcommand; see
  'get --help'`) instead of being silently dropped. Global flags
  (`-q`, `-v`, `--log-level`) are exception: they are stripped before
  resolution and may appear anywhere.
* **Flag syntax is explicit for long and short forms.**

  ```text
  --long          long boolean flag
  --long=value    value flag (or --bool=true/false)
  -x              single-letter short alias, only when declared as short
  ```

  A single-dash token with more than one character (`-json`, `-name foo`,
  `-scope x`) is never a long flag and is rejected. Short aliases exist
  only where declared: `-d` = `--detach`, `-f` = `--follow`, plus `-q`,
  `-v`, `-h`. Accidental long forms of shorts (`--d`, `--f`) are rejected.
* **Unknown flags fail.** A typo is never silently ignored:
  `tubo get pipes --scpoe solar/default` fails with
  `invalid_input: get pipes: unknown flag --scpoe; see 'get pipes --help'`.
* **Required flags fail clearly**: `invalid_input: connect: --local is
  required; see 'connect --help'`. An empty `--name=` fails the same way.
* **A value flag followed by another flag fails as “requires a value”**
  instead of consuming the flag: `--name --json` is rejected, never
  interpreted as the name `--json`.
* **Extra or missing positionals fail clearly** with the offending argument.
* **Duplicate flags are rejected** for both value and boolean flags
  (`--json --json`, `-d -d`, `-d --detach` all fail). Verbosity is additive.
  Explicit empty option values are rejected except `--note=` to clear a peer note.
* **Obsolete flags fail with a replacement hint**: `--live` is rejected with
  `invalid_input: --live is obsolete; use --refresh`.
* **Global flags** (`-q`/`--quiet`, `-v/-vv/-vvv`, `--log-level <level>`)
  are accepted anywhere in the argument list.
* Errors identify the command: `tubo: invalid_input: attach: unknown flag
  --detail; see 'attach --help'`.

## Contextual help

Help is available at every level of the command tree and requires no
initialized Store, config, or network access:

```bash
tubo --help
tubo attach --help
tubo get --help
tubo get pipes --help
tubo scope --help
tubo scope invite --help
tubo supervise install --help
tubo help <command> [<subcommand>]   # same output
```

Help is generated from the same declarative command specification that drives
parsing and validation, so described flags, requiredness and the real surface
cannot drift apart. The top-level help lists the full public command surface;
hidden internal commands (e.g. `_run-pipe`, used by detached children) are
not advertised.

## stdout / stderr discipline

```text
stdout = primary command result (machine-friendly)
stderr = progress, warnings, hints, diagnostics
```

* Mutations print their result to stdout: which resource was affected and
  what happened (`created` / `reused` / `removed`), plus readiness when it is
  actually known (detached starts).
* Progress (`starting pipe/origin...`), warnings (refresh failures), and next
  actions (`share it: tubo share pipe/origin`) go to stderr.
* `--json` prints **exactly one parseable JSON value** to stdout; stderr stays
  clean for normal listing commands.
* `watch pipes --json` is the explicit exception: it emits NDJSON (one JSON object
  per event).
* Detached child output is redirected to per-resource log files and never
  leaks into structured stdout.

### Happy path

Both `attach` and `connect` start their Pipe. Use `-d` to continue in the same terminal. A separate `start` is only needed to run an existing stopped definition. Check the service on the owner first: a Pipe shares the endpoint, not a particular HTTP route.

Publisher:

```console
$ tubo attach http://127.0.0.1:8080 --name origin -d
service/origin created
pipe/origin created
pipe/origin ready (pid 5021)
$ INVITE="$(tubo share pipe/origin)"
```

`share` keeps the raw invite as the **only** stdout line so command
substitution works unchanged; expiry, one-time semantics and the recipient
command are printed to stderr:

```console
$ tubo share pipe/origin
eyJ2ZXJzaW9uIjoxLCJ0eXBlIjoicGlwZS5vcGVuLmludml0ZSI...
```

Send the invite over a private channel. Before redemption, revoke an exact invite on the owner's installation with its **full token**, not just its JTI. Tubo verifies its signature and owner binding before recording the revocation. Expired signed invites can still identify a revocation target, never authorize redemption. Only explicit `jti_` identifiers use the stored redemption lookup. Prefer `--token-stdin` for exact `accept`, `connect`, and `revoke invite`. Use a pipe or redirected file containing one base64url invite (max 48 KiB, optional final LF or CRLF) followed by EOF. Empty input, extra lines, terminal input and conflicting sources are rejected. No invite is passed to the detached child in its arguments. Do not export tokens or enable shell tracing. Legacy `--token` and positional revoke tokens remain visible in process arguments. These stdin forms are not in v0.13.0.

Recipient (two-step durable model):

```console
$ ( read -rs -p 'Invite: ' invite && printf '%s\n' "$invite" ) | tubo accept --token-stdin
pip_3bgpjcjak67vx5xj3zw4wftpwztqdnn7
$ tubo connect --remote pip_3bgpjcjak67vx5xj3zw4wftpwztqdnn7 --local 127.0.0.1:51234 --name west -d
pipe/west ready (pid 7244)
local listen: 127.0.0.1:51234
```

`accept` redeems the one-time invite exactly once, persists the durable
remote-Pipe binding (`AcceptedBinding != AccessLease`, `AcceptedBinding !=
local Pipe`, `AcceptedBinding != invite`), caches the initial short-lived
Access Lease, and creates no local Pipe, no ingress, and no runtime. After
acceptance the invite is never needed again: `connect --remote <pipe-id>`
reacquires a fresh short-lived Access Lease through the durable binding
(post-acceptance renewal), including after lease expiry, after local
restart, and after the owner runtime restarts. The original `connect
--token <invite>` form remains supported as one-shot bootstrap + local Pipe
creation and exercises the same accepted-binding foundation.

On the recipient, `ready` reports local listener readiness; verify traffic with an application request. New connections may reuse a valid lease or renew it automatically. An already-open Session ends at its lease's expiry (at most 10 minutes from issuance); this is not continuous renewal of a live stream. `stop` does not revoke the accepted relationship. `tubo stop pipe/west` reports `stopping`, not completion. Wait for exit before `tubo start pipe/west -d`, or use `tubo restart pipe/west` to stop, wait and start without another invite.

`connect` accepts an optional friendly `--name`; without it the local Pipe
uses the canonical deterministic name derived from the remote Pipe ID
(`connect-<pipe_id>`, bounded to 63 chars), so lifecycle commands stay stable
across reconnects. `attach` and `pipe create` reserve the `connect-pip_`
prefix so a publisher cannot inherit a recipient identity. This does not
restrict the automatic name assigned by `connect`.
The recipient identity key (and therefore the derived
local Pipe ID) is canonical per remote Pipe ID, never per name. Reconnects
to the same remote therefore resolve one durable local Pipe definition, and
an existing definition is reusable only when every relevant durable semantic
matches the request. Definition conflicts are checked before redemption (#76),
so that conflict does not consume the invite. Relay setup and recipient key
provisioning can already have happened. Later startup failures, including
an occupied port, can happen **after** successful acceptance.

* same name, same remote, same local listener — compatible reuse;
* reconnect without `--name` on the same local listener — the existing
  connection's ref is returned (no duplicate identity, no rename);
* reconnect with a **different local listener** — `conflict` naming the
  effective persisted listener and the requested one, e.g.
  `conflict: pipe/west already connects this remote pipe on
  127.0.0.1:9004; reuse that listener or remove the pipe before
  reconnecting on 127.0.0.1:9005`;
* explicit different name for an already-connected remote — `conflict`
  naming the ref that already owns the connection, suggesting reuse or
  remove-before-renaming;
* same name, different remote — `conflict` (different target);
* an existing non-local-ingress or differently-owned Pipe under the
  requested ref — `conflict` (incompatible shape/identity).

`connect` does not implicitly rename or rebind an existing definition. To
change the name or listener, stop and remove the recipient Pipe, then use
`connect --remote <pipe-id>` with the new options in the same `TUBO_HOME`.
Removal preserves the accepted identity; it does not revoke access. A key
already deleted by an earlier build cannot be recovered by upgrading.
For a fixed port, connect output
(human `local listen` and JSON `local`) reports the effective persisted listener.
Use `--local 127.0.0.1:0 -d` to have the OS pick a free loopback port. Detached
connect then prints the bound address, not `:0`. The definition still contains
`:0` (also in `inspect --json` → `ingress.listen`), so a restart may use a
different port. Check `tubo inspect pipe/west` → `Listen` (`listen` in JSON)
or `tubo ps` → `ADDRESS` before making a request. Foreground output
precedes binding and reports only the definition.

## Resource lifecycle vs operation result

Two distinct concepts are never conflated:

**Operation result** — what the command just did:

* `created`, `reused`, `removed`, `joined`, `configured`, `saved`,
  `current`, `stopping`, `ready` (a detached start that reached readiness).

**Runtime lifecycle** — the durable resource's state:

* Service: always `defined` (a Service has no runtime).
* Pipe: `defined` (never started), `starting`, `ready`, `degraded`,
  `stopped`, `stale` (the process is gone, its fingerprint differs, or a
  legacy PID-less startup reservation timed out), `unknown` (status or identity
  could not be verified).

**Remote availability** — verified network records:

* `available` for remote Pipe records projected by discovery.

Mapping: `attach` prints result semantics (`service/origin created`,
`pipe/origin reused`); `get pipes` and `inspect pipe/<name>` print runtime
status (`defined`, `ready`, `available`). `ps` and `top` print run records
only — never-started definitions have no run. Retained stopped records can
still appear. An unreadable process identity is not proof of exit. Lifecycle
commands preserve an unverified run rather than replacing or signaling it;
check local process permissions and, on Linux, `/proc` availability. A live
`degraded` process still owns its run: another start refuses to replace it. Check
`tubo logs pipe/<name>` before deciding whether to restart.

Use the exact `pipe/<name>` ref for `start`, not a Pipe ID. During `starting`, the PID can still be the launcher. A conflicting start or stop does not replace or signal that owner. After a crash, retry `start` to reclaim a verified stale run. If a detached child exits before readiness (for example, a listener port is occupied), the command fails without waiting out the readiness timeout. Check the Pipe log, free the port and start the saved definition; do not replay a redeemed invite.

## View commands

### `get` — compact inventory

| Command | Columns |
| --- | --- |
| `tubo get pipes` | NAME, ID (truncated), STATUS, SOURCE, PATH, ACCESS, SCOPE |
| `tubo get pipes --wide` | adds INGRESS, TARGET, SESSIONS, FRESHNESS, RECORD AGE, PATH SOURCE, full ID |
| `tubo get services` | NAME, KIND, TARGET |
| `tubo get scopes` | SCOPE, ROLE (authority/member/...), CURRENT |
| `tubo get peers` | PEER ID, ALIAS, SOURCE, CONNECTED, OBSERVED BY, ADDRESSES, LAST SEEN |
| `tubo get overlays` | REF, RELAY, REACHABILITY, CURRENT SCOPE |

`get pipes` is cache-first (see Discovery below) and shows local definitions
plus verified network records. Empty inventories print a short hint teaching
the next action (`No services. Define one with: tubo service create
<name> --target <url>`) instead of a bare header. `--json` prints a
structured projection for every collection (`{"items": [...]}`; `get pipes`
adds a typed `{"scopes": [...]}` refresh-status array).

### `inspect` — labeled detail

`inspect` is the detailed view of exactly one resource. The human form is
labeled plain text, not a collapsed JSON line:

```console
$ tubo inspect pipe/origin
Pipe:
Ref       pipe/origin
ID        pip_3bgpjcjak67vx5xj3zw4wftpwztqdnn7
Status    ready
Ingress   tubo
Listen    -
Target    service/origin
Scope     -
Access    invite-only
Path      relayed (last session)
Sessions  2 this run, 2 in recent history
Record    -
```

Resources: `pipe/<name>`, `service/<name>`, `scope/<cluster>/<namespace>`,
`overlay/default`, `session/<id>`, `peer/<peer-id>`, `relay/default`,
`authority/<cluster>`. A remote record is shown as `Status available` with
peer, scope, advertised path, and record age/freshness. `--json` emits the
full structured view (logical path, authorization path, transport summary,
sessions) without changing what human users see.

### `ps` vs `top`

* **`ps`** — compact lifecycle overview: REF, KIND, STATUS, PID, SOURCE,
  SESS, LAST PATH, ADDRESS. It shows run state, not an application health probe.
* **`top`** — live runtime/network metrics: adds APP RX/TX, NET RX/TX,
  RX/s, TX/s, PEERS, CONNS, refreshed every second (`--interval 1s`,
  `--once` for a single snapshot). `--json` also exits after one snapshot with `observed_at` plus items.

For local Pipes in `ps`, `top`, `get pipes` and `inspect`, path means the
most recently opened Session recorded for this run, **not** an active stream
or a prediction. `direct` and `relayed` come from the connection carrying
that stream. A bootstrap relay, reservation, or advertised address is not
proof of traversal. Before the first Session or after restart the path is
`unknown` (`path_source: none`); an unclassifiable Session is also `unknown`
but has `path_source: last_session`. `inspect` exposes this pair as
`transport_summary.current` and `.source`, plus `last_session_at` when known.
Network-only records report advertised candidates (`source: advertised`).

`SESS`, `APP RX/TX`, `recent_sessions` and `session_counts` cover up to 100
recent records since this run started, not active clients or lifetime totals.
Application counters are finalized on Session close. The `inspect` JSON
`sessions` list retains recent history across restarts. `NET`, `PEERS` and
`CONNS` include libp2p control traffic and relay connections. Without a
current-run sample no older than three seconds, `top` shows dashes and
JSON omits `network_sample_at`; ignore the numeric network fields then.
Neither a connected peer nor an open Session proves an HTTP response.

## Workflow and administration semantics

* `attach` – create-if-missing, reuse-if-compatible, fail-if-conflicting.
  Detached (`-d`) reports real readiness before returning; foreground runs
  until Ctrl-C.
* `share` – succeeds only for a current, ready, live owned Pipe runtime; it
  derives one canonical exact-redemption circuit locator and confirms it
  matches runtime state. Missing/stopped/stale/mismatched state fails as
  `runtime_unavailable` before any invite output. Invites target the exact
  `pipe_id`, are one-time (one successful redemption; idempotent only for
  the same client key/JTI retry), and expire after 10 minutes.
* `accept` – validates and redeems the one-time invite (bounded, fail
  closed), provisions the canonical recipient identity key, persists the
  durable remote-Pipe binding and caches the initial short-lived Access
  Lease. It never creates a local Pipe, ingress, or runtime. A different
  recipient can never consume an already-accepted invite; same-recipient
  retry is deterministic.
* `connect` – with `--token-stdin` or `--token` it composes `accept` (durable binding) with the
  legacy local-ingress Pipe creation; with `--remote <pipe-id>` it reuses the
  accepted binding and reacquires verified access material (cached lease or
  post-acceptance renewal), still requiring no invite. Once the local Pipe
  exists, its detached runtime keeps reacquiring short-lived leases from the
  binding after expiry or restart. See “connect identity” below for reuse
  and rename rules.
* `service create` / `pipe create` – durable definitions; the Pipe needs
  `start` (or `attach`/`connect -d`) to run. Recreating identical definitions
  reports `reused`; conflicts fail. A definition is not a connectivity test.
  `--scope`, `--visibility` and `--access` apply only to `tubo` ingress.
  Neither a discovered Pipe nor an access policy supplies a lease. For P0
  use `attach`, `share` and `connect` for an authorized HTTP path.
* `authority start` – foreground only; detached authority launch on macOS uses
  supervision (`tubo supervise install authority/<cluster> --scope <cluster/namespace>`).
  One authority runtime serves one namespace. Use the same Scope for `scope invite`:
  the ready address is looked up by cluster, so minting an invite alone does not
  prove the authority is serving the requested namespace.
  `-d` is rejected with that hint.
* `supervise install` (macOS) writes a user-owned launchd plist under
  `~/Library/LaunchAgents`, bootstraps the exact label, waits for a
  `source=launchd` ready run, and registers it transactionally. A live degraded
  runtime does not satisfy readiness; `supervise status` reports `degraded`.
  If readiness fails and launchd refuses to unload a registered job, the
  registry and plist remain available for a later `supervise uninstall`.
  Real reboot/relogin behavior has not been qualified. `uninstall`
  boots out the exact label, waits for the recorded process identity to exit,
  then removes registry and plist. `stop`, `restart` and `rm` reject a
  supervised resource; uninstall/disable supervision first.

## Status, errors, and hints

`doctor` checks the signed bootstrap when no overlay is configured. `doctor --bootstrap-only --json` explicitly checks the embedded public trust material regardless of local configuration. It performs no network or target probes. `checks[0].expires_at` is a UTC RFC3339 timestamp only when verification succeeds. A valid bundle with 60 days or less left reports `warning` with the deadline. Invalid, expired and not-yet-valid bundles report `warning` without `expires_at`. As with other doctor checks, inspect the result rather than the command exit code. Do not disable time or signature checks to restore connectivity.

The separate [bootstrap integration test executable](../testing/BOOTSTRAP_ROTATION.md#cli-integration) uses the same command against authenticated local update metadata. It reports the earlier of metadata and bundle expiry, with a refresh warning at 24 hours or less. `cmd/tubo` still checks embedded trust only; no CLI flag selects an alternate root or endpoint.

Errors carry stable classes, lower layers first:

```text
invalid_input          unknown command/flag/argument or malformed value
not_found              resource does not exist
conflict               already exists / already running / ambiguous match
authorization_denied   invalid, expired, tampered or mis-bound credential
authority_unreachable  scope authority not ready
discovery_unreachable  discovery refresh failed (verified cache still shown)
pipe_unreachable       carrier acquisition failed
runtime_unavailable    required runtime state missing or mismatched
persistence_failed     storage write failed
readiness_failed       detached start did not become ready
```

Where a deterministic next action exists, the top-level error presentation
adds a concise `Try:` hint on stderr:

```console
$ tubo stop pipe/nope
tubo: not_found: pipe/nope is not running

Try:
  start it first: tubo start pipe/nope
```

Hints never echo credentials, tokens, key paths or private addresses.

## Discovery and caches (`get pipes`, `watch pipes`)

`get pipes` is cache-first. A scope cache is `fresh` only after a complete
pinned-authority snapshot success strictly less than five minutes old. The
default listing opens no discovery socket for fresh scopes; stale or missing
selected memberships receive one bounded synchronous refresh before verified
cached/local projection. `--refresh` refreshes every selected membership and
bypasses the freshness window and persisted retry cooldown, without bypassing
request bounds or verification. `--cached-only` never refreshes or opens
discovery sockets. The flags are mutually exclusive.

* Rows: local definitions (`source=local`), verified network records
  (`source=network`, `status=available`), and merged rows (`local+network`).
  Unscoped local pipes are local-only and remain visible under any `--scope`
  filter.
* `--scope cluster/namespace` filters both network rows and scoped local
  definitions to that scope.
* JSON stdout is one object: `items` plus typed `scopes` entries with
  `scope`, `cache_state` (`fresh`/`stale`/`missing`), optional
  `source`/`last_success`, `refresh_attempted`, and optional
  `refresh_error.class`. Refresh warnings go only to stderr; verified
  unexpired cache stays visible.

`watch pipes` polls only the locally persisted, verified pipe projection; it
never opens a discovery socket and never treats a remote event as trusted
input. Events: `added`, `updated`, `expired`, `removed`, `degraded`,
`recovered`. Human stdout has one stable key/value line per event; `--json`
writes NDJSON with `event_type`, `scope`, `pipe_id`, `name`, `observed_at`,
and `item`/`previous`/`changed` per event type. Default interval 2s, minimum
500ms.

## Peers and configuration

`get peers` returns the union of local aliases and peers currently observed
by live local libp2p runtimes; `SOURCE` is `alias`, `observed`, or
`alias+observed`; `OBSERVED BY` names the local primary runs. This is a local
network view, not a synchronized roster. Peer aliases are operator-only
metadata, never authorization input.

`config validate` and `config print` present the static overlay
configuration. `config print` masks the key path (`<configured>`), not the
configured relay addresses. Both JSON and YAML can contain private network
addresses. Review output before sharing it.
`get scopes --json` and `inspect scope/<scope> --json` expose a `sync`
projection (owner_ref, lease_expires_at, last_success, next_retry,
error_class) but never fencing tokens, process identity, membership material,
or service targets.

## JSON reference

Mutation outputs:

```json
{"ref":"pipe/lmstudio-team","id":"pip_...","status":"created"}
{"service_ref":"service/origin","service_status":"created","pipe_ref":"pipe/origin","pipe_id":"pip_...","pipe_status":"created"}
{"ref":"pipe/origin","id":"pip_...","local":"127.0.0.1:51234","target_id":"pip_...","status":"ready","pid":7244}
```

`share --json`:

```json
{"pipe_id":"pip_...","invite":"eyJ2ZXJzaW9uIjox...","expires_at":"2026-08-28T16:41:46.379485Z"}
```

`accept --json`:

```json
{"remote_pipe_id":"pip_...","recipient_public":"...","lease_expires_at":"2026-08-28T16:41:46.379485Z"}
```

`attach -d --json` adds `"status":"ready"` and `"pid"` only when readiness is
known; the non-detached JSON form carries no fabricated state.

## Canonical commands and retained aliases

The following historical spellings were resolved deliberately:

| Resolved | Final form | Reason |
| --- | --- | --- |
| `describe` | `inspect` | one command for detailed views |
| `get processes` / `get runs` | `ps` | one runtime overview |
| `connect <pipe-name>` (legacy scope direct connect) | `connect (--token <invite>\|--remote <pipe-id>) --local <host:port>` | the A0 CLI connects through exact redemption/accepted-binding renewal only; the legacy scope-based direct connect was never rewired through L4 and is not part of the surface |
| `join overlay` (reachability) vs `scope join` (membership) | both retained | distinct concepts, distinct verbs |
| `authority start` vs generic `start` | both retained | infrastructure verb; generic `start` stays Pipe-scoped |
| `inspect peer/<id>` vs `peers alias` vs `get peers` | all three | inspect = one alias; peers alias = mutation; get peers = inventory |
| `--live` | `--refresh` | obsolete; rejected with hint |

Retained aliases with real UX value: `-f` for `--follow` on `logs`
(tail-style muscle memory), `-d` for detach across `attach`, `connect`,
`start`, `-q`/`-v` for global verbosity. Everything else is canonical only.

## Global flags

| Flag | Effect |
| --- | --- |
| `-q`, `--quiet` | suppress stderr progress/hints |
| `-v`, `-vv`, `-vvv` | increase verbosity (debug lines on stderr) |
| `--log-level error\|warn\|info\|debug\|trace` | set embedded runtime log level |
| `-h`, `--help` | contextual help at any command level |