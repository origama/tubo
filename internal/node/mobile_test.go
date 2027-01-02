package node

import (
	"context"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/protocol/holepunch"
	ma "github.com/multiformats/go-multiaddr"
)

func TestMobileRelayRedial(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	r, err := Open(ctx, Options{KeyFile: filepath.Join(t.TempDir(), "r.key"), Listen: []string{"/ip4/127.0.0.1/tcp/0"}, RelayService: true})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	h, err := Open(ctx, Options{KeyFile: filepath.Join(t.TempDir(), "c.key")})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	info := peer.AddrInfo{ID: r.ID(), Addrs: r.Addrs()}
	if err := EnsureRelay(ctx, h, info, false); err != nil {
		t.Fatal(err)
	}
	var rotations atomic.Int32
	client := MobileRelayClient(h, info, func(code string) {
		if code == "relay_tcp_rotated" {
			rotations.Add(1)
		}
	})
	ports := func() (tcp, udp string) {
		t.Helper()
		for _, addr := range h.Network().ListenAddresses() {
			if p, e := addr.ValueForProtocol(ma.P_TCP); e == nil {
				if tcp != "" {
					t.Fatal("extra TCP listener")
				}
				tcp = p
			}
			if p, e := addr.ValueForProtocol(ma.P_UDP); e == nil {
				udp = p
			}
		}
		if tcp == "" || udp == "" {
			t.Fatal("missing TCP or QUIC")
		}
		return
	}
	tcp, udp := ports()
	if err := client.Connect(ctx, info); err != nil {
		t.Fatal(err)
	}
	if rotations.Load() != 0 {
		t.Fatal("rotated a live connection")
	}
	if err := h.Network().ClosePeer(info.ID); err != nil {
		t.Fatal(err)
	}
	dead, stop := context.WithCancel(ctx)
	stop()
	_ = client.Connect(dead, info)
	if rotations.Load() != 0 {
		t.Fatal("rotated on cancellation")
	}
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			if err := EnsureRelay(ctx, client, info, false); err != nil {
				t.Errorf("redial: %v", err)
			}
		})
	}
	wg.Wait()
	next, quic := ports()
	if next == tcp || udp != quic || rotations.Load() != 1 || !PeerConnected(client, r.ID()) || client.ID() != h.ID() {
		t.Fatalf("bad relay recovery: rotations=%d TCP changed=%v QUIC stable=%v", rotations.Load(), next != tcp, quic == udp)
	}
}

type stalledRelayDial struct {
	host.Host
	first   atomic.Bool
	started chan struct{}
}

func (h *stalledRelayDial) Connect(ctx context.Context, _ peer.AddrInfo) error {
	if h.first.CompareAndSwap(false, true) {
		close(h.started)
		<-ctx.Done()
	}
	return context.DeadlineExceeded
}

// A recovery tick can overlap a slow circuit dial after the cooldown. The
// swarm can coalesce both onto the same socket: do not retire its listener.
func TestSlowRelayDialKeepsItsListener(t *testing.T) {
	h, err := Open(t.Context(), Options{KeyFile: filepath.Join(t.TempDir(), "client.key")})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	relay, err := peer.Decode(testRelayPeer)
	if err != nil {
		t.Fatal(err)
	}
	underlying := &stalledRelayDial{Host: h, started: make(chan struct{})}
	var rotations atomic.Int32
	client := &mobileClient{Host: underlying, relay: relay, emit: func(event string) {
		if event == "relay_tcp_rotated" {
			rotations.Add(1)
		}
	}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	via := peer.AddrInfo{Addrs: []ma.Multiaddr{ma.StringCast("/ip4/127.0.0.1/tcp/4001/p2p/" + relay.String() + "/p2p-circuit")}}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = client.Connect(ctx, via)
	}()
	<-underlying.started
	client.mu.Lock()
	client.next = time.Time{} // expire cooldown before the circuit dial returns
	client.mu.Unlock()
	_ = client.Connect(t.Context(), peer.AddrInfo{ID: relay})
	cancel()
	<-done
	if got := rotations.Load(); got != 1 {
		t.Fatalf("overlapping redial rotated TCP %d times", got)
	}
	_ = client.Connect(t.Context(), peer.AddrInfo{ID: relay})
	if got := rotations.Load(); got != 2 {
		t.Fatalf("new recovery attempt did not rotate: %d", got)
	}
}

func TestRotationScope(t *testing.T) {
	relay, err := peer.Decode(testRelayPeer)
	if err != nil {
		t.Fatal(err)
	}
	via := peer.AddrInfo{Addrs: []ma.Multiaddr{ma.StringCast("/ip4/127.0.0.1/tcp/4001/p2p/" + relay.String() + "/p2p-circuit")}}
	if !viaRelay(via, relay) || viaRelay(via, "another-peer") {
		t.Fatal("only circuits via the configured relay may trigger rotation")
	}
	direct := peer.AddrInfo{Addrs: []ma.Multiaddr{ma.StringCast("/ip4/127.0.0.1/tcp/4001")}}
	if viaRelay(direct, relay) {
		t.Fatal("direct dial treated as a circuit")
	}
	quic := peer.AddrInfo{ID: relay, Addrs: []ma.Multiaddr{ma.StringCast("/ip4/127.0.0.1/udp/4001/quic-v1")}}
	if MobileRelayClient(nil, quic, nil) != nil {
		t.Fatal("QUIC-only relay should not change TCP listeners")
	}
}

func TestPathEventsOnlyEmitFixedCodes(t *testing.T) {
	var got []string
	tr := pathTracer(func(code string) { got = append(got, code) })
	for _, v := range []any{
		&holepunch.DirectDialEvt{Error: "sensitive"},
		&holepunch.ProtocolErrorEvt{Error: "sensitive"},
		&holepunch.HolePunchAttemptEvt{Attempt: 1},
		&holepunch.EndHolePunchEvt{Error: "sensitive"},
		&holepunch.EndHolePunchEvt{Success: true},
		"ignored",
	} {
		tr.Trace(&holepunch.Event{Evt: v})
	}
	if !slices.Equal(got, []string{"direct_dial_failed", "punch_protocol_error", "punch_attempt", "punch_failed", "punch_succeeded"}) {
		t.Fatalf("unexpected codes %q", got)
	}
}
