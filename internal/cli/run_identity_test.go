package cli

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/origama/tubo/internal/store"
)

func TestMatchRunIdentityRequiresEvidence(t *testing.T) {
	run := store.Run{PrimaryRef: "pipe/origin", PID: 42, ProcessIdentity: "expected"}
	for _, tc := range []struct {
		name, identity string
		lookupErr      error
		live, unknown  bool
	}{
		{"match", "expected", nil, true, false},
		{"recycled", "different", nil, false, false},
		{"gone", "", store.ErrProcessGone, false, false},
		{"boot metadata missing", "", os.ErrNotExist, false, true},
		{"permission denied", "", os.ErrPermission, false, true},
		{"incomplete lookup", "expected", errors.New("unavailable"), false, true},
		{"empty result", "", nil, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			live, err := matchRunIdentity(run, tc.identity, tc.lookupErr)
			if live != tc.live || (err != nil) != tc.unknown {
				t.Fatalf("live=%v, err=%v", live, err)
			}
		})
	}
}

func TestUnverifiedRunBlocksLifecycleChanges(t *testing.T) {
	state, ctx := openPipeViewState(t)
	seedViewState(t, ctx, state)
	const ref = "pipe/origin"
	run := store.Run{PrimaryRef: ref, Kind: "pipe", PID: os.Getpid(), ProcessIdentity: store.UnverifiedProcessIdentity, Status: "degraded"}
	if err := state.PutRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	if status := localPipeStatus(run, nil); status != "unknown" || supervisorRunHealthy(run, run.Source) {
		t.Fatalf("unverified process reported known: %s", status)
	}
	app := App{Out: &bytes.Buffer{}, Err: &bytes.Buffer{}}
	args := flags{args: []string{ref}, bools: map[string]bool{"force": true}}
	for _, tc := range []struct {
		name string
		act  func() error
	}{
		{"foreground", func() error { return reserveForeground(ctx, state, ref, "pipe") }},
		{"detached preflight", func() error { _, err := prepareRunStart(ctx, state, ref, true); return err }},
		{"restart", func() error { return app.restart(ctx, state, args) }},
		{"remove", func() error { return app.remove(ctx, state, args) }},
		{"stale cleanup", func() error { _, err := staleRuns(ctx, state); return err }},
		{"wait", func() error { return waitForRunExit(ctx, run) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.act(); err == nil || !strings.Contains(err.Error(), "identity") {
				t.Fatalf("expected identity conflict, got %v", err)
			}
			got, err := state.Run(ctx, ref)
			if err != nil || got.PID != run.PID || got.ProcessIdentity != run.ProcessIdentity || got.Status != run.Status {
				t.Fatalf("unverified run changed: %v", err)
			}
			if _, _, _, err := state.Pipe(ctx, ref); err != nil {
				t.Fatal(err)
			}
		})
	}
}
