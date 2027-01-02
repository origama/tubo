package sdk_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/origama/tubo/sdk"
	"github.com/origama/tubo/sdk/sdktest"
)

func TestRestartWithSameHome(t *testing.T) {
	overlay := sdktest.Relay(t)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "ok") }))
	defer origin.Close()
	owner := open(t, overlay, 0)
	pub, err := owner.Attach(t.Context(), sdk.AttachOptions{Name: "docs", Target: origin.URL})
	if err != nil {
		t.Fatal(err)
	}
	inv, err := pub.Share(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	first, err := sdk.Open(t.Context(), sdk.Config{Home: home, Overlay: overlay})
	if err != nil {
		t.Fatal(err)
	}
	pipe, err := first.Accept(t.Context(), inv.Token)
	if closeErr := first.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil || pipe != pub.PipeID() {
		t.Fatalf("initial acceptance: %v", err)
	}
	// Check the saved binding before doing anything with the original invite.
	for _, tc := range []struct {
		name string
		opt  sdk.ConnectOptions
	}{
		{"pipe id", sdk.ConnectOptions{PipeID: pipe}},
		{"same recipient and invite", sdk.ConnectOptions{Invite: inv.Token}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n, err := sdk.Open(t.Context(), sdk.Config{Home: home, Overlay: overlay})
			if err != nil {
				t.Fatal(err)
			}
			defer n.Close()
			c, err := n.Connect(t.Context(), tc.opt)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if code, body := get(t, "http://"+c.Addr()+"/"); c.PipeID() != pipe || code != 200 || body != "ok" {
				t.Fatalf("wrong Pipe or response after restart: HTTP %d", code)
			}
		})
	}
}
