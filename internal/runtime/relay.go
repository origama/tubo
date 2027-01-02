package runtime

import (
	"context"
	"fmt"
	"os"
	"time"

	coremetrics "github.com/libp2p/go-libp2p/core/metrics"

	"github.com/origama/tubo/internal/node"
	"github.com/origama/tubo/internal/relayaddr"
	"github.com/origama/tubo/internal/store"
)

func RunRelay(ctx context.Context, state *store.Store, listen, publicAddress, swarmKey, expectedPeerID string) error {
	return RunRelayWith(ctx, state, listen, publicAddress, swarmKey, expectedPeerID, false)
}

// RunRelayWith is RunRelay with an embedding switch: noSignals leaves process
// signal disposition untouched and ends only when ctx is done.
func RunRelayWith(ctx context.Context, state *store.Store, listen, publicAddress, swarmKey, expectedPeerID string, noSignals bool) error {
	public, err := relayaddr.ParsePublic(publicAddress)
	if err != nil {
		return fmt.Errorf("invalid_input: --public-addr: %w", err)
	}
	bandwidth := coremetrics.NewBandwidthCounter()
	h, err := node.Open(ctx, node.Options{
		KeyFile:           state.SecretPath("nodes", "relay-default.key"),
		SwarmKeyFile:      swarmKey,
		ExpectedPeerID:    expectedPeerID,
		Listen:            []string{listen},
		RelayService:      true,
		BandwidthReporter: bandwidth,
	})
	if err != nil {
		return err
	}
	defer h.Close()
	address := public.String() + "/p2p/" + h.ID().String()
	source := "foreground"
	if !noSignals {
		source = RunSource()
	}
	run := store.Run{PrimaryRef: "relay/default", Kind: "relay", PID: os.Getpid(), Source: source, Status: "ready", PeerID: h.ID().String(), Address: address, StartedAt: time.Now().UTC()}
	if err := state.PutRun(ctx, run); err != nil {
		return err
	}
	runtimeInfof(ctx, "ready relay/default peer=%s", h.ID())
	stopTelemetry := startRuntimeTelemetry(ctx, state, "relay/default", h, bandwidth)
	defer stopTelemetry()
	defer func() {
		run.Status = "stopped"
		_ = state.PutRun(context.Background(), run)
		runtimeInfof(ctx, "stopped relay/default")
	}()
	if noSignals {
		<-ctx.Done()
		return nil
	}
	return waitSignal(ctx)
}
