package bootstraprotation

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/theupdateframework/go-tuf/v2/metadata"
	"github.com/theupdateframework/go-tuf/v2/metadata/config"
)

// Exercise the real go-tuf HTTP fetcher, not a public mirror. The only possible
// origin is the test server and its TLS certificate is explicitly trusted.
func (c client) fromLoopback(ctx context.Context, handler http.HandlerFunc) error {
	s := httptest.NewTLSServer(handler)
	defer s.Close()
	cfg, err := config.New(s.URL, nil)
	if err != nil {
		return err
	}
	hc := s.Client()
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	hc.Timeout = 3 * time.Second
	if err := cfg.SetDefaultFetcherHTTPClient(hc); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return c.update(ctx, cfg)
}

func TestLoopbackTLS(t *testing.T) {
	k := newKeys(t)
	c := provision(t, k)
	now := time.Now().UTC().Truncate(time.Second)
	end := now.Add(14 * 24 * time.Hour)
	repo := publish(t, k, 1, k.issue(t, c.peer, end))
	serve := func(files mirror) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			data, exists := files[strings.TrimPrefix(r.URL.Path, "/")]
			if !exists {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write(data)
		}
	}
	if err := c.fromLoopback(t.Context(), serve(repo)); err != nil {
		t.Fatal(err)
	}
	stamp := stampOnly(t, repo, k.roles[metadata.TIMESTAMP], now.Add(6*24*time.Hour))
	if err := c.fromLoopback(t.Context(), serve(stamp)); err != nil {
		t.Fatal(err)
	}
	// A redirected metadata request must not be followed, even on the same host.
	err := c.fromLoopback(t.Context(), func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/2.root.json" {
			t.Error("followed metadata redirect")
			http.NotFound(w, r)
			return
		}
		http.Redirect(w, r, "/unexpected", http.StatusFound)
	})
	var status *metadata.ErrDownloadHTTP
	if !errors.As(err, &status) || status.StatusCode != http.StatusFound {
		t.Fatalf("redirect: %v", err)
	}
	err = c.fromLoopback(t.Context(), func(w http.ResponseWriter, r *http.Request) {
		w.(http.Flusher).Flush() // unknown-length response
		_, _ = w.Write(make([]byte, maxMetadata+1))
	})
	if !errors.Is(err, &metadata.ErrDownloadLengthMismatch{}) {
		t.Fatalf("oversized response: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err = c.fromLoopback(ctx, func(w http.ResponseWriter, r *http.Request) {
		cancel()
		<-r.Context().Done()
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled refresh: %v", err)
	}
	if b, err := c.offlineAt(t.Context(), now.Add(48*time.Hour)); err != nil || !b.NotAfter.Equal(end) {
		t.Fatalf("cache after failed refreshes: %v", err)
	}
}
