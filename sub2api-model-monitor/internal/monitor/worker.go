package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Ljzd-PRO/sub2api-model-monitor/internal/dubias"
	"github.com/Ljzd-PRO/sub2api-model-monitor/internal/publicapi"
	"github.com/Ljzd-PRO/sub2api-model-monitor/internal/store"
	"github.com/Ljzd-PRO/sub2api-model-monitor/internal/sub2api"
)

const attributionWindow = 30 * time.Second

type Worker struct {
	Config     *Config
	Store      *store.Store
	Client     *sub2api.Client
	Router     *sub2api.Router
	HTTPClient *http.Client
	ProbeKey   string
	ref        *dubias.Reference
	ready      atomic.Bool
}

func (w *Worker) Ready(context.Context) error {
	if !w.ready.Load() {
		return errors.New("worker initialization or dependency check in progress")
	}
	return nil
}

func (w *Worker) Run(ctx context.Context) error {
	if err := w.Store.Interrupt(ctx, time.Now()); err != nil {
		return err
	}
	var targets []Target
	var discoverAt, pruneAt, referenceAt time.Time
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		now := time.Now()
		if !now.Before(referenceAt) {
			referenceAt = now.Add(time.Minute)
			if err := w.loadReference(ctx); err != nil {
				slog.Warn("reference synchronization failed", "error", err)
			} else if w.Config.Reference.RefreshInterval > 0 {
				referenceAt = now.Add(w.Config.Reference.RefreshInterval)
			} else {
				referenceAt = time.Time{}.AddDate(9998, 0, 0)
			}
		}
		if !now.Before(discoverAt) {
			discoverAt = now.Add(time.Minute)
			found, err := w.Discover(ctx, now)
			if err == nil {
				err = w.sync(ctx, found)
			}
			if err != nil {
				w.ready.Store(false)
				targets = nil
				slog.Warn("target discovery failed", "error", err)
			} else {
				targets = found
			}
		}
		if !now.Before(pruneAt) {
			pruneAt = now.Add(time.Hour)
			if err := w.Store.Prune(ctx, now.Add(-w.Config.Storage.PrivateRetention)); err != nil {
				slog.Warn("history pruning failed", "error", err)
			}
		}
		if err := w.tick(ctx, targets, now); err != nil && ctx.Err() == nil {
			w.ready.Store(false)
			slog.Warn("worker tick failed", "error", err)
			select {
			case <-ctx.Done():
			case <-time.After(5 * time.Second):
			}
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
	w.ready.Store(false)
	return nil
}

func (w *Worker) Discover(ctx context.Context, now time.Time) ([]Target, error) {
	accounts, err := w.Client.Accounts(ctx)
	if err != nil {
		return nil, err
	}
	return w.Config.Resolve(accounts, now)
}

func (w *Worker) sync(ctx context.Context, targets []Target) error {
	records := make([]store.Target, 0, len(targets))
	for _, target := range targets {
		records = append(records, target.Target)
	}
	return w.Store.SyncTargets(ctx, records)
}

func (w *Worker) CheckReference(ctx context.Context) (*dubias.Reference, error) {
	cfg := w.Config.Reference
	checkCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if cfg.Directory != "" {
		return dubias.Load(checkCtx, cfg.Directory, cfg.Digest)
	}
	return dubias.Refresh(checkCtx, w.HTTPClient, cfg.Source, cfg.Cache, cfg.Digest)
}

func (w *Worker) loadReference(ctx context.Context) error {
	cfg := w.Config.Reference
	if cfg.Directory != "" {
		ref, err := dubias.Load(ctx, cfg.Directory, cfg.Digest)
		if err == nil {
			w.ref = ref
		}
		return err
	}
	if w.ref == nil {
		digest, err := w.Store.GetMetadata(ctx, "reference_digest")
		if err != nil {
			return err
		}
		if digest != "" && (cfg.Digest == "" || cfg.Digest == digest) {
			if ref, err := dubias.Load(ctx, filepath.Join(cfg.Cache, digest), digest); err == nil {
				w.ref = ref
			}
		}
	}
	fetchCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	ref, err := dubias.Refresh(fetchCtx, w.HTTPClient, cfg.Source, cfg.Cache, cfg.Digest)
	if err != nil {
		return err
	}
	if err := w.Store.SetMetadata(ctx, "reference_digest", ref.Digest); err != nil {
		return err
	}
	w.ref = ref
	return nil
}

func (w *Worker) tick(ctx context.Context, targets []Target, now time.Time) error {
	op, err := w.Store.Load(ctx)
	if err != nil {
		return err
	}
	if op != nil {
		if err := w.Router.Recover(ctx); err != nil {
			return fmt.Errorf("probe group recovery: %w", err)
		}
	}
	if targets == nil || w.ref == nil {
		w.ready.Store(false)
		return nil
	}
	w.ready.Store(true)
	active, err := w.Store.ActiveTargets(ctx)
	if err != nil {
		return err
	}
	byKey := make(map[string]Target, len(targets))
	for _, target := range targets {
		byKey[target.Key] = target
	}
	for _, record := range active {
		target, ok := byKey[record.Key]
		if !ok || record.NextAt.After(now) {
			continue
		}
		due, nextAt, nextBase, missed := advance(record, target.Schedule, now)
		if err := w.Store.Schedule(ctx, record.Key, due, nextAt, nextBase, missed); err != nil {
			return err
		}
	}
	dispatch := w.Config.Dispatch
	task, err := w.Store.Due(ctx, now, store.DispatchPolicy{
		RandomizeAccounts: dispatch.RandomizeAccounts,
		AccountGapMin:     dispatch.AccountGapMin,
		AccountGapMax:     dispatch.AccountGapMax,
	})
	if err != nil || task == nil {
		return err
	}
	target, ok := byKey[task.TargetKey]
	if !ok {
		result := failure("not_configured", "检测配置已变更")
		finishedAt := time.Now()
		result.FinishedAt = &finishedAt
		return w.Store.Finish(ctx, task.ID, result, false, nil, nil)
	}
	return w.execute(ctx, *task, target)
}

func advance(record store.Target, schedule Schedule, now time.Time) (due, nextAt, nextBase time.Time, missed int64) {
	due = record.NextAt
	base := record.NextBase
	if schedule.Interval > 0 && now.Sub(base) >= schedule.Interval {
		// The penultimate base is certainly due because jitter is shorter than the interval.
		n := int64(now.Sub(base)/schedule.Interval) - 1
		if n > 0 {
			base = base.Add(time.Duration(n) * schedule.Interval)
			due = schedule.jitter(base)
			missed = n
		}
	}
	for {
		nextBase = schedule.next(base)
		nextAt = schedule.jitter(nextBase)
		if nextAt.After(now) {
			return
		}
		base, due = nextBase, nextAt
		missed++
	}
}

type evidence struct {
	samples  []sampleEvidence
	analysis any
}

type sampleEvidence struct {
	Prompt    string         `json:"prompt"`
	Sample    dubias.Sample  `json:"sample"`
	Usage     *sub2api.Usage `json:"usage,omitempty"`
	ErrorCode string         `json:"errorCode,omitempty"`
}

func (w *Worker) execute(ctx context.Context, task store.Task, target Target) error {
	run, valid, proof, recheckAt := w.measure(ctx, task, target)
	measuredAt := time.Now()
	run.FinishedAt = &measuredAt
	if recheckAt != nil && !recheckAt.After(measuredAt) {
		at := measuredAt.Add(w.Config.RecheckMin)
		recheckAt = &at
	}
	// Persist results and finish rollback even if the daemon is shutting down.
	finalCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	cleanupErr := w.recover(finalCtx)
	var private json.RawMessage
	if proof != nil {
		var err error
		private, err = json.Marshal(struct {
			Model    Model            `json:"model"`
			Stream   bool             `json:"stream"`
			Samples  []sampleEvidence `json:"samples"`
			Analysis any              `json:"analysis,omitempty"`
		}{target.Model, *target.Model.Stream, proof.samples, proof.analysis})
		if err != nil {
			return err
		}
	}
	finishCtx, finishCancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer finishCancel()
	return errors.Join(w.Store.Finish(finishCtx, task.ID, run, valid, private, recheckAt), cleanupErr)
}

func (w *Worker) recover(ctx context.Context) error {
	op, err := w.Store.Load(ctx)
	if err != nil || op == nil {
		return err
	}
	return w.Router.Recover(ctx)
}

func (w *Worker) measure(ctx context.Context, task store.Task, target Target) (run publicapi.Run, valid bool, proof *evidence, recheckAt *time.Time) {
	ref := w.ref
	run = publicapi.Run{SDKVersion: dubias.SDKVersion, ReferenceVersion: ref.Digest, ReferenceBuiltAt: ref.BuiltAt}
	fail := func(code, reason string) (publicapi.Run, bool, *evidence, *time.Time) {
		failed := failure(code, reason)
		failed.SDKVersion, failed.ReferenceVersion, failed.ReferenceBuiltAt = run.SDKVersion, run.ReferenceVersion, run.ReferenceBuiltAt
		return failed, false, proof, nil
	}
	account, err := w.Client.Account(ctx, target.AccountID)
	if err != nil {
		return fail("account_unavailable", "暂时无法读取账号")
	}
	if !account.Available(time.Now()) {
		return fail("account_unschedulable", "账号当前不可调度")
	}
	if account.Platform != target.Account.Platform || account.Type != target.Account.Type {
		return fail("account_changed", "账号配置已变更")
	}
	challenges, err := dubias.Challenges()
	if err != nil {
		return fail("challenge_error", "无法生成检测题")
	}
	if err := w.Router.Prepare(ctx, account.ID); err != nil {
		slog.Warn("probe routing failed", "accountId", account.ID, "error", err)
		return fail("routing_error", "无法将检测分组切换到该账号")
	}
	// The admin readback sees the database immediately. Sub2API scheduling
	// snapshots take another outbox poll to consume the membership update.
	settle := time.NewTimer(w.Config.Sub2API.RouteSettle)
	defer settle.Stop()
	select {
	case <-ctx.Done():
		return fail("interrupted", "检测已中断")
	case <-settle.C:
	}
	if err := w.Router.Verify(ctx, account.ID); err != nil {
		return fail("routing_error", "检测分组当前与目标账号不匹配")
	}
	day := time.Now().In(w.Config.location).Format(time.DateOnly)
	reserved, err := w.Store.ReserveRound(ctx, task.ID, day, w.Config.DailyRequestLimit)
	if err != nil {
		slog.Warn("probe budget reservation failed", "task", task.ID, "error", err)
		return fail("storage_error", "暂时无法记录检测预算")
	}
	if !reserved {
		return fail("daily_budget", "已达到当日检测请求上限")
	}
	proof = &evidence{}
	probeCtx, cancel := context.WithTimeout(ctx, target.Model.Timeout+attributionWindow)
	defer cancel()
	baseURL := w.Config.Sub2API.BaseURL
	if target.Model.Protocol == "gemini" {
		baseURL = strings.TrimRight(baseURL, "/") + "/v1beta"
	}
	// Keep each round under one deadline, but leave time for usage log attribution.
	sampleCtx, stopSamples := context.WithTimeout(probeCtx, target.Model.Timeout)
	defer stopSamples()
	cfg := dubias.Config{
		BaseURL: baseURL, APIKey: w.ProbeKey, Model: target.Model.RequestedModel, Protocol: target.Model.Protocol,
		Effort: target.Model.Effort, ServiceTier: target.Model.ServiceTier, Stream: *target.Model.Stream, Timeout: target.Model.Timeout,
	}
	var good []dubias.Sample
	var usedIDs []string
	for _, challenge := range challenges {
		if err := w.Router.Verify(sampleCtx, account.ID); err != nil {
			return fail("routing_error", "检测分组当前与目标账号不匹配")
		}
		sample, err := dubias.Collect(sampleCtx, w.HTTPClient, cfg, challenge)
		item := sampleEvidence{Prompt: challenge.Prompt, Sample: sample}
		proof.samples = append(proof.samples, item)
		if err != nil {
			code, reason := sampleFailure(sample.HTTPStatus, err)
			proof.samples[len(proof.samples)-1].ErrorCode = code
			return fail(code, reason)
		}
		good = append(good, sample)
	}
	// One deadline shared by all samples bounds any delayed use-log writes.
	attrCtx, stopAttribution := context.WithTimeout(probeCtx, attributionWindow)
	defer stopAttribution()
	for index, sample := range good {
		match, err := w.attribute(attrCtx, sample.ClientRequestID, target.AccountID)
		if err != nil || match.RequestID == "" || slices.Contains(usedIDs, match.RequestID) {
			proof.samples[index].ErrorCode = "attribution_unverified"
			return fail("attribution_unverified", "无法确认命中账号")
		}
		usedIDs = append(usedIDs, match.RequestID)
		proof.samples[index].Usage = &match
	}
	analysis, err := ref.Score(good)
	if err != nil || analysis == nil {
		return fail("score_error", "无法为检测回答评分")
	}
	proof.analysis = analysis
	run.CandidateModel = analysis.Prediction
	run.SamplesUsed = analysis.UsedOutputs
	if analysis.ProbabilityStatus == "reference_calibrated" {
		run.Probability = analysis.Probability
	}
	if analysis.Decision != "scored" {
		run.StatusCode, run.Label = "uncertain", "结果不确定"
		return run, false, proof, nil
	}
	if len(target.ExpectedModels) == 0 || slices.ContainsFunc(target.ExpectedModels, func(id string) bool {
		_, exists := ref.Models[id]
		return !exists
	}) {
		run.StatusCode, run.Label = "reference_uncovered", "参考库未覆盖"
		return run, false, proof, nil
	}
	if slices.Contains(target.ExpectedModels, run.CandidateModel) {
		run.StatusCode, run.Label = "consistent", "与预期一致"
		return run, true, proof, nil
	}
	previous, err := w.Store.LastValid(ctx, target.Key, ref.Digest)
	if err != nil {
		return fail("storage_error", "暂时无法读取历史结论")
	}
	run.StatusCode, run.Label, run.ConsecutiveRounds = "suspected_drift", "疑似偏移", 1
	if previous != nil && previous.CandidateModel == run.CandidateModel &&
		(previous.StatusCode == "suspected_drift" || previous.StatusCode == "persistent_drift") {
		run.StatusCode, run.Label = "persistent_drift", "持续偏移"
		run.ConsecutiveRounds = max(previous.ConsecutiveRounds, 1) + 1
	}
	if run.StatusCode == "suspected_drift" && task.RecheckOf == "" {
		at := time.Now().Add(randomDelay(w.Config.RecheckMin, w.Config.RecheckMax))
		recheckAt = &at
	}
	return run, true, proof, recheckAt
}

func (w *Worker) attribute(ctx context.Context, clientRequestID string, accountID int64) (sub2api.Usage, error) {
	if clientRequestID == "" {
		return sub2api.Usage{}, errors.New("gateway did not return a client request ID")
	}
	// Sub2API persists its middleware-generated ID with this namespace.
	requestID := "client:" + clientRequestID
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		usage, err := w.Client.VerifyAttribution(ctx, requestID, accountID, w.Config.Sub2API.ProbeGroupID, w.Config.Sub2API.ProbeAPIKeyID)
		if !errors.Is(err, sub2api.ErrUsagePending) {
			return usage, err
		}
		select {
		case <-ctx.Done():
			return sub2api.Usage{}, ctx.Err()
		case <-ticker.C:
		}
	}
}

func failure(code, reason string) publicapi.Run {
	return publicapi.Run{StatusCode: "unavailable", Label: "本次未能检测", ReasonCode: code, Reason: reason}
}

func sampleFailure(status int, err error) (string, string) {
	switch {
	case status == http.StatusTooManyRequests:
		return "rate_limited", "上游请求受到限流"
	case status >= http.StatusInternalServerError:
		return "upstream_unavailable", "上游暂时不可用"
	case status == http.StatusBadRequest || status == http.StatusNotFound:
		return "model_or_protocol_unavailable", "该模型或协议当前不可用"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout", "检测请求超时"
	case errors.Is(err, context.Canceled):
		return "interrupted", "检测已中断"
	default:
		return "sample_failed", "未收到完整的检测回答"
	}
}
