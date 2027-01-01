package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/origama/tubo/internal/domain"
	"github.com/origama/tubo/internal/openauth"
	"github.com/origama/tubo/internal/store"
)

// PipeRun is one in-process Pipe runtime. It is the embeddable counterpart of
// the CLI's foreground/detached start: the caller owns it, observes readiness
// and termination, and stops it. No process signal handler, no re-exec, no
// process-global state.
type PipeRun struct {
	Ref    string
	state  *store.Store
	cancel context.CancelFunc
	done   chan struct{}

	mu  sync.Mutex
	err error
}

// StartPipe runs the durable Pipe ref in this process. life bounds the whole
// run; cancelling it (or calling Stop) ends it. acquirer feeds the exact
// downstream open path of a local-ingress Pipe; owner Pipes ignore it. One
// Assembly (one home) must run a given ref at most once at a time.
func (a Assembly) StartPipe(life context.Context, ref string, acquirer openauth.AccessAcquirer) (*PipeRun, error) {
	if parsed, err := domain.ParseRef(ref); err != nil || parsed.Kind != domain.KindPipe || parsed.String() != ref {
		return nil, errors.New("invalid_input: start requires a pipe ref like pipe/<name>")
	}
	if err := a.reserve(life, ref); err != nil {
		return nil, err
	}
	network := a.Network
	network.NoSignals = true
	network.Source = "foreground"
	ctx, cancel := context.WithCancel(life)
	run := &PipeRun{Ref: ref, state: a.State, cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(run.done)
		err := network.RunPipe(ctx, a.State, ref, acquirer)
		clearStarting(a.State, ref)
		run.mu.Lock()
		run.err = err
		run.mu.Unlock()
	}()
	return run, nil
}

// reserve claims the run slot for ref. A leftover row owned by this very
// process (a previous run of this embedder that already ended) is reclaimed;
// a row owned by a live foreign process is a conflict. Two live runs of the
// same ref in one home are the caller's error and are not detected here.
func (a Assembly) reserve(ctx context.Context, ref string) error {
	run, err := a.State.Run(ctx, ref)
	switch {
	case errors.Is(err, domain.ErrNotFound):
	case err != nil:
		return err
	case run.PID == os.Getpid():
		if err := a.State.DeleteRun(ctx, run); err != nil {
			return err
		}
	default:
		identity, idErr := store.ProcessIdentity(run.PID)
		switch {
		case errors.Is(idErr, store.ErrProcessGone):
			if err := a.State.DeleteRun(ctx, run); err != nil {
				return err
			}
		case idErr != nil:
			return fmt.Errorf("conflict: cannot verify process identity for %s; preserving run", ref)
		case identity == run.ProcessIdentity:
			return fmt.Errorf("conflict: %s is already running in another process", ref)
		default:
			if err := a.State.DeleteRun(ctx, run); err != nil {
				return err
			}
		}
	}
	return a.State.ReserveRun(ctx, ref, "pipe")
}

func clearStarting(state *store.Store, ref string) {
	ctx := context.Background()
	if run, err := state.Run(ctx, ref); err == nil && run.Status == "starting" && run.PID == os.Getpid() {
		_ = state.DeleteRun(ctx, run)
	}
}

// WaitReady blocks until the runtime reports ready, it exits, or ctx ends.
func (r *PipeRun) WaitReady(ctx context.Context) error {
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-r.done:
			if err := r.Err(); err != nil {
				return err
			}
			return errors.New("readiness_failed: runtime exited before readiness")
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
			run, err := r.state.Run(ctx, r.Ref)
			if err == nil && run.Status == "ready" && run.PID == os.Getpid() {
				return nil
			}
		}
	}
}

// Address returns the ingress address the runtime reports (for a local-ingress
// Pipe, the bound listener). Empty until ready.
func (r *PipeRun) Address(ctx context.Context) (string, error) {
	run, err := r.state.Run(ctx, r.Ref)
	if err != nil {
		return "", err
	}
	return run.Address, nil
}

// Done is closed when the runtime has fully stopped.
func (r *PipeRun) Done() <-chan struct{} { return r.done }

// Err is the runtime's terminal error, valid after Done is closed.
func (r *PipeRun) Err() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.err
}

// Stop ends the runtime and waits for it to finish.
func (r *PipeRun) Stop() {
	r.cancel()
	<-r.done
}

// RevokePipeAccess advances the pipe-access revocation epoch for an owned
// published Pipe, so every lease and accepted relationship at the old epoch
// stops authorizing. It is owner-local and monotonic.
func (a Assembly) RevokePipeAccess(ctx context.Context, ref string) error {
	spec, ownerKey, _, err := a.State.Pipe(ctx, ref)
	if errors.Is(err, domain.ErrNotFound) {
		return fmt.Errorf("not_found: %s", ref)
	}
	if err != nil {
		return fmt.Errorf("persistence_failed: find publication: %w", err)
	}
	if spec.Ingress.Kind != domain.IngressTubo || ownerKey == "" {
		return errors.New("invalid_input: revoke access on the publishing side, not the local listener")
	}
	current, err := a.State.RevocationEpoch(ctx, spec.PipeID, "pipe-access", spec.PipeID)
	if err != nil {
		return fmt.Errorf("persistence_failed: revocation epoch: %w", err)
	}
	if err := a.State.Revoke(ctx, spec.PipeID, "pipe-access", spec.PipeID, current+1); err != nil {
		return fmt.Errorf("persistence_failed: %w", err)
	}
	return nil
}
