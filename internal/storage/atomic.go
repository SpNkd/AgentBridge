package storage

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/sergpolozov/agentbridge/internal/security"
)

// ErrVersionConflict is returned when an optimistic concurrency check fails.
var ErrVersionConflict = errors.New("storage version conflict: project was modified concurrently")

// AtomicWriteFile writes data to a temporary file in the same directory,
// fsyncs it, and atomically renames it over targetPath.
func AtomicWriteFile(targetPath string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(targetPath)
	if err := os.MkdirAll(dir, security.DirPerm); err != nil {
		return err
	}
	var rnd [6]byte
	_, _ = rand.Read(rnd[:])
	tmpPath := filepath.Join(dir, fmt.Sprintf(".%s.tmp.%s", filepath.Base(targetPath), hex.EncodeToString(rnd[:])))

	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

// AppendLineLocked appends a single line (adding '\n' if needed) under an
// exclusive advisory lock to prevent interleaved JSONL writes.
func AppendLineLocked(targetPath string, line []byte) error {
	lock, err := AcquireLock(targetPath + ".lock")
	if err != nil {
		return err
	}
	defer func() { _ = lock.Release() }()

	if err := os.MkdirAll(filepath.Dir(targetPath), security.DirPerm); err != nil {
		return err
	}
	f, err := os.OpenFile(targetPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, security.FilePerm)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	if len(line) == 0 || line[len(line)-1] != '\n' {
		line = append(line, '\n')
	}
	if _, err := f.Write(line); err != nil {
		return err
	}
	return f.Sync()
}
