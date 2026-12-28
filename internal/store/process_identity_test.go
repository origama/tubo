package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestProcessIdentityPrivacy(t *testing.T) {
	// Re-exec with a synthetic argument so the OS process table, not just
	// Go's os.Args, contains the marker. Never use a real invite.
	const marker = "synthetic-process-privacy-marker"
	if os.Args[len(os.Args)-1] != marker {
		cmd := exec.Command(os.Args[0], "-test.run=^TestProcessIdentityPrivacy$", "--", "--token", marker)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("privacy check: %v\n%s", err, out)
		}
		if _, err := ProcessIdentity(cmd.Process.Pid); !errors.Is(err, ErrProcessGone) {
			t.Fatalf("reaped process must be known gone, got %v", err)
		}
		for _, pid := range []int{-1, 0, cmd.Process.Pid} {
			if identity, err := ProcessIdentity(pid); err == nil || identity != "" {
				t.Fatalf("invalid or exited PID %d has a process identity", pid)
			}
		}
		return
	}
	t.Setenv("TUBO_HOME", t.TempDir())
	ctx := context.Background()
	state, err := Open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	identity, err := ProcessIdentity(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	assertPrivate := func(label, value string) {
		t.Helper()
		if value == "" || strings.Contains(value, marker) || strings.Contains(value, "--token") {
			t.Errorf("%s missing or contains process arguments", label)
		}
	}
	assertPrivate("current identity", identity)
	run := Run{PrimaryRef: "pipe/privacy", Kind: "pipe", PID: os.Getpid()}
	for _, status := range []string{"ready", "stopped"} {
		run.Status = status
		if err := state.PutRun(ctx, run); err != nil {
			t.Fatal(err)
		}
		var persisted string
		if err := state.db.QueryRow(`SELECT process_identity FROM runs WHERE primary_ref=?`, run.PrimaryRef).Scan(&persisted); err != nil {
			t.Fatal(err)
		}
		assertPrivate(status, persisted)
		if persisted != identity {
			t.Fatalf("%s identity changed", status)
		}
	}

	// Even caller-supplied opaque identities must not be written verbatim.
	run.ProcessIdentity = "unverified --token " + marker
	if err := state.PutRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	var stored string
	if err := state.db.QueryRow(`SELECT process_identity FROM runs WHERE primary_ref=?`, run.PrimaryRef).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	assertPrivate("supplied identity", stored)
	if stored == identity {
		t.Fatal("mismatched caller identity rebound to live process")
	}
	now := time.Now().UTC()
	lease, acquired, err := state.AcquireScopeSyncLease(ctx, "solar/default", run.PrimaryRef, run.ProcessIdentity, now, time.Minute)
	if err != nil || !acquired {
		t.Fatalf("acquire: %v, %v", acquired, err)
	}
	if err := state.db.QueryRow(`SELECT holder_process_identity FROM scope_sync_leases WHERE scope=?`, lease.Scope).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	assertPrivate("lease holder", stored)
	if ok, err := state.RenewScopeSyncLease(ctx, lease, now.Add(time.Second), time.Minute); err != nil || !ok {
		t.Fatalf("renew: %v, %v", ok, err)
	}
	if ok, err := state.ReleaseScopeSyncLease(ctx, lease); err != nil || !ok {
		t.Fatalf("release: %v, %v", ok, err)
	}
}

func TestLegacyProcessIdentityLookupFailureIsNotMismatch(t *testing.T) {
	t.Setenv("PATH", t.TempDir()) // force ps lookup failure without changing the system
	pid := os.Getpid()
	identity := runIdentity(pid, fmt.Sprintf("%d:legacy", pid))
	if identity != UnverifiedProcessIdentity || privateIdentity(identity) != UnverifiedProcessIdentity {
		t.Fatal("failed legacy lookup converted to a positive mismatch")
	}
}

func TestLegacyProcessIdentityRequiresExactMatch(t *testing.T) {
	t.Setenv("TUBO_HOME", t.TempDir())
	ctx := context.Background()
	state, err := Open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	pid := os.Getpid()
	out, err := exec.Command("ps", "-o", "lstart=", "-o", "command=", "-p", fmt.Sprint(pid)).Output()
	if err != nil {
		t.Fatal(err)
	}
	legacy := fmt.Sprintf("%d:%s", pid, strings.TrimSpace(string(out)))
	current, err := ProcessIdentity(pid)
	if err != nil {
		t.Fatal(err)
	}
	const ref = "pipe/old"
	if err := state.ReserveRun(ctx, ref, "pipe"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		stored string
		live   bool
	}{{legacy, true}, {legacy + "-different-command", false}} {
		if _, err := state.db.Exec(`UPDATE runs SET pid=?, process_identity=?, status='ready' WHERE primary_ref=?`, pid, tc.stored, ref); err != nil {
			t.Fatal(err)
		}
		run, err := state.Run(ctx, ref)
		if err != nil {
			t.Fatal(err)
		}
		runs, err := state.Runs(ctx)
		if err != nil || len(runs) != 1 {
			t.Fatalf("runs: count=%d err=%v", len(runs), err)
		}
		for _, got := range []string{run.ProcessIdentity, runs[0].ProcessIdentity} {
			if (got == current) != tc.live || got == tc.stored {
				t.Errorf("legacy identity mismatch or raw command exposed (want live=%t)", tc.live)
			}
		}
	}
}
