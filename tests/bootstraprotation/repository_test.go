package bootstraprotation

import (
	"bytes"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	p2pcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/origama/tubo/internal/reachability/bundle"
	"github.com/sigstore/sigstore/pkg/signature"
	"github.com/theupdateframework/go-tuf/v2/metadata"
)

const base = "https://tubo.invalid/"

// In-memory transport. Never delegate missing fixtures to an HTTP client.
type mirror map[string][]byte

func (m mirror) DownloadFile(url string, limit int64, _ time.Duration) ([]byte, error) {
	name, ok := strings.CutPrefix(url, base)
	data, found := m[name]
	if !ok || !found {
		return nil, &metadata.ErrDownloadHTTP{URL: url, StatusCode: http.StatusNotFound}
	}
	if int64(len(data)) > limit || len(data) > maxMetadata {
		return nil, fmt.Errorf("oversized fixture: %s", name)
	}
	return bytes.Clone(data), nil
}

// All private material is ephemeral. No signing key is shared between roles.
type keySet struct {
	roots     []ed25519.PrivateKey
	roles     map[string]ed25519.PrivateKey
	bootstrap ed25519.PrivateKey
}

func newKeys(t *testing.T) *keySet {
	generate := func() ed25519.PrivateKey {
		_, k, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	return &keySet{
		roots: []ed25519.PrivateKey{generate(), generate(), generate()},
		roles: map[string]ed25519.PrivateKey{
			metadata.TIMESTAMP: generate(),
			metadata.SNAPSHOT:  generate(),
			metadata.TARGETS:   generate(),
		},
		bootstrap: generate(),
	}
}

func (k *keySet) pin() string {
	return hex.EncodeToString(k.bootstrap.Public().(ed25519.PublicKey))
}

func signed[T metadata.Roles](t *testing.T, md *metadata.Metadata[T], keys ...ed25519.PrivateKey) []byte {
	t.Helper()
	for _, key := range keys {
		signer, err := signature.LoadSigner(key, crypto.Hash(0))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := md.Sign(signer); err != nil {
			t.Fatal(err)
		}
	}
	data, err := md.ToBytes(false)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func (k *keySet) root(t *testing.T, version int64, old, current []ed25519.PrivateKey) []byte {
	r := metadata.Root(time.Now().Add(365 * 24 * time.Hour))
	r.Signed.Version = version
	r.Signed.Roles[metadata.ROOT].Threshold = 2
	r.Signed.UnrecognizedFields = map[string]any{pinField: k.pin()}
	add := func(role string, key ed25519.PrivateKey) {
		pub, err := metadata.KeyFromPublicKey(key.Public())
		if err != nil {
			t.Fatal(err)
		}
		if err := r.Signed.AddKey(pub, role); err != nil {
			t.Fatal(err)
		}
	}
	for _, key := range k.roots {
		add(metadata.ROOT, key)
	}
	for role, key := range k.roles {
		add(role, key)
	}
	return signed(t, r, slices.Concat(old, current)...)
}

func newPeer(t *testing.T) string {
	_, pub, err := p2pcrypto.GenerateEd25519Key(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return id.String()
}

func (k *keySet) issue(t *testing.T, id string, end time.Time) []byte {
	return k.issueAt(t, id, "/ip4/127.0.0.1/tcp/4001", end)
}

func (k *keySet) issueAt(t *testing.T, id, addr string, end time.Time) []byte {
	data, err := bundle.Sign(&bundle.Bundle{
		Version: 1, Kind: bundle.KindBootstrap, RootKeyID: k.pin(), PeerID: id,
		Addresses: []string{addr + "/p2p/" + id},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: end,
	}, k.bootstrap)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func publish(t *testing.T, k *keySet, version int64, data []byte) mirror {
	link := func(raw []byte) *metadata.MetaFiles {
		h := sha256.Sum256(raw)
		return &metadata.MetaFiles{Version: version, Length: int64(len(raw)), Hashes: metadata.Hashes{"sha256": h[:]}}
	}
	info, err := metadata.TargetFile().FromBytes(target, data, "sha256")
	if err != nil {
		t.Fatal(err)
	}
	files := metadata.Targets(time.Now().Add(30 * 24 * time.Hour))
	files.Signed.Version = version
	files.Signed.Targets[target] = info
	filesRaw := signed(t, files, k.roles[metadata.TARGETS])
	snap := metadata.Snapshot(time.Now().Add(7 * 24 * time.Hour))
	snap.Signed.Version = version
	snap.Signed.Meta["targets.json"] = link(filesRaw)
	snapRaw := signed(t, snap, k.roles[metadata.SNAPSHOT])
	stamp := metadata.Timestamp(time.Now().Add(24 * time.Hour))
	stamp.Signed.Version = version
	stamp.Signed.Meta["snapshot.json"] = link(snapRaw)
	return mirror{
		"timestamp.json":                                          signed(t, stamp, k.roles[metadata.TIMESTAMP]),
		fmt.Sprintf("%d.snapshot.json", version):                  snapRaw,
		fmt.Sprintf("%d.targets.json", version):                   filesRaw,
		fmt.Sprintf("targets/%x.%s", sha256.Sum256(data), target): data,
	}
}
