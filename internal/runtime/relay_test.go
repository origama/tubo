package runtime

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/origama/tubo/internal/domain"
	"github.com/origama/tubo/internal/store"
)

func relayTestStore(t *testing.T) *store.Store {
	t.Helper()
	t.Setenv("TUBO_HOME", t.TempDir())
	state, err := store.Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { state.Close() })
	return state
}

func TestRunRelayAdvertisesOwnPeer(t *testing.T) {
	// Private relay coverage uses fresh keys from keygen swarm in the CLI
	// integrations. These cases cover the public TCP and QUIC listeners.
	for _, tc := range []struct{ name, listen, public string }{
		{"tcp", "/ip4/127.0.0.1/tcp/0", "/dns4/relay.example/tcp/4001"},
		{"quic", "/ip4/127.0.0.1/udp/0/quic-v1", "/ip4/127.0.0.1/udp/4001/quic-v1/"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := relayTestStore(t)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- RunRelay(ctx, state, tc.listen, tc.public, "", "") }()
			for {
				select {
				case err := <-done:
					t.Fatalf("relay exited before ready: %v", err)
				case <-time.After(10 * time.Millisecond):
				}
				run, err := state.Run(t.Context(), "relay/default")
				if errors.Is(err, domain.ErrNotFound) {
					continue
				}
				cancel()
				if stopErr := <-done; !errors.Is(stopErr, context.Canceled) {
					t.Fatalf("relay shutdown: %v", stopErr)
				}
				want := strings.TrimSuffix(tc.public, "/") + "/p2p/" + run.PeerID
				if err != nil || run.Status != "ready" || run.PeerID == "" || run.Address != want {
					t.Fatalf("expected ready relay at %s, got status=%q address=%q err=%v", want, run.Status, run.Address, err)
				}
				return
			}
		})
	}
}

func TestRunRelayDoesNotFallBackWhenListenBusy(t *testing.T) {
	state := relayTestStore(t)
	busy, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	listen := fmt.Sprintf("/ip4/127.0.0.1/tcp/%d", busy.Addr().(*net.TCPAddr).Port)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	// libp2p accepts partial listen success. An extra ephemeral QUIC
	// listener would mask this TCP bind failure and publish a ready run.
	err = RunRelay(ctx, state, listen, listen, "", "")
	if err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("expected bind failure for occupied --listen, got %v", err)
	}
	if run, err := state.Run(t.Context(), "relay/default"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("unexpected relay run after bind failure: status=%q err=%v", run.Status, err)
	}
}

func TestRunRelayRejectsInvalidPublicAddressBeforeOpen(t *testing.T) {
	state := relayTestStore(t)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	err := RunRelay(ctx, state, "/ip4/127.0.0.1/tcp/0", "not-a-multiaddr", "", "")
	if err == nil || !strings.Contains(err.Error(), "--public-addr") {
		t.Errorf("expected --public-addr error, got %v", err)
	}
	if _, err := os.Stat(state.SecretPath("nodes", "relay-default.key")); !os.IsNotExist(err) {
		t.Errorf("invalid --public-addr reached host identity creation: %v", err)
	}
	if run, err := state.Run(t.Context(), "relay/default"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("unexpected relay run after invalid --public-addr: status=%q err=%v", run.Status, err)
	}
}
