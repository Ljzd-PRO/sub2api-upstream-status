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
	ExpectedModels  []string   `json:"expectedModels"`
	StatusCode      string     `json:"statusCode"`
	Label           string     `json:"label"`
	CandidateModel  string     `json:"candidateModel,omitempty"`
	LastAttempt     *Run       `json:"lastAttempt"`
	LastValidResult *Run       `json:"lastValidResult"`
	NextScheduledAt *time.Time `json:"nextScheduledAt"`
	Stale           bool       `json:"stale"`
}

type Run struct {
	ConsecutiveRounds int        `json:"consecutiveRounds"`
	ReasonCode        string     `json:"reasonCode,omitempty"`
	Reason            string     `json:"reason,omitempty"`
	ReferenceBuiltAt  string     `json:"referenceBuiltAt,omitempty"`
	RunID             string     `json:"runId"`
	AccountID         int64      `json:"accountId"`
	RequestedModel    string     `json:"requestedModel"`
	ExpectedModels    []string   `json:"expectedModels"`
	CandidateModel    string     `json:"candidateModel,omitempty"`
	StatusCode        string     `json:"statusCode"`
	Label             string     `json:"label"`
	StartedAt         time.Time  `json:"startedAt"`
	FinishedAt        *time.Time `json:"finishedAt"`
	SamplesUsed       int        `json:"samplesUsed"`
	SDKVersion        string     `json:"sdkVersion,omitempty"`
	ReferenceVersion  string     `json:"referenceVersion,omitempty"`
	RecheckOf         string     `json:"recheckOf,omitempty"`
	Probability       *float64   `json:"probability,omitempty"`
}
