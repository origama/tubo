package runtime

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/origama/tubo/internal/reachability"
	"github.com/origama/tubo/internal/store"
)

func TestBootstrapSourceIsExclusiveAndOverlayTakesPrecedence(t *testing.T) {
	t.Setenv("TUBO_HOME", t.TempDir())
	ctx := t.Context()
	state, err := store.Open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	calls := 0
	lost := errors.New("trust history unavailable")
	n := Network{Bootstrap: func(context.Context, time.Time) (reachability.SignedBootstrap, error) {
		calls++
		return reachability.SignedBootstrap{}, lost
	}}
	if h, _, err := n.OpenOverlayHost(ctx, state, "must-not-open"); !errors.Is(err, lost) || h != nil {
		t.Fatalf("source failure must precede host acquisition: %v", err)
	}
	if _, err := os.Stat(state.SecretPath("nodes", "must-not-open.key")); !os.IsNotExist(err) {
		t.Fatal("node key created on failed bootstrap")
	}
	if calls != 1 {
		t.Fatalf("got %d bootstrap reads", calls)
	}
	const relay = "/ip4/127.0.0.1/tcp/4001/p2p/12D3KooWM2hGwzrJYGyjUwtzrzLZuPWAmjiG8JeNM5YYJNPeHLME"
	if err := state.PutOverlay(ctx, relay, "fixture.key", "private"); err != nil {
		t.Fatal(err)
	}
	got, _, mode, err := n.relayOrBootstrap(ctx, state)
	if err != nil || got != relay || mode != "private" || calls != 1 {
		t.Fatalf("overlay did not take precedence: relay=%s mode=%s calls=%d err=%v", got, mode, calls, err)
	}
}
