package circuit

import (
	"fmt"
	"sync"
	"time"
)

const (
	Closed   = "CLOSED"
	Open     = "OPEN"
	HalfOpen = "HALF_OPEN"
)

// Health is the live view of one worker.
type Health struct {
	Worker            string  `json:"worker"`
	State             string  `json:"state"`
	FailureRate       float64 `json:"failureRate"`
	QueueDepth        int     `json:"queueDepth"`
	CapacityPct       int     `json:"capacityPct"`
	CooldownRemaining string  `json:"cooldownRemaining"`
}

// Breaker trips a worker after consecutive failures or a high recent failure rate.
type Breaker struct {
	mu       sync.Mutex
	cooldown time.Duration
	now      func() time.Time
	onChange func(worker, from, to string)
	workers  map[string]*wire
}

type wire struct {
	state       string
	consecutive int
	recent      []bool
	openedAt    time.Time
	probeSent   bool
	queue       int
	capacity    int
}

func New(cooldown time.Duration, onChange func(worker, from, to string)) *Breaker {
	if cooldown <= 0 {
		cooldown = 60 * time.Second
	}
	return &Breaker{
		cooldown: cooldown,
		now:      time.Now,
		onChange: onChange,
		workers:  map[string]*wire{},
	}
}

// Allow reports whether a worker may receive a new probe or task.
func (b *Breaker) Allow(worker string) bool {
	if b == nil || worker == "" {
		return true
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	item := b.ensure(worker)
	b.advance(worker, item)
	switch item.state {
	case Open:
		return false
	case HalfOpen:
		if item.probeSent {
			return false
		}
		item.probeSent = true
		return true
	default:
		return true
	}
}

// Record stores the outcome of a probe, timeout, 5xx, or evaluator rejection.
func (b *Breaker) Record(worker string, failed, slash bool) {
	if b == nil || worker == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	item := b.ensure(worker)
	b.advance(worker, item)
	bad := failed || slash
	item.recent = append(item.recent, bad)
	if len(item.recent) > 10 {
		item.recent = item.recent[len(item.recent)-10:]
	}
	if bad {
		item.consecutive++
	} else {
		item.consecutive = 0
	}
	if item.state == HalfOpen {
		if bad {
			b.transition(worker, item, Open)
		} else {
			item.recent = nil
			item.consecutive = 0
			b.transition(worker, item, Closed)
		}
		item.probeSent = false
		return
	}
	if item.state == Closed && (item.consecutive >= 3 || failureRate(item.recent) > 0.40 && len(item.recent) >= 10) {
		b.transition(worker, item, Open)
	}
}

// NoteLoad stores the latest backpressure headers.
func (b *Breaker) NoteLoad(worker string, queue, capacity int) {
	if b == nil || worker == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	item := b.ensure(worker)
	item.queue = queue
	item.capacity = capacity
}

// Report lists every worker the breaker has seen.
func (b *Breaker) Report() []Health {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]Health, 0, len(b.workers))
	for worker, item := range b.workers {
		b.advance(worker, item)
		left := "0s"
		if item.state == Open {
			remain := b.cooldown - b.now().Sub(item.openedAt)
			if remain < 0 {
				remain = 0
			}
			left = remain.Truncate(time.Second).String()
		}
		out = append(out, Health{
			Worker: worker, State: display(item.state), FailureRate: failureRate(item.recent),
			QueueDepth: item.queue, CapacityPct: item.capacity, CooldownRemaining: left,
		})
	}
	return out
}

// MetricLines renders circuit gauges for Prometheus.
func (b *Breaker) MetricLines() string {
	if b == nil {
		return ""
	}
	lines := "# HELP nexus402_worker_circuit_open Worker circuit is open.\n# TYPE nexus402_worker_circuit_open gauge\n"
	for _, item := range b.Report() {
		value := 0
		if item.State == "CIRCUIT OPEN" {
			value = 1
		}
		lines += fmt.Sprintf("nexus402_worker_circuit_open{worker=%q} %d\n", item.Worker, value)
	}
	return lines
}

func (b *Breaker) ensure(worker string) *wire {
	item := b.workers[worker]
	if item == nil {
		item = &wire{state: Closed}
		b.workers[worker] = item
	}
	return item
}

func (b *Breaker) advance(worker string, item *wire) {
	if item.state == Open && b.now().Sub(item.openedAt) >= b.cooldown {
		item.probeSent = false
		b.transition(worker, item, HalfOpen)
	}
}

func (b *Breaker) transition(worker string, item *wire, to string) {
	from := item.state
	if from == to {
		return
	}
	item.state = to
	if to == Open {
		item.openedAt = b.now()
		item.probeSent = false
	}
	if b.onChange != nil {
		b.onChange(worker, from, to)
	}
}

func failureRate(recent []bool) float64 {
	if len(recent) == 0 {
		return 0
	}
	bad := 0
	for _, failed := range recent {
		if failed {
			bad++
		}
	}
	return float64(bad) / float64(len(recent))
}

func display(state string) string {
	switch state {
	case Open:
		return "CIRCUIT OPEN"
	case HalfOpen:
		return "HALF-OPEN"
	default:
		return "CLOSED (HEALTHY)"
	}
}
