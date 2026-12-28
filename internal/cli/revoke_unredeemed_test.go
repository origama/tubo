package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/origama/tubo/internal/accesslease"
	"github.com/origama/tubo/internal/reachability"
	"github.com/origama/tubo/internal/store"
)

// TestRevokeUnredeemedExactInviteByToken: an unredeemed exact invite has no
// persisted redemption evidence, but the owner holds the invite credential
// itself. `revoke invite <full-token>` must classify it as exact.invite under
// the invite's exact Pipe audience — the exact row the redemption path
// checks — never as a scoped share.invite revocation the exact path ignores.
func TestRevokeUnredeemedExactInviteByToken(t *testing.T) {
	t.Run("argv", func(t *testing.T) { checkUnredeemedInvite(t, false) })
	t.Run("stdin", func(t *testing.T) { checkUnredeemedInvite(t, true) })
}

func checkUnredeemedInvite(t *testing.T, stdin bool) {
	home := t.TempDir()
	t.Setenv("TUBO_HOME", home)
	ctx := context.Background()

	// Real `share` flow against a running owner run yields a genuine exact
	// invite token (also provisions the owner/exact authority keys).
	prepareSharePipe(t, ctx, shareTestDNSRelay, true, nil)
	provider := mustProvider(t, shareTestDNSRelay)
	var out bytes.Buffer
	app := App{
		Out: &out,
		Err: &bytes.Buffer{},
		resolveDefault: func(context.Context) (p *reachability.Provider, e error) {
			return provider, nil
		},
	}
	if err := app.Run(ctx, []string{"share", "pipe/shared", "--json"}); err != nil {
		t.Fatal(err)
	}
	var result struct {
		PipeID string `json:"pipe_id"`
		Invite string `json:"invite"`
	}
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatalf("share output: %v", err)
	}
	invite, err := accesslease.DecodeInvite(result.Invite)
	if err != nil {
		t.Fatal(err)
	}

	revoke := func(token string) error {
		out.Reset()
		args := []string{"revoke", "invite", token}
		if stdin {
			args[2] = "--token-stdin"
			app.In = bytes.NewBufferString(token + "\r\n")
		}
		return app.Run(ctx, args)
	}
	for name, change := range map[string]func(*accesslease.ExactInvite){
		"jti":      func(i *accesslease.ExactInvite) { i.JTI = "jti_changed" },
		"audience": func(i *accesslease.ExactInvite) { i.AudiencePipeID = "pip_changed" },
		"binding":  func(i *accesslease.ExactInvite) { i.Binding = "invalid" },
		"unsigned": func(i *accesslease.ExactInvite) { i.Signature = "" },
		"one_time": func(i *accesslease.ExactInvite) { i.OneTime = false },
	} {
		bad := invite
		change(&bad)
		token, err := accesslease.EncodeInvite(bad)
		if err != nil {
			t.Fatal(err)
		}
		if err := revoke(token); err == nil || !strings.Contains(err.Error(), "invalid_input") || strings.Contains(err.Error(), token) || out.Len() != 0 {
			t.Fatalf("%s: malformed invite accepted or disclosed", name)
		}
		state, err := store.Open(ctx)
		if err != nil {
			t.Fatal(err)
		}
		revoked, err := state.IsRevoked(ctx, bad.AudiencePipeID, "exact.invite", bad.JTI)
		state.Close()
		if err != nil || revoked {
			t.Fatalf("%s: unexpected revocation or read failure", name)
		}
	}
	t.Run("not the owner", func(t *testing.T) {
		t.Setenv("TUBO_HOME", t.TempDir())
		if err := revoke(result.Invite); err == nil || out.Len() != 0 {
			t.Fatal("reported revocation outside owner state")
		}
	})
	// Expiry prevents redemption but does not prevent revoking the signed JTI.
	if stdin {
		app.now = func() time.Time { return invite.ExpiresAt.Add(time.Minute) }
	}
	if err := revoke(result.Invite); err != nil {
		t.Fatalf("revoke unredeemed exact invite by token: %v", err)
	}
	if bytes.Contains(out.Bytes(), []byte(result.Invite)) || bytes.Contains(app.Err.(*bytes.Buffer).Bytes(), []byte(result.Invite)) {
		t.Fatal("revocation printed an invite")
	}

	state, err := store.Open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	revoked, err := state.IsRevoked(ctx, result.PipeID, "exact.invite", invite.JTI)
	if err != nil || !revoked {
		t.Fatalf("unredeemed exact invite not fenced for redemption: revoked=%v %v", revoked, err)
	}
	// No scoped share.invite row may exist for the JTI.
	if scoped, serr := state.IsRevoked(ctx, "solar/default", "share.invite", invite.JTI); serr == nil && scoped {
		t.Fatal("exact invite revocation leaked into scoped share.invite family")
	}
}
