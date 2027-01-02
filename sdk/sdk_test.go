package sdk_test

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/origama/tubo/sdk"
	"github.com/origama/tubo/sdk/sdktest"
)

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
	overlay := sdktest.Relay(t)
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
		t.Fatal("missing invite token or wrong Pipe ID")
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

func TestRepeatedStopPreservesReplacementRun(t *testing.T) {
	n := open(t, sdktest.Relay(t), 0)
	opt := sdk.AttachOptions{Name: "docs", Target: "http://127.0.0.1:8090"}
	first, err := n.Attach(t.Context(), opt)
	if err != nil {
		t.Fatal(err)
	}
	first.Stop()
	second, err := n.Attach(t.Context(), opt)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Stop()
	// A deferred cleanup on the old handle must not release the new claim.
	first.Stop()
	if _, err := n.Attach(t.Context(), opt); !errors.Is(err, sdk.ErrConflict) {
		t.Fatalf("duplicate attach after stale Stop: want ErrConflict, got %v", err)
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
