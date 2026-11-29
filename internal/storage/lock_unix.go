//go:build !windows

package storage

import (
	"os"
	"path/filepath"
	"syscall"

	"github.com/sergpolozov/agentbridge/internal/security"
)

// FileLock provides an exclusive advisory lock on a lock file.
type FileLock struct {
	file *os.File
}

// AcquireLock opens or creates lockPath and acquires an exclusive flock.
func AcquireLock(lockPath string) (*FileLock, error) {
	if err := os.MkdirAll(filepath.Dir(lockPath), security.DirPerm); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, security.FilePerm)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()
		return nil, err
	}
	return &FileLock{file: f}, nil
}

// Release unlocks and closes the lock file.
func (l *FileLock) Release() error {
	if l == nil || l.file == nil {
		return nil
	}
	err1 := syscall.Flock(int(l.file.Fd()), syscall.LOCK_UN)
	err2 := l.file.Close()
	l.file = nil
	if err1 != nil {
		return err1
	}
	return err2
}
