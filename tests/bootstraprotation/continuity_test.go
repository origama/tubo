package bootstraprotation

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/origama/tubo/internal/reachability/bundle"
	"github.com/theupdateframework/go-tuf/v2/metadata"
	"golang.org/x/sys/unix"
)

// Reissue one timestamp pointing at the same snapshot. No access to the root,
// snapshot, targets or Tubo signing keys is needed for this operation.
func stampOnly(t *testing.T, initial mirror, key ed25519.PrivateKey, expires time.Time) mirror {
	t.Helper()
	stamp, err := metadata.Timestamp().FromBytes(initial["timestamp.json"])
	if err != nil {
		t.Fatal(err)
	}
	stamp.ClearSignatures()
	stamp.Signed.Version++
	stamp.Signed.Expires = expires
	return mirror{"timestamp.json": signed(t, stamp, key)}
}

func TestRefreshTimestampWithoutTarget(t *testing.T) {
	k := newKeys(t)
	c := provision(t, k)
	now := time.Now().UTC().Truncate(time.Second)
	end := now.Add(30 * 24 * time.Hour)
	initial := publish(t, k, 1, k.issue(t, c.peer, end))
	if err := c.refresh(t.Context(), initial); err != nil {
		t.Fatal(err)
	}
	// Independent test policy: extend freshness to six days from now with
	// a signed timestamp. The original snapshot is valid for seven days.
	expiry := now.Add(6 * 24 * time.Hour)
	stamp := stampOnly(t, initial, k.roles[metadata.TIMESTAMP], expiry)
	if err := c.refresh(t.Context(), stamp); err != nil {
		t.Fatalf("timestamp-only refresh: %v", err)
	}
	if err := c.refresh(t.Context(), initial); !errors.Is(err, &metadata.ErrBadVersionNumber{}) {
		t.Fatalf("stale timestamp replay: %v", err)
	}
	if b, err := c.offlineAt(t.Context(), expiry.Add(-time.Nanosecond)); err != nil || !b.NotAfter.Equal(end) {
		t.Fatalf("verified offline window lost: %v", err)
	}
	for _, at := range []time.Time{expiry, expiry.Add(time.Nanosecond)} {
		if b, err := c.offlineAt(t.Context(), at); b != nil || !errors.Is(err, &metadata.ErrExpiredMetadata{}) {
			t.Fatalf("timestamp expiry must be exclusive: %v", err)
		}
	}
	if err := os.WriteFile(filepath.Join(c.dir, target), []byte("truncated"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := c.refresh(t.Context(), stamp); err == nil {
		t.Fatal("timestamp alone repaired invalid target")
	}
}

func TestTimestampCannotExtendSnapshot(t *testing.T) {
	k := newKeys(t)
	c := provision(t, k)
	now := time.Now().UTC()
	initial := publish(t, k, 1, k.issue(t, c.peer, now.Add(30*24*time.Hour)))
	snap, err := metadata.Snapshot().FromBytes(initial["1.snapshot.json"])
	if err != nil {
		t.Fatal(err)
	}
	initial["timestamp.json"] = stampOnly(t, initial, k.roles[metadata.TIMESTAMP], snap.Signed.Expires.Add(time.Hour))["timestamp.json"]
	if err := c.refresh(t.Context(), initial); err != nil {
		t.Fatal(err)
	}
	if b, err := c.offlineAt(t.Context(), snap.Signed.Expires); b != nil || !errors.Is(err, &metadata.ErrExpiredMetadata{}) {
		t.Fatalf("snapshot expired while timestamp still valid: %v", err)
	}
}

func TestNewPinRechecksCachedBundle(t *testing.T) {
	k := newKeys(t)
	c := provision(t, k)
	initial := publish(t, k, 1, k.issue(t, c.peer, time.Now().Add(time.Hour)))
	if err := c.refresh(t.Context(), initial); err != nil {
		t.Fatal(err)
	}
	k.bootstrap = newKeys(t).bootstrap
	initial["2.root.json"] = k.root(t, 2, nil, k.roots[:2])
	if err := c.refresh(t.Context(), initial); !errors.Is(err, bundle.ErrUnpinnedRoot) {
		t.Fatalf("cached bytes trusted despite new pin: %v", err)
	}
	if b, err := c.offline(t.Context()); err == nil || b != nil {
		t.Fatal("cached bytes accepted after signer retirement")
	}
}

func TestInterruptedUpdateRejectsStaleChainAndRecovers(t *testing.T) {
	k := newKeys(t)
	end := time.Now().Add(time.Hour)
	for _, missing := range []string{"2.snapshot.json", "2.targets.json", "targets/"} {
		t.Run(missing, func(t *testing.T) {
			c := provision(t, k)
			old := publish(t, k, 1, k.issue(t, c.peer, end))
			if err := c.refresh(t.Context(), old); err != nil {
				t.Fatal(err)
			}
			until := end.Add(time.Hour)
			next := publish(t, k, 2, k.issue(t, c.peer, until))
			incomplete := mirror{}
			for path, data := range next {
				if !strings.HasPrefix(path, missing) {
					incomplete[path] = data
				}
			}
			if err := c.refresh(t.Context(), incomplete); !errors.Is(err, &metadata.ErrDownloadHTTP{}) {
				t.Fatalf("expected interrupted fetch, got %v", err)
			}
			if b, err := c.offline(t.Context()); err == nil || b != nil {
				t.Fatal("accepted stale file after metadata advanced")
			}
			if err := c.refresh(t.Context(), old); !errors.Is(err, &metadata.ErrBadVersionNumber{}) {
				t.Fatalf("lost timestamp rollback protection: %v", err)
			}
			if err := c.refresh(t.Context(), next); err != nil {
				t.Fatal(err)
			}
			if b, err := c.offline(t.Context()); err != nil || !b.NotAfter.Equal(until) {
				t.Fatalf("retry did not activate the new bundle: %v", err)
			}
		})
	}
}

func TestPartialHistoryLossDoesNotResetRollbackProtection(t *testing.T) {
	k := newKeys(t)
	for _, lost := range []string{metadata.TIMESTAMP, metadata.SNAPSHOT, metadata.TARGETS} {
		t.Run(lost, func(t *testing.T) {
			c := provision(t, k)
			data := k.issue(t, c.peer, time.Now().Add(time.Hour))
			if err := c.refresh(t.Context(), publish(t, k, 2, data)); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(c.dir, trustFile)
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var docs map[string][]byte
			if err := json.Unmarshal(raw, &docs); err != nil {
				t.Fatal(err)
			}
			delete(docs, lost)
			partial, err := json.Marshal(docs)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, partial, 0600); err != nil {
				t.Fatal(err)
			}
			if err := c.refresh(t.Context(), publish(t, k, 1, data)); err == nil {
				t.Fatal("older repository accepted after history loss")
			}
			if b, err := c.offline(t.Context()); err == nil || b != nil {
				t.Fatal("cache used without complete history")
			}
		})
	}
}

func TestBusyTrustDirectory(t *testing.T) {
	k := newKeys(t)
	c := provision(t, k)
	repo := publish(t, k, 1, k.issue(t, c.peer, time.Now().Add(time.Hour)))
	if err := c.refresh(t.Context(), repo); err != nil {
		t.Fatal(err)
	}
	other, err := os.Open(c.dir)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if err := unix.Flock(int(other.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if err := c.refresh(t.Context(), repo); !errors.Is(err, unix.EWOULDBLOCK) {
		t.Fatalf("conflicting writer: %v", err)
	}
	if b, err := c.offline(t.Context()); b != nil || !errors.Is(err, unix.EWOULDBLOCK) {
		t.Fatalf("conflicting reader: %v", err)
	}
	if err := other.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.offline(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestRootPolicyPrecedesPersistence(t *testing.T) {
	for _, tc := range []string{"lower threshold", "role reuse", "bootstrap reuse", "missing pin"} {
		t.Run(tc, func(t *testing.T) {
			k := newKeys(t)
			c := provision(t, k)
			initial := publish(t, k, 1, k.issue(t, c.peer, time.Now().Add(time.Hour)))
			if err := c.refresh(t.Context(), initial); err != nil {
				t.Fatal(err)
			}
			r, err := metadata.Root().FromBytes(k.root(t, 2, nil, k.roots[:2]))
			if err != nil {
				t.Fatal(err)
			}
			r.ClearSignatures()
			switch tc {
			case "lower threshold":
				r.Signed.Roles[metadata.ROOT].Threshold = 1
			case "role reuse":
				r.Signed.Roles[metadata.TARGETS].KeyIDs = r.Signed.Roles[metadata.SNAPSHOT].KeyIDs
			case "bootstrap reuse":
				k.bootstrap = k.roles[metadata.TIMESTAMP]
				r.Signed.UnrecognizedFields[pinField] = k.pin()
			case "missing pin":
				delete(r.Signed.UnrecognizedFields, pinField)
			}
			initial["2.root.json"] = signed(t, r, k.roots[:2]...)
			if err := c.refresh(t.Context(), initial); err == nil {
				t.Fatal("unsafe root accepted")
			}
			if _, err := c.offline(t.Context()); err != nil {
				t.Fatalf("rejected root changed offline state: %v", err)
			}
		})
	}
}
