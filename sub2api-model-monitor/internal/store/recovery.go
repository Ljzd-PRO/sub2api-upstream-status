package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Ljzd-PRO/sub2api-model-monitor/internal/sub2api"
)

const journalKey = "routing_journal"

var _ sub2api.Journal = (*Store)(nil)

func (s *Store) Load(ctx context.Context) (*sub2api.Operation, error) {
	value, err := s.GetMetadata(ctx, journalKey)
	if err != nil || value == "" {
		return nil, err
	}
	var operation sub2api.Operation
	if err := json.Unmarshal([]byte(value), &operation); err != nil {
		return nil, fmt.Errorf("invalid routing journal: %w", err)
	}
	return &operation, nil
}

func (s *Store) Save(ctx context.Context, operation sub2api.Operation) error {
	data, err := json.Marshal(operation)
	if err != nil {
		return err
	}
	return s.SetMetadata(ctx, journalKey, string(data))
}

func (s *Store) Clear(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM metadata WHERE key=?`, journalKey)
	return err
}

// Backup makes a consistent standalone snapshot, including committed WAL data.
func (s *Store) Backup(ctx context.Context, destination string) error {
	return copySQLite(ctx, s.db, destination, false)
}

// Restore installs a validated backup into an absent destination. The restored
// data is paused until the service has inspected its persisted routing journal.
func Restore(ctx context.Context, source, destination string) error {
	db, err := openSQLite(source, true)
	if err != nil {
		return err
	}
	defer db.Close()
	return copySQLite(ctx, db, destination, true)
}

func copySQLite(ctx context.Context, db *sql.DB, destination string, pause bool) error {
	if destination == "" {
		return errors.New("backup or restore destination is required")
	}
	for _, path := range []string{destination, destination + "-wal", destination + "-shm"} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			if err != nil {
				return err
			}
			return errors.New("destination or its SQLite sidecar already exists")
		}
	}
	dir := filepath.Dir(destination)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	work, err := os.MkdirTemp(dir, ".model-monitor-snapshot-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	snapshot := filepath.Join(work, "snapshot.sqlite")
	if _, err := db.ExecContext(ctx, `VACUUM INTO ?`, snapshot); err != nil {
		return fmt.Errorf("make SQLite snapshot: %w", err)
	}
	if err := os.Chmod(snapshot, 0600); err != nil {
		return err
	}
	if err := inspectSnapshot(ctx, snapshot, pause); err != nil {
		return err
	}
	file, err := os.OpenFile(snapshot, os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	if err := errors.Join(file.Sync(), file.Close()); err != nil {
		return err
	}
	if err := os.Link(snapshot, destination); err != nil {
		return fmt.Errorf("publish SQLite snapshot: %w", err)
	}
	parent, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(parent.Sync(), parent.Close())
}

func inspectSnapshot(ctx context.Context, path string, pause bool) error {
	db, err := openSQLite(path, !pause)
	if err != nil {
		return err
	}
	defer db.Close()
	version, appID, err := versionOf(ctx, db)
	if err != nil {
		return err
	}
	if appID != applicationID || (version != 1 && version != schemaVersion) {
		return errors.New("snapshot does not have a supported monitor schema")
	}
	var result string
	if err := db.QueryRowContext(ctx, `PRAGMA quick_check`).Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return fmt.Errorf("snapshot integrity check: %s", result)
	}
	if pause {
		store := Store{db: db}
		return store.SetPaused(ctx, true)
	}
	return nil
}
