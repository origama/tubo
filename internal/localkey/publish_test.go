package localkey

import (
	"bytes"
	"crypto/ed25519"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// denyLink simulates a platform whose untrusted apps may not create hard links
// (Android SELinux), or a filesystem without them.
func denyLink(t *testing.T, errno error) {
	t.Helper()
	old := linkFile
	linkFile = func(string, string) error { return &os.LinkError{Op: "link", Err: errno} }
	t.Cleanup(func() { linkFile = old })
}

func TestProvisionWithoutHardLinks(t *testing.T) {
	for name, errno := range map[string]error{"EPERM": syscall.EPERM, "EACCES": syscall.EACCES, "ENOTSUP": syscall.ENOTSUP} {
		t.Run(name, func(t *testing.T) {
			denyLink(t, errno)
			path := filepath.Join(t.TempDir(), "secrets", "pipes", "owner.key")
			first, err := Provision(path)
			if err != nil {
				t.Fatalf("provision without link: %v", err)
			}
			loaded, err := Load(path)
			if err != nil || !bytes.Equal(first, loaded) {
				t.Fatalf("durable key mismatch: %v", err)
			}
			if got := modeOf(t, path); got != 0o600 {
				t.Fatalf("mode %o", got)
			}
			entries, _ := os.ReadDir(filepath.Dir(path))
			if got := entryNames(entries); len(got) != 1 || got[0] != "owner.key" {
				t.Fatalf("leftovers: %v", got)
			}
			again, err := Provision(path)
			if err != nil || !bytes.Equal(first, again) {
				t.Fatalf("second provision must return the same key: %v", err)
			}
		})
	}
}

func TestFallbackNeverReplacesExistingKey(t *testing.T) {
	denyLink(t, syscall.EPERM)
	dir := t.TempDir()
	path := filepath.Join(dir, "owner.key")
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	_, existing, _ := ed25519.GenerateKey(nil)
	if err := writeDurableNoClobber(path, existing); err != nil {
		t.Fatalf("first write: %v", err)
	}
	_, other, _ := ed25519.GenerateKey(nil)
	err := writeDurableNoClobber(path, other)
	if !errors.Is(err, ErrUnsafe) {
		t.Fatalf("want ErrUnsafe on existing key, got %v", err)
	}
	loaded, err := Load(path)
	if err != nil || !bytes.Equal(loaded, existing) {
		t.Fatal("existing key was replaced")
	}
	entries, _ := os.ReadDir(dir)
	if got := entryNames(entries); len(got) != 1 || got[0] != "owner.key" {
		t.Fatalf("tmp leaked: %v", got)
	}
}

func TestUnrelatedLinkErrorsStillFail(t *testing.T) {
	denyLink(t, syscall.EIO)
	path := filepath.Join(t.TempDir(), "secrets", "owner.key")
	if _, err := Provision(path); err == nil {
		t.Fatal("I/O error must not be papered over by rename")
	}
	if _, err := os.Lstat(path); err == nil {
		t.Fatal("key published despite failure")
	}
}

func TestConcurrentProvisionWithoutHardLinks(t *testing.T) {
	denyLink(t, syscall.EPERM)
	path := filepath.Join(t.TempDir(), "secrets", "owner.key")
	const workers = 16
	start := make(chan struct{})
	keys := make(chan ed25519.PrivateKey, workers)
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		go func() {
			<-start
			k, err := Provision(path)
			if err != nil {
				errs <- err
				return
			}
			keys <- k
		}()
	}
	close(start)
	var first ed25519.PrivateKey
	for i := 0; i < workers; i++ {
		select {
		case err := <-errs:
			t.Fatalf("provision: %v", err)
		case k := <-keys:
			if first == nil {
				first = k
			} else if !bytes.Equal(first, k) {
				t.Fatal("different keys under concurrency")
			}
		}
	}
}
