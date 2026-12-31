// Package relayaddr parses relay dial addresses without opening a host.
package relayaddr

import (
	"errors"
	"fmt"
	"net"
	"regexp"
	"strings"

	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"
)

var dnsLabel = regexp.MustCompile(`^[A-Za-z0-9_](?:[A-Za-z0-9_-]{0,61}[A-Za-z0-9_])?$`)

// ParsePublic accepts a bare advertised transport. The relay supplies its own
// peer ID. Loopback and private destinations are valid for local overlays.
func ParsePublic(address string) (ma.Multiaddr, error) {
	addr, err := ma.NewMultiaddr(address)
	if err != nil || !dialTransport(addr) {
		return nil, errors.New("expected host and supported transport with nonzero port, without /p2p or circuit")
	}
	host := strings.TrimSuffix(addr[0].Value(), ".")
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsUnspecified() || ip.IsMulticast() {
			return nil, errors.New("expected a unicast relay address, not a wildcard or multicast IP")
		}
	} else {
		// Multiaddr DNS components accept arbitrary nonempty text.
		if len(host) > 253 {
			return nil, errors.New("relay hostname too long")
		}
		for label := range strings.SplitSeq(host, ".") {
			if !dnsLabel.MatchString(label) {
				return nil, errors.New("invalid relay hostname")
			}
		}
	}
	return addr, nil
}

// Parse requires a transport and one terminal relay peer, not a circuit.
func Parse(address string) (*peer.AddrInfo, error) {
	value, err := ma.NewMultiaddr(address)
	if err != nil {
		return nil, fmt.Errorf("invalid relay address: %w", err)
	}
	p2pCount := 0
	hasCircuit := false
	ma.ForEach(value, func(component ma.Component) bool {
		switch component.Protocol().Code {
		case ma.P_P2P:
			p2pCount++
		case ma.P_CIRCUIT:
			hasCircuit = true
		}
		return true
	})
	if p2pCount != 1 || hasCircuit {
		return nil, errors.New("invalid relay address: require one terminal relay peer and no circuit")
	}
	info, err := peer.AddrInfoFromP2pAddr(value)
	if err != nil {
		return nil, fmt.Errorf("invalid relay address: %w", err)
	}
	if len(info.Addrs) != 1 || !dialTransport(info.Addrs[0]) {
		return nil, errors.New("invalid relay address: expected a host and supported transport with nonzero port")
	}
	return info, nil
}

// Check the complete transport stack before replacing a working overlay.
// A multiaddr can be well-formed without being a dial destination.
func dialTransport(addr ma.Multiaddr) bool {
	if len(addr) < 2 || addr[1].Value() == "0" {
		return false
	}
	switch addr[0].Protocol().Code {
	case ma.P_IP4, ma.P_IP6, ma.P_DNS, ma.P_DNS4, ma.P_DNS6:
	default:
		return false
	}
	switch addr[1].Protocol().Code {
	case ma.P_TCP:
		return len(addr) == 2 || len(addr) == 3 && (addr[2].Protocol().Code == ma.P_WS || addr[2].Protocol().Code == ma.P_WSS)
	case ma.P_UDP:
		return len(addr) == 3 && addr[2].Protocol().Code == ma.P_QUIC_V1
	}
	return false
}
