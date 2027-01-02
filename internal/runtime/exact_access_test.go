package runtime

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/origama/tubo/internal/usecase"
)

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
