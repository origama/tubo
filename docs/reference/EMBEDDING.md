# Embedding Tubo in a Go program

Status: implemented (ADR 0007). Public API: `github.com/origama/tubo/sdk`.

The SDK is a thin facade over Tubo's own use cases. It adds no authorization, no discovery and no application concept. A host adapts to it through its own port; Tubo names and depends on no host.

## Install and vendor

Use Go 1.26.12 or newer. Import `github.com/origama/tubo/sdk` in your module first, then pin the opt-in prerelease explicitly. The stable CLI tag `v0.14.0` does not contain the SDK.

```sh
go get github.com/origama/tubo/sdk@v0.15.0-rc.1
go mod tidy
go mod vendor
GOPROXY=off go test -mod=vendor ./...
```

The dependency in `go.mod` is **`github.com/origama/tubo`**, not a separate `sdk` module. Remove any local Tubo `replace` or workspace override first. Keep `go.mod` and `go.sum`. Vendoring includes the signed bootstrap via `go:embed`; do not copy only `.go` files. Rebuild and distribute the host before the [embedded bootstrap expires](../runbooks/PUBLIC_BOOTSTRAP.md). No CLI installation is needed.

## Model

- `sdk.Open(ctx, Config{Home: dir})` opens one `Node` that owns `dir` and every runtime started from it. Keep Tubo's home separate from the host's own data.
- `Node.Attach` publishes a local Service as an exact Pipe and starts its runtime in-process. Nothing is shared yet.
- `Published.Share` mints an exact, one-time, short-lived `Invite`. Treat `Token` as a secret.
- `Node.Connect` redeems an invite (or reuses a saved `PipeID`) and returns a `Connection` bound to a loopback port. The port is reserved until `Connection.Close`.
- `Node.Accept` only redeems, returning the remote `PipeID`.
- The publisher enforces a short-lived Access Lease on every open. `RevokeAccess` advances the epoch, fencing stale leases on new opens and denying renewal of the old relationship. It does not replay or migrate active streams. The consumer renews on demand, including within the final 30 seconds of a ten-minute lease (for short leases the margin never exceeds a quarter of their lifetime).

## Owner

```go
node, err := sdk.Open(ctx, sdk.Config{Home: dir})
if err != nil { return err }
defer node.Close()
pub, err := node.Attach(ctx, sdk.AttachOptions{Name: "docs", Target: "http://127.0.0.1:8090"})
if err != nil { return err }
inv, err := pub.Share(ctx)
if err != nil { return err }
// Send inv.Token over a private channel. Keep the Node open while serving.
```

## Consumer

```go
conn, err := node.Connect(ctx, sdk.ConnectOptions{Invite: token})
if err != nil { return err }
pipeID := conn.PipeID()
// Use the loopback origin "http://" + conn.Addr() while the connection is live.
conn.Close()
// Later, without a new invite, using the same home:
conn2, err := node.Connect(ctx, sdk.ConnectOptions{PipeID: pipeID})
if err != nil { return err }
defer conn2.Close()
```

## Errors

Branch with `errors.Is`: `ErrInvalidInput`, `ErrNotFound`, `ErrDenied`, `ErrUnreachable`, `ErrUnavailable`, `ErrConflict`, `ErrPersistence`, `ErrUnsupported`, `ErrClosed`. Message text is not stable and may contain peer details; do not show it to end users or log invites.

## Configuration

`Config.Overlay` selects a private relay and persists that choice in the home. Omitting it reuses the stored overlay, or the verified public bootstrap if none is configured. `Config.ListenAddrs`, `LeaseTTL` and `ReadyTimeout` tune the node. The SDK does not read CLI `TUBO_*` settings, install signal handlers or re-execute the program.

## Direct connectivity and Android recovery

Keep `ListenAddrs` unset to use the default TCP and QUIC peer listeners. On Android public clients, after losing the TCP relay, a new attempt to that relay or through its circuit can replace the wildcard ephemeral TCP listener before dialing. The new listener is bound first. A five-second cooldown limits rotation, and overlapping relay dials keep the same listener until they return, even if they outlast that cooldown. This avoids repeatedly dialing from a stale mobile TCP mapping while retaining libp2p's observed-address mechanism for hole punching. It does not rebind the loopback application port, rotate keys, change the trusted relay, retry application writes or migrate established streams. Explicit bindings and private overlays opt out.

Test from the installed Android application, not just an executable run under a developer shell. Android may restrict the Netlink calls behind `net.InterfaceAddrs`. With `go-multiaddr` v0.16.1 this can prevent wildcard listener expansion, leaving DCUtR pending despite a working relay. In that case the Android build needs a compatible interface enumerator (for example `anet.InterfaceAddrs` in the build-local `InterfaceMultiaddrs` implementation). The SDK does not patch the application's dependencies. A successful cross-build alone is not evidence of direct connectivity.

With `Config.Logger`, data hosts report fixed `reachability event=` codes for direct dials, DCUtR attempts, results, protocol errors and relay TCP rotation. An authorized exact client stream reports `reachability path=direct|relayed|unknown dcutr_ready=true|false`. Readiness means only that the local DCUtR handler is registered. A successful punch is not evidence that an existing stream changed path. NATs or network policy may still leave every stream relayed. Other runtime log messages may contain identifiers; filter rather than forwarding raw logs.

When comparing an Android device with a laptop on its hotspot, check whether tethering uses a different cellular interface. The same LTE radio does not imply the same NAT or routing policy. See the [Android LTE and hotspot investigation](../testing/ANDROID_LTE_DCUTR_2027-01-02.md) for a repeatable comparison using new Sessions.

## Testing your integration

`sdk/sdktest.Relay(t)` starts a private in-process relay and returns the overlay. Two `Node`s on separate homes then exercise the real path without a `tubo` binary or public infrastructure.

## Platforms

`sdk` builds for darwin, linux, `ios/arm64` and `android/arm64` (`CGO_ENABLED=0` for the Go side). On Android, libp2p's `wlynxg/anet` needs `-ldflags=-checklinkname=0` with Go 1.23+. Windows is not supported.

## Limits

- One live runtime per Pipe ref per `Node`.
- Nodes on different homes are independent; two nodes must not share a home.
- The SDK does not yet expose Scope, discovery or Pipe-to-Pipe composition.
