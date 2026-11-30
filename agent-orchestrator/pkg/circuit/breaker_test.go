package circuit

import (
	"testing"
	"time"
)

func TestThreeFailuresOpenAndHalfOpenProbe(t *testing.T) {
	now := time.Now()
	var transitions []string
	breaker := New(60*time.Second, func(_, from, to string) {
		transitions = append(transitions, from+"->"+to)
	})
	breaker.now = func() time.Time { return now }
	worker := "http://worker"
	if !breaker.Allow(worker) {
		t.Fatal("closed circuit rejected a probe")
	}
	breaker.Record(worker, true, false)
	breaker.Record(worker, true, false)
	if !breaker.Allow(worker) {
		t.Fatal("circuit opened before the third failure")
	}
	breaker.Record(worker, false, true)
	if breaker.Allow(worker) {
		t.Fatal("open circuit accepted work")
	}
	now = now.Add(60 * time.Second)
	if !breaker.Allow(worker) {
		t.Fatal("half-open probe was refused")
	}
	if breaker.Allow(worker) {
		t.Fatal("half-open allowed a second probe")
	}
	breaker.Record(worker, true, false)
	if breaker.Allow(worker) {
		t.Fatal("failed probe left the circuit closed")
	}
	now = now.Add(60 * time.Second)
	if !breaker.Allow(worker) {
		t.Fatal("second cooldown did not half-open")
	}
	breaker.Record(worker, false, false)
	if !breaker.Allow(worker) {
		t.Fatal("successful probe did not close the circuit")
	}
	if len(transitions) < 4 {
		t.Fatalf("transitions = %v", transitions)
	}
}

func TestFailureRateOpensAfterTenSamples(t *testing.T) {
	breaker := New(time.Second, nil)
	worker := "http://flaky"
	for i := 0; i < 6; i++ {
		breaker.Record(worker, true, false)
		breaker.Record(worker, false, false)
	}
	// The first three failures already open the circuit. Reset by closing through the public path.
	breaker.mu.Lock()
	breaker.workers[worker].state = Closed
	breaker.workers[worker].consecutive = 0
	breaker.workers[worker].recent = []bool{true, true, true, true, true, false, false, false, false, false}
	breaker.mu.Unlock()
	breaker.Record(worker, false, false)
	report := breaker.Report()
	if len(report) != 1 || report[0].State == "CIRCUIT OPEN" {
		t.Fatalf("report = %+v", report)
	}
	breaker.mu.Lock()
	breaker.workers[worker].state = Closed
	breaker.workers[worker].consecutive = 0
	breaker.workers[worker].recent = []bool{true, true, true, true, true, false, false, false, false}
	breaker.mu.Unlock()
	breaker.Record(worker, true, false)
	found := false
	for _, item := range breaker.Report() {
		if item.State == "CIRCUIT OPEN" {
			found = true
		}
	}
	if !found {
		t.Fatal("40 percent of the last 10 outcomes did not open the circuit")
	}
}
