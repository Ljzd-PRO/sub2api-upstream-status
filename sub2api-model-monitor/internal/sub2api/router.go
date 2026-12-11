package sub2api

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"
)

// Operation is persisted before the first external write. Recovery can distinguish
// the target and original configurations even after a lost HTTP response.
type Operation struct {
	GroupID          int64   `json:"group_id"`
	KeyID            int64   `json:"key_id"`
	AccountID        int64   `json:"account_id"`
	OriginalPlatform string  `json:"original_platform"`
	TargetPlatform   string  `json:"target_platform"`
	OriginalGroups   []int64 `json:"original_groups"`
}
type Journal interface {
	Load(context.Context) (*Operation, error)
	Save(context.Context, Operation) error
	Clear(context.Context) error
}
type Router struct {
	ProbeKey string
	Client   *Client
	GroupID  int64
	KeyID    int64
	Journal  Journal
	mu       sync.Mutex
}

func groupSet(ids []int64) ([]int64, error) {
	result := append([]int64{}, ids...)
	slices.Sort(result)
	for i, id := range result {
		if id <= 0 || (i > 0 && result[i-1] == id) {
			return nil, ErrRoutingConflict
		}
	}
	return result, nil
}
func sameGroups(a, b []int64) bool {
	x, e := groupSet(a)
	if e != nil {
		return false
	}
	y, e := groupSet(b)
	return e == nil && slices.Equal(x, y)
}
func (r *Router) valid() error {
	if r.Client == nil || r.Journal == nil || r.GroupID <= 0 || r.KeyID <= 0 {
		return errors.New("incomplete router configuration")
	}
	return nil
}
func (r *Router) group(ctx context.Context) (Group, error) {
	g, err := r.Client.Group(ctx, r.GroupID)
	if err != nil {
		return g, err
	}
	if g.Status != "active" || g.Platform == "composite" || g.ModelRoutingEnabled || g.FallbackGroupID != nil || g.FallbackGroupIDOnInvalidRequest != nil {
		return g, fmt.Errorf("%w: group status, platform or routing changed", ErrRoutingConflict)
	}
	keys, err := r.Client.Keys(ctx, r.GroupID)
	if err != nil {
		return g, err
	}
	if len(keys) != 1 || keys[0].ID != r.KeyID || keys[0].GroupID != r.GroupID || keys[0].Status != "active" || !keys[0].matches(r.ProbeKey) {
		return g, fmt.Errorf("%w: expected one active diagnostic key", ErrRoutingConflict)
	}
	return g, nil
}
func (r *Router) expectMembers(ctx context.Context, id int64) error {
	members, err := r.Client.accounts(ctx, r.GroupID)
	if err != nil {
		return err
	}
	if id == 0 && len(members) == 0 {
		return nil
	}
	if id > 0 && len(members) == 1 && members[0].ID == id {
		return nil
	}
	return fmt.Errorf("%w: unexpected diagnostic group membership", ErrRoutingConflict)
}
func (r *Router) changePlatform(ctx context.Context, current, target string) error {
	g, err := r.group(ctx)
	if err != nil {
		return err
	}
	if g.Platform != current {
		return ErrRoutingConflict
	}
	if err = r.expectMembers(ctx, 0); err != nil {
		return err
	}
	if current != target {
		if !g.platformPolicy.safeFor(target) {
			return fmt.Errorf("%w: group has platform-specific settings", ErrRoutingConflict)
		}
		err = r.Client.call(ctx, "PUT", "/groups/"+ident(r.GroupID), nil, map[string]string{"platform": target}, nil)
		if err != nil {
			return err
		}
		g, err = r.group(ctx)
		if err != nil {
			return err
		}
		if g.Platform != target {
			return fmt.Errorf("%w: group platform did not change", ErrRoutingConflict)
		}
	}
	return nil
}
func (r *Router) changeMembership(ctx context.Context, op Operation, attach bool) error {
	before := op.OriginalGroups
	after := append(append([]int64{}, before...), r.GroupID)
	a, err := r.Client.Account(ctx, op.AccountID)
	if err != nil {
		return err
	}
	if !attach {
		current, err := groupSet(a.GroupIDs)
		if err != nil || !slices.Contains(current, r.GroupID) {
			return ErrRoutingConflict
		}
		before = current
		after = slices.DeleteFunc(slices.Clone(current), func(id int64) bool { return id == r.GroupID })
	}
	if a.Platform != op.TargetPlatform || !sameGroups(a.GroupIDs, before) {
		return fmt.Errorf("%w: account memberships changed", ErrRoutingConflict)
	}
	// Sub2API replaces the complete writable group set. Read immediately before
	// the write, send only group_ids, and verify the full resulting set. External
	// group editors must serialize this short window (the API has no CAS).
	err = r.Client.call(ctx, "PUT", "/accounts/"+ident(op.AccountID), nil, map[string]any{"group_ids": append([]int64{}, after...)}, nil)
	if err != nil {
		return err
	}
	a, err = r.Client.Account(ctx, op.AccountID)
	if err != nil {
		return err
	}
	if !sameGroups(a.GroupIDs, after) {
		return fmt.Errorf("%w: membership write was not verified", ErrRoutingConflict)
	}
	return nil
}

// Preflight is read-only. Unowned members require operator review.
func (r *Router) Preflight(ctx context.Context) error {
	if r.Client == nil || r.GroupID <= 0 || r.KeyID <= 0 || r.ProbeKey == "" {
		return errors.New("incomplete diagnostic route identity")
	}
	if _, err := r.group(ctx); err != nil {
		return err
	}
	return r.expectMembers(ctx, 0)
}
func (r *Router) Prepare(ctx context.Context, accountID int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.valid(); err != nil {
		return err
	}
	pending, err := r.Journal.Load(ctx)
	if err != nil {
		return err
	}
	if pending != nil {
		return fmt.Errorf("%w: outstanding journal", ErrRoutingConflict)
	}
	g, err := r.group(ctx)
	if err != nil {
		return err
	}
	if err = r.expectMembers(ctx, 0); err != nil {
		return err
	}
	a, err := r.Client.Account(ctx, accountID)
	if err != nil {
		return err
	}
	if !a.Available(time.Now()) || a.Platform == "composite" {
		return errors.New("target account unavailable")
	}
	if g.Platform != a.Platform && !g.platformPolicy.safeFor(a.Platform) {
		return fmt.Errorf("%w: group has incompatible platform settings", ErrRoutingConflict)
	}
	original, err := groupSet(a.GroupIDs)
	if err != nil || slices.Contains(original, r.GroupID) {
		return ErrRoutingConflict
	}
	op := Operation{GroupID: r.GroupID, KeyID: r.KeyID, AccountID: a.ID, OriginalPlatform: g.Platform, TargetPlatform: a.Platform, OriginalGroups: original}
	if err = r.Journal.Save(ctx, op); err != nil {
		return err
	}
	if err = r.changePlatform(ctx, g.Platform, a.Platform); err != nil {
		return err
	}
	if err = r.changeMembership(ctx, op, true); err != nil {
		return err
	}
	return r.verify(ctx, op)
}

func (a Account) Available(now time.Time) bool {
	if a.ID <= 0 || !a.Schedulable || a.Status != "active" || (a.ExpiresAt != nil && !now.Before(*a.ExpiresAt)) {
		return false
	}
	for _, until := range []*time.Time{a.RateLimitResetAt, a.OverloadUntil, a.TempUnschedulableUntil} {
		if until != nil && now.Before(*until) {
			return false
		}
	}
	return true
}
func (r *Router) verify(ctx context.Context, op Operation) error {
	g, err := r.group(ctx)
	if err != nil {
		return err
	}
	if g.Platform != op.TargetPlatform {
		return ErrRoutingConflict
	}
	if err = r.expectMembers(ctx, op.AccountID); err != nil {
		return err
	}
	a, err := r.Client.Account(ctx, op.AccountID)
	if err != nil {
		return err
	}
	expected := append(append([]int64{}, op.OriginalGroups...), r.GroupID)
	if !a.Available(time.Now()) || a.Platform != op.TargetPlatform || !sameGroups(a.GroupIDs, expected) {
		return ErrRoutingConflict
	}
	return nil
}
func (r *Router) Verify(ctx context.Context, accountID int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.valid(); err != nil {
		return err
	}
	op, err := r.Journal.Load(ctx)
	if err != nil {
		return err
	}
	if op == nil || op.AccountID != accountID || op.GroupID != r.GroupID || op.KeyID != r.KeyID {
		return ErrRoutingConflict
	}
	return r.verify(ctx, *op)
}

func (r *Router) Recover(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.valid(); err != nil {
		return err
	}
	op, err := r.Journal.Load(ctx)
	if err != nil {
		return err
	}
	if op == nil {
		return r.Preflight(ctx)
	}
	if op.AccountID <= 0 || op.GroupID != r.GroupID || op.KeyID != r.KeyID || op.OriginalPlatform == "" || op.TargetPlatform == "" || slices.Contains(op.OriginalGroups, r.GroupID) {
		return ErrRoutingConflict
	}
	g, err := r.group(ctx)
	if err != nil {
		return err
	}
	if g.Platform != op.OriginalPlatform && g.Platform != op.TargetPlatform {
		return ErrRoutingConflict
	}
	members, err := r.Client.accounts(ctx, r.GroupID)
	if err != nil {
		return err
	}
	a, err := r.Client.Account(ctx, op.AccountID)
	if err != nil {
		return err
	}
	switch {
	case len(members) == 1 && members[0].ID == op.AccountID:
		if g.Platform != op.TargetPlatform {
			return ErrRoutingConflict
		}
		if err = r.changeMembership(ctx, *op, false); err != nil {
			return err
		}
	case len(members) == 0 && !slices.Contains(a.GroupIDs, r.GroupID):
		// The attach write had not run, or the detach write already succeeded.
	default:
		return fmt.Errorf("%w: recovery found unexpected state", ErrRoutingConflict)
	}
	if err = r.changePlatform(ctx, g.Platform, op.OriginalPlatform); err != nil {
		return err
	}
	if err = r.expectMembers(ctx, 0); err != nil {
		return err
	}
	return r.Journal.Clear(ctx)
}
