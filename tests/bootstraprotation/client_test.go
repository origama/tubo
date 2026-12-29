// Isolated feasibility test, not part of the Tubo client or its trust store.
package bootstraprotation

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/origama/tubo/internal/reachability"
	"github.com/origama/tubo/internal/reachability/bundle"
	"github.com/theupdateframework/go-tuf/v2/metadata"
	"github.com/theupdateframework/go-tuf/v2/metadata/config"
	"github.com/theupdateframework/go-tuf/v2/metadata/trustedmetadata"
	"github.com/theupdateframework/go-tuf/v2/metadata/updater"
	"golang.org/x/sys/unix"
)

const (
	target      = "bootstrap.bundle"
	pinField    = "x-tubo-bootstrap-ed25519"
	maxMetadata = 64 << 10
)

// Private temporary directory, trusted local storage. Provisioning
// is a separate operation; a restart must never silently recreate a missing pin.
type client struct{ dir, peer string }

func provision(t *testing.T, k *keySet) client {
	c := client{dir: t.TempDir(), peer: newPeer(t)}
	dir, err := c.lock(unix.LOCK_EX)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	store := roleStore{dir: dir, docs: make(map[string][]byte)}
	if err := store.Persist(t.Context(), metadata.ROOT, k.root(t, 1, nil, k.roots[:2])); err != nil {
		t.Fatal(err)
	}
	return c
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

var errTarget = errors.New("missing or invalid Tubo target")

func checkTarget(info *metadata.TargetFiles) error {
	if info == nil || info.Path != target || info.Length <= 0 || info.Length > bundle.MaxBundleSize || len(info.Hashes["sha256"]) != sha256.Size {
		return errTarget
	}
	return nil
}

// Only the authenticated root metadata may name the Tubo signer.
func bootstrapPin(root *metadata.Metadata[metadata.RootType]) (bundle.Root, error) {
	id, _ := root.Signed.UnrecognizedFields[pinField].(string)
	pub, err := hex.DecodeString(id)
	if err != nil || len(pub) != ed25519.PublicKeySize || hex.EncodeToString(pub) != id {
		return bundle.Root{}, bundle.ErrUnpinnedRoot
	}
	return bundle.Root{KeyID: id, Role: bundle.RoleBootstrap, Public: pub}, nil
}

// go-tuf checks the old and new signature thresholds. Additionally keep the
// lab's minimum quorum and role separation invariant across replacements.
func validateRoot(data []byte) error {
	r, err := metadata.Root().FromBytes(data)
	if err != nil {
		return err
	}
	pin, err := bootstrapPin(r)
	if err != nil {
		return err
	}
	seen := map[string]bool{string(pin.Public): true}
	for _, name := range metadata.TOP_LEVEL_ROLE_NAMES {
		role := r.Signed.Roles[name]
		if role == nil || role.Threshold < 1 || role.Threshold > len(role.KeyIDs) ||
			(name == metadata.ROOT && (role.Threshold < 2 || len(role.KeyIDs) < 3)) {
			return errors.New("insufficient role quorum")
		}
		for _, id := range role.KeyIDs {
			key := r.Signed.Keys[id]
			if key == nil {
				return errors.New("missing role key")
			}
			pub, err := key.ToPublicKey()
			ed, ok := pub.(ed25519.PublicKey)
			if err != nil || !ok || len(ed) != ed25519.PublicKeySize || seen[string(ed)] {
				return errors.New("invalid or reused role key")
			}
			seen[string(ed)] = true
		}
	}
	return nil
}

func (c client) material(chain *trustedmetadata.TrustedMetadata, raw []byte, now time.Time) (*reachability.SignedBootstrap, error) {
	deadline := chain.Root.Signed.Expires
	// The experiment uses an exclusive upper bound for every layer, even
	// when a library considers equality with the expiration instant valid.
	for _, until := range []time.Time{chain.Root.Signed.Expires, chain.Timestamp.Signed.Expires,
		chain.Snapshot.Signed.Expires, chain.Targets[metadata.TARGETS].Signed.Expires} {
		if !now.Before(until) {
			return nil, &metadata.ErrExpiredMetadata{Msg: "bootstrap metadata expired"}
		}
		if until.Before(deadline) {
			deadline = until
		}
	}
	pin, err := bootstrapPin(chain.Root)
	if err != nil {
		return nil, err
	}
	return &reachability.SignedBootstrap{Raw: raw, Pin: pin, PeerID: c.peer, FreshUntil: deadline}, nil
}

func (c client) verify(chain *trustedmetadata.TrustedMetadata, raw []byte, now time.Time) (*bundle.Bundle, error) {
	in, err := c.material(chain, raw, now)
	if err != nil {
		return nil, err
	}
	b, _, err := in.Verify(now)
	return b, err
}

func (c client) refresh(ctx context.Context, repo mirror) error {
	cfg, err := config.New(base, nil)
	if err != nil {
		return err
	}
	cfg.Fetcher = repo
	return c.update(ctx, cfg)
}

func (c client) update(ctx context.Context, cfg *config.UpdaterConfig) error {
	dir, err := c.lock(unix.LOCK_EX)
	if err != nil {
		return err
	}
	defer dir.Close()
	store, err := loadRoles(dir)
	if err != nil {
		return err
	}
	cfg.MetadataStore = store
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
	chain := u.GetTrustedMetadataSet()
	// Timestamp-only renewal: reuse bytes only if authorized by the current
	// metadata, still signed by the current Tubo key and valid at use time.
	if raw, err := readBounded(filepath.Join(c.dir, target), bundle.MaxBundleSize); err == nil && info.VerifyLengthHashes(raw) == nil {
		if _, err := c.verify(&chain, raw, time.Now()); err != nil {
			return err
		}
		return ctx.Err()
	}
	// go-tuf verifies the target before writing it. Stage separately because
	// the Tubo signature, validity window and expected peer still need checks.
	stage := filepath.Join(c.dir, target+".new")
	defer os.Remove(stage)
	_, raw, err := u.DownloadTargetContext(ctx, info, stage, "")
	if err != nil {
		return err
	}
	if _, err := c.verify(&chain, raw, time.Now()); err != nil {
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

func (c client) offlineAt(ctx context.Context, now time.Time) (*bundle.Bundle, error) {
	b, _, err := reachability.BootstrapSource(c.source).Verify(ctx, now)
	return b, err
}

func (c client) source(ctx context.Context, now time.Time) (reachability.SignedBootstrap, error) {
	in, err := c.installed(ctx, now)
	if err != nil {
		return reachability.SignedBootstrap{}, err
	}
	return *in, nil
}

// Recheck the chain on every offline read, including an interrupted update.
func (c client) installed(ctx context.Context, now time.Time) (*reachability.SignedBootstrap, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dir, err := c.lock(unix.LOCK_SH)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	store, err := loadRoles(dir)
	if err != nil {
		return nil, err
	}
	docs := store.docs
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
	return c.material(trusted, raw, now)
}
