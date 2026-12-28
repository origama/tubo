package store

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/prometheus/procfs"
	"golang.org/x/sys/unix"
)

func processLookupError(pid int, err error) error {
	// A missing /proc path can also mean hidden or unmounted metadata.
	// Signal 0 only probes existence; it never delivers a signal.
	if errors.Is(err, os.ErrNotExist) && unix.Kill(pid, 0) == unix.ESRCH {
		return ErrProcessGone
	}
	return err
}

func processInstance(pid int) (string, error) {
	proc, err := procfs.NewProc(pid)
	if err != nil {
		return "", processLookupError(pid, err)
	}
	stat, err := proc.Stat()
	if err != nil {
		return "", processLookupError(pid, err)
	}
	if stat.State == "Z" || stat.State == "X" {
		return "", ErrProcessGone
	}
	// Starttime counts ticks since boot, not since the Unix epoch.
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return "", err
	}
	bootID := strings.TrimSpace(string(boot))
	if bootID == "" || stat.Starttime == 0 || stat.Comm == "" {
		return "", errors.New("missing process identity")
	}
	return fmt.Sprintf("linux:%s:%d:%s", bootID, stat.Starttime, stat.Comm), nil
}
