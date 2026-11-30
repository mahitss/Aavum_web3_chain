package scheduler

import (
	"sync/atomic"
	"testing"
	"time"
)

func TestCronTickFiresOnceWhenDue(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 30, 0, time.UTC)
	var calls atomic.Int32
	runner := New(func(Schedule, string) (int64, error) {
		calls.Add(1)
		return 150_000, nil
	}, nil)
	runner.now = func() time.Time { return now }
	if _, err := runner.Create(sample("hourly")); err != nil {
		t.Fatal(err)
	}
	runner.Tick()
	if calls.Load() != 0 {
		t.Fatalf("fired before the hour")
	}
	now = time.Date(2026, 11, 30, 13, 0, 1, 0, time.UTC)
	runner.Tick()
	if calls.Load() != 1 {
		t.Fatalf("calls = %d", calls.Load())
	}
	runner.Tick()
	if calls.Load() != 1 {
		t.Fatalf("same tick fired twice: %d", calls.Load())
	}
}

func TestOverlapPreventsASecondRun(t *testing.T) {
	now := time.Date(2026, 11, 30, 13, 0, 1, 0, time.UTC)
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	runner := New(func(Schedule, string) (int64, error) {
		if calls.Add(1) == 1 {
			close(started)
			<-release
		}
		return 100_000, nil
	}, nil)
	runner.now = func() time.Time { return now }
	item, err := runner.Create(sample("hourly"))
	if err != nil {
		t.Fatal(err)
	}
	runner.mu.Lock()
	runner.items[item.ScheduleID].NextRunAt = now.Add(-time.Minute)
	runner.mu.Unlock()
	done := make(chan struct{})
	go func() {
		runner.Tick()
		close(done)
	}()
	<-started
	if err := runner.Trigger(item.ScheduleID); err == nil || !contains(err.Error(), "already running") {
		t.Fatalf("overlap err = %v", err)
	}
	close(release)
	<-done
	if calls.Load() != 1 {
		t.Fatalf("calls = %d", calls.Load())
	}
}

func TestRestartReusesTheTickKey(t *testing.T) {
	now := time.Date(2026, 11, 30, 13, 0, 5, 0, time.UTC)
	var calls atomic.Int32
	first := New(func(Schedule, string) (int64, error) {
		calls.Add(1)
		return 100_000, nil
	}, nil)
	first.now = func() time.Time { return now }
	item, err := first.Create(sample("hourly"))
	if err != nil {
		t.Fatal(err)
	}
	first.mu.Lock()
	first.items[item.ScheduleID].NextRunAt = now.Add(-time.Minute)
	first.mu.Unlock()
	first.Tick()
	saved := first.List()[0]
	second := New(func(Schedule, string) (int64, error) {
		calls.Add(1)
		return 100_000, nil
	}, nil)
	second.now = func() time.Time { return now }
	saved.NextRunAt = now.Add(-time.Minute)
	second.Restore(saved)
	second.Tick()
	if calls.Load() != 1 {
		t.Fatalf("calls = %d", calls.Load())
	}
}

func TestBudgetExhaustionHaltsTheSchedule(t *testing.T) {
	now := time.Date(2026, 11, 30, 13, 0, 1, 0, time.UTC)
	var calls atomic.Int32
	var skipped atomic.Int32
	runner := New(func(Schedule, string) (int64, error) {
		calls.Add(1)
		return 100_000, nil
	}, func(_ Schedule, _ string, exhausted bool) {
		if exhausted {
			skipped.Add(1)
		}
	})
	runner.now = func() time.Time { return now }
	item := sample("hourly")
	item.MaxRunBudgetTusd8 = "0.100000"
	item.MaxPeriodBudgetTusd8 = "0.100000"
	created, err := runner.Create(item)
	if err != nil {
		t.Fatal(err)
	}
	runner.mu.Lock()
	runner.items[created.ScheduleID].NextRunAt = now.Add(-time.Minute)
	runner.mu.Unlock()
	runner.Tick()
	runner.mu.Lock()
	runner.items[created.ScheduleID].NextRunAt = now
	runner.items[created.ScheduleID].LastKey = ""
	runner.mu.Unlock()
	now = now.Add(time.Minute)
	runner.Tick()
	if calls.Load() != 1 || skipped.Load() != 1 {
		t.Fatalf("calls=%d skipped=%d", calls.Load(), skipped.Load())
	}
	listed := runner.List()
	if len(listed) != 1 || listed[0].Status != "BUDGET_EXHAUSTED" {
		t.Fatalf("status = %+v", listed)
	}
}

func sample(name string) Schedule {
	return Schedule{
		ScheduleID: "sched_" + name, Name: name, CronExpr: "0 * * * *", TargetType: "job",
		PayloadJSON: `{"service":"chain_audit","scheme":"exact"}`, MaxRunBudgetTusd8: "0.500000",
		MaxPeriodBudgetTusd8: "2.000000", CostCenter: "security",
	}
}

func contains(value, part string) bool {
	return len(part) == 0 || (len(value) >= len(part) && indexOf(value, part) >= 0)
}

func indexOf(value, part string) int {
	for i := 0; i+len(part) <= len(value); i++ {
		if value[i:i+len(part)] == part {
			return i
		}
	}
	return -1
}
