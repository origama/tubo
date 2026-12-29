// Isolated feasibility test, not part of the Tubo client or its trust store.
package bootstraprotation

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/origama/tubo/internal/reachability/bundle"
	"github.com/theupdateframework/go-tuf/v2/metadata"
	"github.com/theupdateframework/go-tuf/v2/metadata/config"
	"github.com/theupdateframework/go-tuf/v2/metadata/trustedmetadata"
	"github.com/theupdateframework/go-tuf/v2/metadata/updater"
)

const (
	target      = "bootstrap.bundle"
	pinField    = "x-tubo-bootstrap-ed25519"
	maxMetadata = 64 << 10
)

// Single writer, private temporary directory, trusted local storage. Provisioning
// is a separate operation; a restart must never silently recreate a missing pin.
type client struct{ dir, peer string }

func provision(t *testing.T, k *keySet) client {
	c := client{dir: t.TempDir(), peer: newPeer(t)}
	if err := c.Persist(t.Context(), metadata.ROOT, k.root(t, 1, nil, k.roots[:2])); err != nil {
		t.Fatal(err)
	}
	return c
}

func (c client) path(role string) (string, error) {
	switch role {
	case metadata.ROOT, metadata.TIMESTAMP, metadata.SNAPSHOT, metadata.TARGETS:
		return filepath.Join(c.dir, role+".json"), nil
	default:
		return "", errors.New("only top-level roles are supported")
	}
}

func readBounded(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || int64(len(data)) > limit {
		return nil, errors.New("invalid cached file size")
	}
	return data, nil
}

func (c client) Load(ctx context.Context, role string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	path, err := c.path(role)
	if err != nil {
		return nil, err
	}
	return readBounded(path, maxMetadata)
}

func (c client) Persist(ctx context.Context, role string, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	path, err := c.path(role)
	if err != nil {
		return err
	}
	if len(data) == 0 || len(data) > maxMetadata {
		return errors.New("invalid metadata size")
	}
	if err := os.WriteFile(path+".new", data, 0600); err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}

var errTarget = errors.New("missing or invalid Tubo target")

func checkTarget(info *metadata.TargetFiles) error {
	if info == nil || info.Path != target || info.Length <= 0 || info.Length > bundle.MaxBundleSize || len(info.Hashes["sha256"]) != sha256.Size {
		return errTarget
	}
	return nil
}

// Only authenticated root metadata can name the Tubo verifier key. Neither
// targets metadata nor the bundle itself gets to supply its own trust anchor.
func (c client) verify(root *metadata.Metadata[metadata.RootType], raw []byte, now time.Time) (*bundle.Bundle, error) {
	id, _ := root.Signed.UnrecognizedFields[pinField].(string)
	pub, err := hex.DecodeString(id)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return nil, bundle.ErrUnpinnedRoot
	}
	pin := bundle.Root{KeyID: id, Role: bundle.RoleBootstrap, Public: pub}
	b, err := bundle.ParseVerify(raw, []bundle.Root{pin}, now)
	if err != nil {
		return nil, err
	}
	if b.PeerID != c.peer {
		return nil, fmt.Errorf("unexpected relay: %w", bundle.ErrIdentityMismatch)
	}
	return b, nil
}

func (c client) refresh(ctx context.Context, repo mirror) error {
	cfg, err := config.New(base, nil)
	if err != nil {
		return err
	}
	cfg.Fetcher, cfg.MetadataStore = repo, c
	cfg.RootMaxLength, cfg.TargetsMaxLength, cfg.SnapshotMaxLength = maxMetadata, maxMetadata, maxMetadata
	u, err := updater.NewContext(ctx, cfg)
	if err != nil {
		return err
	}
	if err := u.RefreshContext(ctx); err != nil {
		return err
	}
	info := u.GetTopLevelTargets()[target]
	if err := checkTarget(info); err != nil {
		return err
	}
	// go-tuf verifies the target before writing it. Stage separately because
	// the Tubo signature, validity window and expected peer still need checks.
	stage := filepath.Join(c.dir, target+".new")
	defer os.Remove(stage)
	_, raw, err := u.DownloadTargetContext(ctx, info, stage, "")
	if err != nil {
		return err
	}
	if _, err := c.verify(u.GetTrustedMetadataSet().Root, raw, time.Now()); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.Rename(stage, filepath.Join(c.dir, target))
}

func (c client) offline(ctx context.Context) (*bundle.Bundle, error) {
	return c.offlineAt(ctx, time.Now())
}

// Never equate 'active file present' with 'still authorized by current metadata'.
// Recheck the chain on every offline read, including an interrupted update.
func (c client) offlineAt(ctx context.Context, now time.Time) (*bundle.Bundle, error) {
	docs := make(map[string][]byte)
	for _, role := range []string{metadata.ROOT, metadata.TIMESTAMP, metadata.SNAPSHOT, metadata.TARGETS} {
		raw, err := c.Load(ctx, role)
		if err != nil {
			return nil, err
		}
		docs[role] = raw
	}
	trusted, err := trustedmetadata.New(docs[metadata.ROOT])
	if err != nil {
		return nil, err
	}
	trusted.RefTime = now
	if _, err := trusted.UpdateTimestamp(docs[metadata.TIMESTAMP]); err != nil {
		return nil, err
	}
	if _, err := trusted.UpdateSnapshot(docs[metadata.SNAPSHOT], false); err != nil {
		return nil, err
	}
	files, err := trusted.UpdateTargets(docs[metadata.TARGETS])
	if err != nil {
		return nil, err
	}
	info := files.Signed.Targets[target]
	if err := checkTarget(info); err != nil {
		return nil, err
	}
	raw, err := readBounded(filepath.Join(c.dir, target), bundle.MaxBundleSize)
	if err != nil {
		return nil, err
	}
	if err := info.VerifyLengthHashes(raw); err != nil {
		return nil, err
	}
	return c.verify(trusted.Root, raw, now)
}
