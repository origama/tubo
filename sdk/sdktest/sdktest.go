// Package sdktest gives tests of embedding programs a private in-process relay,
// so they can exercise the real sdk end to end without public infrastructure or
// a tubo binary.
package sdktest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	appRuntime "github.com/origama/tubo/internal/runtime"
	"github.com/origama/tubo/internal/store"
	"github.com/origama/tubo/sdk"
)

// Relay starts a private relay on loopback and returns the overlay that points
// sdk nodes at it. The relay stops with the test.
func Relay(t testing.TB) *sdk.PrivateOverlay {
	t.Helper()
	dir := t.TempDir()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	keyFile := filepath.Join(dir, "swarm.key")
	if err := os.WriteFile(keyFile, []byte("/key/swarm/psk/1.0.0/\n/base16/\n"+hex.EncodeToString(key)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	state, err := store.OpenAt(t.Context(), filepath.Join(dir, "relay"))
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := fmt.Sprintf("/ip4/127.0.0.1/tcp/%d", l.Addr().(*net.TCPAddr).Port)
	_ = l.Close()

	ctx, cancel := context.WithCancel(appRuntime.WithLogger(context.Background(), nil))
	done := make(chan error, 1)
	go func() { done <- appRuntime.RunRelayWith(ctx, state, addr, addr, keyFile, "", true) }()
	finished := false
	t.Cleanup(func() {
		cancel()
		if !finished {
			<-done
		}
		_ = state.Close()
	})
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if run, err := state.Run(ctx, "relay/default"); err == nil && run.Status == "ready" {
			return &sdk.PrivateOverlay{Relay: run.Address, SwarmKeyFile: keyFile}
		}
		select {
		case err := <-done:
			finished = true
			t.Fatalf("relay exited: %v", err)
		case <-time.After(50 * time.Millisecond):
		}
	}
	t.Fatal("relay not ready")
	return nil
}
