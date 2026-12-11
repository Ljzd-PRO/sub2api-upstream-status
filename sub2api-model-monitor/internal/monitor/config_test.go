package monitor

import (
	"testing"
	"time"

	"github.com/Ljzd-PRO/sub2api-model-monitor/internal/store"
	"github.com/Ljzd-PRO/sub2api-model-monitor/internal/sub2api"
)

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
