package bootstraprotation

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/origama/tubo/internal/reachability/bundle"
	"github.com/theupdateframework/go-tuf/v2/metadata"
)

func TestRenewAndRotate(t *testing.T) {
	old, next := newKeys(t), newKeys(t)
	c := provision(t, old)
	end := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	for i, keys := range []*keySet{old, old, next} {
		until := end.Add(time.Duration(i) * time.Hour)
		repo := publish(t, keys, int64(i+1), keys.issue(t, c.peer, until))
		if keys == next {
			repo["2.root.json"] = next.root(t, 2, old.roots[:2], next.roots[:2])
		}
		if err := c.refresh(t.Context(), repo); err != nil {
			t.Fatal(err)
		}
		// Discard all updater state. Only the test directory survives.
		restarted := client{dir: c.dir, peer: c.peer}
		b, err := restarted.offline(t.Context())
		if err != nil || b.RootKeyID != keys.pin() || !b.NotAfter.Equal(until) || b.PeerID != c.peer {
			t.Fatalf("generation %d failed after restart: %v", i+1, err)
		}
	}
	if err := c.refresh(t.Context(), publish(t, old, 4, old.issue(t, c.peer, end))); !errors.Is(err, &metadata.ErrUnsignedMetadata{}) {
		t.Fatalf("retired repository keys: %v", err)
	}
	if err := c.refresh(t.Context(), publish(t, next, 4, old.issue(t, c.peer, end))); !errors.Is(err, bundle.ErrUnpinnedRoot) {
		t.Fatalf("retired Tubo key in newly authenticated target: %v", err)
	}
	if b, err := c.offline(t.Context()); err == nil || b != nil {
		t.Fatal("silently fell back to older target after newer metadata was accepted")
	}
}

func TestReplaceOnlyBootstrapSigner(t *testing.T) {
	old := newKeys(t)
	c := provision(t, old)
	end := time.Now().Add(7 * 24 * time.Hour)
	previous := old.issue(t, c.peer, end)
	if err := c.refresh(t.Context(), publish(t, old, 1, previous)); err != nil {
		t.Fatal(err)
	}
	// Metadata version changes, but the offline quorum and repository keys do not.
	next := *old
	next.bootstrap = newKeys(t).bootstrap
	repo := publish(t, &next, 2, next.issue(t, c.peer, end))
	repo["2.root.json"] = next.root(t, 2, nil, old.roots[:2])
	if err := c.refresh(t.Context(), repo); err != nil {
		t.Fatal(err)
	}
	if b, err := c.offline(t.Context()); err != nil || b.RootKeyID != next.pin() {
		t.Fatalf("new signer unavailable: %v", err)
	}
	// A week-long bundle does not grant a week of offline use with a 24h timestamp.
	if b, err := c.offlineAt(t.Context(), time.Now().Add(25*time.Hour)); b != nil || !errors.Is(err, &metadata.ErrExpiredMetadata{}) {
		t.Fatalf("stale timestamp with unexpired bundle: %v", err)
	}
	if err := c.refresh(t.Context(), publish(t, &next, 3, previous)); !errors.Is(err, bundle.ErrUnpinnedRoot) {
		t.Fatalf("retired signer after same-root rotation: %v", err)
	}
}

func TestMissingRootDoesNotReprovision(t *testing.T) {
	k := newKeys(t)
	c := provision(t, k)
	repo := publish(t, k, 1, k.issue(t, c.peer, time.Now().Add(time.Hour)))
	if err := c.refresh(t.Context(), repo); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(c.dir, "root.json")); err != nil {
		t.Fatal(err)
	}
	repo["1.root.json"] = k.root(t, 1, nil, k.roots[:2])
	if err := c.refresh(t.Context(), repo); err == nil {
		t.Fatal("accepted network root without trust anchor")
	}
	if b, err := c.offline(t.Context()); b != nil || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing root: %v", err)
	}
}

func TestBothRootQuorumsRequired(t *testing.T) {
	old, next := newKeys(t), newKeys(t)
	for _, counts := range [][2]int{{1, 2}, {2, 1}} {
		c := provision(t, old)
		repo := publish(t, next, 2, next.issue(t, c.peer, time.Now().Add(time.Hour)))
		repo["2.root.json"] = next.root(t, 2, old.roots[:counts[0]], next.roots[:counts[1]])
		if err := c.refresh(t.Context(), repo); !errors.Is(err, &metadata.ErrUnsignedMetadata{}) {
			t.Fatalf("signatures %v: %v", counts, err)
		}
		if err := c.refresh(t.Context(), publish(t, old, 1, old.issue(t, c.peer, time.Now().Add(time.Hour)))); err != nil {
			t.Fatalf("failed rotation displaced trusted root: %v", err)
		}
	}
}

func TestInterruptedRotationDoesNotRestoreRetiredTrust(t *testing.T) {
	old, next := newKeys(t), newKeys(t)
	c := provision(t, old)
	end := time.Now().Add(time.Hour)
	v1 := publish(t, old, 1, old.issue(t, c.peer, end))
	if err := c.refresh(t.Context(), v1); err != nil {
		t.Fatal(err)
	}
	if err := c.refresh(t.Context(), mirror{"2.root.json": next.root(t, 2, old.roots[:2], next.roots[:2])}); err == nil {
		t.Fatal("missing timestamp accepted")
	}
	if b, err := c.offline(t.Context()); err == nil || b != nil {
		t.Fatal("stale chain accepted after root change")
	}
	if err := c.refresh(t.Context(), v1); err == nil {
		t.Fatal("retired trust reinstated")
	}
	// No copy of 2.root.json on this mirror: recovery needs the persisted root.
	if err := c.refresh(t.Context(), publish(t, next, 2, next.issue(t, c.peer, end))); err != nil {
		t.Fatal(err)
	}
}

func TestNoRollbackAndOfflineExpiry(t *testing.T) {
	k := newKeys(t)
	c := provision(t, k)
	end := time.Now().Add(time.Hour)
	first := publish(t, k, 1, k.issue(t, c.peer, end))
	for _, repo := range []mirror{first, publish(t, k, 2, k.issue(t, c.peer, end.Add(time.Hour)))} {
		if err := c.refresh(t.Context(), repo); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.refresh(t.Context(), first); !errors.Is(err, &metadata.ErrBadVersionNumber{}) {
		t.Fatalf("replayed mirror: %v", err)
	}
	if err := c.refresh(t.Context(), mirror{}); err == nil {
		t.Fatal("missing mirror not reported")
	}
	if b, err := c.offline(t.Context()); err != nil || !b.NotAfter.Equal(end.Add(time.Hour)) {
		t.Fatalf("offline verified target unavailable: %v", err)
	}
	if b, err := c.offlineAt(t.Context(), end.Add(2*time.Hour)); b != nil || !errors.Is(err, bundle.ErrExpired) {
		t.Fatalf("expired bundle: %v", err)
	}
	if b, err := c.offlineAt(t.Context(), end.Add(48*time.Hour)); b != nil || !errors.Is(err, &metadata.ErrExpiredMetadata{}) {
		t.Fatalf("expired TUF metadata: %v", err)
	}
	if err := os.WriteFile(filepath.Join(c.dir, target), []byte("truncated"), 0600); err != nil {
		t.Fatal(err)
	}
	if b, err := c.offline(t.Context()); err == nil || b != nil {
		t.Fatal("damaged cached target accepted")
	}
}

func TestInvalidCandidateNeverReplacesFile(t *testing.T) {
	k := newKeys(t)
	end := time.Now().Add(time.Hour)
	for tc, want := range map[string]error{
		"corrupt download":    &metadata.ErrLengthOrHashMismatch{},
		"bad inner signature": bundle.ErrInvalidSignature,
		"expired":             bundle.ErrExpired,
		"other peer":          bundle.ErrIdentityMismatch,
		"oversized":           errTarget,
	} {
		t.Run(tc, func(t *testing.T) {
			c := provision(t, k)
			initial := k.issue(t, c.peer, end)
			if err := c.refresh(t.Context(), publish(t, k, 1, initial)); err != nil {
				t.Fatal(err)
			}
			candidate := k.issue(t, c.peer, end.Add(time.Hour))
			switch tc {
			case "expired":
				candidate = k.issue(t, c.peer, time.Now().Add(-time.Minute))
			case "bad inner signature":
				candidate[len(candidate)-1] ^= 1
			case "other peer":
				candidate = k.issue(t, newPeer(t), end)
			case "oversized":
				candidate = make([]byte, bundle.MaxBundleSize+1)
			}
			repo := publish(t, k, 2, candidate)
			if tc == "corrupt download" {
				candidate[0] ^= 1
			}
			if err := c.refresh(t.Context(), repo); !errors.Is(err, want) {
				t.Fatalf("got %v, want %T: %v", err, want, want)
			}
			got, err := os.ReadFile(filepath.Join(c.dir, target))
			if err != nil || !bytes.Equal(got, initial) {
				t.Fatal("active file changed on failure")
			}
		})
	}
}
