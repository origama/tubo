package store

import (
	"errors"
	"fmt"

	"golang.org/x/sys/unix"
)

func processInstance(pid int) (string, error) {
	// The single-result helper translates a missing PID to generic EIO.
	entries, err := unix.SysctlKinfoProcSlice("kern.proc.pid", pid)
	if errors.Is(err, unix.ESRCH) || (err == nil && len(entries) == 0) {
		return "", ErrProcessGone
	}
	if err != nil {
		return "", err
	}
	p := entries[0].Proc
	name := unix.ByteSliceToString(p.P_comm[:])
	const zombie = 5 // SZOMB in Darwin's sys/proc.h
	if int(p.P_pid) == pid && p.P_stat == zombie {
		return "", ErrProcessGone
	}
	if int(p.P_pid) != pid || p.P_starttime.Sec <= 0 || name == "" {
		return "", errors.New("missing process identity")
	}
	return fmt.Sprintf("darwin:%d:%s", p.P_starttime.Nano(), name), nil
}
