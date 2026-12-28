package node

import (
	"context"
	"io"
	"testing"
	"time"

	libp2p "github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/host"
	core "github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/relay"
	"github.com/libp2p/go-libp2p/p2p/transport/tcp"
	ma "github.com/multiformats/go-multiaddr"
)

type pathStream struct {
	core.Stream
	conn core.Conn
}

func (s pathStream) Conn() core.Conn { return s.conn }

type pathConn struct {
	core.Conn
	remote ma.Multiaddr
}

func (c pathConn) RemoteMultiaddr() ma.Multiaddr { return c.remote }

func TestTransportPath(t *testing.T) {
	for _, tc := range []struct {
		name    string
		carrier Carrier
		want    string
	}{
		{"nil", nil, "unknown"},
		{"typed nil", (*libp2pCarrier)(nil), "unknown"},
		{"foreign carrier", struct{ Carrier }{}, "unknown"},
		{"missing stream", &libp2pCarrier{}, "unknown"},
		{"missing connection", WrapStream(pathStream{}), "unknown"},
		{"missing address", WrapStream(pathStream{conn: pathConn{}}), "unknown"},
		{"no transport", pathCarrier("/ip4/127.0.0.1"), "unknown"},
		{"bare UDP", pathCarrier("/ip4/127.0.0.1/udp/1024"), "unknown"},
		{"TCP", pathCarrier("/ip4/127.0.0.1/tcp/1024"), "direct"},
		{"QUIC", pathCarrier("/ip6/::1/udp/1024/quic-v1"), "direct"},
		{"WebRTC direct", pathCarrier("/ip4/127.0.0.1/udp/1024/webrtc-direct"), "direct"},
		{"TCP to relay", pathCarrier("/ip4/127.0.0.1/tcp/1024/p2p/" + testRelayPeer + "/p2p-circuit"), "relayed"},
		{"circuit alone", pathCarrier("/p2p-circuit"), "relayed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := TransportPath(tc.carrier); got != tc.want {
				t.Fatalf("TransportPath = %q, want %q", got, tc.want)
			}
		})
	}
}

func pathCarrier(addr string) Carrier {
	return WrapStream(pathStream{conn: pathConn{remote: ma.StringCast(addr)}})
}

// Only loopback TCP and circuit transport; no hole punching or discovery.
func pathHost(t *testing.T) host.Host {
	t.Helper()
	h, err := libp2p.New(
		libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"),
		libp2p.Transport(tcp.NewTCPTransport),
		libp2p.EnableRelay(),
		libp2p.DisableMetrics(),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	return h
}

func TestTransportPathLoopback(t *testing.T) {
	for _, want := range []string{"direct", "relayed"} {
		t.Run(want, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			deadline, _ := ctx.Deadline()
			server, client := pathHost(t), pathHost(t)
			const proto = "/tubo/test/carrier-path/1"
			observed := make(chan string, 1)
			server.SetStreamHandler(proto, func(s core.Stream) {
				defer s.Close()
				_ = s.SetDeadline(deadline)
				observed <- TransportPath(WrapStream(s))
				_, _ = io.CopyN(s, s, 1)
			})
			target := peer.AddrInfo{ID: server.ID()}
			if want == "direct" {
				target.Addrs = server.Addrs()
			} else {
				hop := pathHost(t)
				r, err := relay.New(hop)
				if err != nil {
					t.Fatal(err)
				}
				defer r.Close()
				info := peer.AddrInfo{ID: hop.ID(), Addrs: hop.Addrs()}
				if _, err := ReserveRelay(ctx, server, info); err != nil {
					t.Fatal(err)
				}
				if err := client.Connect(ctx, info); err != nil {
					t.Fatal(err)
				}
				// Never give the client a direct address for the destination.
				target.Addrs = []ma.Multiaddr{ma.StringCast("/p2p/" + hop.ID().String() + "/p2p-circuit")}
			}
			if err := client.Connect(ctx, target); err != nil {
				t.Fatal(err)
			}
			s, err := client.NewStream(core.WithAllowLimitedConn(ctx, "test circuit"), server.ID(), proto)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			_ = s.SetDeadline(deadline)
			if got := TransportPath(WrapStream(s)); got != want {
				t.Fatalf("client = %q, want %q", got, want)
			}
			if _, err := s.Write([]byte{42}); err != nil {
				t.Fatal(err)
			}
			var reply [1]byte
			if _, err := io.ReadFull(s, reply[:]); err != nil || reply[0] != 42 {
				t.Fatalf("echo failed: %v", err)
			}
			if got := <-observed; got != want {
				t.Fatalf("server = %q, want %q", got, want)
			}
		})
	}
}
