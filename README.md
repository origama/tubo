# Tubo

Tubo is a secure peer-to-peer connectivity and collaboration platform.

```text
local service -> tubo attach -> tubo share -> exact invite -> clean Tubo installation
              -> short-lived Access Lease -> authorized encrypted connectivity
```

Tubo grows from exact sharing into scoped collaboration, private/hybrid infrastructure, persistent service connectivity, signed Pipe discovery, gateways, catalogs, MCP, A2A, agent discovery, and capability search. It is not primarily a VPN, reverse proxy, service mesh, or centralized tunnel broker.

[Try sharing an HTTP service](#minimal-use-case-exact-sharing) · [Download Tubo for macOS or Linux](https://github.com/origama/tubo/releases/latest)

## Model

- **Service:** local HTTP, TCP, or Unix endpoint. Never automatically discoverable.
- **Pipe:** stable directed resource, `Ingress -> Pipe -> Target`; target is Service or Pipe.
- **Session:** live traversal with byte-flow and continuity semantics.
- **Invite:** exact bootstrap/redemption credential.
- **Access Lease:** short-lived cryptographic authorization checked on every remote Pipe open.
- **Scope:** optional collaboration/security domain, not prerequisite for connectivity.
- **Descriptor:** higher-level metadata, such as AgentDescriptor, referencing a Pipe.

Every remote Pipe open requires verified short-lived Access Lease. Pipe ID, route, record, invite, or membership alone never authorize. Public bootstrap/relay provides reachability, never ambient authorization.

## Development status

Pre-A0 implementation is permanently preserved as **prototype reference baseline**: [`prototype-v2-final`](docs/implementation/PROTOTYPE_BASELINE.md), commit `637c3859051103c844a042dac04c40b7ce0627e1`. Code, tests, and docs at tag preserve prototype behavior, security learning, and failure modes. Main progressively diverges during A0 and later phases; prototype internals are not target architecture or compatibility constraint.

**A0 — Layered Architecture Foundation** shipped in v0.13.0. The immediate focus is making exact HTTP sharing reliable and easy to use. See the [product checklist and roadmap](docs/implementation/ROADMAP.md) and [tracking issue](https://github.com/origama/tubo/issues/1).

## Embed in Go (preview)

Use `go get github.com/origama/tubo/sdk@v0.15.0-rc.1` with Go 1.26.12 or newer. The [embedding guide](docs/reference/EMBEDDING.md) covers vendoring, in-process tests and mobile limitations. No CLI process is needed. The stable CLI release below predates the SDK.

## Minimal use case (exact sharing)

No overlay or account needed. Both `attach` and `connect` start their Pipe; `-d` returns the terminal once it is ready. **Use [v0.14.0](https://github.com/origama/tubo/releases/tag/v0.14.0) on both machines.** See [installation](https://www.tubo.click/docs/getting-started.html) and [verification instructions](docs/testing/INSTALLER.md). Run `tubo version` and `tubo doctor --bootstrap-only` before sharing.

**Upgrading from v0.13.0?** Stop old runs and back up your private state first. Upgrade both ends before **2027-02-23 00:00 UTC**. The v0.14.0 embedded bootstrap expires **2027-06-28 00:00 UTC**; updates are not automatic.

To try this checkout on both machines with Go 1.26.12, without replacing your installation, run the following in Bash. Keep this terminal open for the remaining commands. Each `mktemp` creates a different identity, so reuse the same `TUBO_HOME` when reconnecting.

```bash
work="$(mktemp -d)" &&
  go build -o "$work/tubo" ./cmd/tubo &&
  export TUBO_HOME="$work" PATH="$work:$PATH" &&
  tubo doctor --bootstrap-only
```

The offline check verifies the signed public bootstrap, not relay availability. An expiry warning means update before the printed deadline. Do not proceed with an expired or invalid bundle.

**A — Share a running HTTP service.** Use a service you are comfortable sharing in full: Tubo does not restrict HTTP paths or methods. Replace the URL and port as needed.

```bash
curl http://127.0.0.1:8080/ &&
  tubo attach http://127.0.0.1:8080 --name origin -d &&
  tubo share pipe/origin
```

Send only the invite printed by `share` to the intended recipient over a private channel. The first recipient to redeem it within 10 minutes establishes durable access. Keep A running.

**B — Connect and verify.** Paste the invite at the hidden Bash prompt. Use a free local port. The Bash builtins below keep the invite out of shell history and process arguments; do not enable shell tracing.

```bash
( read -rs -p 'Invite: ' invite && printf '%s\n' "$invite" ) |
  tubo connect --token-stdin --local 127.0.0.1:9000 --name west -d &&
  curl http://127.0.0.1:9000/
```

Check that the response matches A. `ready` on B means the local listener started, not that the remote application responded. In `tubo ps`, `LAST PATH` starts as `unknown`. After a request, `tubo inspect pipe/west` shows the last observed transport (`direct`, `relayed`, or `unknown`), not a live health check. If the request fails, check `tubo logs pipe/origin` on A, `tubo logs pipe/west` on B, and `tubo ps` on both. Each command reads the current installation's `TUBO_HOME`, not every process on the machine.

Need a free port? Use `--local 127.0.0.1:0 -d` instead of a fixed port. Use the printed `local listen` address for curl; after a restart check `Listen` in `tubo inspect pipe/west` again.

**Stop or reconnect.** On B, run `tubo stop pipe/west`. Once stopped, `tubo start pipe/west -d` reuses the accepted relationship without another invite. On A, `tubo stop pipe/origin` stops serving but does not revoke access.

**Revoke on A.** Before redemption, pipe the **full invite** to `tubo revoke invite --token-stdin`. After sharing, `tubo revoke pipe-access pipe/origin` blocks new opens for all existing recipients. To grant access again, share a fresh invite and have the recipient accept it.

**Session limit:** new connections can renew access automatically. An existing connection closes when its current lease expires (at most 10 minutes from issuance), so a long-running stream may be interrupted.

After testing, stop both Pipes before closing the terminals. Treat both temporary directories as private: they contain keys and state. Removing the recipient's directory loses its identity and requires a fresh invite. See the [CLI reference](docs/reference/CLI.md) for separate `accept` and `connect --remote` commands.

## Start here

- [Coding-agent contract](AGENTS.md)
- [High-level design](docs/reference/HIGH_LEVEL_DESIGN.md)
- [Implementation boundaries](docs/reference/ARCHITECTURE.md)
- [A0–A4 roadmap](docs/implementation/ROADMAP.md)
- [Prototype baseline](docs/implementation/PROTOTYPE_BASELINE.md)
- [Architecture acceptance](docs/testing/ARCHITECTURE_ACCEPTANCE.md)
- [Documentation map](docs/README.md)

## Verification

```bash
go test ./...
make verify-local
make audit  # requires access to the Go vulnerability database
```

Distributed tests require isolated state and explicit confirmation. Read [three-machine E2E runbook](docs/runbooks/THREE_MACHINE_E2E.md) before running them.
