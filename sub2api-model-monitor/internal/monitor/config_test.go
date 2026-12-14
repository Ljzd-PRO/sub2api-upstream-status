package monitor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Ljzd-PRO/sub2api-model-monitor/internal/store"
	"github.com/Ljzd-PRO/sub2api-model-monitor/internal/sub2api"
)

func TestModelIntervalOverride(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "config.yaml")
	defaultConfig := `instanceId: test
sub2api:
  baseUrl: https://sub2api.example
  probeGroupId: 27
  probeApiKeyId: 114
jobs:
  - name: test
    accounts:
      ids: [5]
    models:
      - requestedModel: sol
      - requestedModel: astra
    schedule:
      interval: 1h
      jitter: 30m
`
	write := func(data string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	db, err := store.Open(filepath.Join(t.TempDir(), "monitor.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	accounts := []sub2api.Account{{ID: 5, Platform: "openai"}}
	resolveAndSync := func() []Target {
		t.Helper()
		cfg, err := LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		targets, err := cfg.Resolve(accounts, now)
		if err != nil || len(targets) != 2 {
			t.Fatalf("expected two targets: %v, %v", targets, err)
		}
		if err := (&Worker{Store: db}).sync(ctx, targets); err != nil {
			t.Fatal(err)
		}
		return targets
	}
	write(defaultConfig)
	before := resolveAndSync()
	persisted, err := db.ActiveTargets(ctx)
	if err != nil || len(persisted) != 2 {
		t.Fatalf("expected two saved targets: %v, %v", persisted, err)
	}
	withInterval := strings.Replace(defaultConfig, "- requestedModel: astra\n", "- requestedModel: astra\n        interval: 2h\n", 1)
	write(withInterval)
	after := resolveAndSync()
	saved, err := db.ActiveTargets(ctx)
	if err != nil || len(saved) != 2 {
		t.Fatalf("expected two saved targets after upgrade: %v, %v", saved, err)
	}
	for index, want := range []time.Duration{2 * time.Hour, time.Hour} {
		target := after[index]
		if target.Key != before[index].Key || !saved[index].NextAt.Equal(persisted[index].NextAt) {
			t.Fatalf("%s lost target identity or next occurrence", target.RequestedModel)
		}
		_, nextAt, nextBase, _ := advance(saved[index], target.Schedule, saved[index].NextAt)
		if got := nextBase.Sub(saved[index].NextBase); got != want {
			t.Fatalf("%s interval = %v, want %v", target.RequestedModel, got, want)
		}
		if jitter := nextAt.Sub(nextBase); jitter < 0 || jitter > 30*time.Minute {
			t.Fatalf("%s jitter = %v, outside [0, 30m]", target.RequestedModel, jitter)
		}
	}
	for _, interval := range []string{"0s", "-2h", "30m"} {
		write(strings.Replace(withInterval, "interval: 2h", "interval: "+interval, 1))
		if _, err := LoadConfig(path); err == nil || !strings.Contains(err.Error(), "model astra interval") {
			t.Fatalf("invalid model interval %s: %v", interval, err)
		}
	}
}

func TestResolveCopiesRequestedEffortToTarget(t *testing.T) {
	stream := true
	config := Config{
		InstanceID: "test",
		Jobs: []Job{{Models: []Model{
			{RequestedModel: "configured", Effort: "high", Stream: &stream},
			{RequestedModel: "default", Stream: &stream},
		}}},
	}
	targets, err := config.Resolve([]sub2api.Account{{ID: 17, Platform: "openai"}}, time.Now())
	if err != nil || len(targets) != 2 {
		t.Fatalf("resolved targets: %+v, %v", targets, err)
	}
	if targets[0].RequestedEffort != "high" || targets[1].RequestedEffort != "" {
		t.Fatalf("requested effort did not follow model configuration: %+v", targets)
	}
}

func TestAdvanceIntervalCatchup(t *testing.T) {
	base := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	schedule := Schedule{Interval: time.Hour}
	due, nextAt, nextBase, missed := advance(store.Target{NextBase: base, NextAt: base}, schedule, base.Add(20*time.Hour+5*time.Minute))
	if want := base.Add(20 * time.Hour); !due.Equal(want) {
		t.Fatalf("due %v want %v", due, want)
	}
	if want := base.Add(21 * time.Hour); !nextAt.Equal(want) || !nextBase.Equal(want) || missed != 20 {
		t.Fatalf("next %v/%v missed %d", nextAt, nextBase, missed)
	}
}

func TestCronWindowUsesConfiguredTimezone(t *testing.T) {
	schedule := Schedule{Cron: "0 3 * * *", Jitter: 20 * time.Minute}
	if err := schedule.parse("Asia/Shanghai"); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	base := schedule.next(now)
	if want := now.Add(19 * time.Hour); !base.Equal(want) {
		t.Fatalf("base %v want %v", base, want)
	}
	for range 40 {
		start := schedule.jitter(base)
		if start.Before(base) || start.After(base.Add(20*time.Minute)) {
			t.Fatalf("jitter outside window: %v", start)
		}
	}
}
