package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/origama/tubo/internal/domain"
	"github.com/origama/tubo/internal/store"
	"github.com/origama/tubo/internal/usecase"
)

func TestLocalTransportViewsUseOnlyCurrentRunSessions(t *testing.T) {
	state, ctx := openPipeViewState(t)
	seedViewState(t, ctx, state)
	now := time.Now().UTC().Truncate(time.Second)
	run := store.Run{PrimaryRef: "pipe/origin", Kind: "pipe", PID: os.Getpid(), Status: "ready", Address: "/p2p-circuit", StartedAt: now}
	if err := state.PutRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	put := func(id, initial, current string, when time.Time) {
		t.Helper()
		if err := state.PutSession(ctx, store.Session{ID: id, PipeRef: run.PrimaryRef, StartedAt: when, InitialTransportPath: initial, CurrentTransportPath: current, BytesIn: 42}); err != nil {
			t.Fatal(err)
		}
	}
	check := func(status, path, source string, count int) {
		t.Helper()
		for _, cmd := range [][]string{{"ps", "--json"}, {"top", "--once", "--json"}} {
			var view struct{ Items []runtimeView }
			if err := json.Unmarshal([]byte(runViewCommand(t, state, cmd...)), &view); err != nil || len(view.Items) != 1 {
				t.Fatalf("%s: %v", cmd, err)
			}
			got := view.Items[0]
			if got.Status != status || got.Path != path || got.PathSource != source || got.Sessions != count || got.BytesIn != 42*int64(count) {
				t.Fatalf("%s: %+v", cmd, got)
			}
		}
		var pipe inspectPipeView
		if err := json.Unmarshal([]byte(runViewCommand(t, state, "inspect", run.PrimaryRef, "--json")), &pipe); err != nil {
			t.Fatal(err)
		}
		if pipe.Status != status || pipe.TransportSummary["current"] != path || pipe.TransportSummary["source"] != source || pipe.TransportSummary["recent_sessions"] != float64(count) {
			t.Fatalf("inspect: %s %+v", pipe.Status, pipe.TransportSummary)
		}
		items, err := buildPipeViews(ctx, state, "", nil)
		if err != nil || len(items) != 1 || items[0].Path != path || items[0].Status != status || items[0].Sessions != count {
			t.Fatalf("get pipes: %+v %v", items, err)
		}
	}
	check("ready", "unknown", "none", 0)
	put("old", "relayed", "relayed", now.Add(-time.Second))
	check("ready", "unknown", "none", 0)
	put("first", "relayed", "direct", now)
	check("ready", "direct", "last_session", 1)
	put("second", "relayed", "", now.Add(time.Millisecond))
	check("ready", "relayed", "last_session", 2)
	put("third", "direct", "unknown", now.Add(2*time.Millisecond))
	check("ready", "unknown", "last_session", 3)
	run.ProcessIdentity = "different process"
	if err := state.PutRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	check("stale", "unknown", "none", 0)
	run.Status = "stopped"
	if err := state.PutRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	check("stopped", "unknown", "none", 0)
}

func TestDegradedLiveRunCannotBeReplaced(t *testing.T) {
	state, ctx := openPipeViewState(t)
	ref := "pipe/origin"
	if err := state.PutRun(ctx, store.Run{PrimaryRef: ref, Kind: "pipe", PID: os.Getpid(), Status: "degraded"}); err != nil {
		t.Fatal(err)
	}
	if err := reserveForeground(ctx, state, ref, "pipe"); err == nil {
		t.Fatal("overwrote a live degraded process")
	}
	if _, err := (App{}).startDetached(ctx, state, ref); err == nil || !strings.Contains(err.Error(), "degraded") || Hint(err) == "" {
		t.Fatalf("expected degraded conflict and hint, got %v", err)
	}
	run, err := state.Run(ctx, ref)
	if err != nil || run.Status != "degraded" || run.PID != os.Getpid() {
		t.Fatalf("run changed: %v %v", run, err)
	}
}

func TestLocalPathNotInferredFromVerifiedRecord(t *testing.T) {
	state, ctx := openPipeViewState(t)
	scope, _ := parseScope("solar/default")
	id := putVerifiedPipeViewRecord(t, ctx, state, scope.String())
	ref, _ := domain.NewRef(domain.KindPipe, "local")
	target, _ := domain.NewRef(domain.KindPipe, "pip_target")
	spec := domain.PipeSpec{Ref: ref, PipeID: id, Scope: scope, Ingress: domain.PipeIngress{Kind: domain.IngressLocal, Listen: "127.0.0.1:1"}, Target: target, Visibility: domain.VisibilityPrivate, Access: domain.AccessMembers, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	if _, err := state.PutPipe(ctx, spec, "", ""); err != nil {
		t.Fatal(err)
	}
	items, err := buildPipeViews(ctx, state, "", nil)
	if err != nil || len(items) != 1 || items[0].Source != "local+network" || items[0].Path != "unknown" || items[0].PathSource != "none" {
		t.Fatalf("merged projection: %+v %v", items, err)
	}
	summary := transportSummary(ctx, state, spec, nil)
	if summary["current"] != "unknown" || summary["source"] != "none" || summary["advertised_path"] != "direct" {
		t.Fatalf("summary: %v", summary)
	}
}

func TestNetworkSampleMustBeRecentAndFromThisRun(t *testing.T) {
	now := time.Now().UTC()
	run := store.Run{StartedAt: now.Add(-time.Second)}
	for _, tc := range []struct {
		at    time.Time
		valid bool
	}{
		{now.Add(-2 * time.Second), false}, {run.StartedAt, true}, {now, true}, {now.Add(time.Second), false},
	} {
		if currentSample(run, store.RuntimeStats{UpdatedAt: tc.at}, now) != tc.valid {
			t.Errorf("wrong sample status for %v", tc.at)
		}
	}
	if currentSample(run, store.RuntimeStats{UpdatedAt: now}, now.Add(4*time.Second)) {
		t.Error("expired telemetry shown as current")
	}
}

func TestConnectEphemeralPortReportsBoundAddress(t *testing.T) {
	var out bytes.Buffer
	app := App{Out: &out, Err: &out}
	ref, _ := domain.NewRef(domain.KindPipe, "west")
	result := usecase.ConnectExactResult{PipeRef: ref, LocalListen: "127.0.0.1:0"}
	for _, jsonOut := range []bool{true, false} {
		out.Reset()
		if err := app.emitConnect(jsonOut, result, &store.Run{PID: 123, Address: "127.0.0.1:43210"}); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), "127.0.0.1:43210") {
			t.Fatal(out.String())
		}
	}
}
