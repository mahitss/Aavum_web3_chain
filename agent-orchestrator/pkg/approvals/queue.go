package approvals

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sync"
	"time"
)

// ErrHeld tells the settlement path to stop before lockTaskEscrow.
var ErrHeld = errors.New("approval required")

const (
	Pending  = "PENDING"
	Approved = "APPROVED"
	Rejected = "REJECTED"
	Expired  = "EXPIRED"
)

// Request is one held spend.
type Request struct {
	ApprovalID         string    `json:"approvalId"`
	TenantID           string    `json:"tenantId,omitempty"`
	Service            string    `json:"service"`
	Scheme             string    `json:"scheme"`
	QuotedMaxTusd8     string    `json:"quotedMaxTusd8"`
	WorkerAddress      string    `json:"workerAddress,omitempty"`
	WorkerReliability  uint64    `json:"workerReliabilityBps"`
	MatchedRule        string    `json:"matchedRule"`
	RequestPayloadJSON string    `json:"requestPayloadJson"`
	Status             string    `json:"status"`
	ExpiresAt          time.Time `json:"expiresAt"`
	DecidedBy          string    `json:"decidedBy,omitempty"`
	DecidedAt          time.Time `json:"decidedAt,omitempty"`
	Reason             string    `json:"reason,omitempty"`
	TaskID             string    `json:"taskId,omitempty"`
}

// Queue stores pending approvals and lets only one approve win.
type Queue struct {
	mu       sync.Mutex
	items    map[string]*Request
	now      func() time.Time
	persist  func(Request)
	onChange func(event string, item Request)
}

// New returns an empty queue.
func New(persist func(Request), onChange func(event string, item Request)) *Queue {
	return &Queue{items: map[string]*Request{}, now: time.Now, persist: persist, onChange: onChange}
}

// Hold records a pending approval and emits APPROVAL_REQUIRED.
func (q *Queue) Hold(item Request, ttl time.Duration) Request {
	if ttl <= 0 {
		ttl = 300 * time.Second
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	item.ApprovalID = randomID()
	item.Status = Pending
	item.ExpiresAt = q.now().Add(ttl)
	stored := item
	q.items[item.ApprovalID] = &stored
	q.save(stored)
	q.emit("APPROVAL_REQUIRED", stored)
	return stored
}

// List returns items with the requested status. An empty status returns every item.
func (q *Queue) List(status string) []Request {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := []Request{}
	for _, item := range q.items {
		if status == "" || item.Status == status {
			out = append(out, *item)
		}
	}
	return out
}

// Get returns one request.
func (q *Queue) Get(id string) (Request, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	item, ok := q.items[id]
	if !ok {
		return Request{}, false
	}
	return *item, true
}

// Approve transitions PENDING to APPROVED once. A second call returns fresh=false.
func (q *Queue) Approve(id, by, taskID string) (Request, bool, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	item, ok := q.items[id]
	if !ok {
		return Request{}, false, errors.New("approval was not found")
	}
	if item.Status == Approved {
		return *item, false, nil
	}
	if item.Status != Pending {
		return *item, false, errors.New("approval is " + item.Status)
	}
	if !item.ExpiresAt.After(q.now()) {
		item.Status = Expired
		item.DecidedAt = q.now()
		q.save(*item)
		return *item, false, errors.New("approval expired")
	}
	item.Status = Approved
	item.DecidedBy = by
	item.DecidedAt = q.now()
	item.TaskID = taskID
	q.save(*item)
	q.emit("APPROVAL_GRANTED", *item)
	return *item, true, nil
}

// Reject transitions PENDING to REJECTED once.
func (q *Queue) Reject(id, by, reason string) (Request, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	item, ok := q.items[id]
	if !ok {
		return Request{}, errors.New("approval was not found")
	}
	if item.Status == Rejected {
		return *item, nil
	}
	if item.Status != Pending {
		return *item, errors.New("approval is " + item.Status)
	}
	item.Status = Rejected
	item.DecidedBy = by
	item.DecidedAt = q.now()
	item.Reason = reason
	q.save(*item)
	q.emit("APPROVAL_REJECTED", *item)
	return *item, nil
}

// Expire marks pending rows whose TTL has passed.
func (q *Queue) Expire() []Request {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := []Request{}
	now := q.now()
	for _, item := range q.items {
		if item.Status == Pending && !item.ExpiresAt.After(now) {
			item.Status = Expired
			item.DecidedAt = now
			q.save(*item)
			out = append(out, *item)
		}
	}
	return out
}

// Restore reloads a persisted row.
func (q *Queue) Restore(item Request) {
	q.mu.Lock()
	defer q.mu.Unlock()
	stored := item
	q.items[item.ApprovalID] = &stored
}

func (q *Queue) save(item Request) {
	if q.persist != nil {
		q.persist(item)
	}
}

func (q *Queue) emit(event string, item Request) {
	if q.onChange != nil {
		q.onChange(event, item)
	}
}

// Payload decodes the held job JSON.
func Payload(item Request, dest any) error {
	if item.RequestPayloadJSON == "" {
		return errors.New("approval payload is empty")
	}
	return json.Unmarshal([]byte(item.RequestPayloadJSON), dest)
}

func randomID() string {
	buf := make([]byte, 8)
	_, _ = rand.Read(buf)
	return "apr_" + hex.EncodeToString(buf)
}
