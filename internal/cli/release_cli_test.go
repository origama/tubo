package cli

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/origama/tubo/internal/domain"
	"github.com/origama/tubo/internal/store"
)

func TestStaleCleanupIsStandalone(t *testing.T) {
	state, ctx := openPipeViewState(t)
	const ref = "pipe/old"
	if err := state.PutRun(ctx, store.Run{PrimaryRef: ref, PID: os.Getpid(), ProcessIdentity: "old-process", Kind: "pipe", Status: "ready"}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	app := App{Out: &out, Err: &bytes.Buffer{}}
	for _, args := range [][]string{{"rm", ref, "--stale"}, {"rm", "--stale", "--force"}} {
		if err := app.runCommandForTest(t, ctx, state, args); err == nil || out.Len() != 0 {
			t.Fatal("ambiguous stale cleanup was accepted")
		}
	}
	if err := app.runCommandForTest(t, ctx, state, []string{"rm", "--stale", "--json"}); err != nil || !strings.Contains(out.String(), `"count":1`) {
		t.Fatalf("stale cleanup: %v", err)
	}
}

func TestRevokeRejectsIneffectiveTargets(t *testing.T) {
	state, ctx := openPipeViewState(t)
	seedViewState(t, ctx, state)
	for _, tc := range []struct{ kind, id string }{
		{"pipe-access", "pip_absent"}, {"pipe-publish", "pip_absent"}, {"pipe-access", "typo"},
		{"pipe-access", "pipe/origin"}, {"pipe-publish", "pip_local"}, {"session", "ses_missing"},
	} {
		t.Run(tc.kind+"/"+tc.id, func(t *testing.T) {
			var out bytes.Buffer
			app := App{Out: &out, Err: &bytes.Buffer{}}
			err := app.runCommandForTest(t, ctx, state, []string{"revoke", tc.kind, tc.id, "--json"})
			if err == nil || out.Len() != 0 {
				t.Fatal("ineffective revocation reported success")
			}
		})
	}
}

func TestRevokeOnScopedPublisher(t *testing.T) {
	state, ctx := openPipeViewState(t)
	spec := domain.PipeSpec{
		Ref: domain.Ref{Kind: domain.KindPipe, Name: "team"}, PipeID: "pip_team",
		Target:  domain.Ref{Kind: domain.KindService, Name: "web"},
		Ingress: domain.PipeIngress{Kind: domain.IngressTubo}, Scope: &domain.Scope{Cluster: "solar", Namespace: "default"},
		Visibility: domain.VisibilityDiscoverable, Access: domain.AccessMembers,
	}
	if _, err := state.PutPipe(ctx, spec, "owner", "grant"); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	app := App{Out: &out, Err: &bytes.Buffer{}}
	for i, target := range []string{spec.Ref.String(), spec.PipeID} {
		if err := app.runCommandForTest(t, ctx, state, []string{"revoke", "pipe-access", target}); err != nil {
			t.Fatal(err)
		}
		if epoch, err := state.RevocationEpoch(ctx, spec.PipeID, "pipe-access", spec.PipeID); err != nil || epoch != uint64(i+1) {
			t.Errorf("%s: wrong exact epoch: %d, %v", target, epoch, err)
		}
	}
	putPipeViewMembership(t, ctx, state, spec.Scope.String())
	out.Reset()
	err := app.runCommandForTest(t, ctx, state, []string{"revoke", "pipe-publish", spec.PipeID})
	if err == nil || !strings.HasPrefix(err.Error(), "unsupported:") || out.Len() != 0 {
		t.Error("remote publication revocation must fail before dialing")
	}
}

func TestCleanHomeOperationalErrors(t *testing.T) {
	state, ctx := openPipeViewState(t)
	if err := state.PutScope(ctx, store.Scope{Name: "solar/default"}); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"scope", "use", "solar/default"}, {"revoke", "invite", "jti_unknown"}, {"logs", "relay/default"}, {"stop", "authority/solar"}} {
		app := App{Out: &bytes.Buffer{}, Err: &bytes.Buffer{}}
		err := app.runCommandForTest(t, ctx, state, args)
		if err == nil || strings.Contains(err.Error(), state.Home()) || strings.Contains(Hint(err), "tubo start ") {
			t.Errorf("%v: inaccessible state or inapplicable hint", args)
		}
	}
}
