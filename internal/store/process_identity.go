package store

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// ErrProcessGone means the kernel confirmed exit or a zombie. A failed
// metadata read alone must never authorize replacing a registered process.
var ErrProcessGone = errors.New("process no longer running")

// UnverifiedProcessIdentity keeps failed legacy lookups distinct from both
// a real fingerprint mismatch and an empty (auto-captured) identity.
const UnverifiedProcessIdentity = "unverified"

// ProcessIdentity binds a PID to its kernel-reported start and executable
// name. Never use command-line arguments: foreground runs may carry invites.
func ProcessIdentity(pid int) (string, error) {
	if pid <= 0 || int(int32(pid)) != pid {
		return "", errors.New("invalid pid")
	}
	instance, err := processInstance(pid)
	if err != nil {
		return "", err
	}
	return identityDigest(fmt.Sprintf("process:%d:%s", pid, instance)), nil
}

func identityDigest(value string) string {
	return fmt.Sprintf("v2:%x", sha256.Sum256([]byte(value)))
}

// Keep empty reservations and already-normalized values intact. Other
// caller-supplied identities are opaque fences, not evidence of a live PID.
func privateIdentity(value string) string {
	if value == "" || value == UnverifiedProcessIdentity {
		return value
	}
	if digest, ok := strings.CutPrefix(value, "v2:"); ok && len(digest) == sha256.Size*2 && strings.Trim(digest, "0123456789abcdef") == "" {
		return value
	}
	return identityDigest("opaque:" + value)
}

// Legacy rows used PID:lstart command. Compare the complete original value
// only when reading such a row. Capture the new identity BEFORE checking the
// old one: never bind a PID recycled after that check to the old record.
func runIdentity(pid int, stored string) string {
	legacy, ok := strings.CutPrefix(stored, strconv.Itoa(pid)+":")
	if !ok || pid <= 0 {
		return privateIdentity(stored)
	}
	identity, err := ProcessIdentity(pid)
	if err != nil || legacy == "" {
		return UnverifiedProcessIdentity
	}
	out, err := exec.Command("ps", "-o", "lstart=", "-o", "command=", "-p", strconv.Itoa(pid)).Output()
	if err != nil || strings.TrimSpace(string(out)) != legacy {
		// Legacy text can differ solely due to locale or truncation.
		return UnverifiedProcessIdentity
	}
	return identity
}
