package scheduler

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
	"time"
)

// Schedule is one recurring job or DAG under a rolling spend ceiling.
type Schedule struct {
	ScheduleID           string    `json:"scheduleId"`
	TenantID             string    `json:"tenantId,omitempty"`
	Name                 string    `json:"name"`
	CronExpr             string    `json:"cronExpr"`
	TargetType           string    `json:"targetType"`
	PayloadJSON          string    `json:"payloadJson"`
	MaxRunBudgetTusd8    string    `json:"maxRunBudgetTusd8"`
	MaxPeriodBudgetTusd8 string    `json:"maxPeriodBudgetTusd8"`
	CostCenter           string    `json:"costCenter"`
	Status               string    `json:"status"`
	LastRunAt            time.Time `json:"lastRunAt,omitempty"`
	NextRunAt            time.Time `json:"nextRunAt"`
	SpentPeriodTusd8     string    `json:"spentPeriodTusd8"`
	LastKey              string    `json:"lastKey,omitempty"`
	runUnits             int64
	periodUnits          int64
	periodStart          time.Time
}

// Runner fires due schedules without overlapping a schedule with itself.
type Runner struct {
	mu       sync.Mutex
	items    map[string]*Schedule
	inflight map[string]bool
	now      func() time.Time
	exec     func(schedule Schedule, key string) (int64, error)
	skip     func(schedule Schedule, reason string, exhausted bool)
	gate     func(schedule Schedule) (string, bool)
	persist  func(schedule Schedule)
}

func New(exec func(schedule Schedule, key string) (int64, error), skip func(schedule Schedule, reason string, exhausted bool)) *Runner {
	return &Runner{
		items:    map[string]*Schedule{},
		inflight: map[string]bool{},
		now:      func() time.Time { return time.Now().UTC() },
		exec:     exec,
		skip:     skip,
	}
}

func (r *Runner) SetPersist(fn func(schedule Schedule)) {
	r.persist = fn
}

func (r *Runner) SetGate(fn func(schedule Schedule) (string, bool)) {
	r.gate = fn
}

func (r *Runner) Restore(item Schedule) {
	if r == nil || item.ScheduleID == "" {
		return
	}
	run, _ := parseTusd8(item.MaxRunBudgetTusd8)
	period, _ := parseTusd8(item.SpentPeriodTusd8)
	item.runUnits = run
	item.periodUnits = period
	if item.periodStart.IsZero() {
		item.periodStart = item.LastRunAt
	}
	r.mu.Lock()
	r.items[item.ScheduleID] = &item
	r.mu.Unlock()
}

func (r *Runner) Create(item Schedule) (Schedule, error) {
	item.ScheduleID = strings.TrimSpace(item.ScheduleID)
	item.Name = strings.TrimSpace(item.Name)
	item.CronExpr = strings.TrimSpace(item.CronExpr)
	item.TargetType = strings.TrimSpace(item.TargetType)
	item.CostCenter = strings.TrimSpace(item.CostCenter)
	if item.ScheduleID == "" || item.Name == "" || item.CostCenter == "" {
		return Schedule{}, fmt.Errorf("schedule id, name, and cost center are required")
	}
	if item.TargetType != "job" && item.TargetType != "workflow_dag" {
		return Schedule{}, fmt.Errorf("target type must be job or workflow_dag")
	}
	run, err := parseTusd8(item.MaxRunBudgetTusd8)
	if err != nil || run <= 0 {
		return Schedule{}, fmt.Errorf("max run budget must be a positive tUSD8 amount")
	}
	period, err := parseTusd8(item.MaxPeriodBudgetTusd8)
	if err != nil || period < run {
		return Schedule{}, fmt.Errorf("max period budget must cover at least one run")
	}
	next, err := Next(item.CronExpr, r.now())
	if err != nil {
		return Schedule{}, err
	}
	item.runUnits = run
	item.periodUnits = 0
	item.periodStart = r.now()
	item.Status = "ACTIVE"
	item.NextRunAt = next
	item.SpentPeriodTusd8 = "0.000000"
	item.MaxRunBudgetTusd8 = formatTusd8(run)
	item.MaxPeriodBudgetTusd8 = formatTusd8(period)
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.items[item.ScheduleID]; ok {
		return Schedule{}, fmt.Errorf("schedule already exists")
	}
	stored := item
	r.items[item.ScheduleID] = &stored
	r.saveLocked(&stored)
	return stored, nil
}

func (r *Runner) List() []Schedule {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Schedule, 0, len(r.items))
	for _, item := range r.items {
		r.rollLocked(item, r.now())
		out = append(out, *item)
	}
	return out
}

func (r *Runner) Pause(id string) error {
	return r.setStatus(id, "PAUSED", false)
}

func (r *Runner) Resume(id string) error {
	r.mu.Lock()
	item := r.items[id]
	if item == nil {
		r.mu.Unlock()
		return fmt.Errorf("schedule not found")
	}
	r.rollLocked(item, r.now())
	if item.Status == "BUDGET_EXHAUSTED" && item.periodUnits+item.runUnits > periodLimit(item) {
		r.mu.Unlock()
		return fmt.Errorf("rolling budget is still exhausted")
	}
	r.mu.Unlock()
	return r.setStatus(id, "ACTIVE", true)
}

func (r *Runner) Trigger(id string) error {
	r.mu.Lock()
	item := r.items[id]
	if item == nil {
		r.mu.Unlock()
		return fmt.Errorf("schedule not found")
	}
	if item.Status == "BUDGET_EXHAUSTED" {
		r.mu.Unlock()
		return fmt.Errorf("schedule budget is exhausted")
	}
	tick := r.now().UTC().Truncate(time.Minute)
	r.mu.Unlock()
	return r.fire(id, tick, true)
}

// Tick starts every due schedule whose previous run has finished.
func (r *Runner) Tick() {
	if r == nil {
		return
	}
	now := r.now()
	r.mu.Lock()
	var due []dueTick
	for id, item := range r.items {
		if item.Status != "ACTIVE" || item.NextRunAt.After(now) {
			continue
		}
		due = append(due, dueTick{id, item.NextRunAt.UTC()})
	}
	r.mu.Unlock()
	for _, item := range due {
		_ = r.fire(item.id, item.tick, false)
	}
}

type dueTick struct {
	id   string
	tick time.Time
}

func (r *Runner) fire(id string, tick time.Time, manual bool) error {
	key := IdempotencyKey(id, tick)
	r.mu.Lock()
	item := r.items[id]
	if item == nil {
		r.mu.Unlock()
		return fmt.Errorf("schedule not found")
	}
	if r.inflight[id] {
		r.mu.Unlock()
		return fmt.Errorf("schedule is already running")
	}
	if item.LastKey == key {
		r.mu.Unlock()
		return nil
	}
	if r.gate != nil {
		copyItem := *item
		r.mu.Unlock()
		reason, exhaust := r.gate(copyItem)
		r.mu.Lock()
		item = r.items[id]
		if item == nil {
			r.mu.Unlock()
			return fmt.Errorf("schedule not found")
		}
		if reason != "" {
			if exhaust {
				item.Status = "BUDGET_EXHAUSTED"
				r.saveLocked(item)
			}
			copyItem = *item
			r.mu.Unlock()
			if r.skip != nil {
				r.skip(copyItem, reason, exhaust)
			}
			return fmt.Errorf("%s", reason)
		}
	}
	r.rollLocked(item, r.now())
	if reason, exhaust := r.blockedLocked(item); reason != "" {
		if exhaust {
			item.Status = "BUDGET_EXHAUSTED"
			r.saveLocked(item)
		}
		copyItem := *item
		r.mu.Unlock()
		if r.skip != nil {
			r.skip(copyItem, reason, exhaust)
		}
		return fmt.Errorf("%s", reason)
	}
	r.inflight[id] = true
	item.LastKey = key
	r.saveLocked(item)
	copyItem := *item
	r.mu.Unlock()

	spent := int64(0)
	var execErr error
	if r.exec != nil {
		spent, execErr = r.exec(copyItem, key)
	}
	if spent < 0 {
		spent = 0
	}
	r.mu.Lock()
	delete(r.inflight, id)
	item = r.items[id]
	if item != nil {
		item.LastRunAt = tick
		item.periodUnits += spent
		item.SpentPeriodTusd8 = formatTusd8(item.periodUnits)
		if !manual {
			if next, err := Next(item.CronExpr, tick); err == nil {
				item.NextRunAt = next
			}
		}
		r.saveLocked(item)
	}
	r.mu.Unlock()
	return execErr
}

func (r *Runner) blockedLocked(item *Schedule) (string, bool) {
	if item.Status == "PAUSED" {
		return "schedule is paused", false
	}
	if item.Status == "BUDGET_EXHAUSTED" || item.periodUnits+item.runUnits > periodLimit(item) {
		return "rolling budget is exhausted", true
	}
	return "", false
}

func (r *Runner) setStatus(id, status string, refreshNext bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	item := r.items[id]
	if item == nil {
		return fmt.Errorf("schedule not found")
	}
	item.Status = status
	if refreshNext {
		if next, err := Next(item.CronExpr, r.now()); err == nil {
			item.NextRunAt = next
		}
	}
	r.saveLocked(item)
	return nil
}

func (r *Runner) rollLocked(item *Schedule, now time.Time) {
	if item.periodStart.IsZero() || now.Sub(item.periodStart) >= 24*time.Hour {
		item.periodStart = now
		item.periodUnits = 0
		item.SpentPeriodTusd8 = "0.000000"
		if item.Status == "BUDGET_EXHAUSTED" {
			item.Status = "ACTIVE"
		}
	}
}

func (r *Runner) saveLocked(item *Schedule) {
	if r.persist != nil {
		r.persist(*item)
	}
}

func periodLimit(item *Schedule) int64 {
	limit, err := parseTusd8(item.MaxPeriodBudgetTusd8)
	if err != nil {
		return 0
	}
	return limit
}

// IdempotencyKey is stable for one schedule tick, including across a restart.
func IdempotencyKey(scheduleID string, tick time.Time) string {
	sum := sha256.Sum256([]byte(scheduleID + "|" + fmt.Sprintf("%d", tick.UTC().Unix())))
	return hex.EncodeToString(sum[:])
}

// Next returns the first UTC minute after 'after' that matches a 5-field cron expression.
func Next(expr string, after time.Time) (time.Time, error) {
	fields, err := parseCron(expr)
	if err != nil {
		return time.Time{}, err
	}
	cursor := after.UTC().Truncate(time.Minute).Add(time.Minute)
	limit := cursor.Add(366 * 24 * time.Hour)
	for !cursor.After(limit) {
		if fields.matches(cursor) {
			return cursor, nil
		}
		cursor = cursor.Add(time.Minute)
	}
	return time.Time{}, fmt.Errorf("cron expression has no upcoming tick")
}

type cronFields struct {
	minute, hour, dom, month, dow cronPart
}

func (f cronFields) matches(t time.Time) bool {
	return f.minute.match(t.Minute()) && f.hour.match(t.Hour()) && f.month.match(int(t.Month())) && f.dom.match(t.Day()) && f.dow.match(int(t.Weekday()))
}

type cronPart struct {
	any  bool
	step int
	set  map[int]bool
}

func (p cronPart) match(value int) bool {
	if p.any && p.step <= 1 {
		return true
	}
	if p.any && p.step > 1 {
		return value%p.step == 0
	}
	return p.set[value]
}

func parseCron(expr string) (cronFields, error) {
	parts := strings.Fields(expr)
	if len(parts) != 5 {
		return cronFields{}, fmt.Errorf("cron expression must have 5 UTC fields")
	}
	ranges := [][2]int{{0, 59}, {0, 23}, {1, 31}, {1, 12}, {0, 6}}
	var parsed [5]cronPart
	for i, part := range parts {
		item, err := parsePart(part, ranges[i][0], ranges[i][1])
		if err != nil {
			return cronFields{}, err
		}
		parsed[i] = item
	}
	return cronFields{parsed[0], parsed[1], parsed[2], parsed[3], parsed[4]}, nil
}

func parsePart(raw string, min, max int) (cronPart, error) {
	if raw == "*" {
		return cronPart{any: true, step: 1}, nil
	}
	if strings.HasPrefix(raw, "*/") {
		step := 0
		for _, ch := range raw[2:] {
			if ch < '0' || ch > '9' {
				return cronPart{}, fmt.Errorf("cron step is invalid")
			}
			step = step*10 + int(ch-'0')
		}
		if step <= 0 {
			return cronPart{}, fmt.Errorf("cron step is invalid")
		}
		return cronPart{any: true, step: step}, nil
	}
	set := map[int]bool{}
	for _, piece := range strings.Split(raw, ",") {
		n := 0
		if piece == "" {
			return cronPart{}, fmt.Errorf("cron field is empty")
		}
		for _, ch := range piece {
			if ch < '0' || ch > '9' {
				return cronPart{}, fmt.Errorf("cron field is invalid")
			}
			n = n*10 + int(ch-'0')
		}
		if n < min || n > max {
			return cronPart{}, fmt.Errorf("cron field is out of range")
		}
		set[n] = true
	}
	return cronPart{set: set}, nil
}

func parseTusd8(value string) (int64, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, fmt.Errorf("amount is required")
	}
	whole, frac, _ := strings.Cut(value, ".")
	if whole == "" {
		whole = "0"
	}
	if len(frac) > 6 {
		return 0, fmt.Errorf("amount has more than 6 decimal places")
	}
	for len(frac) < 6 {
		frac += "0"
	}
	var n int64
	for _, ch := range whole + frac {
		if ch < '0' || ch > '9' {
			return 0, fmt.Errorf("amount is not tUSD8")
		}
		n = n*10 + int64(ch-'0')
	}
	return n, nil
}

func formatTusd8(units int64) string {
	if units < 0 {
		units = 0
	}
	return fmt.Sprintf("%d.%06d", units/1_000_000, units%1_000_000)
}
