package monitor

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Ljzd-PRO/sub2api-model-monitor/internal/dubias"
	"github.com/Ljzd-PRO/sub2api-model-monitor/internal/publicapi"
	"github.com/Ljzd-PRO/sub2api-model-monitor/internal/store"
	"github.com/Ljzd-PRO/sub2api-model-monitor/internal/sub2api"
)

type scoredReply struct {
	Text string `json:"text"`
}

type workerGateway struct {
	replies          []scoredReply
	t                *testing.T
	account          sub2api.Account
	group            sub2api.Group
	wrongAccount     bool
	requests, probes int
	checks           []string
	userUsage        bool
	usageChecks      int
	groupWrites      int
}

func (g *workerGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.requests++
	w.Header().Set("Content-Type", "application/json")
	if r.URL.Path == "/v1/chat/completions" {
		if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer example-probe" ||
			!slices.Contains(g.account.GroupIDs, int64(87)) || g.group.Platform != g.account.Platform {
			g.t.Error("model request outside isolated route")
			http.Error(w, "bad route", 400)
			return
		}
		var body struct {
			Model    string
			Messages []struct{ Content string }
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || body.Model != "configured-alias" || len(body.Messages) == 0 || body.Messages[len(body.Messages)-1].Content == "" {
			g.t.Error("expected SDK challenge")
			http.Error(w, "bad prompt", 400)
			return
		}
		g.probes++
		w.Header().Set("X-Client-Request-ID", fmt.Sprintf("generated-%d", g.probes))
		w.Header().Set("X-Request-ID", "unrelated-gateway-id")
		if g.probes > len(g.replies) {
			g.t.Error("unexpected extra model call")
			http.Error(w, "extra call", 500)
			return
		}
		fmt.Fprintf(w, `{"id":"upstream-response","choices":[{"message":{"content":%q},"finish_reason":"stop"}]}`, g.replies[g.probes-1].Text)
		return
	}
	if r.Header.Get("x-api-key") != "example-admin" {
		http.Error(w, "admin auth", 403)
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/api/v1/admin")
	page := func(items any, n int) any { return map[string]any{"items": items, "total": n} }
	var data any
	switch r.Method + " " + path {
	case "GET /accounts":
		accounts := []sub2api.Account{}
		if r.URL.Query().Get("group") == "" || slices.Contains(g.account.GroupIDs, int64(87)) {
			accounts = append(accounts, g.account)
		}
		data = page(accounts, len(accounts))
	case "GET /accounts/17":
		data = g.account
	case "GET /groups/87":
		data = g.group
	case "GET /groups/87/api-keys":
		data = page([]any{map[string]any{"id": 99, "key": "example-probe", "group_id": 87, "status": "active"}}, 1)
	case "PUT /groups/87":
		var fields struct{ Platform string }
		if err := json.NewDecoder(r.Body).Decode(&fields); err != nil {
			g.t.Error(err)
		}
		g.group.Platform = fields.Platform
		data = g.group
	case "PUT /accounts/17":
		g.groupWrites++
		var fields struct {
			IDs []int64 `json:"group_ids"`
		}
		if err := json.NewDecoder(r.Body).Decode(&fields); err != nil {
			g.t.Error(err)
		}
		g.account.GroupIDs = fields.IDs
		data = g.account
	case "GET /usage":
		rid := r.URL.Query().Get("request_id")
		if rid == "" {
			g.usageChecks++
			if r.URL.Query().Get("account_id") != "17" {
				g.t.Error("missing account usage filter")
			}
			row := sub2api.Usage{ID: 1, AccountID: 17, GroupID: 87, APIKeyID: 99, CreatedAt: time.Now().UTC()}
			if g.userUsage {
				row.GroupID, row.APIKeyID = 4, 42
			}
			data = page([]sub2api.Usage{row}, 1)
			break
		}
		g.checks = append(g.checks, rid)
		expected := fmt.Sprintf("client:generated-%d", len(g.checks))
		if rid != expected {
			g.t.Errorf("usage query got %q, want %q", rid, expected)
			http.Error(w, "bad correlation", 400)
			return
		}
		id := g.account.ID
		if g.wrongAccount {
			id++
		}
		data = page([]sub2api.Usage{{ID: int64(len(g.checks)), RequestID: rid, AccountID: id, GroupID: 87, APIKeyID: 99}}, 1)
	default:
		g.t.Errorf("unexpected request: %s %s", r.Method, path)
		http.NotFound(w, r)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": data})
}

// An offline fixture supplies the official detector. All model and admin traffic
// stays on localhost, including authentication, attribution and group recovery.
func TestWorkerRoundTrip(t *testing.T) {
	dir := os.Getenv("DUBIAS_TEST_BUNDLE_DIR")
	if dir == "" {
		t.Skip("set DUBIAS_TEST_BUNDLE_DIR to a local official bundle")
	}
	data := httptest.NewServer(http.FileServer(http.Dir(dir)))
	t.Cleanup(data.Close)
	ref, err := dubias.Refresh(t.Context(), data.Client(), data.URL, t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join("..", "dubias", "testdata", "scored.json"))
	if err != nil {
		t.Fatal(err)
	}
	var replies []scoredReply
	if json.Unmarshal(raw, &replies) != nil || len(replies) != 3 {
		t.Fatal("invalid official three-sample conformance fixture")
	}
	stream := false
	for _, wrong := range []bool{false, true} {
		t.Run(fmt.Sprintf("wrongAccount=%t", wrong), func(t *testing.T) {
			ctx := t.Context()
			gateway := &workerGateway{t: t, wrongAccount: wrong, replies: append(slices.Clone(replies), replies...),
				account: sub2api.Account{ID: 17, Platform: "openai", Type: "apikey", Status: "active", Schedulable: true, GroupIDs: []int64{4, 9}},
				group:   sub2api.Group{ID: 87, Name: "diagnostic", Platform: "anthropic", IsExclusive: true, Status: "active"}}
			server := httptest.NewServer(gateway)
			t.Cleanup(server.Close)
			client, err := sub2api.New(server.URL, "example-admin", server.Client())
			if err != nil {
				t.Fatal(err)
			}
			db, err := store.Open(filepath.Join(t.TempDir(), "history.sqlite"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = db.Close() })
			job := Job{Name: "fixture", Schedule: Schedule{Interval: 25 * time.Millisecond}, Models: []Model{{RequestedModel: "configured-alias", ExpectedModels: []string{"claude-haiku-4.5"}, Protocol: "chat_completions", Stream: &stream, Timeout: 5 * time.Second}}}
			job.Accounts.IDs = []int64{17}
			cfg := Config{InstanceID: "fixture", location: time.UTC, Timezone: "UTC", DailyRequestLimit: 6, Jobs: []Job{job}}
			cfg.Sub2API.BaseURL, cfg.Sub2API.ProbeGroupID, cfg.Sub2API.ProbeAPIKeyID = server.URL, 87, 99
			cfg.Public.AccountIDs = []int64{17}
			cfg.Dispatch.SkipUnusedAccounts = true
			worker := Worker{Config: &cfg, Store: db, Client: client, HTTPClient: server.Client(), ProbeKey: "example-probe", ref: ref,
				Router: &sub2api.Router{Client: client, GroupID: 87, KeyID: 99, ProbeKey: "example-probe", Journal: db}}
			now := time.Now().UTC()
			targets, err := worker.Discover(ctx, now)
			if err != nil || len(targets) != 1 {
				t.Fatalf("discovery returned %d: %v", len(targets), err)
			}
			if err := worker.sync(ctx, targets); err != nil {
				t.Fatal(err)
			}
			if err := worker.tick(ctx, targets, now); err != nil {
				t.Fatal(err)
			}
			if gateway.probes != 3 || gateway.group.Platform != "anthropic" || !slices.Equal(gateway.account.GroupIDs, []int64{4, 9}) {
				t.Fatalf("probes=%d platform=%s groups=%v", gateway.probes, gateway.group.Platform, gateway.account.GroupIDs)
			}
			if op, err := db.Load(ctx); err != nil || op != nil {
				t.Fatalf("routing journal: %+v %v", op, err)
			}
			checks := 3
			if wrong {
				checks = 1
			}
			if len(gateway.checks) != checks {
				t.Fatalf("attribution lookups: %v", gateway.checks)
			}
			count := gateway.requests
			handler := publicapi.New(db, publicapi.Options{InstanceID: cfg.InstanceID})
			for range 2 {
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, httptest.NewRequest("GET", "/public/v1/accounts/17/history?model=configured-alias", nil))
				var history struct {
					Runs []struct {
						OutcomeCode      int
						ReasonCode       int
						Message          string
						CandidateModel   string
						Probability      *float64
						SamplesUsed      int
						ReferenceVersion string
					}
				}
				if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &history) != nil || len(history.Runs) != 1 {
					t.Fatalf("history: %d %s", w.Code, w.Body.String())
				}
				run := history.Runs[0]
				if wrong {
					if run.ReasonCode != 1010 || run.CandidateModel != "" || run.Probability != nil || run.OutcomeCode != 250 {
						t.Fatalf("wrong-account verdict: %+v", run)
					}
				} else if run.OutcomeCode != 200 || run.SamplesUsed != 3 || run.CandidateModel == "" || run.ReferenceVersion != ref.Digest {
					t.Fatalf("scored run: %+v", run)
				}
			}
			summary, err := db.Targets(ctx, publicapi.Filter{AccountID: 17})
			if err != nil || len(summary) != 1 || (summary[0].LastScoredRun == nil) != wrong {
				t.Fatalf("unexpected last valid result: %+v %v", summary, err)
			}
			if gateway.requests != count {
				t.Fatalf("public reads made %d upstream requests", gateway.requests-count)
			}
			if wrong {
				return
			}
			tickNext := func() {
				t.Helper()
				records, err := db.ActiveTargets(ctx)
				if err != nil || len(records) != 1 {
					t.Fatalf("active targets: %v %v", records, err)
				}
				if delay := time.Until(records[0].NextAt); delay > 0 {
					time.Sleep(delay)
				}
				if err := worker.tick(ctx, targets, time.Now()); err != nil {
					t.Fatal(err)
				}
			}
			tickNext()
			summary, err = db.Targets(ctx, publicapi.Filter{AccountID: 17})
			if err != nil || len(summary) != 1 || summary[0].LastAttempt.StatusCode != "skipped" ||
				summary[0].LastScoredRun == nil || gateway.probes != 3 || gateway.groupWrites != 2 {
				t.Fatalf("idle check should preserve last sample without routing or probing: %v %v", summary, err)
			}
			gateway.userUsage = true
			tickNext()
			summary, err = db.Targets(ctx, publicapi.Filter{AccountID: 17})
			if err != nil || len(summary) != 1 || summary[0].LastAttempt.StatusCode != "consistent" ||
				gateway.probes != 6 || gateway.usageChecks != 2 || gateway.groupWrites != 4 {
				t.Fatalf("account with renewed user activity should be probed: %v %v", summary, err)
			}

		})
	}
}
