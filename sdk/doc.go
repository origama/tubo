// Package sdk embeds Tubo in another Go program.
//
// It is a thin facade over Tubo's own use cases; it adds no policy. Everything
// it exposes is a Tubo primitive: a local Service published as a Pipe, an
// exact one-time Invite, and a loopback Connection to a remote Pipe. Every
// remote open still requires a short-lived Access Lease, enforced at the
// receiving boundary; the SDK cannot bypass or replace that.
//
// A Node owns one state directory (Home) and every runtime started from it.
// Nodes on different homes are fully independent. The SDK reads no process
// environment, installs no signal handlers and re-executes nothing.
//
// Typical owner flow:
//
//	node, _ := sdk.Open(ctx, sdk.Config{Home: dir})
//	pub, _ := node.Attach(ctx, sdk.AttachOptions{Name: "docs", Target: "http://127.0.0.1:8090"})
//	inv, _ := pub.Share(ctx) // send inv.Token over a private channel
//
// Typical consumer flow:
//
//	conn, _ := node.Connect(ctx, sdk.ConnectOptions{Invite: token})
//	defer conn.Close()
//	// talk to conn.Addr() over loopback
package sdk
