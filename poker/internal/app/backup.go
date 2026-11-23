package app

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Backup writes a consistent copy of the live database into dir.
//
// VACUUM INTO reads through a transaction, so the snapshot is valid even while a
// hand is in progress, and the result is a small self-contained SQLite file with
// no WAL sidecars — which is exactly what you want to hand back during a restore.
// The oldest snapshots beyond keep are removed afterwards.
func (s *Store) Backup(dir string, keep int, now time.Time) (string, error) {
	if keep <= 0 {
		keep = 7
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	target := filepath.Join(dir, "poker-"+now.Format("20060102-150405")+".db")
	if _, err := os.Stat(target); err == nil {
		// Two snapshots inside the same second: keep both instead of failing.
		target = filepath.Join(dir, "poker-"+now.Format("20060102-150405.000000000")+".db")
	}
	// VACUUM INTO takes a literal path, and a bound parameter is not accepted.
	statement := "VACUUM INTO '" + strings.ReplaceAll(target, "'", "''") + "'"
	if _, err := s.db.Exec(statement); err != nil {
		return "", fmt.Errorf("vacuum into %s: %w", target, err)
	}
	pruneBackups(dir, keep)
	return target, nil
}

// StartBackups takes a snapshot immediately and then repeats every interval,
// returning a function that stops the loop. A failed backup is logged and
// retried on the next tick: a broken backup must never take the game down.
// keep <= 0 or interval <= 0 disables the whole thing.
func (s *Store) StartBackups(dir string, keep int, interval time.Duration, log *slog.Logger) func() {
	if keep <= 0 || interval <= 0 {
		return func() {}
	}
	stop := make(chan struct{})
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		backupOnce(s, dir, keep, log)
		for {
			select {
			case <-ticker.C:
				backupOnce(s, dir, keep, log)
			case <-stop:
				return
			}
		}
	}()
	return func() { close(stop) }
}

func backupOnce(s *Store, dir string, keep int, log *slog.Logger) {
	path, err := s.Backup(dir, keep, time.Now())
	if err != nil {
		log.Error("database backup failed", "dir", dir, "error", err)
		return
	}
	log.Info("database backed up", "path", path)
}

// pruneBackups keeps the newest keep snapshots and deletes the rest. Anything
// that does not look like a snapshot is left alone: the directory may be shared
// with files a human put there on purpose.
func pruneBackups(dir string, keep int) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var snapshots []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), "poker-") || !strings.HasSuffix(entry.Name(), ".db") {
			continue
		}
		snapshots = append(snapshots, entry.Name())
	}
	if len(snapshots) <= keep {
		return
	}
	sort.Sort(sort.Reverse(sort.StringSlice(snapshots)))
	for _, name := range snapshots[keep:] {
		_ = os.Remove(filepath.Join(dir, name))
	}
}
