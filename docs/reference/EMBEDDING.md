# Embedding Tubo in a Go program

Status: implemented (ADR 0007). Public API: `github.com/origama/tubo/sdk`.

The SDK is a thin facade over Tubo's own use cases. It adds no authorization, no discovery and no application concept. A host adapts to it through its own port; Tubo names and depends on no host.

## Model

- `sdk.Open(ctx, Config{Home: dir})` opens one `Node` that owns `dir` and every runtime started from it. Keep Tubo's home separate from the host's own data.
- `Node.Attach` publishes a local Service as an exact Pipe and starts its runtime in-process. Nothing is shared yet.
- `Published.Share` mints an exact, one-time, short-lived `Invite`. Treat `Token` as a secret.
- `Node.Connect` redeems an invite (or reuses a saved `PipeID`) and returns a `Connection` bound to a loopback port. The port is reserved until `Connection.Close`.
- `Node.Accept` only redeems, returning the remote `PipeID`.
- Authorization is enforced by the publishing side on every open with a short-lived Access Lease. `RevokeAccess` advances the epoch; renewal is denied once the current lease lapses.

## Owner

```go
node, err := sdk.Open(ctx, sdk.Config{Home: dir})
pub, err := node.Attach(ctx, sdk.AttachOptions{Name: "docs", Target: "http://127.0.0.1:8090"})
inv, err := pub.Share(ctx) // send inv.Token over a private channel
```

## Consumer

```go
conn, err := node.Connect(ctx, sdk.ConnectOptions{Invite: token})
defer conn.Close()
http.Get("http://" + conn.Addr() + "/")
// later, without a new invite:
conn2, err := node.Connect(ctx, sdk.ConnectOptions{PipeID: conn.PipeID()})
```

## Errors

Branch with `errors.Is`: `ErrInvalidInput`, `ErrNotFound`, `ErrDenied`, `ErrUnreachable`, `ErrUnavailable`, `ErrConflict`, `ErrPersistence`, `ErrUnsupported`, `ErrClosed`. Message text is not stable and may contain peer details; do not show it to end users or log invites.

## Configuration

`Config.Overlay` selects a private relay instead of the verified public bootstrap. `Config.ListenAddrs`, `LeaseTTL` and `ReadyTimeout` tune the node. Nothing is read from the process environment; the SDK installs no signal handler and re-executes nothing.

## Testing your integration

`sdk/sdktest.Relay(t)` starts a private in-process relay and returns the overlay. Two `Node`s on separate homes then exercise the real path without a `tubo` binary or public infrastructure.

## Platforms

`sdk` builds for darwin, linux, `ios/arm64` and `android/arm64` (`CGO_ENABLED=0` for the Go side). On Android, libp2p's `wlynxg/anet` needs `-ldflags=-checklinkname=0` with Go 1.23+. Windows is not supported.

## Limits

- One live runtime per Pipe ref per `Node`.
- Nodes on different homes are independent; two nodes must not share a home.
- The SDK does not yet expose Scope, discovery or Pipe-to-Pipe composition.
