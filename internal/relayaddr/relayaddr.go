// Package relayaddr parses relay dial addresses without opening a host.
package relayaddr

import (
	"errors"
	"fmt"

	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"
)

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
