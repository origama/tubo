package bootstraprotation

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/theupdateframework/go-tuf/v2/metadata"
	"golang.org/x/sys/unix"
)

// Lab only: cooperating processes on a private, trusted local filesystem.
// Hold the same directory lock for a full refresh or a full offline read.
func (c client) lock(mode int) (*os.File, error) {
	d, err := os.Open(c.dir)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(d.Fd()), mode|unix.LOCK_NB); err != nil {
		d.Close()
		return nil, err
	}
	return d, nil
}

// Store all high-water metadata together. Losing the file is an error, not
// permission to initialize from the mirror. Persist each accepted role before
// fetching the next one, including a replacement root on an interrupted run.
const trustFile = "trusted.json"

type roleStore struct {
	dir  *os.File
	docs map[string][]byte
}

func loadRoles(dir *os.File) (*roleStore, error) {
	// Four base64 documents plus JSON framing.
	raw, err := readBounded(filepath.Join(dir.Name(), trustFile), 6*maxMetadata)
	if err != nil {
		return nil, err
	}
	s := &roleStore{dir: dir}
	if err := json.Unmarshal(raw, &s.docs); err != nil {
		return nil, err
	}
	order := []string{metadata.ROOT, metadata.TIMESTAMP, metadata.SNAPSHOT, metadata.TARGETS}
	if len(s.docs) == 0 || len(s.docs) > len(order) {
		return nil, errors.New("invalid trusted role count")
	}
	for _, name := range order[:len(s.docs)] {
		if n := len(s.docs[name]); n == 0 || n > maxMetadata {
			return nil, errors.New("missing or invalid trusted role")
		}
	}
	if len(s.docs) < len(order) {
		if _, err := os.Stat(filepath.Join(dir.Name(), target)); !errors.Is(err, os.ErrNotExist) {
			return nil, errors.New("incomplete trust history for active target")
		}
	}
	if err := validateRoot(s.docs[metadata.ROOT]); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *roleStore) Load(ctx context.Context, name string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	data, ok := s.docs[name]
	if !ok {
		return nil, os.ErrNotExist
	}
	return data, nil
}

func (s *roleStore) Persist(ctx context.Context, name string, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(data) == 0 || len(data) > maxMetadata {
		return errors.New("invalid metadata size")
	}
	switch name {
	case metadata.ROOT:
		if err := validateRoot(data); err != nil {
			return err
		}
	case metadata.TIMESTAMP, metadata.SNAPSHOT, metadata.TARGETS:
	default:
		return errors.New("only top-level roles are supported")
	}
	// A failed write aborts this updater. Every retry reloads from disk.
	s.docs[name] = data
	raw, err := json.Marshal(s.docs)
	if err != nil {
		return err
	}
	path := filepath.Join(s.dir.Name(), trustFile)
	f, err := os.CreateTemp(s.dir.Name(), ".metadata-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(raw); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	return s.dir.Sync()
}
