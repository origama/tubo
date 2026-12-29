package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/origama/tubo/internal/domain"
)

func TestConcurrentMembershipPinsFirstIssuer(t *testing.T) {
	t.Setenv("TUBO_HOME", t.TempDir())
	ctx := t.Context()
	state, err := Open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	const scope = "solar/default"
	start := make(chan struct{})
	type result struct {
		value Membership
		err   error
	}
	results := make(chan result, 2)
	for _, issuer := range []string{"first", "second"} {
		go func() {
			v := Membership{Scope: scope, AuthorityPublic: issuer, AuthorityAddress: issuer, Role: "viewer"}
			<-start
			results <- result{v, state.PutMembership(ctx, v)}
		}()
	}
	close(start)
	winner, loser := <-results, <-results
	if winner.err != nil {
		winner, loser = loser, winner
	}
	if winner.err != nil || loser.err == nil || !strings.HasPrefix(loser.err.Error(), "conflict:") {
		t.Fatal("expected exactly one membership commit and one issuer conflict")
	}
	if stored, err := state.Membership(ctx, scope); err != nil || stored != winner.value {
		t.Fatal("winning membership was replaced")
	}
	winner.value.Role = "member"
	if err := state.PutMembership(ctx, winner.value); err != nil {
		t.Fatal(err)
	}
	if stored, err := state.Membership(ctx, scope); err != nil || stored != winner.value {
		t.Fatal("same issuer could not update membership")
	}
}

func TestRefuseSymlinkedStateDirectories(t *testing.T) {
	for _, name := range []string{"secrets", "logs", "run"} {
		home := t.TempDir()
		t.Setenv("TUBO_HOME", home)
		outside := t.TempDir()
		if err := os.Chmod(outside, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(home, name)); err != nil {
			t.Fatal(err)
		}
		if state, err := Open(context.Background()); err == nil {
			state.Close()
			t.Errorf("accepted symlinked %s", name)
		}
		if info, err := os.Stat(outside); err != nil || info.Mode().Perm() != 0o755 {
			t.Error("changed unrelated directory mode")
		}
	}
}

func TestOverlayOnlyMissingConfigAllowsPublicBootstrap(t *testing.T) {
	home := t.TempDir()
	t.Setenv("TUBO_HOME", home)
	ctx := context.Background()
	state, err := Open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	if _, _, _, err := state.Overlay(ctx); !errors.Is(err, domain.ErrNotFound) {
		t.Fatal("absent config should allow public bootstrap")
	}
	const header = "version: 1\ncurrent_context: default\n"
	path := filepath.Join(home, "config.yaml")
	if err := os.Symlink("missing.yaml", path); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := state.Overlay(ctx); err == nil || errors.Is(err, domain.ErrNotFound) {
		t.Error("broken config link allowed public bootstrap")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"malformed":          "invalid: [",
		"missing context":    header,
		"incomplete overlay": header + "contexts: {default: {overlay: {}}}\n",
		"multiple documents": header + "contexts: {default: {overlay: {relays: [relay], swarm_key_file: key}}}\n---\nextra: 1\n",
	} {
		t.Run(name, func(t *testing.T) {
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, _, _, err := state.Overlay(ctx); err == nil || errors.Is(err, domain.ErrNotFound) {
				t.Error("invalid config did not fail closed")
			}
			if name == "multiple documents" {
				if err := state.PutOverlay(ctx, "relay", "key", "private"); err == nil {
					t.Error("discarded extra YAML document")
				}
				if got, err := os.ReadFile(path); err != nil || string(got) != content {
					t.Error("changed invalid config")
				}
			}
		})
	}
}
