package relayaddr

import (
	"testing"

	ma "github.com/multiformats/go-multiaddr"
)

func TestParsePublic(t *testing.T) {
	const peerID = "12D3KooWM2hGwzrJYGyjUwtzrzLZuPWAmjiG8JeNM5YYJNPeHLME"
	for _, address := range []string{
		"/ip4/203.0.113.1/tcp/4001",
		"/ip4/127.0.0.1/tcp/4001",
		"/ip4/10.0.0.2/tcp/4001/ws",
		"/ip6/::1/udp/4001/quic-v1",
		"/dns4/relay.example/tcp/4001",
		"/dns6/relay.example./tcp/4001",
		"/dns/relay.example/tcp/443/wss",
	} {
		base, err := ParsePublic(address)
		if err != nil {
			t.Errorf("%s: %v", address, err)
			continue
		}
		if _, err := Parse(base.String() + "/p2p/" + peerID); err != nil {
			t.Errorf("%s: cannot dial advertised address: %v", address, err)
		}
	}
	for _, address := range []string{
		"not-a-multiaddr",
		"/ip4/127.0.0.1",
		"/ip4/127.0.0.1/tcp/0",
		"/ip4/127.0.0.1/udp/4001",
		"/ip4/127.0.0.1/tcp/4001/p2p/" + peerID,
		"/ip4/127.0.0.1/tcp/4001/p2p-circuit",
		"/ip4/0.0.0.0/tcp/4001",
		"/ip6/::/udp/4001/quic-v1",
		"/ip4/224.0.0.1/tcp/4001",
		"/ip6/ff02::1/tcp/4001",
		"/dns4/not a host/tcp/4001",
		"/dns/relay..example/tcp/4001",
	} {
		if base, err := ParsePublic(address); err == nil {
			t.Errorf("unexpectedly accepted %q as %s", address, base)
		}
	}
}

func TestDialTransport(t *testing.T) {
	for address, want := range map[string]bool{
		"/dns4/relay.example/tcp/4001":     true,
		"/ip4/127.0.0.1/tcp/4001/ws":       true,
		"/dns/relay.example/tcp/443/wss":   true,
		"/ip6/::1/udp/4001/quic-v1":        true,
		"/ip6/::1/udp/0/quic-v1":           false,
		"/ip4/127.0.0.1/tcp/4001/tcp/4002": false,
		"/ip4/127.0.0.1/tcp/4001/quic-v1":  false,
		"/dns6/relay.example/udp/4001":     false,
		"/tcp/4001":                        false,
	} {
		addr, err := ma.NewMultiaddr(address)
		if err != nil {
			t.Fatal(err)
		}
		if dialTransport(addr) != want {
			t.Errorf("%s: want valid=%t", address, want)
		}
	}
}
