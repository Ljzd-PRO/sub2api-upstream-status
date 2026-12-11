package publicapi

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Options controls the public instance identifier, browser origins and operational health.
type Options struct {
	InstanceID     string
	AllowedOrigins []string
	Ready          func(context.Context) error
}

type api struct {
	reader  Reader
	options Options
}

type account struct {
	AccountID int64            `json:"accountId"`
	Models    []targetResponse `json:"models"`
}

type pageCursor struct {
	AccountID int64
	Model     string
	From, To  *time.Time
	Position  Position
}

var runIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

func New(reader Reader, opts Options) http.Handler {
	a := &api{reader, opts}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /public/v1/accounts", a.accounts)
	mux.HandleFunc("GET /public/v1/accounts/{accountId}", a.account)
	mux.HandleFunc("GET /public/v1/accounts/{accountId}/history", a.history)
	mux.HandleFunc("GET /public/v1/runs/{runId}", a.run)
	mux.HandleFunc("GET /healthz", a.health)
	mux.HandleFunc("GET /readyz", a.health)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if strings.HasPrefix(r.URL.Path, "/public/v1/") {
			w.Header().Add("Vary", "Origin")
			origin := r.Header.Get("Origin")
			if origin != "" {
				for _, allowed := range opts.AllowedOrigins {
					if allowed == origin || allowed == "*" {
						w.Header().Set("Access-Control-Allow-Origin", allowed)
						w.Header().Set("Access-Control-Expose-Headers", "ETag")
						break
					}
				}
			}
			if r.Method == http.MethodOptions {
				if w.Header().Get("Access-Control-Allow-Origin") == "" {
					writeError(w, http.StatusForbidden, "origin_denied")
					return
				}
				w.Header().Set("Access-Control-Allow-Methods", "GET, HEAD, OPTIONS")
				w.Header().Set("Access-Control-Allow-Headers", "If-None-Match")
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		if _, pattern := mux.Handler(r); pattern == "" && strings.HasPrefix(r.URL.Path, "/public/v1/") {
			probe := r.WithContext(r.Context())
			probe.Method = http.MethodGet
			if _, getPattern := mux.Handler(probe); getPattern != "" {
				w.Header().Set("Allow", "GET, HEAD, OPTIONS")
				writeError(w, http.StatusMethodNotAllowed, "method_not_allowed")
			} else {
				writeError(w, http.StatusNotFound, "not_found")
			}
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (a *api) health(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.Path == "/readyz" && a.options.Ready != nil && a.options.Ready(r.Context()) != nil {
		writeError(w, 503, "not_ready")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"status":"ok"}`))
}

func (a *api) accounts(w http.ResponseWriter, r *http.Request) {
	v, err := params(r, "accountId", "model")
	if err != nil {
		writeError(w, 400, "invalid_filter")
		return
	}
	f := Filter{Model: v.Get("model")}
	if v.Has("accountId") {
		f.AccountID, err = id(v.Get("accountId"))
		if err != nil {
			writeError(w, 400, "invalid_account")
			return
		}
	}
	targets, err := a.reader.Targets(r.Context(), f)
	if err != nil {
		readError(w, err)
		return
	}
	a.respond(w, r, "accounts", group(targets), nil)
}

func (a *api) account(w http.ResponseWriter, r *http.Request) {
	f, ok := accountFilter(w, r)
	if !ok {
		return
	}
	if _, err := params(r); err != nil {
		writeError(w, 400, "invalid_filter")
		return
	}
	targets, err := a.reader.Targets(r.Context(), f)
	if err != nil {
		readError(w, err)
		return
	}
	accounts := group(targets)
	if len(accounts) != 1 || accounts[0].AccountID != f.AccountID {
		readError(w, ErrNotFound)
		return
	}
	a.respond(w, r, "account", accounts[0], nil)
}

func group(targets []Target) []account {
	targets = slices.Clone(targets)
	sort.Slice(targets, func(i, j int) bool {
		if targets[i].AccountID == targets[j].AccountID {
			return targets[i].RequestedModel < targets[j].RequestedModel
		}
		return targets[i].AccountID < targets[j].AccountID
	})
	result := make([]account, 0)
	for _, t := range targets {
		if len(result) == 0 || result[len(result)-1].AccountID != t.AccountID {
			result = append(result, account{AccountID: t.AccountID})
		}
		result[len(result)-1].Models = append(result[len(result)-1].Models, publishTarget(t))
	}
	return result
}

func accountFilter(w http.ResponseWriter, r *http.Request) (Filter, bool) {
	n, err := id(r.PathValue("accountId"))
	if err != nil {
		writeError(w, 400, "invalid_account")
		return Filter{}, false
	}
	return Filter{AccountID: n}, true
}

func id(s string) (int64, error) {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n <= 0 || strconv.FormatInt(n, 10) != s {
		return 0, errors.New("invalid id")
	}
	return n, nil
}

func params(r *http.Request, keys ...string) (url.Values, error) {
	v, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return nil, err
	}
	for k, values := range v {
		found := false
		for _, key := range keys {
			if k == key {
				found = true
				break
			}
		}
		if !found || len(values) != 1 || values[0] == "" || len(values[0]) > 2048 || (k == "model" && len(values[0]) > 256) {
			return nil, errors.New("invalid parameter")
		}
	}
	return v, nil
}

func (a *api) history(w http.ResponseWriter, r *http.Request) {
	f, ok := accountFilter(w, r)
	if !ok {
		return
	}
	v, err := params(r, "model", "from", "to", "limit", "cursor")
	if err != nil {
		writeError(w, 400, "invalid_filter")
		return
	}
	f.Model = v.Get("model")
	for name, dest := range map[string]**time.Time{"from": &f.From, "to": &f.To} {
		if v.Has(name) {
			t, err := time.Parse(time.RFC3339Nano, v.Get(name))
			if err != nil {
				writeError(w, 400, "invalid_time")
				return
			}
			t = t.UTC()
			*dest = &t
		}
	}
	if f.From != nil && f.To != nil && !f.From.Before(*f.To) {
		writeError(w, 400, "invalid_time_range")
		return
	}
	limit := 50
	if v.Has("limit") {
		limit, err = strconv.Atoi(v.Get("limit"))
		if err != nil || limit < 1 || limit > 100 {
			writeError(w, 400, "invalid_limit")
			return
		}
	}
	if v.Has("cursor") {
		raw, err := base64.RawURLEncoding.DecodeString(v.Get("cursor"))
		var c pageCursor
		if err != nil || json.Unmarshal(raw, &c) != nil || c.AccountID != f.AccountID || c.Model != f.Model || !sameTime(f.From, c.From) ||
			!sameTime(f.To, c.To) || !runIDPattern.MatchString(c.Position.RunID) || c.Position.StartedAt.IsZero() {
			writeError(w, 400, "invalid_cursor")
			return
		}
		f.Before = &c.Position
	}
	f.Limit = limit + 1
	runs, err := a.reader.Runs(r.Context(), f)
	if err != nil {
		readError(w, err)
		return
	}
	var next *string
	if len(runs) > limit {
		runs = runs[:limit]
		last := runs[limit-1]
		raw, err := json.Marshal(pageCursor{f.AccountID, f.Model, f.From, f.To, Position{last.StartedAt, last.RunID}})
		if err != nil {
			readError(w, err)
			return
		}
		encoded := base64.RawURLEncoding.EncodeToString(raw)
		next = &encoded
	}
	published := make([]runResponse, 0, len(runs))
	for _, run := range runs {
		published = append(published, publishRun(run))
	}
	a.respond(w, r, "runs", published, map[string]any{"nextCursor": next})
}

func sameTime(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
}

func (a *api) run(w http.ResponseWriter, r *http.Request) {
	if _, err := params(r); err != nil {
		writeError(w, 400, "invalid_filter")
		return
	}
	rid := r.PathValue("runId")
	if !runIDPattern.MatchString(rid) {
		readError(w, ErrNotFound)
		return
	}
	run, err := a.reader.Run(r.Context(), rid)
	if err != nil {
		readError(w, err)
		return
	}
	a.respond(w, r, "run", publishRun(run), nil)
}

func (a *api) respond(w http.ResponseWriter, r *http.Request, key string, data any, extra map[string]any) {
	if extra == nil {
		extra = map[string]any{}
	}
	extra["instanceId"] = a.options.InstanceID
	extra[key] = data
	stable, err := json.Marshal(extra)
	if err != nil {
		readError(w, err)
		return
	}
	sum := sha256.Sum256(stable)
	tag := `"` + hex.EncodeToString(sum[:]) + `"`
	w.Header().Set("ETag", "W/"+tag)
	w.Header().Set("Cache-Control", "public, no-cache")
	for _, match := range strings.Split(r.Header.Get("If-None-Match"), ",") {
		match = strings.TrimSpace(match)
		if match == "*" || strings.TrimPrefix(match, "W/") == tag {
			w.WriteHeader(304)
			return
		}
	}
	extra["generatedAt"] = time.Now().UTC()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(extra)
}

func readError(w http.ResponseWriter, err error) {
	if errors.Is(err, ErrNotFound) {
		writeError(w, 404, "not_found")
		return
	}
	writeError(w, 503, "read_unavailable")
}

func writeError(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	entry := httpErrors[code]
	_ = json.NewEncoder(w).Encode(struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}{entry.code, entry.message})
}
