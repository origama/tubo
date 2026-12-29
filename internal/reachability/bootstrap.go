package reachability

import (
	"context"
	"crypto/ed25519"
	"time"

	"github.com/origama/tubo/internal/reachability/bundle"
)

// BootstrapSource is a trusted, instance-local reader, never an update transport.
// A nil reader selects the shipped bundle. A configured reader is exclusive:
// errors, missing history and expiry must not restore an earlier embedded pin.
type BootstrapSource func(context.Context, time.Time) (SignedBootstrap, error)

// SignedBootstrap is the result of checking an installed metadata chain. The
// reader authenticates the pin separately from the target and supplies the
// earliest metadata expiry. L1 still verifies the Tubo signature and relay ID.
type SignedBootstrap struct {
	Raw        []byte
	Pin        bundle.Root
	PeerID     string
	FreshUntil time.Time
}

// Verify returns signed metadata and its effective deadline, without changing
// the signed validity interval. An error never returns usable metadata.
func (s BootstrapSource) Verify(ctx context.Context, now time.Time) (*bundle.Bundle, time.Time, error) {
	if err := ctx.Err(); err != nil {
		return nil, time.Time{}, err
	}
	if s == nil {
		b, err := bundle.VerifyProduction(now)
		if err != nil {
			return nil, time.Time{}, err
		}
		return b, b.NotAfter, nil
	}
	in, err := s(ctx, now)
	if err != nil {
		return nil, time.Time{}, err
	}
	if err := ctx.Err(); err != nil {
		return nil, time.Time{}, err
	}
	return in.Verify(now)
}

// Verify also checks staged bytes before an updater activates a new file.
func (in SignedBootstrap) Verify(now time.Time) (*bundle.Bundle, time.Time, error) {
	if len(in.Pin.Public) != ed25519.PublicKeySize || in.Pin.Role != bundle.RoleBootstrap {
		return nil, time.Time{}, bundle.ErrUnpinnedRoot
	}
	if !now.Before(in.FreshUntil) {
		return nil, time.Time{}, bundle.ErrExpired
	}
	b, err := bundle.ParseVerify(in.Raw, []bundle.Root{in.Pin}, now)
	if err != nil {
		return nil, time.Time{}, err
	}
	if b.PeerID != in.PeerID {
		return nil, time.Time{}, bundle.ErrIdentityMismatch
	}
	if b.NotAfter.Before(in.FreshUntil) {
		return b, b.NotAfter, nil
	}
	return b, in.FreshUntil, nil
}
