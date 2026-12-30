// Package bundle defines and verifies the bounded, signed public-bootstrap
// bundle contract (A0 issue #44).
//
// This file embeds the production bootstrap trust material: the pinned
// bootstrap root public key and the signed bundle for relay.tubo.click.
// Only the public key and signed bundle bytes are embedded. The dedicated
// signing key is held separately by the operator, never by the relay or CI.
//
// Bundle content:
//   - Version: 1, Kind: bootstrap
//   - Root key ID: tubo-bootstrap-root-2026-02 (Ed25519)
//   - Relay PeerID: 12D3KooWM2hGwzrJYGyjUwtzrzLZuPWAmjiG8JeNM5YYJNPeHLME
//   - Addresses: /dns4/relay.tubo.click/tcp/4001, /ip4/172.232.189.160/tcp/4001
//   - Validity: [2026-12-30T00:00:00Z, 2027-06-28T00:00:00Z) (180 days)
//
// The previous single-use root is not a fallback. Even same-key renewals
// require an updated client distribution; there is no runtime root download.
//
// The public relay was upgraded in Step 10B. Local verification checks the
// signed metadata only, not the availability of the live relay.
package bundle

import (
	"embed"
	"time"
)

// VerifyProduction applies the same pinned trust and time checks to runtime
// resolution and offline diagnostics. Never return unverified metadata.
func VerifyProduction(now time.Time) (*Bundle, error) {
	return ParseVerify(MustProductionBundle(), ProductionRoots(), now)
}

//go:embed production_bundle.bin
var productionBundleFS embed.FS

// MustProductionBundle returns the embedded production bootstrap bundle
// bytes. It panics if the embedded file is missing (a build-time error).
func MustProductionBundle() []byte {
	data, err := productionBundleFS.ReadFile("production_bundle.bin")
	if err != nil {
		panic("production_bundle.bin: " + err.Error())
	}
	return data
}

// ProductionRoots returns the pinned bootstrap trust roots. Each root has
// a dedicated RoleBootstrap role and a public key. A bundle can reference a
// root by KeyID but can never introduce a new root (no TOFU).
func ProductionRoots() []Root {
	return append([]Root(nil), productionRoots...)
}

// productionRoots is the set of pinned bootstrap trust roots.
var productionRoots = []Root{
	{
		KeyID: "tubo-bootstrap-root-2026-02",
		Role:  RoleBootstrap,
		Public: []byte{
			0x9b, 0x74, 0x23, 0x59, 0xbd, 0xfa, 0x76, 0x3e,
			0x20, 0xcd, 0xb0, 0x6d, 0x1a, 0xb6, 0x3b, 0xcf,
			0x00, 0x90, 0xf8, 0x78, 0x55, 0x25, 0xd5, 0xd1,
			0x18, 0x19, 0xfa, 0xc9, 0x07, 0xda, 0xc9, 0x1f,
		},
	},
}
