package store

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Ljzd-PRO/sub2api-model-monitor/internal/publicapi"
	"github.com/Ljzd-PRO/sub2api-model-monitor/internal/sub2api"
)

func TestRestoreVersionOnePreservesTargetsAndEffortCanBeRefreshed(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	backup := filepath.Join(dir, "v1.sqlite")
	file, err := os.Create(backup)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}

	source, err := openSQLite(backup, false)
	if err != nil {
		t.Fatal(err)
	}
	next := time.Date(2026, 12, 12, 3, 0, 0, 0, time.UTC)
	if _, err := source.ExecContext(ctx, schemaV1); err != nil {
		t.Fatal(err)
	}
	if _, err := source.ExecContext(ctx, `INSERT INTO targets
        (key, account_id, requested_model, expected_models, active, published, public_alias, next_at, next_base)
        VALUES ('configured', 17, 'model-a', '["model-a"]', 1, 1, '', ?, ?)`, encodeTime(next), encodeTime(next)); err != nil {
		t.Fatal(err)
	}
	if err := source.Close(); err != nil {
		t.Fatal(err)
	}

	destination := filepath.Join(dir, "restored.sqlite")
	if err := Restore(ctx, backup, destination); err != nil {
		t.Fatal(err)
	}
	repo, err := Open(destination)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	active, err := repo.ActiveTargets(ctx)
	if err != nil || len(active) != 1 || active[0].RequestedEffort != "" || !active[0].NextAt.Equal(next) {
		t.Fatalf("restored target: %+v, %v", active, err)
	}
	active[0].RequestedEffort = "high"
	active[0].NextAt = next.Add(time.Hour)
	if err := repo.SyncTargets(ctx, active); err != nil {
		t.Fatal(err)
	}
	public, err := repo.Targets(ctx, publicapi.Filter{AccountID: 17})
	if err != nil || len(public) != 1 || public[0].RequestedEffort != "high" ||
		public[0].NextScheduledAt == nil || !public[0].NextScheduledAt.Equal(next) {
		t.Fatalf("updated public target: %+v, %v", public, err)
	}
}

func TestRestartPreservesEvidenceWithLegacyBudget(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "monitor.sqlite")
	repo, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	target := Target{Key: "account-10/model-a", AccountID: 10, RequestedModel: "model-a",
		ExpectedModels: []string{"model-a"}, Published: true, PublicAlias: "sample", NextAt: now, NextBase: now}
	if err := repo.SyncTargets(ctx, []Target{target}); err != nil {
		t.Fatal(err)
	}
	next := now.Add(time.Hour)
	if err := repo.Schedule(ctx, target.Key, now, next, next, 0); err != nil {
		t.Fatal(err)
	}
	first, err := repo.Due(ctx, now, DispatchPolicy{})
	if err != nil || first == nil {
		t.Fatalf("claim: %+v %v", first, err)
	}
	day := now.Format(time.DateOnly)
	if _, err := repo.db.ExecContext(ctx, `INSERT INTO daily_budget(day, reserved) VALUES (?, 60)`, day); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := repo.MarkProbeStarted(ctx, first.ID); err != nil {
			t.Fatalf("mark probe started with an exhausted legacy budget: %v", err)
		}
	}
	finished := now.Add(time.Second)
	recheck := finished.Add(time.Minute)
	run := publicapi.Run{StatusCode: "suspected_drift", CandidateModel: "model-b",
		ReferenceVersion: "version-1", FinishedAt: &finished, SamplesUsed: 3, ConsecutiveRounds: 1}
	if err := repo.Finish(ctx, first.ID, run, true, []byte(`{"internal":"sample"}`), &recheck); err != nil {
		t.Fatal(err)
	}
	if err := repo.Finish(ctx, first.ID, publicapi.Run{}, false, nil, nil); err != nil {
		t.Fatalf("idempotent finish: %v", err)
	}
	again, err := repo.Due(ctx, recheck, DispatchPolicy{})
	if err != nil || again == nil || again.RecheckOf != first.ID {
		t.Fatalf("recheck: %+v %v", again, err)
	}
	if err := repo.MarkProbeStarted(ctx, again.ID); err != nil {
		t.Fatalf("mark recheck started with an exhausted legacy budget: %v", err)
	}
	if err := repo.Save(ctx, sub2api.Operation{}); err != nil {
		t.Fatal(err)
	}
	if err := repo.Close(); err != nil {
		t.Fatal(err)
	}

	repo, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	if op, err := repo.Load(ctx); err != nil || op == nil {
		t.Fatalf("routing journal lost: %+v %v", op, err)
	}
	if err := repo.Interrupt(ctx, recheck.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if drained, err := repo.Drained(ctx); err != nil || drained {
		t.Fatalf("outstanding routing journal was ignored: %v %v", drained, err)
	}
	if err := repo.Clear(ctx); err != nil {
		t.Fatal(err)
	}
	if drained, err := repo.Drained(ctx); err != nil || !drained {
		t.Fatalf("expected drained: %v %v", drained, err)
	}
	targets, err := repo.Targets(ctx, publicapi.Filter{AccountID: target.AccountID})
	if err != nil || len(targets) != 1 {
		t.Fatalf("targets: %+v %v", targets, err)
	}
	result := targets[0]
	if result.LastAttempt == nil || result.LastAttempt.StatusCode != "interrupted" ||
		result.LastScoredRun == nil || result.LastScoredRun.RunID != first.ID ||
		result.LastScoredRun.CandidateModel != "model-b" || result.PublicAlias != "sample" {
		t.Fatalf("unexpected public summary: %+v", result)
	}
	history, err := repo.Runs(ctx, publicapi.Filter{AccountID: target.AccountID})
	if err != nil || len(history) != 2 || history[0].RunID != again.ID {
		t.Fatalf("unexpected history: %+v %v", history, err)
	}
	page, err := repo.Runs(ctx, publicapi.Filter{AccountID: target.AccountID, Before: &publicapi.Position{
		StartedAt: history[0].StartedAt, RunID: history[0].RunID,
	}})
	if err != nil || len(page) != 1 || page[0].RunID != first.ID {
		t.Fatalf("unexpected second page: %+v %v", page, err)
	}

	if err := repo.ConstrainPublication(ctx, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Run(ctx, first.ID); !errors.Is(err, publicapi.ErrNotFound) {
		t.Fatalf("revoked run remained public: %v", err)
	}
	if _, err := repo.Runs(ctx, publicapi.Filter{AccountID: target.AccountID}); !errors.Is(err, publicapi.ErrNotFound) {
		t.Fatalf("revoked account remained public: %v", err)
	}
}

func TestSchedulesCoalesceAndBackupRestoresPaused(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	repo, err := Open(filepath.Join(dir, "source.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	now := time.Now().UTC().Truncate(time.Second)
	target := Target{Key: "target", AccountID: 1, RequestedModel: "a", NextAt: now, NextBase: now}
	if err := repo.SyncTargets(ctx, []Target{target}); err != nil {
		t.Fatal(err)
	}
	next := now.Add(time.Hour)
	later := next.Add(time.Hour)
	if err := repo.Schedule(ctx, target.Key, now, next, next, 0); err != nil {
		t.Fatal(err)
	}
	if err := repo.Schedule(ctx, target.Key, next, later, later, 0); err != nil {
		t.Fatal(err)
	}
	active, err := repo.ActiveTargets(ctx)
	if err != nil || len(active) != 1 || active[0].Missed != 1 || !active[0].NextAt.Equal(later) {
		t.Fatalf("unexpected target state: %+v %v", active, err)
	}
	backup := filepath.Join(dir, "copy.sqlite")
	if err := repo.Backup(ctx, backup); err != nil {
		t.Fatal(err)
	}
	restored := filepath.Join(dir, "restored.sqlite")
	if err := Restore(ctx, backup, restored); err != nil {
		t.Fatal(err)
	}
	if err := Restore(ctx, backup, restored); err == nil {
		t.Fatal("restore overwrote existing data")
	}
	copyRepo, err := Open(restored)
	if err != nil {
		t.Fatal(err)
	}
	defer copyRepo.Close()
	if paused, err := copyRepo.Paused(ctx); err != nil || !paused {
		t.Fatalf("expected restored store paused: %v %v", paused, err)
	}
	if task, err := copyRepo.Due(ctx, next, DispatchPolicy{}); err != nil || task != nil {
		t.Fatalf("claim succeeded while paused: %+v %v", task, err)
	}
	if err := copyRepo.SetPaused(ctx, false); err != nil {
		t.Fatal(err)
	}
	if task, err := copyRepo.Due(ctx, next, DispatchPolicy{}); err != nil || task == nil || !task.DueAt.Equal(now) {
		t.Fatalf("original queued occurrence was not recovered: %+v %v", task, err)
	}
}

func TestOverdueAccountTakesPriorityWithRandomDispatch(t *testing.T) {
	ctx := t.Context()
	repo, err := Open(filepath.Join(t.TempDir(), "monitor.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	now := time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC)
	old := now.Add(-time.Hour)
	targets := []Target{
		{Key: "waiting", AccountID: 5, RequestedModel: "astra", NextAt: old, NextBase: old},
		{Key: "fresh", AccountID: 1, RequestedModel: "astra", NextAt: now, NextBase: now},
	}
	if err := repo.SyncTargets(ctx, targets); err != nil {
		t.Fatal(err)
	}
	if err := repo.Schedule(ctx, "waiting", old, now, now, 0); err != nil {
		t.Fatal(err)
	}
	next := now.Add(time.Hour)
	for _, target := range targets {
		if err := repo.Schedule(ctx, target.Key, now, next, next, 0); err != nil {
			t.Fatal(err)
		}
	}
	policy := DispatchPolicy{RandomizeAccounts: true, AccountGapMax: 15 * time.Minute}
	first, err := repo.Due(ctx, now, policy)
	if err != nil || first == nil || first.TargetKey != "waiting" || !first.DueAt.Equal(old) {
		t.Fatalf("overdue account lost priority: %+v %v", first, err)
	}
}

func TestAccountDispatchGapSurvivesReopen(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "monitor.sqlite")
	repo, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	next := base.Add(time.Hour)
	targets := []Target{
		{Key: "first", AccountID: 1, RequestedModel: "first", NextAt: base, NextBase: base},
		{Key: "first-other-model", AccountID: 1, RequestedModel: "second", NextAt: base.Add(time.Second), NextBase: base},
		{Key: "second", AccountID: 2, RequestedModel: "first", NextAt: base.Add(time.Second), NextBase: base},
	}
	if err := repo.SyncTargets(ctx, targets); err != nil {
		t.Fatal(err)
	}
	for _, target := range targets {
		if err := repo.Schedule(ctx, target.Key, target.NextAt, next, next, 0); err != nil {
			t.Fatal(err)
		}
	}
	policy := DispatchPolicy{AccountGapMin: 5 * time.Minute, AccountGapMax: 15 * time.Minute}
	start := base.Add(2 * time.Second)
	first, err := repo.Due(ctx, start, policy)
	if err != nil || first == nil || first.TargetKey != "first" {
		t.Fatalf("first pick with random order off: %+v, %v", first, err)
	}
	if err := repo.MarkProbeStarted(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	if err := repo.Finish(ctx, first.ID, publicapi.Run{StatusCode: "consistent", FinishedAt: &start}, true, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := repo.Close(); err != nil {
		t.Fatal(err)
	}
	repo, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	policy.RandomizeAccounts = true
	same, err := repo.Due(ctx, start.Add(time.Second), policy)
	if err != nil || same == nil || same.TargetKey != "first-other-model" {
		t.Fatalf("same-account model during gap: %+v, %v", same, err)
	}
	sameFinished := start.Add(2 * time.Second)
	if err := repo.Finish(ctx, same.ID, publicapi.Run{StatusCode: "unavailable", FinishedAt: &sameFinished}, false, nil, nil); err != nil {
		t.Fatal(err)
	}
	gap := policy.accountGap(first.ID)
	if gap < 5*time.Minute || gap > 15*time.Minute {
		t.Fatalf("gap outside range: %v", gap)
	}
	if blocked, err := repo.Due(ctx, start.Add(gap-time.Nanosecond), policy); err != nil || blocked != nil {
		t.Fatalf("cross-account test started early: %+v, %v", blocked, err)
	}
	if ready, err := repo.Due(ctx, start.Add(gap), policy); err != nil || ready == nil || ready.TargetKey != "second" {
		t.Fatalf("cross-account test not selected at end of gap: %+v, %v", ready, err)
	}
}
