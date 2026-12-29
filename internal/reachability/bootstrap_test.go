package reachability

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"testing"
	"time"

	"github.com/origama/tubo/internal/reachability/bundle"
)

func TestSignedBootstrapChecksBothLayers(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := testPeer(t).String()
	now := time.Now().UTC()
	end := now.Add(2 * time.Hour)
	raw, err := bundle.Sign(&bundle.Bundle{Version: 1, Kind: bundle.KindBootstrap,
		RootKeyID: "test", PeerID: id, Addresses: []string{"/ip4/127.0.0.1/tcp/4001/p2p/" + id},
		NotBefore: now, NotAfter: end}, priv)
	if err != nil {
		t.Fatal(err)
	}
	in := SignedBootstrap{Pin: bundle.Root{KeyID: "test", Role: bundle.RoleBootstrap, Public: pub},
		Raw: raw, PeerID: id, FreshUntil: now.Add(time.Hour)}
	read := BootstrapSource(func(context.Context, time.Time) (SignedBootstrap, error) { return in, nil })
	for _, freshness := range []time.Time{now.Add(time.Hour), now.Add(3 * time.Hour)} {
		in.FreshUntil = freshness
		want := freshness
		if end.Before(want) {
			want = end
		}
		b, until, err := read.Verify(t.Context(), now)
		if err != nil || !b.NotAfter.Equal(end) || !until.Equal(want) {
			t.Fatalf("effective deadline %s, want %s: %v", until, want, err)
		}
		if b, until, err := read.Verify(t.Context(), want); !errors.Is(err, bundle.ErrExpired) || b != nil || !until.IsZero() {
			t.Fatal("expired source returned usable metadata")
		}
	}
	for _, tc := range []struct {
		name  string
		alter func(*SignedBootstrap)
		want  error
	}{
		{"wrong peer", func(s *SignedBootstrap) { s.PeerID = testPeer(t).String() }, bundle.ErrIdentityMismatch},
		{"wrong role", func(s *SignedBootstrap) { s.Pin.Role = "other" }, bundle.ErrUnpinnedRoot},
		{"short pin", func(s *SignedBootstrap) { s.Pin.Public = []byte{1} }, bundle.ErrUnpinnedRoot},
		{"no freshness", func(s *SignedBootstrap) { s.FreshUntil = time.Time{} }, bundle.ErrExpired},
		{"invalid signature", func(s *SignedBootstrap) { s.Raw = append([]byte(nil), raw...); s.Raw[len(raw)-1] ^= 1 }, bundle.ErrInvalidSignature},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := in
			tc.alter(&bad)
			if b, until, err := bad.Verify(now); b != nil || !until.IsZero() || !errors.Is(err, tc.want) {
				t.Fatalf("invalid input: %v", err)
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if p, err := read.Resolve(ctx); p != nil || !errors.Is(err, context.Canceled) {
		t.Fatal("cancelled resolution returned a provider")
	}
}
