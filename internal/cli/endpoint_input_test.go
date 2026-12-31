package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCreateRejectsInvalidEndpointsBeforePersistence(t *testing.T) {
	state, ctx := openPipeViewState(t)
	var output bytes.Buffer
	app := App{Out: &output, Err: &output}
	for _, args := range [][]string{
		{"service", "create", "web", "--target", "http://127.0.0.1:7890/admin"},
		{"service", "create", "db", "--target", "tcp://127.0.0.1:99999"},
		{"pipe", "create", "bad", "--target", "service/web", "--ingress", "local://not-valid"},
	} {
		err := app.runCommandForTest(t, ctx, state, args)
		if err == nil || !strings.HasPrefix(err.Error(), "invalid_input:") {
			t.Errorf("%v: expected invalid_input, got %v", args, err)
		}
	}
	if services, err := state.Services(ctx); err != nil || len(services) != 0 {
		t.Errorf("services after rejection: %d, err: %v", len(services), err)
	}
	if pipes, err := state.Pipes(ctx); err != nil || len(pipes) != 0 {
		t.Errorf("pipes after rejection: %d, err: %v", len(pipes), err)
	}
	if _, err := os.Stat(state.SecretPath("pipes", "bad.key")); !os.IsNotExist(err) {
		t.Errorf("expected no owner key, got %v", err)
	}
	if output.Len() != 0 {
		t.Error("invalid input produced output")
	}
}

func TestServiceSpecEndpointInput(t *testing.T) {
	for _, target := range []string{
		"http://127.0.0.1:7890/", "https://api-2.example.test:443", "tcp://localhost:1",
		"tcp://[::1]:65535/", "http://[fe80::1%25en0]:80", "unix:///tmp/test%20socket.sock",
	} {
		spec, err := serviceSpec("web", target)
		if err != nil || spec.Target != target {
			t.Errorf("valid target %q: got %q, %v", target, spec.Target, err)
		}
	}
	for _, target := range []string{
		"http://localhost", "https://localhost:", "tcp://:123", "tcp://localhost:0", "http://localhost:65536",
		"tcp://localhost:not-a-port", "http://[broken]:443", "http://::1:443", "tcp://999.1.2.3:80",
		"unix:///", "unix://server/tmp/socket", "unix:///tmp/socket%00", "unix:///tmp/socket?private-marker",
		"http://user:private-marker@localhost:80", "tcp://private-marker@localhost:80", "http://private-marker:bad",
		"http://localhost:80/?", "http://localhost:80#", "https://localhost:443/?private-marker",
		"tcp://localhost:80#private-marker", "tcp://localhost:80/private-marker", "https://localhost:443/%2F",
	} {
		_, err := serviceSpec("web", target)
		if err == nil || !strings.HasPrefix(err.Error(), "invalid_input:") || strings.Contains(err.Error(), "private-marker") {
			t.Errorf("expected private input error for %q, got %v", target, err)
		}
	}
}

func TestLocalIngressAcceptsValidListeners(t *testing.T) {
	for _, addr := range []string{"localhost:1234", "127.0.0.1:0", "[::1]:0", "[fe80::1%en0]:65535", "web-1.example.test.:80"} {
		t.Run(addr, func(t *testing.T) {
			state, ctx := openPipeViewState(t)
			var output bytes.Buffer
			app := App{Out: &output, Err: &output}
			if err := app.runCommandForTest(t, ctx, state, []string{"pipe", "create", "web", "--target", "pipe/pip_remote", "--ingress", "local://" + addr}); err != nil {
				t.Fatal(err)
			}
			pipes, err := state.Pipes(ctx)
			if err != nil || len(pipes) != 1 || pipes[0].Ingress.Listen != addr {
				t.Fatalf("listener not preserved: %v, %v", pipes, err)
			}
		})
	}
}

func TestAttachAndConnectRejectEndpointsBeforeUseCasesOrReachability(t *testing.T) {
	state, ctx := openPipeViewState(t)
	var output bytes.Buffer
	app := App{Out: &output, Err: &output}
	// A broken overlay prevents public bootstrap even if ordering regresses.
	if err := os.WriteFile(filepath.Join(state.Home(), "config.yaml"), []byte("["), 0600); err != nil {
		t.Fatal(err)
	}
	app.UseCases = app.newUseCases(state)
	err := app.runCommandForTest(t, ctx, state, []string{"attach", "http://localhost:80/private-marker", "--name", "web"})
	if err == nil || !strings.Contains(err.Error(), "byte tunnel") || strings.Contains(err.Error(), "private-marker") {
		t.Fatalf("expected private byte tunnel error, got %v", err)
	}
	if services, err := state.Services(ctx); err != nil || len(services) != 0 {
		t.Fatalf("services after rejected attach: %d, err: %v", len(services), err)
	}
	for _, addr := range []string{"private-marker", ":0", "localhost:00", "localhost:", "localhost:+1", "localhost:65536", "bad host:80", "user@host:80", "::1:0", "[bad]:80", "[::1]:80/path"} {
		for _, args := range [][]string{
			{"connect", "--token", "private-marker", "--local", addr},
			{"connect", "--remote", "pip_x", "--local", addr},
			{"pipe", "create", "bad", "--target", "service/web", "--ingress", "local://" + addr},
		} {
			err := app.runCommandForTest(t, ctx, state, args)
			if err == nil || !strings.HasPrefix(err.Error(), "invalid_input:") || !strings.Contains(err.Error(), "host:port") || strings.Contains(err.Error(), "private-marker") {
				t.Errorf("%s: expected private listener error for %q, got %v", args[0], addr, err)
			}
		}
	}
	if output.Len() != 0 {
		t.Error("invalid input produced output")
	}
}
