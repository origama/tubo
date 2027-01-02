package sdk_test

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/origama/tubo/sdk"
	"github.com/origama/tubo/sdk/sdktest"
)

type renewals struct {
	slog.Handler
	count atomic.Int32
}

func (r *renewals) Enabled(context.Context, slog.Level) bool { return true }
func (r *renewals) Handle(_ context.Context, record slog.Record) error {
	if strings.HasPrefix(record.Message, "exact lease renewed ") {
		r.count.Add(1)
	}
	return nil
}

func TestReconnectRenewalUsesNodeLogger(t *testing.T) {
	overlay := sdktest.Relay(t)
	owner := open(t, overlay, 2*time.Second)
	pub, err := owner.Attach(t.Context(), sdk.AttachOptions{Name: "docs", Target: "http://127.0.0.1:8090"})
	if err != nil {
		t.Fatal(err)
	}
	inv, err := pub.Share(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	log := &renewals{Handler: slog.DiscardHandler}
	consumer, err := sdk.Open(t.Context(), sdk.Config{Home: t.TempDir(), Overlay: overlay, Logger: slog.New(log)})
	if err != nil {
		t.Fatal(err)
	}
	defer consumer.Close()
	id, err := consumer.Accept(t.Context(), inv.Token)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(3 * time.Second)
	// The renewal happens in Connect, before the new runtime starts.
	conn, err := consumer.Connect(t.Context(), sdk.ConnectOptions{PipeID: id})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if got := log.count.Load(); got != 1 {
		t.Fatalf("reconnect renewals logged by Node: got %d, want 1", got)
	}
}

// Force distinct TCP connections: an HTTP keep-alive is not a new Pipe open.
// A burst following expiry should refresh the lease only once per runtime.
func TestConnectionSurvivesLeaseExpiry(t *testing.T) {
	overlay := sdktest.Relay(t)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "ok") }))
	defer origin.Close()
	owner := open(t, overlay, 2*time.Second)
	log := &renewals{Handler: slog.DiscardHandler}
	consumer, err := sdk.Open(t.Context(), sdk.Config{Home: t.TempDir(), Overlay: overlay, Logger: slog.New(log), ListenAddrs: []string{"/ip4/127.0.0.1/tcp/0"}})
	if err != nil {
		t.Fatal(err)
	}
	defer consumer.Close()
	pub, err := owner.Attach(t.Context(), sdk.AttachOptions{Name: "docs", Target: origin.URL})
	if err != nil {
		t.Fatal(err)
	}
	inv, err := pub.Share(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	conn, err := consumer.Connect(t.Context(), sdk.ConnectOptions{Invite: inv.Token})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	c := http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 10 * time.Second}
	for round := 0; round < 3; round++ {
		if round > 0 {
			time.Sleep(3 * time.Second)
		}
		var wg sync.WaitGroup
		start := make(chan struct{})
		for range 5 {
			wg.Go(func() {
				<-start
				res, err := c.Get("http://" + conn.Addr() + "/")
				if err != nil {
					t.Error(err)
					return
				}
				defer res.Body.Close()
				body, err := io.ReadAll(res.Body)
				if res.StatusCode != 200 || err != nil || string(body) != "ok" {
					t.Errorf("round %d: HTTP %d, read %v", round, res.StatusCode, err)
				}
			})
		}
		close(start)
		wg.Wait()
		if n := log.count.Load(); n != int32(round) {
			t.Fatalf("round %d: got %d total renewals", round, n)
		}
	}
}
