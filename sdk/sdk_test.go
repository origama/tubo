package sdk_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	appRuntime "github.com/origama/tubo/internal/runtime"
	"github.com/origama/tubo/internal/store"
	"github.com/origama/tubo/sdk"
)

// relay starts a private in-process relay and returns its overlay.
func relay(t *testing.T) *sdk.PrivateOverlay {
	t.Helper()
	dir := t.TempDir()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	keyFile := filepath.Join(dir, "swarm.key")
	if err := os.WriteFile(keyFile, []byte("/key/swarm/psk/1.0.0/\n/base16/\n"+hex.EncodeToString(key)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	state, err := store.OpenAt(t.Context(), filepath.Join(dir, "relay"))
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	_ = l.Close()
	addr := fmt.Sprintf("/ip4/127.0.0.1/tcp/%d", port)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- appRuntime.RunRelayWith(ctx, state, addr, addr, keyFile, "", true)
	}()
	var finished bool
	t.Cleanup(func() {
		cancel()
		if !finished {
			<-done
		}
		_ = state.Close()
	})
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if run, err := state.Run(ctx, "relay/default"); err == nil && run.Status == "ready" {
			return &sdk.PrivateOverlay{Relay: run.Address, SwarmKeyFile: keyFile}
		}
		select {
		case err := <-done:
			finished = true
			t.Fatalf("relay exited: %v", err)
		case <-time.After(50 * time.Millisecond):
		}
	}
	t.Fatal("relay not ready")
	return nil
}

func open(t *testing.T, overlay *sdk.PrivateOverlay, ttl time.Duration) *sdk.Node {
	t.Helper()
	n, err := sdk.Open(t.Context(), sdk.Config{
		Home: t.TempDir(), Overlay: overlay, LeaseTTL: ttl,
		ListenAddrs: []string{"/ip4/127.0.0.1/tcp/0"}, ReadyTimeout: 20 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })
	return n
}

func get(t *testing.T, url string) (int, string) {
	t.Helper()
	c := &http.Client{Timeout: 10 * time.Second}
	resp, err := c.Get(url)
	if err != nil {
		return 0, err.Error()
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// TestJourneyAInProcess runs the full exact-share journey with two embedded
// Nodes on separate homes and no process environment, signals or re-exec.
func TestJourneyAInProcess(t *testing.T) {
	overlay := relay(t)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "hello-from-origin")
	}))
	defer origin.Close()

	owner, consumer := open(t, overlay, 3*time.Second), open(t, overlay, 0)
	pub, err := owner.Attach(t.Context(), sdk.AttachOptions{Name: "docs", Target: origin.URL})
	if err != nil {
		t.Fatalf("attach: %v", err)
	}
	inv, err := pub.Share(t.Context())
	if err != nil {
		t.Fatalf("share: %v", err)
	}
	if inv.Token == "" || inv.PipeID != pub.PipeID() {
		t.Fatalf("bad invite %#v", inv)
	}

	conn, err := consumer.Connect(t.Context(), sdk.ConnectOptions{Invite: inv.Token})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer conn.Close()
	if code, body := get(t, "http://"+conn.Addr()+"/"); code != 200 || body != "hello-from-origin" {
		t.Fatalf("through tubo: %d %q", code, body)
	}

	// Invite is one-time: a second consumer cannot redeem it.
	third := open(t, overlay, 0)
	if _, err := third.Connect(t.Context(), sdk.ConnectOptions{Invite: inv.Token}); !errors.Is(err, sdk.ErrDenied) {
		t.Fatalf("reused invite: want ErrDenied, got %v", err)
	}

	// Close releases the port.
	addr := conn.Addr()
	conn.Close()
	if code, _ := get(t, "http://"+addr+"/"); code != 0 {
		t.Fatal("listener still reachable after Close")
	}

	// Reconnect with the durable relationship, no new invite.
	again, err := consumer.Connect(t.Context(), sdk.ConnectOptions{PipeID: inv.PipeID})
	if err != nil {
		t.Fatalf("reconnect without invite: %v", err)
	}
	defer again.Close()
	if code, body := get(t, "http://"+again.Addr()+"/"); code != 200 || body != "hello-from-origin" {
		t.Fatalf("reconnect: %d %q", code, body)
	}

	// Owner revokes. The epoch fences every lease issued before it: once the
	// current short-lived lease lapses, renewal is denied and no new session
	// reaches the origin.
	if err := pub.RevokeAccess(t.Context()); err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Second)
	if code, body := get(t, "http://"+again.Addr()+"/"); code == 200 {
		t.Fatalf("traffic succeeded after revoke: %q", body)
	}
}

func TestConnectRejectsNonLoopbackListen(t *testing.T) {
	n := open(t, nil, 0)
	for _, l := range []string{"0.0.0.0:0", "192.168.1.5:80", "example.com:80", "junk"} {
		if _, err := n.Connect(t.Context(), sdk.ConnectOptions{PipeID: "pip_x", Listen: l}); !errors.Is(err, sdk.ErrInvalidInput) {
			t.Fatalf("listen %q: want ErrInvalidInput, got %v", l, err)
		}
	}
}

func TestOperationsAfterCloseFail(t *testing.T) {
	n, err := sdk.Open(t.Context(), sdk.Config{Home: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}
	if err := n.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if _, err := n.Attach(t.Context(), sdk.AttachOptions{Name: "x", Target: "http://127.0.0.1:1"}); !errors.Is(err, sdk.ErrClosed) {
		t.Fatalf("want ErrClosed, got %v", err)
	}
}

func TestAttachValidatesTarget(t *testing.T) {
	n := open(t, nil, 0)
	for _, target := range []string{"", "ftp://h:1", "http://h", "http://h:1/path", "http://u:p@h:1"} {
		if _, err := n.Attach(t.Context(), sdk.AttachOptions{Name: "x", Target: target}); !errors.Is(err, sdk.ErrInvalidInput) {
			t.Fatalf("target %q: want ErrInvalidInput, got %v", target, err)
		}
	}
}

func TestIndependentHomes(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	na, err := sdk.Open(t.Context(), sdk.Config{Home: a})
	if err != nil {
		t.Fatal(err)
	}
	defer na.Close()
	nb, err := sdk.Open(t.Context(), sdk.Config{Home: b})
	if err != nil {
		t.Fatal(err)
	}
	defer nb.Close()
}
