// Package store persists scheduled work, detection evidence, and routing recovery
// state in a single SQLite database.
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

const schemaVersion = 2

const applicationID = 0x534D4D31

type Store struct {
	db *sql.DB
}

const schemaV1 = `
CREATE TABLE IF NOT EXISTS metadata (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS targets (
    key TEXT PRIMARY KEY,
    account_id INTEGER NOT NULL CHECK(account_id > 0),
    requested_model TEXT NOT NULL,
    expected_models TEXT NOT NULL,
    active INTEGER NOT NULL CHECK(active IN (0, 1)),
    published INTEGER NOT NULL CHECK(published IN (0, 1)),
    public_alias TEXT NOT NULL,
    next_at INTEGER NOT NULL,
    next_base INTEGER NOT NULL,
    missed INTEGER NOT NULL DEFAULT 0
);
CREATE UNIQUE INDEX IF NOT EXISTS active_target ON targets (account_id, requested_model) WHERE active = 1;
CREATE TABLE IF NOT EXISTS tasks (
    id TEXT PRIMARY KEY,
    target_key TEXT NOT NULL REFERENCES targets(key),
    due_at INTEGER NOT NULL,
    recheck_of TEXT REFERENCES tasks(id),
    state TEXT NOT NULL CHECK(state IN ('queued','started','finished')),
    started_at INTEGER,
    finished_at INTEGER,
    valid INTEGER NOT NULL DEFAULT 0 CHECK(valid IN (0, 1)),
    reference_version TEXT NOT NULL DEFAULT '',
    public_result TEXT,
    private_result BLOB,
    reservations INTEGER NOT NULL DEFAULT 0
);
CREATE UNIQUE INDEX IF NOT EXISTS regular_slot ON tasks(target_key, due_at) WHERE recheck_of IS NULL;
CREATE UNIQUE INDEX IF NOT EXISTS recheck_slot ON tasks(recheck_of) WHERE recheck_of IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS running_task ON tasks(state) WHERE state = 'started';
CREATE INDEX IF NOT EXISTS due_tasks ON tasks(state, due_at, id);
CREATE INDEX IF NOT EXISTS target_history ON tasks(target_key, state, started_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS valid_history ON tasks(target_key, reference_version, started_at DESC, id DESC) WHERE valid = 1;
CREATE TABLE IF NOT EXISTS daily_budget (
    day TEXT PRIMARY KEY,
    reserved INTEGER NOT NULL CHECK(reserved >= 0)
);
PRAGMA application_id = 1397574961;
PRAGMA user_version = 1;`

func Open(path string) (*Store, error) {
	if path == "" {
		return nil, errors.New("database path is empty")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := file.Close(); err != nil {
		return nil, err
	}
	db, err := openSQLite(path, false)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := initialize(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

func openSQLite(path string, readOnly bool) (*sql.DB, error) {
	fullPath, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	dsn := url.URL{Scheme: "file", Path: fullPath}
	query := url.Values{}
	query.Add("_pragma", "busy_timeout(5000)")
	if readOnly {
		query.Set("mode", "ro")
	} else {
		query.Set("mode", "rw")
		query.Add("_pragma", "foreign_keys(1)")
		query.Add("_pragma", "synchronous(FULL)")
		query.Set("_txlock", "immediate")
	}
	dsn.RawQuery = query.Encode()
	db, err := sql.Open("sqlite", dsn.String())
	if err == nil {
		db.SetMaxOpenConns(4)
	}
	return db, err
}

func initialize(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	version, appID, err := versionOf(ctx, tx)
	if err != nil {
		return err
	}
	switch {
	case appID == applicationID && (version == 1 || version == schemaVersion):
	case version == 0 && appID == 0:
		var objects int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE name NOT LIKE 'sqlite_%'`).Scan(&objects); err != nil {
			return err
		}
		if objects != 0 {
			return errors.New("the database belongs to a different application")
		}
		if _, err := tx.ExecContext(ctx, schemaV1); err != nil {
			return fmt.Errorf("create monitor schema: %w", err)
		}
		version = 1
	default:
		return fmt.Errorf("unsupported monitor database schema (application %d, version %d)", appID, version)
	}
	if version == 1 {
		if _, err := tx.ExecContext(ctx, `ALTER TABLE targets ADD COLUMN requested_effort TEXT NOT NULL DEFAULT '';
            PRAGMA user_version = 2`); err != nil {
			return fmt.Errorf("migrate monitor schema to version 2: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS recent_probe
        ON tasks(finished_at DESC, id DESC) WHERE state='finished' AND reservations>0`); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	var mode string
	if err := db.QueryRowContext(ctx, `PRAGMA journal_mode=WAL`).Scan(&mode); err != nil {
		return err
	}
	if mode != "wal" {
		return fmt.Errorf("SQLite did not enable WAL (journal_mode=%s)", mode)
	}
	return nil
}

type queryRower interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func versionOf(ctx context.Context, q queryRower) (int, int, error) {
	var version, id int
	if err := q.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		return 0, 0, err
	}
	if err := q.QueryRowContext(ctx, `PRAGMA application_id`).Scan(&id); err != nil {
		return 0, 0, err
	}
	return version, id, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) GetMetadata(ctx context.Context, key string) (string, error) {
	var value string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM metadata WHERE key=?`, key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return value, err
}

func (s *Store) SetMetadata(ctx context.Context, key, value string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO metadata (key, value) VALUES (?,?)
        ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}

func (s *Store) SetPaused(ctx context.Context, paused bool) error {
	if paused {
		return s.SetMetadata(ctx, "paused", "true")
	}
	return s.SetMetadata(ctx, "paused", "false")
}

func (s *Store) Paused(ctx context.Context) (bool, error) {
	value, err := s.GetMetadata(ctx, "paused")
	return value == "true", err
}

func (s *Store) Drained(ctx context.Context) (bool, error) {
	var drained bool
	err := s.db.QueryRowContext(ctx, `SELECT NOT EXISTS (SELECT 1 FROM tasks WHERE state='started')
        AND NOT EXISTS (SELECT 1 FROM metadata WHERE key=? AND value <> '')`, journalKey).Scan(&drained)
	return drained, err
}

func (s *Store) Prune(ctx context.Context, before time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE tasks SET private_result=NULL
        WHERE finished_at < ? AND private_result IS NOT NULL`, encodeTime(before))
	return err
}

type Target struct {
	Key             string
	AccountID       int64
	RequestedModel  string
	RequestedEffort string
	ExpectedModels  []string
	Published       bool
	PublicAlias     string
	NextAt          time.Time
	NextBase        time.Time
	Missed          int64
}

// SyncTargets installs a complete set atomically. Removed targets keep their
// finished history but cannot be claimed or exposed by the public reader.
func (s *Store) SyncTargets(ctx context.Context, targets []Target) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE targets SET active=0 WHERE active=1`); err != nil {
		return err
	}
	for _, target := range targets {
		expected, err := json.Marshal(target.ExpectedModels)
		if err != nil {
			return err
		}
		updated, err := tx.ExecContext(ctx, `INSERT INTO targets
            (key, account_id, requested_model, requested_effort, expected_models, active, published, public_alias, next_at, next_base, missed)
            VALUES (?, ?, ?, ?, ?, 1, ?, ?, ?, ?, ?)
            ON CONFLICT(key) DO UPDATE SET active=1, published=excluded.published, public_alias=excluded.public_alias,
                requested_effort=excluded.requested_effort
            WHERE targets.account_id=excluded.account_id AND targets.requested_model=excluded.requested_model
              AND targets.expected_models=excluded.expected_models`, target.Key, target.AccountID, target.RequestedModel,
			target.RequestedEffort, string(expected), target.Published, target.PublicAlias, encodeTime(target.NextAt), encodeTime(target.NextBase), target.Missed)
		if err != nil {
			return err
		}
		count, err := updated.RowsAffected()
		if err != nil {
			return err
		}
		if count != 1 {
			return fmt.Errorf("stored configuration differs for target key %q", target.Key)
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM tasks WHERE state='queued'
        AND EXISTS (SELECT 1 FROM targets WHERE key=tasks.target_key AND active=0)`); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) ActiveTargets(ctx context.Context) ([]Target, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key, account_id, requested_model, requested_effort, expected_models, published,
        public_alias, next_at, next_base, missed FROM targets WHERE active=1 ORDER BY account_id, requested_model`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var targets []Target
	for rows.Next() {
		var t Target
		var expected []byte
		var at, base int64
		if err := rows.Scan(&t.Key, &t.AccountID, &t.RequestedModel, &t.RequestedEffort, &expected, &t.Published, &t.PublicAlias, &at, &base, &t.Missed); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(expected, &t.ExpectedModels); err != nil {
			return nil, err
		}
		t.NextAt, t.NextBase = decodeTime(at), decodeTime(base)
		targets = append(targets, t)
	}
	return targets, rows.Err()
}

func encodeTime(value time.Time) int64 {
	if value.IsZero() {
		return 0
	}
	return value.UnixNano()
}

func decodeTime(value int64) time.Time {
	if value == 0 {
		return time.Time{}
	}
	return time.Unix(0, value).UTC()
}

// ConstrainPublication applies a new allowlist before rediscovery. It can hide
// records immediately. Only a successful target sync can make them public again.
func (s *Store) ConstrainPublication(ctx context.Context, accountIDs []int64, hiddenModels []string) error {
	ids, err := json.Marshal(accountIDs)
	if err != nil {
		return err
	}
	models, err := json.Marshal(hiddenModels)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE targets SET published=0 WHERE published=1 AND (
        NOT EXISTS (SELECT 1 FROM json_each(?) WHERE value=targets.account_id)
        OR EXISTS (SELECT 1 FROM json_each(?) WHERE value=targets.requested_model)
    )`, string(ids), string(models))
	return err
}
