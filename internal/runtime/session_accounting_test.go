package runtime

import (
	"context"
	"testing"

	"github.com/origama/tubo/internal/store"
)

func TestSessionAccountingWithoutTransportEvidence(t *testing.T) {
	t.Setenv("TUBO_HOME", t.TempDir())
	ctx := context.Background()
	state, err := store.Open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	finish := beginSessionAccounting(ctx, state, "pipe/west", "ses_unknown", &fakeCarrier{})
	opened, err := state.Session(ctx, "ses_unknown")
	if err != nil || opened.InitialTransportPath != "unknown" || opened.CurrentTransportPath != "unknown" || opened.StartedAt.IsZero() {
		t.Fatalf("opening record: %+v %v", opened, err)
	}
	finish(15, 37)
	closed, err := state.Session(ctx, "ses_unknown")
	opened.BytesIn, opened.BytesOut = 15, 37
	if err != nil || closed != opened {
		t.Fatalf("closing record: %+v %v", closed, err)
	}
}
