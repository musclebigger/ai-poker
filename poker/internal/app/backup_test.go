package app

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A snapshot has to be something you can actually restore, not just a file that
// exists: this opens the copy as a data directory of its own and checks the
// balances survived.
func TestBackupWritesARestorableSnapshot(t *testing.T) {
	dir := t.TempDir()
	store := openTestStore(t, dir, 100_000, []string{"alice", "bob"})
	if err := store.Allocate("alice", 40_000); err != nil {
		t.Fatal(err)
	}

	backupDir := filepath.Join(dir, "backups")
	snapshot := time.Date(2026, 11, 23, 15, 4, 5, 0, time.Local)
	path, err := store.Backup(backupDir, 7, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(path) != "poker-20261123-150405.db" {
		t.Fatalf("snapshot name: %s", filepath.Base(path))
	}

	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	restoreDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(restoreDir, "poker.db"), body, 0o600); err != nil {
		t.Fatal(err)
	}
	restored, err := OpenStore(restoreDir, 100_000)
	if err != nil {
		t.Fatalf("open restored snapshot: %v", err)
	}
	defer restored.Close()

	got := restored.Snapshot()
	if got.PoolTotal != 100_000 || got.Reserve != 60_000 || got.Members["alice"].Available != 40_000 {
		t.Fatalf("restored state is wrong: pool=%d reserve=%d alice=%d",
			got.PoolTotal, got.Reserve, got.Members["alice"].Available)
	}
	if len(got.Ledger) == 0 {
		t.Fatal("restored snapshot lost the ledger")
	}
}

// Old snapshots must age out, or the data volume grows until someone notices.
func TestBackupPrunesOldSnapshots(t *testing.T) {
	dir := t.TempDir()
	store := openTestStore(t, dir, 100_000, []string{"alice"})
	backupDir := filepath.Join(dir, "backups")

	base := time.Date(2026, 11, 23, 10, 0, 0, 0, time.Local)
	for i := 0; i < 5; i++ {
		if _, err := store.Backup(backupDir, 2, base.Add(time.Duration(i)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(backupDir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	if len(names) != 2 {
		t.Fatalf("kept %d snapshots: %v", len(names), names)
	}
	for _, name := range names {
		if name != "poker-20261123-100300.db" && name != "poker-20261123-100400.db" {
			t.Fatalf("kept the wrong snapshot: %s", name)
		}
	}
}

// Two snapshots in the same second must not fight over one filename.
func TestBackupKeepsSameSecondSnapshots(t *testing.T) {
	dir := t.TempDir()
	store := openTestStore(t, dir, 100_000, []string{"alice"})
	backupDir := filepath.Join(dir, "backups")
	at := time.Date(2026, 11, 23, 10, 0, 0, 0, time.Local)

	first, err := store.Backup(backupDir, 7, at)
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.Backup(backupDir, 7, at)
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatalf("second snapshot overwrote the first: %s", first)
	}
}

// keep <= 0 turns the whole loop off, which is what a throwaway test instance
// wants.
func TestBackupLoopCanBeDisabled(t *testing.T) {
	dir := t.TempDir()
	store := openTestStore(t, dir, 100_000, []string{"alice"})
	backupDir := filepath.Join(dir, "backups")
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	stop := store.StartBackups(backupDir, 0, time.Hour, log)
	stop()
	if entries, err := os.ReadDir(backupDir); err == nil && len(entries) > 0 {
		t.Fatalf("disabled backup wrote %d files", len(entries))
	}
}
