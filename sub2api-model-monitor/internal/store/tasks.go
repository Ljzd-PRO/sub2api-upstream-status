package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/Ljzd-PRO/sub2api-model-monitor/internal/publicapi"
)

type Task struct {
	ID        string
	TargetKey string
	RecheckOf string
	DueAt     time.Time
	StartedAt time.Time
}

type DispatchPolicy struct {
	RandomizeAccounts bool
	AccountGapMin     time.Duration
	AccountGapMax     time.Duration
}

func makeTaskID(key string, due int64, recheckOf string) string {
	digest := sha256.Sum256([]byte(strconv.Quote(key) + ":" + strconv.FormatInt(due, 10) + ":" + recheckOf))
	return hex.EncodeToString(digest[:16])
}

// Schedule queues a regular slot and advances its persisted next occurrence in
// one transaction. Any older regular slot still waiting is counted as missed.
func (s *Store) Schedule(ctx context.Context, key string, due, nextAt, nextBase time.Time, missed int64) error {
	if due.IsZero() || !nextAt.After(due) || nextBase.IsZero() || missed < 0 {
		return errors.New("invalid schedule advancement")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	dueAt := encodeTime(due)
	updated, err := tx.ExecContext(ctx, `UPDATE targets SET next_at=?, next_base=?, missed=missed+?
        WHERE key=? AND active=1 AND next_at > 0 AND next_at <= ?`, encodeTime(nextAt), encodeTime(nextBase), missed, key, dueAt)
	if err != nil {
		return err
	}
	count, err := updated.RowsAffected()
	if err != nil || count == 0 {
		return err
	}
	old, err := tx.ExecContext(ctx, `DELETE FROM tasks
        WHERE target_key=? AND state='queued' AND recheck_of IS NULL AND due_at < ?`, key, dueAt)
	if err != nil {
		return err
	}
	oldCount, err := old.RowsAffected()
	if err != nil {
		return err
	}
	if oldCount != 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE targets SET missed=missed+? WHERE key=?`, oldCount, key); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO tasks (id, target_key, due_at, state)
        VALUES (?, ?, ?, 'queued') ON CONFLICT DO NOTHING`, makeTaskID(key, dueAt, ""), key, dueAt)
	if err != nil {
		return err
	}
	return tx.Commit()
}

// Due atomically claims the oldest ready task for the selected account. Choose
// among accounts, so configuring more models does not increase an account's odds.
func (s *Store) Due(ctx context.Context, now time.Time, policy DispatchPolicy) (*Task, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var coolingAccount, lastStarted int64
	if policy.AccountGapMax > 0 {
		var accountID, finished int64
		var runID string
		err := tx.QueryRowContext(ctx, `SELECT t.account_id, q.id, q.started_at, q.finished_at
            FROM tasks q JOIN targets t ON t.key=q.target_key
            WHERE q.state='finished' AND q.reservations>0
            ORDER BY q.finished_at DESC, q.id DESC LIMIT 1`).
			Scan(&accountID, &runID, &lastStarted, &finished)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if err == nil && now.Before(decodeTime(finished).Add(policy.accountGap(runID))) {
			coolingAccount = accountID
		}
	}
	startedAt := encodeTime(now)
	row := tx.QueryRowContext(ctx, `WITH ready AS MATERIALIZED (
        SELECT q.id, q.due_at, t.account_id FROM tasks q JOIN targets t ON t.key=q.target_key AND t.active=1
        WHERE q.state='queued' AND q.due_at <= ?
          AND NOT EXISTS(SELECT 1 FROM tasks busy WHERE busy.state='started')
          AND NOT EXISTS(SELECT 1 FROM metadata WHERE key='paused' AND value='true')
    ), eligible AS (
        SELECT id, due_at, row_number() OVER (PARTITION BY account_id ORDER BY due_at, id) AS rank
        FROM ready
        WHERE ?=0 OR (account_id=? AND (due_at<=? OR NOT EXISTS(
            SELECT 1 FROM ready other WHERE other.account_id<>?
        )))
    )
    UPDATE tasks SET state='started', started_at=? WHERE id=(
        SELECT id FROM eligible WHERE rank=1
        ORDER BY CASE WHEN ? THEN random() END, due_at, id LIMIT 1
    ) RETURNING id, target_key, COALESCE(recheck_of,''), due_at`,
		startedAt, coolingAccount, coolingAccount, lastStarted, coolingAccount, startedAt, policy.RandomizeAccounts)
	var task Task
	var due int64
	if err := row.Scan(&task.ID, &task.TargetKey, &task.RecheckOf, &due); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	task.DueAt, task.StartedAt = decodeTime(due), decodeTime(startedAt)
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &task, nil
}

func (p DispatchPolicy) accountGap(runID string) time.Duration {
	// A completed run fixes one random-looking delay across polls and restarts.
	digest := sha256.Sum256([]byte(runID))
	width := uint64(p.AccountGapMax-p.AccountGapMin) + 1
	return p.AccountGapMin + time.Duration(binary.BigEndian.Uint64(digest[:8])%width)
}

// Reserve records one individual request before it can be sent. A zero limit
// means unlimited, and requests still count toward the internal daily total.
func (s *Store) Reserve(ctx context.Context, taskID, day string, limit int) (bool, error) {
	return s.reserve(ctx, taskID, day, limit, 1, false)
}

// ReserveRound allocates all three requests before any is sent. Retrying a
// reservation for the same running task will reuse its allocation.
func (s *Store) ReserveRound(ctx context.Context, taskID, day string, limit int) (bool, error) {
	return s.reserve(ctx, taskID, day, limit, 3, true)
}

func (s *Store) reserve(ctx context.Context, taskID, day string, limit, count int, fullRound bool) (bool, error) {
	if day == "" || limit < 0 {
		return false, errors.New("invalid daily budget")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var taskTotal int
	if err := tx.QueryRowContext(ctx, `SELECT reservations FROM tasks WHERE id=? AND state='started'`, taskID).Scan(&taskTotal); err != nil {
		return false, fmt.Errorf("reserve for running task: %w", err)
	}
	if fullRound && taskTotal == count {
		return true, nil
	}
	if fullRound && taskTotal != 0 || !fullRound && taskTotal >= 3 {
		return false, errors.New("this task already has incompatible reservations")
	}
	var used int
	err = tx.QueryRowContext(ctx, `SELECT reserved FROM daily_budget WHERE day=?`, day).Scan(&used)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	if limit > 0 && limit-used < count {
		return false, nil
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO daily_budget(day,reserved) VALUES (?,?)
        ON CONFLICT(day) DO UPDATE SET reserved=daily_budget.reserved+excluded.reserved`, day, count); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE tasks SET reservations=reservations+? WHERE id=?`, count, taskID); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// Finish writes the public result and private evidence together. If requested,
// an independent recheck is queued as part of the same commit.
func (s *Store) Finish(ctx context.Context, taskID string, run publicapi.Run, valid bool, private json.RawMessage, recheckAt *time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var key, recheckOf, state string
	var expected []byte
	var startedAt sql.NullInt64
	var active bool
	err = tx.QueryRowContext(ctx, `SELECT q.target_key, COALESCE(q.recheck_of,''), q.state, q.started_at,
        t.account_id, t.requested_model, t.expected_models, t.active
        FROM tasks q JOIN targets t ON t.key=q.target_key WHERE q.id=?`, taskID).
		Scan(&key, &recheckOf, &state, &startedAt, &run.AccountID, &run.RequestedModel, &expected, &active)
	if err != nil {
		return err
	}
	if state == "finished" {
		return nil
	}
	if state != "started" || !startedAt.Valid {
		return errors.New("cannot finalize a task that has not been claimed")
	}
	if run.FinishedAt == nil || encodeTime(*run.FinishedAt) < startedAt.Int64 || run.StatusCode == "" {
		return errors.New("result needs a status code and finish time on or after its start")
	}
	if err := json.Unmarshal(expected, &run.ExpectedModels); err != nil {
		return err
	}
	run.RunID, run.RecheckOf, run.StartedAt = taskID, recheckOf, decodeTime(startedAt.Int64)
	public, err := json.Marshal(run)
	if err != nil {
		return err
	}
	if len(private) != 0 && !json.Valid(private) {
		return errors.New("private result must contain valid JSON")
	}
	if _, err := tx.ExecContext(ctx, `UPDATE tasks SET state='finished', finished_at=?, valid=?,
        reference_version=?, public_result=?, private_result=? WHERE id=?`, encodeTime(*run.FinishedAt),
		valid, run.ReferenceVersion, string(public), []byte(private), taskID); err != nil {
		return err
	}
	if recheckAt != nil && active && recheckOf == "" {
		due := encodeTime(*recheckAt)
		if due <= encodeTime(*run.FinishedAt) {
			return errors.New("recheck must be scheduled after its parent finishes")
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO tasks (id, target_key, due_at, recheck_of, state)
            VALUES (?, ?, ?, ?, 'queued') ON CONFLICT DO NOTHING`, makeTaskID(key, due, taskID), key, due, taskID)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) Interrupt(ctx context.Context, at time.Time) error {
	var id string
	var startedAt int64
	err := s.db.QueryRowContext(ctx, `SELECT id, started_at FROM tasks WHERE state='started'`).Scan(&id, &startedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if encodeTime(at) < startedAt {
		at = decodeTime(startedAt)
	}
	return s.Finish(ctx, id, publicapi.Run{StatusCode: "interrupted", FinishedAt: &at}, false, nil, nil)
}

func (s *Store) LastValid(ctx context.Context, targetKey, referenceVersion string) (*publicapi.Run, error) {
	var raw []byte
	err := s.db.QueryRowContext(ctx, `SELECT public_result FROM tasks
        WHERE state='finished' AND valid=1 AND target_key=? AND reference_version=?
        ORDER BY started_at DESC, id DESC LIMIT 1`, targetKey, referenceVersion).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return decodeRun(raw)
}

// LastSampledAt is per account/model target. Idle skips and incomplete probes
// leave the start of the usage window in place.
func (s *Store) LastSampledAt(ctx context.Context, targetKey string) (time.Time, error) {
	var finished int64
	err := s.db.QueryRowContext(ctx, `SELECT finished_at FROM tasks
        WHERE target_key=? AND state='finished' AND json_extract(public_result,'$.samplesUsed')>=3
        ORDER BY started_at DESC, id DESC LIMIT 1`, targetKey).Scan(&finished)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, nil
	}
	return decodeTime(finished), err
}
