package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDetachedChildCannotDropRequiredBootstrapSource(t *testing.T) {
	t.Setenv("TUBO_RUN_SOURCE", "detached")
	t.Setenv("TUBO_RUN_REQUIRE_BOOTSTRAP_SOURCE", "1")
	// Refuse before claiming any run or opening a network host.
	err := (App{}).runPipeInternal(t.Context(), nil, flags{args: []string{"pipe/test"}})
	if err == nil || !strings.Contains(err.Error(), "required bootstrap source missing") {
		t.Fatalf("child with missing source: %v", err)
	}
}

func TestDoctorBootstrapBoundariesWithoutState(t *testing.T) {
	home := filepath.Join(t.TempDir(), "absent")
	t.Setenv("TUBO_HOME", home)
	from := time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)
	end := time.Date(2027, 6, 28, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		now            time.Time
		status, detail string
		verified       bool
	}{
		{from.Add(-time.Second), "warning", "clock", false},
		{from, "ok", "verified", true},
		{end.Add(-60 * 24 * time.Hour), "warning", "update", true},
		{end.Add(-time.Nanosecond), "warning", "update", true},
		{end, "warning", "expired", false},
		{end.Add(time.Second), "warning", "expired", false},
	} {
		var out bytes.Buffer
		app := App{Out: &out, Err: &out, now: func() time.Time { return tc.now }}
		if err := app.Run(context.Background(), []string{"doctor", "--bootstrap-only", "--json"}); err != nil {
			t.Fatal(err)
		}
		var result struct {
			Status string
			Checks []doctorCheck
		}
		if err := json.Unmarshal(out.Bytes(), &result); err != nil || len(result.Checks) != 1 {
			t.Fatalf("bad bootstrap output: %s", out.String())
		}
		check := result.Checks[0]
		if check.Name != "bootstrap" || result.Status != tc.status || check.Status != tc.status || !strings.Contains(check.Detail, tc.detail) || (check.ExpiresAt == end.Format(time.RFC3339)) != tc.verified {
			t.Fatalf("at %v: %s", tc.now, out.String())
		}
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Fatal("bootstrap-only check opened state")
	}
}

func TestDoctorCleanInstallNeedsNoOverlay(t *testing.T) {
	t.Setenv("TUBO_HOME", t.TempDir())
	var out bytes.Buffer
	app := App{Out: &out, Err: &out, now: func() time.Time { return time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC) }}
	if err := app.Run(context.Background(), []string{"doctor"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "ok\tbootstrap") || strings.Contains(out.String(), "join overlay") {
		t.Fatal(out.String())
	}
}
