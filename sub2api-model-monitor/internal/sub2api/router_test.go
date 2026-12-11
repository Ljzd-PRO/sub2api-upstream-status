package sub2api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

type memoryJournal struct{ op *Operation }

func (j *memoryJournal) Load(context.Context) (*Operation, error) { return j.op, nil }
func (j *memoryJournal) Save(_ context.Context, op Operation) error {
	if j.op != nil {
		return errors.New("already pending")
	}
	j.op = &op
	return nil
}
func (j *memoryJournal) Clear(context.Context) error { j.op = nil; return nil }

type adminFixture struct {
	group           Group
	keys            []Key
	account         Account
	writes          []string
	usages          []Usage
	loseAttachReply bool
}

func (f *adminFixture) serve(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("x-api-key") != "test-admin" {
		http.Error(w, "forbidden", 403)
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/api/v1/admin")
	var result any
	page := func(items any) any { return map[string]any{"items": items, "total": reflect.ValueOf(items).Len()} }
	switch {
	case path == "/groups/87" && r.Method == "GET":
		result = f.group
	case path == "/groups/87/api-keys" && r.Method == "GET":
		rows := make([]any, 0, len(f.keys))
		for _, key := range f.keys {
			rows = append(rows, map[string]any{"id": key.ID, "status": key.Status, "group_id": key.GroupID, "key": "probe-secret"})
		}
		result = page(rows)
	case path == "/accounts/17" && r.Method == "GET":
		result = f.account
	case path == "/accounts" && r.Method == "GET":
		matches := []Account{}
		if r.URL.Query().Get("group") == "87" && slices.Contains(f.account.GroupIDs, int64(87)) {
			matches = append(matches, f.account)
		}
		result = page(matches)
	case path == "/groups/87" && r.Method == "PUT":
		var fields map[string]any
		_ = json.NewDecoder(r.Body).Decode(&fields)
		platform, ok := fields["platform"].(string)
		if !ok || len(fields) != 1 {
			http.Error(w, "wrong fields", 400)
			return
		}
		f.group.Platform = platform
		f.writes = append(f.writes, path)
		result = f.group
	case path == "/accounts/17" && r.Method == "PUT":
		var fields map[string][]int64
		_ = json.NewDecoder(r.Body).Decode(&fields)
		groups, ok := fields["group_ids"]
		if !ok || len(fields) != 1 {
			http.Error(w, "wrong fields", 400)
			return
		}
		f.account.GroupIDs = groups
		f.writes = append(f.writes, path)
		if f.loseAttachReply {
			f.loseAttachReply = false
			http.Error(w, "injected dropped reply", 502)
			return
		}
		result = f.account
	case path == "/usage" && r.Method == "GET" && r.URL.Query().Get("request_id") == "unique-id":
		result = page(f.usages)
	default:
		http.NotFound(w, r)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": result})
}
func fixture(t *testing.T) (*adminFixture, *Router, *memoryJournal) {
	t.Helper()
	f := &adminFixture{group: Group{ID: 87, Name: "diagnostic", Status: "active", Platform: "anthropic", IsExclusive: true}, keys: []Key{{ID: 99, GroupID: 87, Status: "active"}}, account: Account{ID: 17, Name: "example", Platform: "openai", Type: "oauth", Status: "active", Schedulable: true, GroupIDs: []int64{4, 9}}, usages: []Usage{}}
	server := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(server.Close)
	client, err := New(server.URL, "test-admin", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	j := &memoryJournal{}
	return f, &Router{Client: client, GroupID: 87, KeyID: 99, ProbeKey: "probe-secret", Journal: j}, j
}

func TestCrossPlatformRouteAndRecovery(t *testing.T) {
	f, r, j := fixture(t)
	ctx := context.Background()
	if err := r.Prepare(ctx, 17); err != nil {
		t.Fatal(err)
	}
	if got := f.account.GroupIDs; !slices.Equal(got, []int64{4, 9, 87}) {
		t.Fatal(got)
	}
	if err := r.Verify(ctx, 17); err != nil {
		t.Fatal(err)
	}
	if err := r.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if j.op != nil || f.group.Platform != "anthropic" || !sameGroups(f.account.GroupIDs, []int64{4, 9}) {
		t.Fatal("did not restore initial state")
	}
	if len(f.writes) != 4 {
		t.Fatal(f.writes)
	}
	if err := r.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if len(f.writes) != 4 {
		t.Fatal("second recovery made writes")
	}
}
func TestLostAttachResponseRecoverFromJournal(t *testing.T) {
	f, r, j := fixture(t)
	ctx := context.Background()
	f.loseAttachReply = true
	if err := r.Prepare(ctx, 17); err == nil || j.op == nil {
		t.Fatal("expected interrupted attach")
	}
	restarted := &Router{Client: r.Client, GroupID: 87, KeyID: 99, ProbeKey: "probe-secret", Journal: j}
	if err := restarted.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if j.op != nil || len(f.account.GroupIDs) != 2 {
		t.Fatal("recovery failed")
	}
}
func TestRecoveryPreservesConflictingExternalEdit(t *testing.T) {
	f, r, j := fixture(t)
	ctx := context.Background()
	if err := r.Prepare(ctx, 17); err != nil {
		t.Fatal(err)
	}
	f.account.GroupIDs = append(f.account.GroupIDs, 11)
	if err := r.Verify(ctx, 17); !errors.Is(err, ErrRoutingConflict) {
		t.Fatalf("expected pre-generation check to halt on external change, got %v", err)
	}
	if err := r.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if j.op != nil || !sameGroups(f.account.GroupIDs, []int64{4, 9, 11}) {
		t.Fatal("external edit lost during cleanup")
	}
}
func TestUnownedMemberExtraKeyOrFallbackRefused(t *testing.T) {
	for _, mutate := range []func(*adminFixture){
		func(f *adminFixture) { f.account.GroupIDs = append(f.account.GroupIDs, 87) },
		func(f *adminFixture) { f.keys = append(f.keys, Key{ID: 2, GroupID: 87, Status: "active"}) },
		func(f *adminFixture) { id := int64(2); f.group.FallbackGroupIDOnInvalidRequest = &id },
	} {
		f, r, j := fixture(t)
		mutate(f)
		if err := r.Prepare(context.Background(), 17); !errors.Is(err, ErrRoutingConflict) {
			t.Fatal(err)
		}
		if len(f.writes) > 0 || j.op != nil {
			t.Fatal("modified conflicting group")
		}
	}
}
func TestAttributionNeedsUniqueExactRequest(t *testing.T) {
	f, r, _ := fixture(t)
	ctx := context.Background()
	record := Usage{ID: 1, RequestID: "unique-id", AccountID: 17, GroupID: 87, APIKeyID: 99}
	check := func(want error) {
		t.Helper()
		_, err := r.Client.VerifyAttribution(ctx, "unique-id", 17, 87, 99)
		if !errors.Is(err, want) {
			t.Fatalf("got %v, want %v", err, want)
		}
	}
	check(ErrUsagePending)
	f.usages = []Usage{record}
	check(nil)
	f.usages[0].AccountID = 55
	check(ErrAttribution)
	f.usages = []Usage{record, record}
	check(ErrAttribution)
	f.usages = []Usage{record}
	f.usages[0].RequestID = "unrelated"
	check(ErrAttribution)
}
func TestAccountExpiryShapes(t *testing.T) {
	for _, wire := range []string{`{"id":1,"expires_at":1735689600}`, `{"id":1,"expires_at":"2025-01-01T00:00:00Z"}`} {
		var a Account
		if err := json.Unmarshal([]byte(wire), &a); err != nil {
			t.Fatal(err)
		}
		if a.ID != 1 || a.ExpiresAt == nil || !a.ExpiresAt.Equal(time.Unix(1735689600, 0)) {
			t.Fatal(a)
		}
	}
}

func TestReadOnlyPreflightAndMismatchedKey(t *testing.T) {
	f, r, _ := fixture(t)
	r.Journal = nil
	if err := r.Preflight(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.ProbeKey = "different"
	if err := r.Preflight(context.Background()); !errors.Is(err, ErrRoutingConflict) {
		t.Fatal(err)
	}
	if len(f.writes) > 0 {
		t.Fatal("read-only preflight wrote to group")
	}
}
func TestPlatformSpecificSettingsPreserved(t *testing.T) {
	f, r, _ := fixture(t)
	f.group.Platform = "openai"
	f.account.Platform = "anthropic"
	f.group.AllowLive = true
	if err := r.Prepare(context.Background(), 17); !errors.Is(err, ErrRoutingConflict) {
		t.Fatal(err)
	}
	if len(f.writes) > 0 {
		t.Fatal("changed customized group")
	}
}
