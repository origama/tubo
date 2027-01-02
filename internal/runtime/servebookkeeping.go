package runtime

// Session bookkeeping for the receiving L2 boundary (issue #48). These helpers
// keep the neutral receiving-boundary file(s) free of any direct
// *store.Store / internal/store import: they are the persistence adapter the
// serve path consumes for post-authorization liveness/accounting only, never
// for remote-open validation. No concrete authority/revocation store access is
// involved here.

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"time"

	"github.com/origama/tubo/internal/node"
	"github.com/origama/tubo/internal/store"
)

// randomSessionID mints a fresh, unguessable session identifier for the
// authorized data plane. It mirrors the prototype authority.SessionID so the
// receiving file need not import a concrete authority package.
func randomSessionID() (string, error) {
	value := make([]byte, 16)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	return "ses_" + base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(value), nil
}

// sessionAllowed reports whether a freshly minted session identifier is not
// revoked under the pipe's scope. It is liveness/accounting data, not a
// remote-open authorization decision; a revoke/epoch error fails closed.
func (s *tunnelServer) sessionAllowed(ctx context.Context, sessionID string) (bool, error) {
	revoked, err := s.state.IsRevoked(ctx, pipeScopeString(s.spec), "session", sessionID)
	if err != nil {
		return false, err
	}
	return !revoked, nil
}

// beginSessionAccounting observes the installed carrier once, after OpenOK.
// A0 has no live migration: closing counters belong to that same stream,
// even if another connection to the peer has since become available.
func beginSessionAccounting(ctx context.Context, state *store.Store, ref, id string, carrier node.Carrier) func(int64, int64) {
	path := node.TransportPath(carrier)
	row := store.Session{ID: id, PipeRef: ref, InitialTransportPath: path, CurrentTransportPath: path, StartedAt: time.Now().UTC()}
	persist := func() {
		if err := state.PutSession(ctx, row); err != nil && ctx.Err() == nil {
			runtimeWarnf(ctx, "session accounting unavailable pipe=%s", ref)
		}
	}
	persist()
	runtimeInfof(ctx, "session opened pipe=%s session=%s path=%s", ref, id, path)
	return func(in, out int64) {
		row.BytesIn, row.BytesOut = in, out
		persist()
		runtimeInfof(ctx, "session closed pipe=%s session=%s path=%s rx=%d tx=%d", ref, id, path, in, out)
	}
}
