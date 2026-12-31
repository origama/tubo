package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/origama/tubo/internal/domain"
	"github.com/origama/tubo/internal/store"
)

// This tests the CLI contract, not launchd restart or login behavior (#4).
func TestSuperviseLifecycle(t *testing.T) {
	const ref = "pipe/demo"
	const label = "io.github.origama.tubo.pipe.demo"
	home := t.TempDir()
	data := filepath.Join(home, "state")
	unit := filepath.Join(home, "Library", "LaunchAgents", label+".plist")
	calls := filepath.Join(home, "calls")
	fake := filepath.Join(home, "launchctl")
	// The store also embeds this path in a SQLite file URI.
	if !filepath.IsAbs(home) || len(filepath.SplitList(home)) != 1 || strings.ContainsAny(home, "?#%") {
		t.Fatal("unsafe temporary PATH entry or SQLite path")
	}
	// Replace, never prepend: a missing or broken fake must fail closed. The
	// script uses only shell builtins and never executes the plist's command.
	t.Setenv("PATH", home)
	t.Setenv("HOME", home)
	t.Setenv("TUBO_HOME", data)
	t.Setenv("TUBO_QUIET", "")
	t.Setenv("TUBO_VERBOSITY", "")
	t.Setenv("FAKE_LAUNCHCTL_FAIL", "")
	if err := os.WriteFile(fake, []byte(`#!/bin/sh -p
printf '%s\n' "$@" >> "$HOME/calls" || exit 2
case "$1" in
  bootstrap|print|bootout) ;;
  *) exit 2 ;;
esac
if [ "$1" = "$FAKE_LAUNCHCTL_FAIL" ]; then
  echo "synthetic $1 failure" >&2
  exit 1
fi
`), 0o700); err != nil {
		t.Fatal(err)
	}
	if got, err := exec.LookPath("launchctl"); err != nil || got != fake {
		t.Fatalf("unsafe launchctl path %q: %v", got, err)
	}
	if got, err := os.UserHomeDir(); err != nil || got != home {
		t.Fatalf("unsafe user home %q: %v", got, err)
	}
	if got, err := store.Home(); err != nil || got != data {
		t.Fatalf("unsafe state home %q: %v", got, err)
	}
	ctx := t.Context()
	state, err := store.Open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	pipe := domain.PipeSpec{
		Ref: domain.Ref{Kind: domain.KindPipe, Name: "demo"}, PipeID: "pip_local",
		Ingress:    domain.PipeIngress{Kind: domain.IngressLocal, Listen: "127.0.0.1:1"},
		Target:     domain.Ref{Kind: domain.KindPipe, Name: "pip_remote"},
		Visibility: domain.VisibilityPrivate, Access: domain.AccessMembers,
	}
	if _, err := state.PutPipe(ctx, pipe, "", ""); err != nil {
		t.Fatal(err)
	}

	run := func(action, wantError string, want map[string]any) {
		t.Helper()
		var out, stderr bytes.Buffer
		app := App{Out: &out, Err: &stderr}
		err := app.Run(ctx, []string{"supervise", action, ref, "--json"})
		if wantError != "" {
			if err == nil || !strings.Contains(err.Error(), wantError) || out.Len() != 0 {
				t.Fatalf("%s: want %q and no stdout, got %v, %q", action, wantError, err, out.String())
			}
			return
		}
		var got map[string]any
		if err != nil || stderr.Len() != 0 || json.Unmarshal(out.Bytes(), &got) != nil {
			t.Fatalf("%s: %v, stdout=%q stderr=%q", action, err, out.String(), stderr.String())
		}
		want["ref"], want["manager"] = ref, "launchd"
		for key, value := range want {
			if got[key] != value {
				t.Fatalf("%s: want %s=%v, got %v", action, key, value, got)
			}
		}
	}
	checkCalls := func(want string) {
		t.Helper()
		got, err := os.ReadFile(calls)
		if (err != nil && !os.IsNotExist(err)) || string(got) != want {
			t.Fatalf("launchctl argv: want %q, got %q (%v)", want, got, err)
		}
		if err == nil {
			if err := os.Remove(calls); err != nil {
				t.Fatal(err)
			}
		}
	}
	checkRemoved := func() {
		t.Helper()
		if _, err := state.Supervisor(ctx, ref); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("expected no supervisor: %v", err)
		}
		if _, err := os.Lstat(unit); !os.IsNotExist(err) {
			t.Fatalf("expected no plist: %v", err)
		}
	}
	// Invalid scopes must fail before looking up resources or calling launchctl.
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"missing scope", []string{"authority/solar"}, "--scope is required"},
		{"malformed scope", []string{"authority/solar", "--scope", "solar"}, "cluster/namespace"},
		{"wrong cluster", []string{"authority/solar", "--scope", "other/default"}, "does not match"},
		{"pipe scope", []string{"pipe/absent", "--scope", "solar/default"}, "--scope"},
		{"empty pipe scope", []string{"pipe/absent", "--scope="}, "--scope"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, stderr bytes.Buffer
			app := App{Out: &out, Err: &stderr}
			err := app.Run(ctx, append([]string{"supervise", "install", "--json"}, tc.args...))
			if err == nil || !strings.HasPrefix(err.Error(), "invalid_input:") || !strings.Contains(err.Error(), tc.want) || out.Len() != 0 {
				t.Fatalf("want invalid_input with %q and no stdout, got %v, %q", tc.want, err, out.String())
			}
		})
	}
	checkCalls("")
	if runtime.GOOS != "darwin" {
		run("install", "unsupported: launchd supervision requires macOS", nil)
		checkRemoved()
		if err := state.PutSupervisor(ctx, store.Supervisor{PrimaryRef: ref, Manager: "launchd", Label: label, UnitPath: unit}); err != nil {
			t.Fatal(err)
		}
		run("uninstall", "unsupported: launchd supervisor can only be removed on macOS", nil)
		run("status", "", map[string]any{"manager_status": "not_checked", "status": "not_loaded", "unit_path": unit})
		checkCalls("")
		return
	}

	domainID := fmt.Sprintf("gui/%d", os.Getuid())
	bootstrap := "bootstrap\n" + domainID + "\n" + unit + "\n"
	printJob := "print\n" + domainID + "/" + label + "\n"
	bootout := "bootout\n" + domainID + "/" + label + "\n"
	t.Setenv("FAKE_LAUNCHCTL_FAIL", "bootstrap")
	run("install", "synthetic bootstrap failure", nil)
	checkRemoved()
	// A rejected bootstrap does not prove ownership of an existing job.
	checkCalls(bootstrap)

	// Simulate readiness only after registration. Use this test's own process
	// identity; no child service, signal, or lookup of an unrelated PID.
	t.Setenv("FAKE_LAUNCHCTL_FAIL", "")
	ready := store.Run{PrimaryRef: ref, Kind: "pipe", PID: os.Getpid(), Source: "launchd", Status: "ready"}
	installWithSyntheticRun(t, state, ready, nil, func() {
		run("install", "", map[string]any{"status": "ready", "pid": float64(ready.PID), "label": label})
	})
	for _, path := range []string{unit, filepath.Join(data, "logs", "pipe-demo.log")} {
		if info, err := os.Lstat(path); err != nil || info.Mode() != 0o600 {
			t.Fatalf("expected private regular file at %s: %v, %v", path, info, err)
		}
	}
	run("install", "already has a supervisor", nil)
	checkCalls(bootstrap)
	run("status", "", map[string]any{"status": "ready", "manager_status": "loaded", "runtime_source": "launchd", "pid": float64(ready.PID), "unit_path": unit, "label": label})
	t.Setenv("FAKE_LAUNCHCTL_FAIL", "print")
	run("status", "", map[string]any{"status": "not_loaded", "manager_status": "not_loaded"})
	checkCalls(printJob + printJob)
	t.Setenv("FAKE_LAUNCHCTL_FAIL", "bootout")
	run("uninstall", "synthetic bootout failure", nil)
	if _, err := os.Lstat(unit); err != nil {
		t.Fatal(err)
	}
	run("status", "", map[string]any{"status": "ready", "manager_status": "loaded"})

	checkCalls(bootout + printJob)

	// A live degraded run is neither ready for install nor a crash loop.
	degraded := ready
	degraded.Status = "degraded"
	if err := state.PutRun(ctx, degraded); err != nil {
		t.Fatal(err)
	}
	waitCtx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	if _, err := waitSupervisorReady(waitCtx, state, ref); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("expected readiness to keep waiting for degraded run, got %v", err)
	}
	run("status", "", map[string]any{"status": "degraded", "runtime_status": "degraded", "manager_status": "loaded"})
	checkCalls(printJob)

	// A mismatched generation must not count as ready or block removal.
	ready.ProcessIdentity = "stale"
	if err := state.PutRun(ctx, ready); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_LAUNCHCTL_FAIL", "")
	run("status", "", map[string]any{"status": "crash_loop_suspected", "manager_status": "loaded"})
	run("uninstall", "", map[string]any{"status": "removed"})
	checkRemoved()
	if _, err := state.Run(ctx, ref); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("stale run not removed: %v", err)
	}
	checkCalls(printJob + bootout)

	// Cancel readiness only after the degraded run is registered. Failed
	// bootout means KeepAlive may still own the job; uninstall must be retryable.
	t.Setenv("FAKE_LAUNCHCTL_FAIL", "bootout")
	installCtx, cancelInstall := context.WithCancel(ctx)
	defer cancelInstall()
	installWithSyntheticRun(t, state, degraded, cancelInstall, func() {
		var out, stderr bytes.Buffer
		app := App{Out: &out, Err: &stderr}
		err := app.Run(installCtx, []string{"supervise", "install", ref, "--json"})
		if !errors.Is(err, context.Canceled) || out.Len() != 0 ||
			!strings.Contains(err.Error(), "synthetic bootout failure") ||
			!strings.Contains(err.Error(), "supervise uninstall "+ref) {
			t.Errorf("missing rollback failure or retry guidance: %v, stdout=%q", err, out.String())
		}
	})
	checkCalls(bootstrap + bootout)
	if _, err := os.Lstat(unit); err != nil {
		t.Errorf("lost plist after failed rollback: %v", err)
	}
	run("status", "", map[string]any{"status": "degraded", "label": label, "unit_path": unit})
	degraded.ProcessIdentity = "stale"
	if err := state.PutRun(ctx, degraded); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_LAUNCHCTL_FAIL", "")
	run("uninstall", "", map[string]any{"status": "removed"})
	checkRemoved()
	checkCalls(printJob + bootout)
}

func installWithSyntheticRun(t *testing.T, state *store.Store, synthetic store.Run, afterRun, install func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	defer func() {
		cancel()
		<-done
	}()
	go func() {
		defer close(done)
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_, err := state.Supervisor(ctx, synthetic.PrimaryRef)
				if errors.Is(err, domain.ErrNotFound) {
					continue
				}
				if err == nil {
					err = state.PutRun(ctx, synthetic)
				}
				if err != nil {
					t.Error(err)
				} else if afterRun != nil {
					afterRun()
				}
				return
			}
		}
	}()
	install()
}
