// Package sub2api provides the Sub2API v0.2.27 admin API integration.
package sub2api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

var ErrUsagePending = errors.New("no matching usage record yet")
var ErrAttribution = errors.New("usage attribution mismatch")
var ErrRoutingConflict = errors.New("diagnostic group configuration conflict")

type Account struct {
	ID                     int64      `json:"id"`
	Name                   string     `json:"name"`
	Platform               string     `json:"platform"`
	Type                   string     `json:"type"`
	Status                 string     `json:"status"`
	Schedulable            bool       `json:"schedulable"`
	GroupIDs               []int64    `json:"group_ids"`
	ParentAccountID        *int64     `json:"parent_account_id"`
	RateLimitResetAt       *time.Time `json:"rate_limit_reset_at"`
	OverloadUntil          *time.Time `json:"overload_until"`
	TempUnschedulableUntil *time.Time `json:"temp_unschedulable_until"`
	ExpiresAt              *time.Time `json:"-"`
}

// Sub2API returns Unix seconds in its standard account DTO and a timestamp
// in the scoped-key DTO. Read both without decoding credential fields.
func (a *Account) UnmarshalJSON(data []byte) error {
	type plain Account
	var raw struct {
		plain
		Expires json.RawMessage `json:"expires_at"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*a = Account(raw.plain)
	if len(raw.Expires) == 0 || string(raw.Expires) == "null" {
		return nil
	}
	var expiration time.Time
	if raw.Expires[0] == '"' {
		if err := json.Unmarshal(raw.Expires, &expiration); err != nil {
			return err
		}
	} else {
		var unix int64
		if err := json.Unmarshal(raw.Expires, &unix); err != nil {
			return err
		}
		expiration = time.Unix(unix, 0).UTC()
	}
	a.ExpiresAt = &expiration
	return nil
}

type Group struct {
	platformPolicy
	ID                              int64  `json:"id"`
	Platform                        string `json:"platform"`
	Name                            string `json:"name"`
	Status                          string `json:"status"`
	IsExclusive                     bool   `json:"is_exclusive"`
	FallbackGroupID                 *int64 `json:"fallback_group_id"`
	FallbackGroupIDOnInvalidRequest *int64 `json:"fallback_group_id_on_invalid_request"`
	ModelRoutingEnabled             bool   `json:"model_routing_enabled"`
}

// The upstream normalizes these fields on a platform change. Reject customized
// settings before touching the group so the operator can preserve their policy.
type platformPolicy struct {
	AllowBatchImages  bool                       `json:"allow_batch_image_generation"`
	ImageCountBilling bool                       `json:"image_count_billing"`
	ProfitEnabled     bool                       `json:"profit_control_enabled"`
	ProfitMargin      float64                    `json:"profit_min_margin"`
	ProfitBuffer      float64                    `json:"profit_safety_buffer"`
	ForceFast         bool                       `json:"force_openai_fast"`
	ForceUltra        bool                       `json:"force_openai_ultrafast"`
	FreeFast          bool                       `json:"free_openai_fast"`
	AllowLive         bool                       `json:"allow_live"`
	Dispatch          bool                       `json:"allow_messages_dispatch"`
	MappedModel       string                     `json:"default_mapped_model"`
	DispatchConfig    map[string]json.RawMessage `json:"messages_dispatch_model_config"`
	Effort            string                     `json:"max_reasoning_effort"`
	EffortLimit       string                     `json:"max_reasoning_effort_over_limit"`
	EffortMappings    []json.RawMessage          `json:"reasoning_effort_mappings"`
	Manifest          struct {
		Enabled    bool    `json:"enabled"`
		Fallback   bool    `json:"fallback_to_scheduler"`
		KeepHidden bool    `json:"keep_hidden_auto_modes"`
		IDs        []int64 `json:"account_ids"`
	} `json:"codex_models_manifest_config"`
}

func (p platformPolicy) safeFor(target string) bool {
	if target != "gemini" && p.AllowBatchImages {
		return false
	}
	if target != "openai" {
		if p.ImageCountBilling || p.ForceFast || p.ForceUltra || p.FreeFast || p.AllowLive || p.Dispatch || p.MappedModel != "" || len(p.DispatchConfig) > 0 {
			return false
		}
		if p.Manifest.Enabled || p.Manifest.Fallback || p.Manifest.KeepHidden || len(p.Manifest.IDs) > 0 {
			return false
		}
	}
	if p.Effort != "" || len(p.EffortMappings) > 0 || (target != "openai" && target != "anthropic" && p.EffortLimit == "deny") {
		return false
	}
	switch target {
	case "anthropic", "openai", "gemini", "grok", "antigravity":
		return true
	default:
		return !p.ProfitEnabled && p.ProfitMargin == 0 && p.ProfitBuffer == 0
	}
}

type Key struct {
	digest  [32]byte
	ID      int64  `json:"id"`
	GroupID int64  `json:"group_id"`
	Status  string `json:"status"`
}

func (k *Key) UnmarshalJSON(data []byte) error {
	type plain Key
	var item struct {
		plain
		Raw string `json:"key"`
	}
	if err := json.Unmarshal(data, &item); err != nil {
		return err
	}
	*k = Key(item.plain)
	if item.Raw != "" {
		k.digest = sha256.Sum256([]byte(item.Raw))
	}
	return nil
}
func (k Key) matches(raw string) bool {
	d := sha256.Sum256([]byte(raw))
	return raw != "" && subtle.ConstantTimeCompare(k.digest[:], d[:]) == 1
}

type Usage struct {
	ID                    int64     `json:"id"`
	RequestID             string    `json:"request_id"`
	UpstreamRequestID     string    `json:"upstream_request_id"`
	AccountID             int64     `json:"account_id"`
	GroupID               int64     `json:"group_id"`
	APIKeyID              int64     `json:"api_key_id"`
	Model                 string    `json:"model"`
	UpstreamModel         string    `json:"upstream_model"`
	UpstreamResponseModel string    `json:"upstream_response_model"`
	InputTokens           int64     `json:"input_tokens"`
	OutputTokens          int64     `json:"output_tokens"`
	ActualCost            float64   `json:"actual_cost"`
	CreatedAt             time.Time `json:"created_at"`
}

type Client struct {
	baseURL, key string
	http         *http.Client
}

// New accepts either the installation URL or the /api/v1/admin prefix.
func New(baseURL, adminKey string, hc *http.Client) (*Client, error) {
	u, err := url.Parse(baseURL)
	if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.TrimSpace(adminKey) == "" {
		return nil, errors.New("invalid Sub2API URL or admin key")
	}
	base := strings.TrimRight(u.String(), "/")
	if !strings.HasSuffix(base, "/api/v1/admin") {
		base += "/api/v1/admin"
	}
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	client := *hc
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Client{baseURL: base, key: adminKey, http: &client}, nil
}
func (c *Client) call(ctx context.Context, method, path string, q url.Values, body, out any) error {
	var data []byte
	var err error
	if body != nil {
		data, err = json.Marshal(body)
		if err != nil {
			return err
		}
	}
	address := c.baseURL + path
	if len(q) > 0 {
		address += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, address, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("x-api-key", c.key)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	// Never include raw admin data in exceptions, even when the server returns an error.
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("Sub2API %s %s: HTTP %d", method, path, resp.StatusCode)
	}
	var envelope struct {
		Code *int            `json:"code"`
		Data json.RawMessage `json:"data"`
	}
	dec := json.NewDecoder(io.LimitReader(resp.Body, 16<<20))
	if err = dec.Decode(&envelope); err != nil {
		return fmt.Errorf("invalid Sub2API response at %s", path)
	}
	if envelope.Code == nil || *envelope.Code != 0 {
		return fmt.Errorf("unsuccessful Sub2API response at %s", path)
	}
	if out != nil && (len(envelope.Data) == 0 || string(envelope.Data) == "null" || json.Unmarshal(envelope.Data, out) != nil) {
		return fmt.Errorf("invalid Sub2API data at %s", path)
	}
	return nil
}

func pages[T any](ctx context.Context, c *Client, path string, q url.Values) ([]T, error) {
	if q == nil {
		q = url.Values{}
	}
	q.Set("page_size", "100")
	var result []T
	for page := 1; page <= 10000; page++ {
		q.Set("page", strconv.Itoa(page))
		var p struct {
			Items *[]T `json:"items"`
			Total *int `json:"total"`
		}
		if err := c.call(ctx, http.MethodGet, path, q, nil, &p); err != nil {
			return nil, err
		}
		if p.Items == nil || p.Total == nil || *p.Total < 0 {
			return nil, errors.New("invalid pagination")
		}
		result = append(result, (*p.Items)...)
		if len(result) >= *p.Total {
			return result, nil
		}
		if len(*p.Items) == 0 {
			return nil, errors.New("incomplete account or usage listing")
		}
	}
	return nil, errors.New("Sub2API pagination limit exceeded")
}
func ident(id int64) string                                       { return strconv.FormatInt(id, 10) }
func (c *Client) Accounts(ctx context.Context) ([]Account, error) { return c.accounts(ctx, 0) }
func (c *Client) accounts(ctx context.Context, groupID int64) ([]Account, error) {
	q := url.Values{"lite": {"true"}, "sort_by": {"id"}, "sort_order": {"asc"}}
	if groupID > 0 {
		q.Set("group", ident(groupID))
	}
	rows, err := pages[Account](ctx, c, "/accounts", q)
	if err != nil {
		return nil, err
	}
	seen := map[int64]bool{}
	for _, a := range rows {
		if a.ID <= 0 || seen[a.ID] {
			return nil, errors.New("inconsistent account inventory")
		}
		seen[a.ID] = true
	}
	return rows, nil
}
func (c *Client) Account(ctx context.Context, id int64) (a Account, err error) {
	err = c.call(ctx, "GET", "/accounts/"+ident(id), nil, nil, &a)
	if err == nil && (a.ID != id || a.Platform == "") {
		err = errors.New("invalid account detail")
	}
	return
}
func (c *Client) Models(ctx context.Context, id int64) ([]string, error) {
	var rows []struct {
		ID string `json:"id"`
	}
	if err := c.call(ctx, "GET", "/accounts/"+ident(id)+"/models", nil, nil, &rows); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		if r.ID != "" {
			ids = append(ids, r.ID)
		}
	}
	sort.Strings(ids)
	return ids, nil
}
func (c *Client) Group(ctx context.Context, id int64) (g Group, err error) {
	err = c.call(ctx, "GET", "/groups/"+ident(id), nil, nil, &g)
	if err == nil && (g.ID != id || g.Platform == "") {
		err = errors.New("invalid group detail")
	}
	return
}
func (c *Client) Keys(ctx context.Context, groupID int64) ([]Key, error) {
	return pages[Key](ctx, c, "/groups/"+ident(groupID)+"/api-keys", nil)
}

// VerifyAttribution uses the unique request ID to find the record across accounts.
// Filtering by expected account here could turn incorrect routing into an apparently pending result.
func (c *Client) VerifyAttribution(ctx context.Context, requestID string, accountID, groupID, keyID int64) (Usage, error) {
	if requestID == "" || accountID <= 0 || groupID <= 0 || keyID <= 0 {
		return Usage{}, ErrAttribution
	}
	rows, err := pages[Usage](ctx, c, "/usage", url.Values{"request_id": {requestID}})
	if err != nil {
		return Usage{}, err
	}
	if len(rows) == 0 {
		return Usage{}, ErrUsagePending
	}
	if len(rows) != 1 {
		return Usage{}, ErrAttribution
	}
	u := rows[0]
	if u.RequestID != requestID || u.AccountID != accountID || u.GroupID != groupID || u.APIKeyID != keyID {
		return Usage{}, ErrAttribution
	}
	return u, nil
}
