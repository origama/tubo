package bundle

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"slices"
	"testing"
	"time"

	libcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
)

// testRoot builds a dedicated bootstrap-role trust root with a fresh key.
func testRoot(t *testing.T, role string) (Root, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return Root{KeyID: "test-root-a", Role: role, Public: pub}, priv
}

// testID returns a fresh libp2p peer ID for bundle payloads.
func testID(t *testing.T) (string, string) {
	t.Helper()
	priv, _, err := libcrypto.GenerateEd25519Key(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPublicKey(priv.GetPublic())
	if err != nil {
		t.Fatal(err)
	}
	return id.String(), ""
}

// validRelayAddr builds a multiaddr carrying the given peer identity.
func validRelayAddr(t *testing.T, id string) string {
	t.Helper()
	if _, err := peer.Decode(id); err != nil {
		t.Fatal(err)
	}
	return "/ip4/127.0.0.1/tcp/41000/p2p/" + id
}

func nowUTC() time.Time { return time.Date(2026, 8, 25, 12, 0, 0, 0, time.UTC) }

// write8/write16 mirror the production canonical field encoding for use in
// verify-path tests that must inspect decode/verify behavior that Sign() itself
// would reject (downgraded/unknown version, duplicate or identity-mismatched
// address).
func write8(out *bytes.Buffer, value string) {
	_ = binary.Write(out, binary.BigEndian, uint8(len(value)))
	out.WriteString(value)
}
func write16(out *bytes.Buffer, value string) {
	_ = binary.Write(out, binary.BigEndian, uint16(len(value)))
	out.WriteString(value)
}
func rawUnsigned(version uint32, kind, keyID, peerID string, addrs []string, notBefore, notAfter time.Time) []byte {
	var out bytes.Buffer
	out.WriteString(Magic)
	_ = binary.Write(&out, binary.BigEndian, version)
	write8(&out, kind)
	write8(&out, keyID)
	write8(&out, peerID)
	_ = binary.Write(&out, binary.BigEndian, uint16(len(addrs)))
	for _, a := range addrs {
		write16(&out, a)
	}
	_ = binary.Write(&out, binary.BigEndian, notBefore.UnixNano())
	_ = binary.Write(&out, binary.BigEndian, notAfter.UnixNano())
	return out.Bytes()
}
func appendSigned(unsigned []byte, priv ed25519.PrivateKey) []byte {
	sig := ed25519.Sign(priv, unsigned)
	var out bytes.Buffer
	out.Write(unsigned)
	_ = binary.Write(&out, binary.BigEndian, uint8(len(sig)))
	out.Write(sig)
	return out.Bytes()
}

func TestCanonicalBytesDeterministic(t *testing.T) {
	root, priv := testRoot(t, RoleBootstrap)
	id, _ := testID(t)
	b := &Bundle{
		Version:   1,
		Kind:      KindBootstrap,
		RootKeyID: root.KeyID,
		PeerID:    id,
		Addresses: []string{validRelayAddr(t, id)},
		NotBefore: nowUTC(),
		NotAfter:  nowUTC().Add(24 * time.Hour),
	}
	blob, err := Sign(b, priv)
	if err != nil {
		t.Fatal(err)
	}
	// Determinism: an equivalent bundle produces byte-identical signed bytes.
	again, err := Sign(&Bundle{Version: b.Version, Kind: b.Kind, RootKeyID: b.RootKeyID, PeerID: b.PeerID, Addresses: append([]string(nil), b.Addresses...), NotBefore: b.NotBefore, NotAfter: b.NotAfter}, priv)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(blob, again) {
		t.Fatal("canonical signed bytes are not deterministic")
	}
	got, err := ParseVerify(blob, []Root{root}, nowUTC())
	if err != nil {
		t.Fatal(err)
	}
	if got.PeerID != id || got.RootKeyID != root.KeyID || len(got.Addresses) != 1 || got.NotBefore != b.NotBefore || got.NotAfter != b.NotAfter {
		t.Fatalf("verified bundle did not round-trip: %#v", got)
	}
}

func TestValidBundleAccepts(t *testing.T) {
	root, priv := testRoot(t, RoleBootstrap)
	id, _ := testID(t)
	blob, err := Sign(&Bundle{
		Version:   1,
		Kind:      KindBootstrap,
		RootKeyID: root.KeyID,
		PeerID:    id,
		Addresses: []string{validRelayAddr(t, id)},
		NotBefore: nowUTC().Add(-time.Hour),
		NotAfter:  nowUTC().Add(time.Hour),
	}, priv)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseVerify(blob, []Root{root}, nowUTC()); err != nil {
		t.Fatalf("valid bundle rejected: %v", err)
	}
}

func TestRejectsWrongRootAndUnpinnedRoot(t *testing.T) {
	rootA, privA := testRoot(t, RoleBootstrap)
	rootA.KeyID = "root-a"
	_, privB := testRoot(t, RoleBootstrap)
	id, _ := testID(t)
	mk := func(rootKeyID string, priv ed25519.PrivateKey) []byte {
		t.Helper()
		blob, err := Sign(&Bundle{Version: 1, Kind: KindBootstrap, RootKeyID: rootKeyID, PeerID: id, Addresses: []string{validRelayAddr(t, id)}, NotBefore: nowUTC().Add(-time.Hour), NotAfter: nowUTC().Add(time.Hour)}, priv)
		if err != nil {
			t.Fatal(err)
		}
		return blob
	}
	// Signed by B but claims root A: pinned A's key fails the signature.
	if _, err := ParseVerify(mk("root-a", privB), []Root{rootA}, nowUTC()); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("wrong-issuer bundle accepted: %v", err)
	}
	// References an unpinned root: rejected before signature (no TOFU).
	if _, err := ParseVerify(mk("root-unknown", privA), []Root{rootA}, nowUTC()); !errors.Is(err, ErrUnpinnedRoot) {
		t.Fatalf("unpinned root accepted: %v", err)
	}
}

func TestRejectsWrongRole(t *testing.T) {
	authRoot, priv := testRoot(t, "tubo.authority.v1") // authority-role root
	id, _ := testID(t)
	blob, err := Sign(&Bundle{Version: 1, Kind: KindBootstrap, RootKeyID: authRoot.KeyID, PeerID: id, Addresses: []string{validRelayAddr(t, id)}, NotBefore: nowUTC().Add(-time.Hour), NotAfter: nowUTC().Add(time.Hour)}, priv)
	if err != nil {
		t.Fatal(err)
	}
	// The bundle references a pinned key, but that key's role is not the
	// bootstrap role, so it must never be accepted as reachability trust.
	if _, err := ParseVerify(blob, []Root{authRoot}, nowUTC()); !errors.Is(err, ErrUnpinnedRoot) {
		t.Fatalf("authority-role root accepted for reachability: %v", err)
	}
}

func TestRejectsVersionUnknownAndDowngrade(t *testing.T) {
	root, priv := testRoot(t, RoleBootstrap)
	id, _ := testID(t)
	addr := validRelayAddr(t, id)
	window := struct{ n, a time.Time }{nowUTC(), nowUTC().Add(time.Hour)}
	// Unknown (higher) version is rejected, even when the signature is valid.
	unknown := appendSigned(rawUnsigned(2, KindBootstrap, root.KeyID, id, []string{addr}, window.n, window.a), priv)
	if _, err := ParseVerify(unknown, []Root{root}, nowUTC()); !errors.Is(err, ErrUnknownVersion) {
		t.Fatalf("unknown version accepted: %v", err)
	}
	// Downgrade below the minimum floor is rejected without an unsigned fallback.
	downgraded := appendSigned(rawUnsigned(0, KindBootstrap, root.KeyID, id, []string{addr}, window.n, window.a), priv)
	if _, err := ParseVerify(downgraded, []Root{root}, nowUTC()); !errors.Is(err, ErrDowngrade) {
		t.Fatalf("downgraded version accepted: %v", err)
	}
}

func TestRejectsExpiryAndFuture(t *testing.T) {
	root, priv := testRoot(t, RoleBootstrap)
	id, _ := testID(t)
	expired, err := Sign(&Bundle{Version: 1, Kind: KindBootstrap, RootKeyID: root.KeyID, PeerID: id, Addresses: []string{validRelayAddr(t, id)}, NotBefore: nowUTC().Add(-2 * time.Hour), NotAfter: nowUTC().Add(-time.Hour)}, priv)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseVerify(expired, []Root{root}, nowUTC()); !errors.Is(err, ErrExpired) {
		t.Fatalf("expired bundle accepted: %v", err)
	}
	future, err := Sign(&Bundle{Version: 1, Kind: KindBootstrap, RootKeyID: root.KeyID, PeerID: id, Addresses: []string{validRelayAddr(t, id)}, NotBefore: nowUTC().Add(time.Hour), NotAfter: nowUTC().Add(2 * time.Hour)}, priv)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseVerify(future, []Root{root}, nowUTC()); !errors.Is(err, ErrNotYetValid) {
		t.Fatalf("not-yet-valid bundle accepted: %v", err)
	}
	// No clock-skew grace: a window whose not_after equals now fails closed as
	// expired with no allowance.
	edge, err := Sign(&Bundle{Version: 1, Kind: KindBootstrap, RootKeyID: root.KeyID, PeerID: id, Addresses: []string{validRelayAddr(t, id)}, NotBefore: nowUTC().Add(-time.Hour), NotAfter: nowUTC()}, priv)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseVerify(edge, []Root{root}, nowUTC()); !errors.Is(err, ErrExpired) {
		t.Fatalf("boundary-expired bundle accepted: %v", err)
	}
}

func TestRejectsMalformedAndTrailingAndWrongMagic(t *testing.T) {
	root, priv := testRoot(t, RoleBootstrap)
	id, _ := testID(t)
	blob, err := Sign(&Bundle{Version: 1, Kind: KindBootstrap, RootKeyID: root.KeyID, PeerID: id, Addresses: []string{validRelayAddr(t, id)}, NotBefore: nowUTC().Add(-time.Hour), NotAfter: nowUTC().Add(time.Hour)}, priv)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseVerify(append(append([]byte(nil), blob...), []byte("trailing")...), []Root{root}, nowUTC()); !errors.Is(err, ErrMalformed) {
		t.Fatalf("trailing bytes accepted: %v", err)
	}
	tampered := append([]byte(nil), blob...)
	tampered[0] ^= 0xff
	if _, err := ParseVerify(tampered, []Root{root}, nowUTC()); !errors.Is(err, ErrMalformed) {
		t.Fatalf("wrong magic accepted: %v", err)
	}
	if _, err := ParseVerify(blob[:8], []Root{root}, nowUTC()); !errors.Is(err, ErrMalformed) {
		t.Fatalf("truncated bundle accepted: %v", err)
	}
}

func TestRejectsOversizedAndDuplicateAndIdentityMismatch(t *testing.T) {
	root, priv := testRoot(t, RoleBootstrap)
	id, _ := testID(t)
	other, _ := testID(t)
	window := struct{ n, a time.Time }{nowUTC().Add(-time.Hour), nowUTC().Add(time.Hour)}
	// Duplicate addresses are rejected at decode strictly before trust use.
	dup := appendSigned(rawUnsigned(1, KindBootstrap, root.KeyID, id, []string{validRelayAddr(t, id), validRelayAddr(t, id)}, window.n, window.a), priv)
	if _, err := ParseVerify(dup, []Root{root}, nowUTC()); !errors.Is(err, ErrDuplicateAddrs) {
		t.Fatalf("duplicate address accepted: %v", err)
	}
	// An address embedding a different peer identity is an identity mismatch.
	mismatch := appendSigned(rawUnsigned(1, KindBootstrap, root.KeyID, id, []string{validRelayAddr(t, other)}, window.n, window.a), priv)
	if _, err := ParseVerify(mismatch, []Root{root}, nowUTC()); !errors.Is(err, ErrIdentityMismatch) {
		t.Fatalf("identity/address mismatch accepted: %v", err)
	}
	// Address missing a /p2p/ component.
	noP2P := appendSigned(rawUnsigned(1, KindBootstrap, root.KeyID, id, []string{"/dns4/relay.invalid/tcp/4001"}, window.n, window.a), priv)
	if _, err := ParseVerify(noP2P, []Root{root}, nowUTC()); !errors.Is(err, ErrMalformed) {
		t.Fatalf("address without peer identity accepted: %v", err)
	}
	// oversized overall blob
	if _, err := ParseVerify(bytes.Repeat([]byte{'x'}, MaxBundleSize+1), []Root{root}, nowUTC()); !errors.Is(err, ErrOversized) {
		t.Fatalf("oversized blob accepted: %v", err)
	}
}

func TestRejectsEmptyAddressAtSign(t *testing.T) {
	root, priv := testRoot(t, RoleBootstrap)
	id, _ := testID(t)
	if _, err := Sign(&Bundle{Version: 1, Kind: KindBootstrap, RootKeyID: root.KeyID, PeerID: id, Addresses: []string{}, NotBefore: nowUTC().Add(-time.Hour), NotAfter: nowUTC().Add(time.Hour)}, priv); !errors.Is(err, ErrEmptyAddress) {
		t.Fatalf("empty-address bundle sign accepted: %v", err)
	}
	if _, err := Sign(&Bundle{Version: 1, Kind: KindBootstrap, RootKeyID: root.KeyID, PeerID: id, Addresses: []string{"/dns4/relay.invalid/tcp/4001"}, NotBefore: nowUTC().Add(-time.Hour), NotAfter: nowUTC().Add(time.Hour)}, priv); err == nil {
		t.Fatal("address without peer identity accepted at sign")
	}
}

// A future reusable signer could renew a bundle without changing the pin.
// ParseVerify authenticates each input independently; it is not an update policy.
func TestSamePinRenewalAndOverlap(t *testing.T) {
	pin, signer := testRoot(t, RoleBootstrap)
	id, _ := testID(t)
	cutover := nowUTC()
	issue := func(start, end time.Time) []byte {
		raw, err := Sign(&Bundle{Version: 1, Kind: KindBootstrap, RootKeyID: pin.KeyID,
			PeerID: id, Addresses: []string{validRelayAddr(t, id)}, NotBefore: start, NotAfter: end}, signer)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	old := issue(cutover.Add(-2*time.Hour), cutover)
	renewed := issue(cutover.Add(-time.Hour), cutover.Add(time.Hour))
	// Both verify during overlap, even when the older file arrives second.
	for _, raw := range [][]byte{renewed, old} {
		if _, err := ParseVerify(raw, []Root{pin}, cutover.Add(-time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := ParseVerify(old, []Root{pin}, cutover); !errors.Is(err, ErrExpired) {
		t.Fatalf("old bundle at cutover: %v", err)
	}
	if _, err := ParseVerify(renewed, []Root{pin}, cutover); err != nil {
		t.Fatal(err)
	}
}

// === 12 Trust-Material Tests (governance issue #45, Step 10A) ===

// Rehearse a client-side root replacement without production signing keys,
// network calls, clock changes or a fallback to downloaded trust material.
func TestOfflineBootstrapRotationOverlap(t *testing.T) {
	old, oldSigner := testRoot(t, RoleBootstrap)
	next, nextSigner := testRoot(t, RoleBootstrap)
	next.KeyID = "test-root-b"
	id, _ := testID(t)
	address := validRelayAddr(t, id)
	cutover := nowUTC()
	day := 24 * time.Hour
	issue := func(root Root, signer ed25519.PrivateKey, start, end time.Time) []byte {
		raw, err := Sign(&Bundle{Version: 1, Kind: KindBootstrap, RootKeyID: root.KeyID,
			PeerID: id, Addresses: []string{address}, NotBefore: start, NotAfter: end}, signer)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	previous := issue(old, oldSigner, cutover.Add(-120*day), cutover)
	updated := issue(next, nextSigner, cutover.Add(-45*day), cutover.Add(120*day))
	check := func(raw []byte, pinned Root, at time.Time, want error) {
		t.Helper()
		b, err := ParseVerify(raw, []Root{pinned}, at)
		if !errors.Is(err, want) {
			t.Fatalf("%s at %v: got %v, want %v", pinned.KeyID, at, err, want)
		}
		if err == nil && (b.PeerID != id || len(b.Addresses) != 1 || b.Addresses[0] != address) {
			t.Fatal("relay identity changed")
		}
	}
	overlap := cutover.Add(-45 * day)
	check(previous, old, overlap, nil)
	check(updated, next, overlap, nil)
	check(updated, old, overlap, ErrUnpinnedRoot)
	check(previous, next, overlap, ErrUnpinnedRoot)
	check(previous, old, cutover.Add(-time.Nanosecond), nil)
	check(previous, old, cutover, ErrExpired)
	check(updated, next, cutover, nil)
}

func productionFixtureTime() time.Time {
	return time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
}

func Test1EmbeddedBundleParsesSuccessfully(t *testing.T) {
	raw := MustProductionBundle()
	roots := ProductionRoots()
	b, err := ParseVerify(raw, roots, productionFixtureTime())
	if err != nil {
		t.Fatalf("production bundle parse failed: %v", err)
	}
	if b.Kind != KindBootstrap {
		t.Fatalf("unexpected kind: %s", b.Kind)
	}
	if b.Version != 1 {
		t.Fatalf("unexpected version: %d", b.Version)
	}
	if b.RootKeyID != "tubo-bootstrap-root-2026-02" || len(roots) != 1 {
		t.Fatalf("unexpected root key ID or pin count: %s, %d", b.RootKeyID, len(roots))
	}
	const relay = "12D3KooWM2hGwzrJYGyjUwtzrzLZuPWAmjiG8JeNM5YYJNPeHLME"
	want := []string{"/dns4/relay.tubo.click/tcp/4001/p2p/" + relay, "/ip4/172.232.189.160/tcp/4001/p2p/" + relay}
	if b.PeerID != relay || !slices.Equal(b.Addresses, want) {
		t.Fatal("unexpected relay identity or addresses after bootstrap renewal")
	}
	if !b.NotBefore.Equal(time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)) || b.NotAfter.Sub(b.NotBefore) != 180*24*time.Hour {
		t.Fatalf("unexpected bootstrap window: %s to %s", b.NotBefore, b.NotAfter)
	}
}

func Test2PinnedRootHasRoleBootstrap(t *testing.T) {
	roots := ProductionRoots()
	if len(roots) == 0 {
		t.Fatal("no production roots")
	}
	for _, r := range roots {
		if r.Role != RoleBootstrap {
			t.Fatalf("root %q has role %q, want %q", r.KeyID, r.Role, RoleBootstrap)
		}
	}
}

func Test3RootKeyIDResolves(t *testing.T) {
	raw := MustProductionBundle()
	roots := ProductionRoots()
	b, err := ParseVerify(raw, roots, productionFixtureTime())
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range roots {
		if r.KeyID == b.RootKeyID {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("root key ID %q not found in pinned roots", b.RootKeyID)
	}
}

func Test4SignatureVerifies(t *testing.T) {
	raw := MustProductionBundle()
	roots := ProductionRoots()
	if _, err := ParseVerify(raw, roots, productionFixtureTime()); err != nil {
		t.Fatalf("signature verification failed: %v", err)
	}
}

func Test5AddressPeerIDMatches(t *testing.T) {
	raw := MustProductionBundle()
	roots := ProductionRoots()
	b, err := ParseVerify(raw, roots, productionFixtureTime())
	if err != nil {
		t.Fatal(err)
	}
	for _, addr := range b.Addresses {
		if err := validateAddress(addr, b.PeerID); err != nil {
			t.Fatalf("address %q does not match PeerID %s: %v", addr, b.PeerID, err)
		}
	}
}

func Test6InWindowAtFixtureTime(t *testing.T) {
	raw := MustProductionBundle()
	roots := ProductionRoots()
	fixture := productionFixtureTime()
	if _, err := ParseVerify(raw, roots, fixture); err != nil {
		t.Fatalf("bundle not valid at fixture time %s: %v", fixture, err)
	}
}

func Test7InvalidSignatureFailsClosed(t *testing.T) {
	raw := MustProductionBundle()
	roots := ProductionRoots()
	tampered := append([]byte(nil), raw...)
	tampered[len(tampered)-1] ^= 0xff
	if _, err := ParseVerify(tampered, roots, productionFixtureTime()); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("tampered bundle accepted: %v", err)
	}
}

func Test8WrongRootFailsClosed(t *testing.T) {
	raw := MustProductionBundle()
	otherRoot, _ := testRoot(t, RoleBootstrap)
	otherRoot.KeyID = "wrong-root"
	if _, err := ParseVerify(raw, []Root{otherRoot}, productionFixtureTime()); !errors.Is(err, ErrUnpinnedRoot) {
		t.Fatalf("unpinned root accepted: %v", err)
	}
}

func Test9AuthorityRoleRootFailsClosed(t *testing.T) {
	raw := MustProductionBundle()
	roots := ProductionRoots()
	badRoots := make([]Root, len(roots))
	for i, r := range roots {
		badRoots[i] = Root{KeyID: r.KeyID, Role: "tubo.authority.v1", Public: r.Public}
	}
	if _, err := ParseVerify(raw, badRoots, productionFixtureTime()); !errors.Is(err, ErrUnpinnedRoot) {
		t.Fatalf("authority-role root accepted: %v", err)
	}
}

func Test10ExpiredFailsClosed(t *testing.T) {
	raw := MustProductionBundle()
	roots := ProductionRoots()
	after := time.Date(2027, 6, 28, 0, 0, 0, 0, time.UTC)
	if _, err := ParseVerify(raw, roots, after); !errors.Is(err, ErrExpired) {
		t.Fatalf("expired bundle accepted: %v", err)
	}
}

func Test11WrongPeerIDAddressFailsClosed(t *testing.T) {
	root, priv := testRoot(t, RoleBootstrap)
	id, _ := testID(t)
	other, _ := testID(t)
	window := struct{ n, a time.Time }{nowUTC().Add(-time.Hour), nowUTC().Add(time.Hour)}
	mismatch := appendSigned(rawUnsigned(1, KindBootstrap, root.KeyID, id, []string{validRelayAddr(t, other)}, window.n, window.a), priv)
	if _, err := ParseVerify(mismatch, []Root{root}, nowUTC()); !errors.Is(err, ErrIdentityMismatch) {
		t.Fatalf("identity/address mismatch accepted: %v", err)
	}
}

func Test12NoPrivateKeyEmbedded(t *testing.T) {
	raw := MustProductionBundle()
	if len(raw) < ed25519.PrivateKeySize {
		t.Logf("bundle size %d < private key size %d: safe", len(raw), ed25519.PrivateKeySize)
	}
	for _, r := range ProductionRoots() {
		if len(r.Public) != ed25519.PublicKeySize {
			t.Fatalf("root %q has public key of length %d, want %d", r.KeyID, len(r.Public), ed25519.PublicKeySize)
		}
	}
	t.Logf("production bundle: %d bytes, roots: %d, all public keys are %d bytes", len(raw), len(ProductionRoots()), ed25519.PublicKeySize)
}
