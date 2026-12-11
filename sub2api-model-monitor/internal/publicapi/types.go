// Package publicapi serves the read-only, public projection of model observations.
package publicapi

import (
	"context"
	"errors"
	"time"
)

var ErrNotFound = errors.New("public record not found")

// Reader must restrict every query to currently published targets. History must
// return ErrNotFound for a hidden/missing account, and an empty slice for a
// published account with no matching history. Runs are ordered by StartedAt DESC,
// RunID DESC and must respect the exclusive Before tuple and Limit.
type Reader interface {
	Targets(context.Context, Filter) ([]Target, error)
	Runs(context.Context, Filter) ([]Run, error)
	Run(context.Context, string) (Run, error)
}

type Filter struct {
	AccountID int64
	Model     string
	From, To  *time.Time
	Before    *Position
	Limit     int
}

type Position struct {
	StartedAt time.Time
	RunID     string
}

type Target struct {
	PublicAlias     string     `json:"alias,omitempty"`
	AccountID       int64      `json:"accountId"`
	RequestedModel  string     `json:"requestedModel"`
	RequestedEffort string     `json:"requestedEffort,omitempty"`
	ExpectedModels  []string   `json:"expectedModels"`
	LastAttempt     *Run       `json:"lastAttempt"`
	LastScoredRun   *Run       `json:"lastScoredRun"`
	NextScheduledAt *time.Time `json:"nextScheduledAt"`
}

type Run struct {
	ConsecutiveRounds int        `json:"consecutiveRounds"`
	RankingScore      *float64   `json:"rankingScore,omitempty"`
	CandidateFamily   string     `json:"candidateFamily,omitempty"`
	AnalysisDecision  string     `json:"analysisDecision,omitempty"`
	ReasonCode        string     `json:"reasonCode,omitempty"`
	ReferenceBuiltAt  string     `json:"referenceBuiltAt,omitempty"`
	RunID             string     `json:"runId"`
	AccountID         int64      `json:"accountId"`
	RequestedModel    string     `json:"requestedModel"`
	ExpectedModels    []string   `json:"expectedModels"`
	CandidateModel    string     `json:"candidateModel,omitempty"`
	StatusCode        string     `json:"statusCode"`
	StartedAt         time.Time  `json:"startedAt"`
	FinishedAt        *time.Time `json:"finishedAt"`
	SamplesUsed       int        `json:"samplesUsed"`
	SDKVersion        string     `json:"sdkVersion,omitempty"`
	ReferenceVersion  string     `json:"referenceVersion,omitempty"`
	RecheckOf         string     `json:"recheckOf,omitempty"`
	Probability       *float64   `json:"probability,omitempty"`
}
