package cli

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestInvalidOptionsBeforeState(t *testing.T) {
	// Point state at a regular file: accidentally opening the store must fail
	// before any network or listener can be acquired, even on regression.
	blocked := filepath.Join(t.TempDir(), "blocked")
	if err := os.WriteFile(blocked, nil, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TUBO_HOME", blocked)
	for _, args := range [][]string{
		{"connect", "--local", "127.0.0.1:0"},
		{"connect", "--local", "127.0.0.1:0", "--token=", "--remote", "pip_x"},
		{"connect", "--local", "127.0.0.1:0", "--token", "x", "--remote", "pip_x"},
		{"relay", "--listen", "/ip4/127.0.0.1/tcp/1", "--public-addr", "/ip4/127.0.0.1/tcp/1", "--swarm-key="},
		{"logs", "pipe/missing", "--json", "--follow"},
		{"logs", "pipe/missing", "--tail="},
		{"top", "--interval=", "--once"},
		{"get", "pipes", "--scope", "bad"},
		{"watch", "pipes", "--scope="},
		{"version", "--log-level="},
		{"version", "--log-level=bad", "--log-level", "info"},
		{"version", "--quiet", "-q"},
	} {
		var out bytes.Buffer
		err := (App{Out: &out, Err: io.Discard}).Run(t.Context(), args)
		if err == nil || !strings.HasPrefix(err.Error(), "invalid_input:") || out.Len() != 0 {
			t.Errorf("%v: expected usage error before state, got %v", args, err)
		}
	}
}

func TestQuietKeepsErrorWithoutTryHint(t *testing.T) {
	t.Setenv("TUBO_HOME", t.TempDir())
	for _, quiet := range []bool{false, true} {
		args := []string{"stop", "pipe/missing"}
		if quiet {
			args = append(args, "-q")
		}
		err := (App{Out: io.Discard, Err: io.Discard}).Run(t.Context(), args)
		if err == nil || !strings.Contains(err.Error(), "not_found:") || (Hint(err) == "") != quiet {
			t.Fatalf("quiet=%v: error %v, hint %q", quiet, err, Hint(err))
		}
	}
}

func TestPipeCreateRejectsIncompatibleOptionsBeforeOwnerKey(t *testing.T) {
	state, ctx := openPipeViewState(t)
	app := App{Out: io.Discard, Err: io.Discard}
	for _, flags := range []string{
		"local://127.0.0.1:0 --target service/web",
		"local://127.0.0.1:0 --target pipe/pip_x --scope solar/default",
		"local://127.0.0.1:0 --target pipe/pip_x --visibility private",
		"local://127.0.0.1:0 --target pipe/pip_x --access members",
		"tubo --target service/web",
		"tubo --target service/web --scope not-a-scope",
		"tubo --target service/web --scope solar/default --access invalid",
	} {
		args := append([]string{"pipe", "create", "bad", "--ingress"}, strings.Fields(flags)...)
		err := app.runCommandForTest(t, ctx, state, args)
		if err == nil || !strings.HasPrefix(err.Error(), "invalid_input:") {
			t.Errorf("%s: expected usage error, got %v", flags, err)
		}
		if _, err := os.Stat(state.SecretPath("pipes", "bad.key")); !os.IsNotExist(err) {
			t.Fatalf("%s: unexpected owner key: %v", flags, err)
		}
	}
}

func TestPublisherCannotReuseReservedRecipientIdentity(t *testing.T) {
	state, ctx := openPipeViewState(t)
	// A regression must not dial a public relay.
	if err := os.WriteFile(filepath.Join(state.Home(), "config.yaml"), []byte("["), 0600); err != nil {
		t.Fatal(err)
	}
	app := App{Out: io.Discard, Err: io.Discard}
	app.UseCases = app.newUseCases(state)
	const name = "connect-pip_abcdefghijklmnopqrstuvwxyz234567"
	for _, args := range [][]string{
		{"attach", "http://127.0.0.1:9999", "--name", " " + name + " "},
		{"pipe", "create", name, "--target", "service/web", "--ingress", "tubo", "--scope", "solar/default"},
	} {
		err := app.runCommandForTest(t, ctx, state, args)
		if err == nil || !strings.Contains(err.Error(), "reserved") {
			t.Errorf("%s: expected reserved name rejection, got %v", args[0], err)
		}
	}
	if services, err := state.Services(ctx); err != nil || len(services) != 0 {
		t.Fatalf("unexpected services: %d, %v", len(services), err)
	}
	if _, err := os.Stat(state.SecretPath("pipes", name+".key")); !os.IsNotExist(err) {
		t.Fatalf("unexpected publisher key: %v", err)
	}
}

type logWriterFunc func([]byte) (int, error)

func (fn logWriterFunc) Write(p []byte) (int, error) { return fn(p) }

func TestFollowDoesNotSkipAppendsWhilePrintingTail(t *testing.T) {
	state, ctx := openPipeViewState(t)
	const ref = "pipe/test"
	if err := seedLogFile(t, state, ref, "old\nfirst\n"); err != nil {
		t.Fatal(err)
	}
	path, err := resourceLogPath(state, ref)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var output bytes.Buffer
	app := App{Out: logWriterFunc(func(data []byte) (int, error) {
		if output.Len() == 0 {
			file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			if _, err := file.WriteString("second\n"); err != nil {
				t.Fatal(err)
			}
		} else {
			cancel()
		}
		return output.Write(data)
	}), Err: io.Discard}
	err = app.runCommandForTest(t, ctx, state, []string{"logs", ref, "--tail", "1", "-f"})
	if err != nil || output.String() != "first\nsecond\n" {
		t.Fatalf("follow got %q, err=%v", output.String(), err)
	}
}
