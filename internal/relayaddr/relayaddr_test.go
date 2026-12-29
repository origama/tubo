package relayaddr

import (
	"testing"

	ma "github.com/multiformats/go-multiaddr"
)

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
