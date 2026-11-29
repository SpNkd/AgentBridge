package storage

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/sergpolozov/agentbridge/internal/security"
)

type transactionFile struct {
	Path string `json:"path"`
	Data []byte `json:"data"`
}
type projectTransaction struct {
	ID    string            `json:"id"`
	Files []transactionFile `json:"files"`
}

// ApplyProjectTransaction writes several authoritative files with replayable
// journaling. If interrupted, RecoverProjectTransactions reapplies all writes.
func (s *Store) ApplyProjectTransaction(projectID string, files map[string][]byte) error {
	dir := s.ProjectDir(projectID)
	lock, err := AcquireLock(filepath.Join(dir, ".project.lock"))
	if err != nil {
		return err
	}
	defer func() { _ = lock.Release() }()
	if _, err := s.recoverProjectTransactionsLocked(projectID); err != nil {
		return err
	}
	if len(files) == 0 {
		return nil
	}
	names := make([]string, 0, len(files))
	for name := range files {
		clean := filepath.Clean(name)
		if filepath.IsAbs(name) || clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			return fmt.Errorf("unsafe transaction path %q", name)
		}
		names = append(names, clean)
	}
	sort.Strings(names)
	transaction := projectTransaction{Files: make([]transactionFile, 0, len(names))}
	hash := sha256.New()
	for _, name := range names {
		transaction.Files = append(transaction.Files, transactionFile{Path: name, Data: files[name]})
		_, _ = hash.Write([]byte(name))
		_, _ = hash.Write(files[name])
	}
	transaction.ID = hex.EncodeToString(hash.Sum(nil)[:12])
	journalDir := filepath.Join(dir, ".transactions")
	if err := os.MkdirAll(journalDir, security.DirPerm); err != nil {
		return err
	}
	journalPath := filepath.Join(journalDir, transaction.ID+".json")
	if _, err := os.Stat(journalPath); err == nil {
		return s.replayTransaction(projectID, journalPath)
	}
	data, err := json.Marshal(transaction)
	if err != nil {
		return err
	}
	if err := AtomicWriteFile(journalPath, data, security.FilePerm); err != nil {
		return err
	}
	return s.replayTransaction(projectID, journalPath)
}

// RecoverProjectTransactions replays incomplete multi-file updates safely and
// reports how many interrupted transactions were recovered.
func (s *Store) RecoverProjectTransactions(projectID string) (int, error) {
	dir := s.ProjectDir(projectID)
	lock, err := AcquireLock(filepath.Join(dir, ".project.lock"))
	if err != nil {
		return 0, err
	}
	defer func() { _ = lock.Release() }()
	return s.recoverProjectTransactionsLocked(projectID)
}

func (s *Store) recoverProjectTransactionsLocked(projectID string) (int, error) {
	dir := filepath.Join(s.ProjectDir(projectID), ".transactions")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	recovered := 0
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		if err := s.replayTransaction(projectID, filepath.Join(dir, entry.Name())); err != nil {
			return recovered, err
		}
		recovered++
	}
	return recovered, nil
}

func (s *Store) replayTransaction(projectID, journalPath string) error {
	data, err := os.ReadFile(journalPath)
	if err != nil {
		return err
	}
	var tx projectTransaction
	if err := json.Unmarshal(data, &tx); err != nil {
		return fmt.Errorf("decode project transaction %s: %w", filepath.Base(journalPath), err)
	}
	for _, file := range tx.Files {
		clean := filepath.Clean(file.Path)
		if filepath.IsAbs(file.Path) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			return fmt.Errorf("unsafe transaction journal path %q", file.Path)
		}
		if err := AtomicWriteFile(filepath.Join(s.ProjectDir(projectID), clean), file.Data, security.FilePerm); err != nil {
			return err
		}
	}
	if err := os.Remove(journalPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// StableTransactionTime formats the current UTC timestamp for generated state.
func StableTransactionTime() string { return time.Now().UTC().Format(time.RFC3339Nano) }
