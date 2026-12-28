//go:build !darwin && !linux

package store

import "errors"

func processInstance(pid int) (string, error) {
	return "", errors.New("process identity unsupported on this platform")
}
