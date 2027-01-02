package node

import (
	"context"
	"sync"
	"time"

	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"
)

// MobileRelayClient is installed after the initial relay connection, only on
// public clients using the default ephemeral listeners. Keep TCP port reuse
// for DCUtR, but do not pin recovery to a dead mobile NAT mapping. This host
// owns no additional goroutines and never closes an established connection.
func MobileRelayClient(h host.Host, relay peer.AddrInfo, emit func(string)) host.Host {
	for _, a := range relay.Addrs {
		if _, err := a.ValueForProtocol(ma.P_TCP); err == nil {
			return &mobileClient{Host: h, relay: relay.ID, emit: emit}
		}
	}
	return h
}

type mobileClient struct {
	host.Host
	relay peer.ID
	emit  func(string)
	mu    sync.Mutex
	dials int // overlapping attempts can share a single in-flight libp2p dial
	next  time.Time
}

func (h *mobileClient) Connect(ctx context.Context, dst peer.AddrInfo) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if (dst.ID == h.relay || viaRelay(dst, h.relay)) && !PeerConnected(h.Host, h.relay) {
		event := h.beginRedial(ctx)
		defer h.endRedial()
		if event != "" && h.emit != nil {
			h.emit(event)
		}
	}
	return h.Host.Connect(ctx, dst)
}

func viaRelay(dst peer.AddrInfo, relay peer.ID) bool {
	for _, a := range dst.Addrs {
		if _, err := a.ValueForProtocol(ma.P_CIRCUIT); err == nil {
			if id, err := a.ValueForProtocol(ma.P_P2P); err == nil && id == relay.String() {
				return true
			}
		}
	}
	return false
}

// A slow dial may still be using the current listener's port when the next
// recovery tick arrives. Keep that listener until all overlapping calls to
// Connect return, even if the cooldown has elapsed. Do not lock across I/O
// to the peer; the swarm itself coalesces concurrent dials.
func (h *mobileClient) beginRedial(ctx context.Context) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.dials++
	if h.dials > 1 || ctx.Err() != nil || time.Now().Before(h.next) || PeerConnected(h.Host, h.relay) {
		return ""
	}
	h.next = time.Now().Add(5 * time.Second)
	n := h.Network()
	closer, ok := n.(interface{ ListenClose(...ma.Multiaddr) })
	if !ok {
		return "relay_tcp_rotation_failed"
	}
	for _, old := range n.ListenAddresses() {
		if len(old) != 2 || old[0].Protocol().Code != ma.P_IP4 || old[0].Value() != "0.0.0.0" || old[1].Protocol().Code != ma.P_TCP {
			continue
		}
		// Bind first. ListenClose removes the old port from the reuse pool.
		if err := n.Listen(ma.StringCast("/ip4/0.0.0.0/tcp/0")); err != nil {
			return "relay_tcp_rotation_failed"
		}
		closer.ListenClose(old)
		return "relay_tcp_rotated"
	}
	return ""
}

func (h *mobileClient) endRedial() {
	h.mu.Lock()
	h.dials--
	h.mu.Unlock()
}
