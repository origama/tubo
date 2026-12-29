package bootstraprotation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/origama/tubo/internal/cli"
	"github.com/origama/tubo/internal/domain"
	"github.com/origama/tubo/internal/node"
	"github.com/origama/tubo/internal/runtime"
	"github.com/theupdateframework/go-tuf/v2/metadata"
)

const loopback = "/ip4/127.0.0.1/tcp/0"

// Only the test executable understands these fixture variables. Invoke the real
// CLI dispatch, including its os.Executable re-entry for detached Pipe owners.
func TestMain(m *testing.M) {
	if os.Getenv("TUBO_TEST_ROTATION_CLI") != "1" {
		os.Exit(m.Run())
	}
	// Bound detached lifetimes even if the test driver is interrupted.
	lifetime, end := context.WithTimeout(context.Background(), 2*time.Minute)
	ctx, cancel := signal.NotifyContext(lifetime, os.Interrupt, syscall.SIGTERM)
	c := client{dir: os.Getenv("TUBO_TEST_TRUST_DIR"), peer: os.Getenv("TUBO_TEST_RELAY_ID")}
	a := cli.App{In: os.Stdin, Out: os.Stdout, Err: os.Stderr,
		Network: runtime.Network{Bootstrap: c.source, HostListen: []string{loopback}}}
	err := a.Run(ctx, os.Args[1:])
	cancel()
	end()
	if errors.Is(err, domain.ErrNotFound) {
		os.Exit(3)
	}
	if err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

type installation struct {
	client
	home string
}

func (i installation) run(t *testing.T, input []byte, args ...string) ([]byte, error) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Env = []string{"TUBO_TEST_ROTATION_CLI=1", "TUBO_TEST_TRUST_DIR=" + i.dir,
		"TUBO_TEST_RELAY_ID=" + i.peer, "HOME=" + i.home, "TUBO_HOME=" + filepath.Join(i.home, "app"),
		"PATH=/usr/bin:/bin", "GORACE=atexit_sleep_ms=0"}
	cmd.Stdin = bytes.NewReader(input)
	return cmd.Output()
}

func (i installation) must(t *testing.T, input []byte, args ...string) []byte {
	t.Helper()
	out, err := i.run(t, input, args...)
	if err != nil {
		t.Fatalf("%s failed: %v", args[0], err)
	}
	return out
}

func (i installation) stopAfter(t *testing.T, ref string) {
	// Unlike stop, rm --force waits for the exact child to exit before
	// removing the disposable Pipe. Cleanup must not require bootstrap.
	t.Cleanup(func() {
		if _, err := i.run(t, nil, "rm", ref, "--force"); err != nil {
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 3 {
				t.Errorf("fixture cleanup of %s failed: %v", ref, err)
			}
		}
		// Detached children report races to their own redirected stderr.
		path := filepath.Join(i.home, "app", "logs", strings.ReplaceAll(ref, "/", "-")+".log")
		data, err := os.ReadFile(path)
		if err != nil && !os.IsNotExist(err) {
			t.Errorf("cannot check %s race output: %v", ref, err)
		}
		if bytes.Contains(data, []byte("WARNING: DATA RACE")) {
			t.Errorf("race detected in detached %s", ref)
		}
	})
}

func (i installation) checkDeadline(t *testing.T, want string) {
	t.Helper()
	out := i.must(t, nil, "doctor", "--bootstrap-only", "--json")
	var report struct {
		Checks []struct {
			ExpiresAt string `json:"expires_at"`
			Status    string
		}
	}
	if json.Unmarshal(out, &report) != nil || len(report.Checks) != 1 || report.Checks[0].ExpiresAt != want || (want == "" && report.Checks[0].Status != "warning") {
		t.Fatal("doctor did not report the selected trust chain's effective expiry")
	}
}

func TestRotatedCLIExactHTTP(t *testing.T) {
	hop, err := node.Open(t.Context(), node.Options{KeyFile: filepath.Join(t.TempDir(), "fixture.key"), Listen: []string{loopback}, RelayService: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { hop.Close() })
	if len(hop.Addrs()) != 1 || !strings.HasPrefix(hop.Addrs()[0].String(), "/ip4/127.0.0.1/tcp/") {
		t.Fatal("test relay must be loopback only")
	}
	id, addr := hop.ID().String(), hop.Addrs()[0].String()
	var requests atomic.Int32
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		io.WriteString(w, "bootstrap-ok")
	}))
	t.Cleanup(origin.Close)
	old, next := newKeys(t), newKeys(t)
	owner := installation{client: provision(t, old), home: t.TempDir()}
	guest := installation{client: provision(t, old), home: t.TempDir()}
	owner.peer, guest.peer = id, id
	end := time.Now().UTC().Add(30 * 24 * time.Hour).Truncate(time.Second)
	initial := publish(t, old, 1, old.issueAt(t, id, addr, end))
	rotated := publish(t, next, 2, next.issueAt(t, id, addr, end))
	rotated["2.root.json"] = next.root(t, 2, old.roots[:2], next.roots[:2])
	for _, i := range []installation{owner, guest} {
		if err := i.refresh(t.Context(), initial); err != nil {
			t.Fatal(err)
		}
	}
	owner.stopAfter(t, "pipe/origin")
	owner.must(t, nil, "attach", origin.URL, "--name", "origin", "-d")
	// Rotate both clients while the publisher stays up. Shut down each
	// mirror before launching the next command: the CLI reads only the cache.
	for _, i := range []installation{owner, guest} {
		if err := i.fromLoopback(t.Context(), func(w http.ResponseWriter, r *http.Request) {
			data, ok := rotated[strings.TrimPrefix(r.URL.Path, "/")]
			if !ok {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write(data)
		}); err != nil {
			t.Fatal(err)
		}
	}
	stamp, err := metadata.Timestamp().FromBytes(rotated["timestamp.json"])
	if err != nil {
		t.Fatal(err)
	}
	guest.checkDeadline(t, stamp.Signed.Expires.UTC().Format(time.RFC3339))
	if _, err := os.Stat(filepath.Join(guest.home, "app")); !os.IsNotExist(err) {
		t.Fatal("offline doctor initialized application state")
	}
	invite := owner.must(t, nil, "share", "pipe/origin")
	guest.stopAfter(t, "pipe/west")
	out := guest.must(t, invite, "connect", "--token-stdin", "--local", "127.0.0.1:0", "--name", "west", "-d", "--json")
	var result struct{ Local string }
	if json.Unmarshal(out, &result) != nil || !strings.HasPrefix(result.Local, "127.0.0.1:") {
		t.Fatal("bad listener")
	}
	httpClient := http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	fetch := func(address string) bool {
		if !strings.HasPrefix(address, "127.0.0.1:") {
			t.Fatal("listener is not on loopback")
		}
		resp, err := httpClient.Get("http://" + address + "/")
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(io.LimitReader(resp.Body, 64))
		return err == nil && resp.StatusCode == 200 && string(body) == "bootstrap-ok"
	}
	if !fetch(result.Local) {
		t.Fatal("wrong HTTP response")
	}
	guest.must(t, nil, "restart", "pipe/west")
	var view struct{ Listen string }
	if err := json.Unmarshal(guest.must(t, nil, "inspect", "pipe/west", "--json"), &view); err != nil || !fetch(view.Listen) {
		t.Fatal("HTTP failed after restart without invite")
	}
	owner.must(t, nil, "revoke", "pipe-access", "pipe/origin")
	if fetch(view.Listen) || requests.Load() != 2 {
		t.Fatal("unexpected fixture traffic after revocation")
	}
	// A running private fixture must not authorize minting via an older pin
	// when updated metadata is lost. Stopping it must still work.
	if err := os.Remove(filepath.Join(owner.dir, trustFile)); err != nil {
		t.Fatal(err)
	}
	owner.checkDeadline(t, "")
	if out, err := owner.run(t, nil, "share", "pipe/origin"); err == nil || len(out) != 0 {
		t.Fatal("share succeeded without current trust")
	}
}
