//go:build windows

package storage

import (
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/sergpolozov/agentbridge/internal/security"
)

// FileLock provides a lockfile-based exclusive lock on Windows.
type FileLock struct {
	path string
	file *os.File
}

// AcquireLock creates an exclusive lockfile with retry.
func AcquireLock(lockPath string) (*FileLock, error) {
	if err := os.MkdirAll(filepath.Dir(lockPath), security.DirPerm); err != nil {
		return nil, err
	}
	for i := 0; i < 100; i++ {
		f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_RDWR, security.FilePerm)
		if err == nil {
			return &FileLock{path: lockPath, file: f}, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		time.Sleep(20 * time.Millisecond)
	}
	return nil, errors.New("timeout acquiring lockfile: " + lockPath)
}

// Release removes the lockfile.
func (l *FileLock) Release() error {
	if l == nil || l.file == nil {
		return nil
	}
	_ = l.file.Close()
	l.file = nil
	return os.Remove(l.path)
}
