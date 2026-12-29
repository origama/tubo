package cli

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/origama/tubo/internal/authority"
	"github.com/origama/tubo/internal/domain"
)

func TestScopeJoinCannotReplaceNamespaceTrust(t *testing.T) {
	for _, local := range []bool{true, false} {
		state, ctx := openPipeViewState(t)
		scope := domain.Scope{Cluster: "solar", Namespace: "default"}
		namespace := state.SecretPath("namespaces", scope.Cluster, scope.Namespace, "current.secret")
		app := App{Out: &bytes.Buffer{}, Err: &bytes.Buffer{}}
		join := func(secret byte) error {
			_, signer, err := ed25519.GenerateKey(rand.Reader)
			if err != nil {
				t.Fatal(err)
			}
			token, err := authority.NewToken("membership.invite", scope, "invitee", "", time.Hour)
			if err != nil {
				t.Fatal(err)
			}
			token.NamespaceKey = base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{secret}, 32))
			token.Role, token.AuthorityAddress = "viewer", "fixture"
			if err := token.Sign(signer); err != nil {
				t.Fatal(err)
			}
			encoded, err := authority.Encode(token)
			if err != nil {
				t.Fatal(err)
			}
			app.In = strings.NewReader(encoded)
			return app.Run(ctx, []string{"scope", "join", "--token-stdin"})
		}
		if local {
			if err := app.Run(ctx, []string{"scope", "create", scope.String()}); err != nil {
				t.Fatal(err)
			}
		} else if err := join(1); err != nil {
			t.Fatal(err)
		}
		original, err := os.ReadFile(namespace)
		if err != nil {
			t.Fatal(err)
		}
		if err := join(2); err == nil || !strings.Contains(err.Error(), "conflict:") {
			t.Errorf("unrelated issuer accepted (local=%v)", local)
		}
		if got, err := os.ReadFile(namespace); err != nil || !bytes.Equal(got, original) {
			t.Errorf("namespace changed (local=%v)", local)
		}
	}
}

func TestNamespaceRejectsSymlinkParents(t *testing.T) {
	for _, part := range []string{"namespaces", "namespaces/solar", "namespaces/solar/default"} {
		state, ctx := openPipeViewState(t)
		outside := t.TempDir()
		if err := os.Chmod(outside, 0o755); err != nil {
			t.Fatal(err)
		}
		link := state.SecretPath(part)
		if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, link); err != nil {
			t.Fatal(err)
		}
		app := App{Out: &bytes.Buffer{}, Err: &bytes.Buffer{}}
		if err := app.Run(ctx, []string{"scope", "create", "solar/default"}); err == nil {
			t.Errorf("accepted symlink at %s", part)
		}
		if info, err := os.Stat(outside); err != nil || info.Mode().Perm() != 0o755 {
			t.Error("changed outside directory mode")
		}
		if items, err := os.ReadDir(outside); err != nil || len(items) != 0 {
			t.Error("wrote outside state")
		}
	}
}

func TestScopeJoinAcceptsEitherInviteSource(t *testing.T) {
	for _, source := range []string{"--token-stdin", "--token=x"} {
		if _, err := parseCommandForTest(t, []string{"scope", "join", source}); err != nil {
			t.Fatalf("scope join rejected %s: %v", source, err)
		}
	}
}

func TestScopeJoinStdinRejectsInvalidSources(t *testing.T) {
	for _, tc := range []struct {
		name  string
		flags []string
		input string
	}{
		{"missing", nil, ""},
		{"conflict", []string{"--token-stdin", "--token=x"}, "marker"},
		{"duplicate", []string{"--token-stdin", "--token-stdin"}, "marker"},
		{"empty", []string{"--token-stdin"}, ""},
		{"multiple", []string{"--token-stdin"}, "marker\nsecond\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := filepath.Join(t.TempDir(), "unopened")
			t.Setenv("TUBO_HOME", home)
			var out bytes.Buffer
			app := App{In: strings.NewReader(tc.input), Out: &out, Err: &out}
			err := app.Run(context.Background(), append([]string{"scope", "join"}, tc.flags...))
			if err == nil || !strings.Contains(err.Error(), "invalid_input") || strings.Contains(err.Error(), "marker") || out.Len() != 0 {
				t.Fatal("invalid input accepted or exposed")
			}
			if _, err := os.Stat(home); !os.IsNotExist(err) {
				t.Fatal("invalid input opened state")
			}
		})
	}
}

func TestScopeJoinRequiresInviteSource(t *testing.T) {
	t.Setenv("TUBO_HOME", t.TempDir())
	var out bytes.Buffer
	app := App{Out: &out, Err: &out}
	err := app.Run(context.Background(), []string{"scope", "join"})
	if err == nil || !strings.Contains(err.Error(), "--token-stdin") || out.Len() != 0 {
		t.Fatal("expected missing source error with stdin guidance")
	}
}
