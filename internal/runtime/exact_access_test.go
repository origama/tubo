package runtime

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/origama/tubo/internal/accesslease"
	"github.com/origama/tubo/internal/usecase"
)

func TestNetworkLeaseTTLIsExplicit(t *testing.T) {
	t.Setenv("TUBO_EXACT_LEASE_TTL", "1s")
	for _, ttl := range []time.Duration{0, -1, accesslease.MaxTTL + time.Second} {
		if got := (Network{LeaseTTL: ttl}).leaseTTL(); got != accesslease.MaxTTL {
			t.Errorf("network TTL %v: got %v, want protocol maximum independent of CLI environment", ttl, got)
		}
	}
	if got := (Network{LeaseTTL: 3 * time.Second}).leaseTTL(); got != 3*time.Second {
		t.Fatalf("explicit TTL ignored: %v", got)
	}
}

func TestExactAccessCanceledWaiterDoesNotWaitForAcquisition(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	finished := make(chan struct{})
	defer func() { close(release); <-finished }()
	acquirer := NewLazyUseCaseAccessAcquirer(usecase.UseCases{}, func() (usecase.ReachabilityAcquirer, error) {
		close(entered)
		<-release
		return nil, errors.New("no route")
	})
	go func() {
		defer close(finished)
		_, _ = acquirer.AcquireAccess(t.Context(), "pip_test")
	}()
	<-entered
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	done := make(chan error, 1)
	go func() {
		_, err := acquirer.AcquireAccess(ctx, "pip_test")
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled waiter returned %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("canceled waiter blocked behind acquisition")
	}
}
