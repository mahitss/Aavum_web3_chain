package webhooks

import "fmt"

const dlqLimit = 200

// DeadLetter is one failed delivery kept for inspection and replay.
type DeadLetter struct {
	ID         string `json:"id"`
	TargetURL  string `json:"targetUrl"`
	Payload    string `json:"payload"`
	LastStatus int    `json:"lastStatus"`
	Error      string `json:"error"`
	Attempts   int    `json:"attempts"`
	Format     string `json:"format"`
}

type deadLetter struct {
	ID         string
	TargetURL  string
	Payload    string
	LastStatus int
	Error      string
	Attempts   int
	Format     string
	Secret     string
	Event      string
}

func (d deadLetter) view() DeadLetter {
	format := d.Format
	if format == "" {
		format = "raw"
	}
	return DeadLetter{
		ID: d.ID, TargetURL: d.TargetURL, Payload: d.Payload,
		LastStatus: d.LastStatus, Error: d.Error, Attempts: d.Attempts, Format: format,
	}
}

func (r *Registry) pushDLQ(item deadLetter) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.dlq = append(r.dlq, item)
	if extra := len(r.dlq) - dlqLimit; extra > 0 {
		r.dlq = append([]deadLetter(nil), r.dlq[extra:]...)
	}
}

// DeadLetters lists failed deliveries. Secrets are not included.
func (r *Registry) DeadLetters() []DeadLetter {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]DeadLetter, len(r.dlq))
	for i, item := range r.dlq {
		out[i] = item.view()
	}
	return out
}

// Replay sends one stored delivery again. A 2xx response removes it from the ring.
func (r *Registry) Replay(id string) error {
	r.mu.Lock()
	var item deadLetter
	found := false
	for _, candidate := range r.dlq {
		if candidate.ID == id {
			item = candidate
			found = true
			break
		}
	}
	r.mu.Unlock()
	if !found {
		return fmt.Errorf("dlq entry not found")
	}
	fields := map[string]string{}
	if err := decodePayload(item.Payload, fields); err != nil {
		return err
	}
	body, err := wireBody(item.Format, item.Event, fields, item.Payload)
	if err != nil {
		return err
	}
	status, postErr := r.postOnce(item.TargetURL, item.Secret, body)
	r.mu.Lock()
	defer r.mu.Unlock()
	if postErr == "" && status >= 200 && status < 300 {
		r.removeLocked(id)
		return nil
	}
	message := postErr
	if message == "" {
		message = fmt.Sprintf("HTTP %d", status)
	}
	for i := range r.dlq {
		if r.dlq[i].ID == id {
			r.dlq[i].LastStatus = status
			r.dlq[i].Error = message
			r.dlq[i].Attempts++
		}
	}
	if postErr != "" {
		return fmt.Errorf("%s", postErr)
	}
	return fmt.Errorf("replay failed with HTTP %d", status)
}

func (r *Registry) removeLocked(id string) {
	kept := r.dlq[:0]
	for _, item := range r.dlq {
		if item.ID != id {
			kept = append(kept, item)
		}
	}
	r.dlq = kept
}
