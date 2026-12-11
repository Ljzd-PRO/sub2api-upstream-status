package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/Ljzd-PRO/sub2api-model-monitor/internal/publicapi"
)

var _ publicapi.Reader = (*Store)(nil)

func (s *Store) Targets(ctx context.Context, filter publicapi.Filter) ([]publicapi.Target, error) {
	query := `SELECT t.account_id, t.requested_model, t.expected_models, t.public_alias, t.next_at,
        COALESCE((SELECT min(q.due_at) FROM tasks q WHERE q.target_key=t.key AND q.state='queued'), 0),
        COALESCE((SELECT max(q.due_at) FROM tasks q WHERE q.target_key=t.key AND q.recheck_of IS NULL), 0),
        (SELECT q.public_result FROM tasks q WHERE q.target_key=t.key AND q.state='finished'
            ORDER BY q.started_at DESC, q.id DESC LIMIT 1),
        (SELECT q.public_result FROM tasks q WHERE q.target_key=t.key AND q.state='finished' AND q.valid=1
            ORDER BY q.started_at DESC, q.id DESC LIMIT 1)
        FROM targets t WHERE t.active=1 AND t.published=1`
	var args []any
	if filter.AccountID != 0 {
		query += ` AND t.account_id=?`
		args = append(args, filter.AccountID)
	}
	if filter.Model != "" {
		query += ` AND t.requested_model=?`
		args = append(args, filter.Model)
	}
	query += ` ORDER BY t.account_id, t.requested_model`
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	targets := make([]publicapi.Target, 0)
	now := time.Now()
	for rows.Next() {
		var target publicapi.Target
		var next, queued, lastDue int64
		var expected, attempt, valid []byte
		if err := rows.Scan(&target.AccountID, &target.RequestedModel, &expected, &target.PublicAlias, &next,
			&queued, &lastDue, &attempt, &valid); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(expected, &target.ExpectedModels); err != nil {
			return nil, err
		}
		if target.LastAttempt, err = decodeRun(attempt); err != nil {
			return nil, err
		}
		if target.LastValidResult, err = decodeRun(valid); err != nil {
			return nil, err
		}
		scheduledAt := next
		if queued != 0 && (next == 0 || queued < next) {
			scheduledAt = queued
		}
		if scheduledAt != 0 {
			due := decodeTime(scheduledAt)
			target.NextScheduledAt = &due
		}
		target.StatusCode, target.Label = "pending", "尚未检测"
		if latest := target.LastAttempt; latest != nil {
			target.StatusCode, target.Label, target.CandidateModel = latest.StatusCode, latest.Label, latest.CandidateModel
		}
		if recent := target.LastValidResult; recent != nil {
			target.StatusCode, target.Label, target.CandidateModel = recent.StatusCode, recent.Label, recent.CandidateModel
			target.Stale = lastDue > encodeTime(recent.StartedAt) || (next != 0 && !decodeTime(next).After(now)) ||
				(target.LastAttempt != nil && target.LastAttempt.RunID != recent.RunID)
		}
		targets = append(targets, target)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return targets, nil
}

func (s *Store) Runs(ctx context.Context, filter publicapi.Filter) ([]publicapi.Run, error) {
	query := `SELECT q.public_result FROM tasks q JOIN targets historical ON historical.key=q.target_key
        JOIN targets current ON current.account_id=historical.account_id AND current.requested_model=historical.requested_model
        WHERE q.state='finished' AND current.active=1 AND current.published=1 AND current.account_id=?`
	args := []any{filter.AccountID}
	if filter.Model != "" {
		query += ` AND current.requested_model=?`
		args = append(args, filter.Model)
	}
	if filter.From != nil {
		query += ` AND q.started_at>=?`
		args = append(args, encodeTime(*filter.From))
	}
	if filter.To != nil {
		query += ` AND q.started_at<?`
		args = append(args, encodeTime(*filter.To))
	}
	if filter.Before != nil {
		query += ` AND (q.started_at, q.id)<(?,?)`
		args = append(args, encodeTime(filter.Before.StartedAt), filter.Before.RunID)
	}
	limit := filter.Limit
	if limit < 1 {
		limit = 20
	}
	query += ` ORDER BY q.started_at DESC,q.id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	runs := make([]publicapi.Run, 0)
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		run, err := decodeRun(raw)
		if err != nil {
			return nil, err
		}
		if run == nil {
			return nil, errors.New("finished task has no public record")
		}
		runs = append(runs, *run)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(runs) == 0 {
		var visible bool
		if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM targets
                WHERE account_id=? AND active=1 AND published=1)`, filter.AccountID).Scan(&visible); err != nil {
			return nil, err
		}
		if !visible {
			return nil, publicapi.ErrNotFound
		}
	}
	return runs, nil
}

func (s *Store) Run(ctx context.Context, id string) (publicapi.Run, error) {
	var raw []byte
	err := s.db.QueryRowContext(ctx, `SELECT q.public_result
        FROM tasks q JOIN targets historical ON historical.key=q.target_key
        JOIN targets current ON current.account_id=historical.account_id AND current.requested_model=historical.requested_model
        WHERE q.id=? AND q.state='finished' AND current.active=1 AND current.published=1`, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return publicapi.Run{}, publicapi.ErrNotFound
	}
	if err != nil {
		return publicapi.Run{}, err
	}
	run, err := decodeRun(raw)
	if err != nil {
		return publicapi.Run{}, err
	}
	if run == nil {
		return publicapi.Run{}, errors.New("finished task has no public record")
	}
	return *run, nil
}

func decodeRun(raw []byte) (*publicapi.Run, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var run publicapi.Run
	err := json.Unmarshal(raw, &run)
	return &run, err
}
