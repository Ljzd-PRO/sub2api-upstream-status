package publicapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

type memoryReader struct {
	targets []Target
	runs    []Run
	filters []Filter
	err     error
}

func (s *memoryReader) Targets(_ context.Context, f Filter) ([]Target, error) {
	var out []Target
	for _, target := range s.targets {
		if (f.AccountID == 0 || f.AccountID == target.AccountID) && (f.Model == "" || f.Model == target.RequestedModel) {
			out = append(out, target)
		}
	}
	return out, s.err
}

func (s *memoryReader) Run(_ context.Context, id string) (Run, error) {
	for _, r := range s.runs {
		if r.RunID == id {
			return r, s.err
		}
	}
	return Run{}, ErrNotFound
}

func (s *memoryReader) Runs(_ context.Context, f Filter) ([]Run, error) {
	s.filters = append(s.filters, f)
	if ts, _ := s.Targets(context.Background(), Filter{AccountID: f.AccountID}); len(ts) == 0 {
		return nil, ErrNotFound
	}
	var out []Run
	for _, r := range s.runs {
		if r.AccountID != f.AccountID || (f.Model != "" && r.RequestedModel != f.Model) {
			continue
		}
		if f.Before != nil && (r.StartedAt.After(f.Before.StartedAt) || (r.StartedAt.Equal(f.Before.StartedAt) && r.RunID >= f.Before.RunID)) {
			continue
		}
		out = append(out, r)
		if len(out) == f.Limit {
			break
		}
	}
	return out, s.err
}

func request(handler http.Handler, method, path string, headers map[string]string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, nil)
	for key, value := range headers {
		r.Header.Set(key, value)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	return w
}

func sampleHandler() (*memoryReader, http.Handler) {
	at := time.Date(2026, 12, 11, 7, 0, 0, 0, time.UTC)
	store := &memoryReader{
		targets: []Target{
			{AccountID: 7, RequestedModel: "B"},
			{AccountID: 3, RequestedModel: "A", PublicAlias: "Primary"},
			{AccountID: 7, RequestedModel: "A", RequestedEffort: "high", LastAttempt: &Run{StatusCode: "unavailable", ReasonCode: "timeout"}, LastScoredRun: &Run{StatusCode: "consistent"}},
		},
		runs: []Run{
			{AccountID: 7, RunID: "b", StartedAt: at, RequestedModel: "A"},
			{AccountID: 7, RunID: "a", StartedAt: at, RequestedModel: "A"},
		},
	}
	return store, New(store, Options{InstanceID: "sg", AllowedOrigins: []string{"https://status.example"}, Ready: func(context.Context) error { return errors.New("private-db-password") }})
}

func TestBrowseAndRevalidate(t *testing.T) {
	s, h := sampleHandler()
	w := request(h, "GET", "/public/v1/accounts", map[string]string{"Origin": "https://status.example"})
	var response struct {
		InstanceID  string
		GeneratedAt time.Time
		Accounts    []account
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if w.Code != 200 || response.InstanceID != "sg" || response.GeneratedAt.IsZero() || len(response.Accounts) != 2 || response.Accounts[0].AccountID != 3 {
		t.Fatalf("unexpected accounts: %s", w.Body.String())
	}
	model := response.Accounts[1].Models[0]
	if model.RequestedModel != "A" || model.RequestedEffort != "high" ||
		model.LastScoredRun.OutcomeCode != 200 || model.LastAttempt.OutcomeCode != 250 || model.LastAttempt.ReasonCode != 1015 {
		t.Fatalf("summary lost measurements: %+v", model)
	}
	if strings.Count(w.Body.String(), `"requestedEffort"`) != 1 {
		t.Fatalf("reasoning effort should be omitted when unset: %s", w.Body.String())
	}
	if model.LastAttempt.Message != "Detection request timed out" || strings.Contains(w.Body.String(), `"label"`) ||
		strings.Contains(w.Body.String(), `"statusCode"`) || strings.Contains(w.Body.String(), `"consecutiveRounds"`) {
		t.Fatalf("unexpected public wording: %s", w.Body.String())
	}
	if w.Header().Get("Access-Control-Allow-Origin") != "https://status.example" {
		t.Fatal("expected allowed origin")
	}
	tag := w.Header().Get("ETag")
	w = request(h, "GET", "/public/v1/accounts", map[string]string{"If-None-Match": tag, "Origin": "https://foreign.example"})
	if tag == "" || w.Code != 304 || w.Body.Len() != 0 || w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("conditional request: %#v", w)
	}
	s.targets[0].LastAttempt = &Run{StatusCode: "suspected_drift"}
	if w = request(h, "GET", "/public/v1/accounts", map[string]string{"If-None-Match": tag}); w.Code != 200 || w.Header().Get("ETag") == tag {
		t.Fatal("changed projection must revalidate")
	}
	if w = request(h, "GET", "/public/v1/accounts?accountId=7&model=B", nil); !strings.Contains(w.Body.String(), "\"outcomeCode\":200") || strings.Contains(w.Body.String(), `"statusCode"`) {
		t.Fatal(w.Body.String())
	}
}

func TestPublicRunReportsReferenceCoverageWhenKnown(t *testing.T) {
	for _, tc := range []struct {
		status   string
		fragment string
	}{
		{"consistent", `"expectedModelsCovered":true`},
		{"suspected_drift", `"expectedModelsCovered":true`},
		{"persistent_drift", `"expectedModelsCovered":true`},
		{"reference_uncovered", `"expectedModelsCovered":false`},
		{"uncertain", ""},
		{"unavailable", ""},
	} {
		t.Run(tc.status, func(t *testing.T) {
			s, h := sampleHandler()
			s.runs[0].StatusCode = tc.status
			w := request(h, "GET", "/public/v1/runs/b", nil)
			if w.Code != 200 {
				t.Fatalf("run response: %d %s", w.Code, w.Body.String())
			}
			if tc.fragment == "" {
				if strings.Contains(w.Body.String(), `"expectedModelsCovered"`) {
					t.Fatalf("coverage must be omitted when unknown: %s", w.Body.String())
				}
			} else if !strings.Contains(w.Body.String(), tc.fragment) {
				t.Fatalf("missing %s in %s", tc.fragment, w.Body.String())
			}
		})
	}
}

func TestHistoryCursorWithTiedTimestamps(t *testing.T) {
	s, h := sampleHandler()
	path := "/public/v1/accounts/7/history?model=A&limit=1&from=2026-12-10T07:00:00Z"
	type page struct {
		Runs       []runResponse
		NextCursor *string
	}
	var first, second page
	w := request(h, "GET", path, nil)
	if err := json.Unmarshal(w.Body.Bytes(), &first); err != nil {
		t.Fatal(err)
	}
	if w.Code != 200 || first.NextCursor == nil || len(first.Runs) != 1 || first.Runs[0].RunID != "b" || s.filters[0].Limit != 2 || s.filters[0].From == nil {
		t.Fatalf("invalid first page: %s", w.Body.String())
	}
	next := "&cursor=" + url.QueryEscape(*first.NextCursor)
	w = request(h, "GET", path+next, nil)
	if err := json.Unmarshal(w.Body.Bytes(), &second); err != nil {
		t.Fatal(err)
	}
	if w.Code != 200 || second.NextCursor != nil || len(second.Runs) != 1 || second.Runs[0].RunID != "a" {
		t.Fatal(w.Body.String())
	}
	if w = request(h, "GET", strings.Replace(path, "model=A", "model=B", 1)+next, nil); w.Code != 400 {
		t.Fatal("cursor used with different filters")
	}
}

func TestHiddenReadOnlyAndSanitizedErrors(t *testing.T) {
	s, h := sampleHandler()
	for _, c := range []struct {
		method, path string
		want         int
	}{
		{"GET", "/public/v1/accounts/999", 404}, {"GET", "/public/v1/accounts/999/history", 404}, {"GET", "/public/v1/runs/private", 404},
		{"POST", "/public/v1/accounts", 405}, {"PUT", "/public/v1/runs/b", 405}, {"DELETE", "/public/v1/accounts/7", 405},
		{"GET", "/public/v1/accounts/7", 200}, {"GET", "/public/v1/runs/b", 200},
		{"GET", "/public/v1/accounts/7/history?limit=0", 400}, {"GET", "/public/v1/accounts/7/history?limit=101", 400},
		{"GET", "/public/v1/accounts/7/history?from=bad", 400}, {"GET", "/public/v1/accounts/7/history?cursor=bad", 400},
		{"GET", "/public/v1/accounts?accountId=-1", 400}, {"GET", "/public/v1/accounts?accountId=7&accountId=3", 400},
		{"GET", "/healthz", 200}, {"GET", "/readyz", 503},
	} {
		w := request(h, c.method, c.path, nil)
		if c.want >= 400 {
			var response struct {
				Code    int
				Message string
			}
			if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || response.Code/100 != c.want || response.Message == "" {
				t.Errorf("%s %s invalid error contract: %s", c.method, c.path, w.Body.String())
			}
		}
		if w.Code != c.want || strings.Contains(w.Body.String(), "private-db-password") {
			t.Errorf("%s %s: %d %s", c.method, c.path, w.Code, w.Body.String())
		}
	}
	s.err = errors.New("upstream leaked Bearer sk-secret-in-body")
	w := request(h, "GET", "/public/v1/accounts", nil)
	if w.Code != 503 || strings.Contains(w.Body.String(), "secret") {
		t.Error(w.Body.String())
	}
}
