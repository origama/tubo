package node

import (
	"slices"

	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/p2p/protocol/holepunch"
)

// HolePunchReady reports local protocol registration, not peer support or success.
func HolePunchReady(h host.Host) bool {
	return slices.Contains(h.Mux().Protocols(), holepunch.Protocol)
}

// DCUtR events describe attempts, not the path of an authorized stream.
// Never forward event payloads: they include peer IDs, addresses and errors.
type pathTracer func(string)

func (emit pathTracer) Trace(event *holepunch.Event) {
	switch e := event.Evt.(type) {
	case *holepunch.DirectDialEvt:
		if e.Success {
			emit("direct_dial_succeeded")
		} else {
			emit("direct_dial_failed")
		}
	case *holepunch.ProtocolErrorEvt:
		emit("punch_protocol_error")
	case *holepunch.HolePunchAttemptEvt:
		emit("punch_attempt")
	case *holepunch.EndHolePunchEvt:
		if e.Success {
			emit("punch_succeeded")
		} else {
			emit("punch_failed")
		}
	}
}
