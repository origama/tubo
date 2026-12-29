package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/origama/tubo/internal/store"
)

func TestMissingOverlayDiagnostics(t *testing.T) {
	state, ctx := openPipeViewState(t)
	for _, args := range [][]string{{"config", "print"}, {"config", "validate"}, {"inspect", "overlay/default"}} {
		var out bytes.Buffer
		app := App{Out: &out, Err: &out}
		err := app.runCommandForTest(t, ctx, state, args)
		if err == nil || out.Len() != 0 || strings.Contains(err.Error(), state.Home()) || !strings.Contains(err.Error(), "public") || !strings.Contains(err.Error(), "join overlay") {
			t.Errorf("%v: expected public default and private join guidance without paths", args)
		}
	}
}

func TestJoinOverlayAndConfigValidateRejectInvalidInputs(t *testing.T) {
	state, ctx := openPipeViewState(t)
	key := state.SecretPath("good.key")
	unsafe := state.SecretPath("unsafe.key")
	bad := state.SecretPath("bad.key")
	for _, path := range []string{key, unsafe} {
		if err := (App{Out: io.Discard, Err: io.Discard}).Run(ctx, []string{"keygen", "swarm", "--out", path}); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(unsafe, 0o640); err != nil {
		t.Fatal(err)
	}
	const sentinel = "invalid-psk-sentinel"
	if err := os.WriteFile(bad, []byte(sentinel+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runViewCommand(t, state, "join", "overlay", "--relay", shareTestDNSRelay, "--swarm-key", key)
	if err := state.PutScope(ctx, store.Scope{Name: "solar/default", AuthorityPublic: "public"}); err != nil {
		t.Fatal(err)
	}
	runViewCommand(t, state, "scope", "use", "solar/default")
	validated := runViewCommand(t, state, "config", "validate", "--json")
	if !strings.Contains(validated, `"current_scope":"solar/default"`) || strings.Contains(validated, key) {
		t.Fatal("validated overlay should preserve scope and mask the swarm key path")
	}
	path := filepath.Join(state.Home(), "config.yaml")
	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, relay, key, want string }{
		{"malformed", "not-a-multiaddr", key, "relay"},
		{"missing peer", "/ip4/127.0.0.1/tcp/4001", key, "relay"},
		{"missing transport", "/p2p/" + shareTestRelayPeer, key, "relay"},
		{"no port", "/ip4/127.0.0.1/p2p/" + shareTestRelayPeer, key, "relay"},
		{"port zero", "/ip4/127.0.0.1/tcp/0/p2p/" + shareTestRelayPeer, key, "relay"},
		{"no host", "/tcp/4001/p2p/" + shareTestRelayPeer, key, "relay"},
		{"bare UDP", "/ip4/127.0.0.1/udp/4001/p2p/" + shareTestRelayPeer, key, "relay"},
		{"duplicate peer", shareTestDNSRelay + "/p2p/" + shareTestRelayPeer, key, "relay"},
		{"circuit", shareTestDNSRelay + "/p2p-circuit", key, "relay"},
		{"missing", shareTestIPRelay, state.SecretPath("missing.key"), "swarm key"},
		{"invalid", shareTestIPRelay, bad, "swarm key"},
		{"directory", shareTestIPRelay, state.Home(), "regular file"},
		{"unsafe", shareTestIPRelay, unsafe, "permissions"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(path, good, 0o600); err != nil {
				t.Fatal(err)
			}
			mustReject := func(args ...string) {
				t.Helper()
				var out bytes.Buffer
				app := App{Out: &out, Err: &out}
				err := app.runCommandForTest(t, ctx, state, args)
				if err == nil || !strings.Contains(err.Error(), tc.want) || out.Len() != 0 || strings.Contains(err.Error(), state.Home()) || strings.Contains(err.Error(), sentinel) {
					t.Errorf("%s: expected safe %s error, no output", args[0], tc.want)
				}
			}
			mustReject("join", "overlay", "--relay", tc.relay, "--swarm-key", tc.key, "--json")
			if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, good) {
				t.Error("rejected join changed config")
			}
			// Simulate a hand-edited file independently of join's preflight.
			if err := state.PutOverlay(ctx, tc.relay, tc.key, "private"); err != nil {
				t.Fatal(err)
			}
			mustReject("config", "validate", "--json")
			result := runViewCommand(t, state, "doctor", "--json")
			var report struct {
				Checks []doctorCheck `json:"checks"`
			}
			if json.Unmarshal([]byte(result), &report) != nil || len(report.Checks) == 0 || report.Checks[0].Name != "config" || report.Checks[0].Status != "warning" || strings.Contains(result, state.Home()) || strings.Contains(result, sentinel) {
				t.Error("expected safe doctor config warning")
			}
		})
	}
}
