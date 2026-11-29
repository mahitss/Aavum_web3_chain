package tracing

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"sync"
	"time"
)

type Trace struct {
	mu     sync.Mutex
	id     string
	spanID string
	origin time.Time
	spans  []recorded
}

type recorded struct {
	Name     string
	Service  string
	Start    time.Time
	Duration time.Duration
	Status   string
}

type Span struct {
	trace   *Trace
	index   int
	started time.Time
	ended   bool
}

type View struct {
	Name          string  `json:"name"`
	Service       string  `json:"service"`
	StartOffsetMs float64 `json:"startOffsetMs"`
	DurationMs    float64 `json:"durationMs"`
	Status        string  `json:"status"`
}

func New() *Trace {
	return &Trace{
		id:     randomHex(16),
		spanID: randomHex(8),
		origin: time.Now(),
	}
}

func Or(trace *Trace) *Trace {
	if trace != nil {
		return trace
	}
	return New()
}

func (t *Trace) Header() string {
	if t == nil {
		return ""
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return "00-" + t.id + "-" + t.spanID + "-01"
}

func Stamp(req *http.Request, trace *Trace) {
	if req == nil {
		return
	}
	parent := ""
	if trace != nil {
		parent = trace.Header()
	}
	if parent == "" {
		parent = New().Header()
	}
	req.Header.Set("traceparent", parent)
}

func (t *Trace) Begin(name, service string) *Span {
	if t == nil {
		return &Span{}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	started := time.Now()
	t.spans = append(t.spans, recorded{Name: name, Service: service, Start: started})
	return &Span{trace: t, index: len(t.spans) - 1, started: started}
}

func (s *Span) End(status string) {
	if s == nil || s.trace == nil || s.ended {
		return
	}
	s.ended = true
	if status == "" {
		status = "ok"
	}
	s.trace.mu.Lock()
	defer s.trace.mu.Unlock()
	if s.index < 0 || s.index >= len(s.trace.spans) {
		return
	}
	s.trace.spans[s.index].Duration = time.Since(s.started)
	s.trace.spans[s.index].Status = status
}

func (s *Span) Started() time.Time {
	if s == nil {
		return time.Time{}
	}
	return s.started
}

func (t *Trace) IngestWorker(parentStart time.Time, header string) {
	if t == nil || header == "" || parentStart.IsZero() {
		return
	}
	var rows []struct {
		Name          string `json:"name"`
		StartOffsetUs int64  `json:"startOffsetUs"`
		DurationUs    int64  `json:"durationUs"`
		Status        string `json:"status"`
	}
	if err := json.Unmarshal([]byte(header), &rows); err != nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, row := range rows {
		if row.Name == "" {
			continue
		}
		status := row.Status
		if status == "" {
			status = "ok"
		}
		t.spans = append(t.spans, recorded{
			Name:     row.Name,
			Service:  "worker",
			Start:    parentStart.Add(time.Duration(row.StartOffsetUs) * time.Microsecond),
			Duration: time.Duration(row.DurationUs) * time.Microsecond,
			Status:   status,
		})
	}
}

func (t *Trace) Snapshot() []View {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	origin := t.origin
	out := make([]View, 0, len(t.spans))
	for _, span := range t.spans {
		if span.Status == "" {
			continue
		}
		out = append(out, View{
			Name:          span.Name,
			Service:       span.Service,
			StartOffsetMs: millis(span.Start.Sub(origin)),
			DurationMs:    millis(span.Duration),
			Status:        span.Status,
		})
	}
	for i := 1; i < len(out); i++ {
		item := out[i]
		j := i
		for j > 0 && (out[j-1].StartOffsetMs > item.StartOffsetMs || (out[j-1].StartOffsetMs == item.StartOffsetMs && out[j-1].Name > item.Name)) {
			out[j] = out[j-1]
			j--
		}
		out[j] = item
	}
	return out
}

func millis(d time.Duration) float64 {
	return float64(d.Microseconds()) / 1000
}

func randomHex(size int) string {
	buf := make([]byte, size)
	if _, err := rand.Read(buf); err != nil {
		for i := range buf {
			buf[i] = byte(i + 1)
		}
	}
	return hex.EncodeToString(buf)
}
