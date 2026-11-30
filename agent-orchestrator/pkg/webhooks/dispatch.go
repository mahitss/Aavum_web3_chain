package webhooks

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/nexus402/agent-orchestrator/pkg/types"
	"github.com/nexus402/agent-orchestrator/pkg/x402"
)

var allowedEvents = map[string]bool{
	"SETTLED":               true,
	"REFUNDED":              true,
	"REJECTED":              true,
	"SESSION_REVOKED":       true,
	"SESSION_KEY_ROTATED":   true,
	"DRAIN_COMPLETE":        true,
	"ORG_VAULT_PAUSED":      true,
	"ANOMALY_PRICE_SPIKE":   true,
	"EVALUATOR_SLASHED":     true,
	"LOW_GAS_RUNWAY":        true,
	"LEDGER_DRIFT_DETECTED": true,
	"APPROVAL_REQUIRED":     true,
	"APPROVAL_GRANTED":      true,
	"APPROVAL_REJECTED":     true,
}

var highSeverity = map[string]bool{
	"ORG_VAULT_PAUSED":      true,
	"ANOMALY_PRICE_SPIKE":   true,
	"EVALUATOR_SLASHED":     true,
	"SESSION_KEY_ROTATED":   true,
	"LOW_GAS_RUNWAY":        true,
	"LEDGER_DRIFT_DETECTED": true,
	"APPROVAL_REQUIRED":     true,
}

type Subscription struct {
	URL    string
	Secret string
	Events map[string]bool
	Format string
}

type Registry struct {
	mu           sync.Mutex
	subs         []Subscription
	dlq          []deadLetter
	allowPrivate bool
	client       *http.Client
	backoff      time.Duration
}

func New(allowPrivate bool) *Registry {
	return &Registry{
		allowPrivate: allowPrivate,
		client:       &http.Client{Timeout: 5 * time.Second},
		backoff:      200 * time.Millisecond,
	}
}

func (r *Registry) Register(rawURL, secret string, events []string) error {
	return r.RegisterFormatted(rawURL, secret, events, "raw")
}

func (r *Registry) RegisterFormatted(rawURL, secret string, events []string, format string) error {
	format = strings.ToLower(strings.TrimSpace(format))
	if format == "" {
		format = "raw"
	}
	if format != "raw" && format != "slack" && format != "discord" {
		return fmt.Errorf("webhook format must be raw, slack, or discord")
	}
	if strings.TrimSpace(secret) == "" {
		return fmt.Errorf("webhook secret is required")
	}
	if err := ValidateURL(rawURL, r.allowPrivate); err != nil {
		return err
	}
	selected := map[string]bool{}
	for _, event := range events {
		if !allowedEvents[event] {
			return fmt.Errorf("unsupported webhook event %s", event)
		}
		selected[event] = true
	}
	if len(selected) == 0 {
		return fmt.Errorf("at least one webhook event is required")
	}
	r.mu.Lock()
	r.subs = append(r.subs, Subscription{URL: rawURL, Secret: secret, Events: selected, Format: format})
	r.mu.Unlock()
	return nil
}

func (r *Registry) Dispatch(job *types.TaskJob) {
	event := TerminalEvent(job)
	if event == "" {
		return
	}
	payload := map[string]string{
		"event":      event,
		"jobId":      job.ID,
		"status":     job.Status,
		"taskId":     job.TaskId,
		"resultHash": job.ResultHash,
		"txHash":     firstNonEmpty(job.ClaimTxHash, job.RefundTxHash, job.LockTxHash),
	}
	if job.Amount != nil {
		payload["amount"] = job.Amount.String()
	}
	canonical, err := x402.Canonical(payload)
	if err != nil {
		return
	}
	r.mu.Lock()
	subs := append([]Subscription(nil), r.subs...)
	r.mu.Unlock()
	for _, sub := range subs {
		if !sub.Events[event] {
			continue
		}
		go r.deliver(sub, uuid.NewString(), event, payload, canonical, 3)
	}
}

func (r *Registry) deliver(sub Subscription, eventID, event string, payload map[string]string, canonical string, attempts int) {
	body, err := wireBody(sub.Format, event, payload, canonical)
	if err != nil {
		r.pushDLQ(deadLetter{ID: eventID, TargetURL: sub.URL, Payload: canonical, Format: sub.Format, Secret: sub.Secret, Event: event, Error: err.Error(), Attempts: attempts})
		return
	}
	delay := r.backoff
	if delay <= 0 {
		delay = 200 * time.Millisecond
	}
	var lastStatus int
	var lastErr string
	for attempt := 0; attempt < attempts; attempt++ {
		lastStatus, lastErr = r.postOnce(sub.URL, sub.Secret, body)
		if lastErr == "" && lastStatus >= 200 && lastStatus < 300 {
			return
		}
		if attempt == attempts-1 {
			break
		}
		time.Sleep(delay)
		delay *= 2
	}
	r.pushDLQ(deadLetter{
		ID:         eventID,
		TargetURL:  sub.URL,
		Payload:    canonical,
		LastStatus: lastStatus,
		Error:      lastErr,
		Attempts:   attempts,
		Format:     sub.Format,
		Secret:     sub.Secret,
		Event:      event,
	})
}

func wireBody(format, event string, payload map[string]string, canonical string) (string, error) {
	if !highSeverity[event] || format == "" || format == "raw" {
		return canonical, nil
	}
	switch format {
	case "slack":
		return FormatSlack(event, payload)
	case "discord":
		return FormatDiscord(event, payload)
	default:
		return canonical, nil
	}
}

func (r *Registry) postOnce(target, secret, body string) (int, string) {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(body))
	signature := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	request, err := http.NewRequest(http.MethodPost, target, bytes.NewReader([]byte(body)))
	if err != nil {
		return 0, err.Error()
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Nexus402-Signature", signature)
	response, err := r.client.Do(request)
	if err != nil {
		return 0, err.Error()
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 1<<20))
	response.Body.Close()
	if response.StatusCode >= 200 && response.StatusCode < 300 {
		return response.StatusCode, ""
	}
	return response.StatusCode, fmt.Sprintf("HTTP %d", response.StatusCode)
}

func TerminalEvent(job *types.TaskJob) string {
	if job == nil {
		return ""
	}
	switch job.Event {
	case "ORG_VAULT_PAUSED", "ANOMALY_PRICE_SPIKE", "EVALUATOR_SLASHED", "SESSION_KEY_ROTATED", "LOW_GAS_RUNWAY":
		return job.Event
	}
	switch {
	case job.Event == "EVALUATOR_REJECTED" || job.Status == "REJECTED":
		return "REJECTED"
	case job.Status == "REFUNDED" || job.Event == "TASK_REFUNDED":
		return "REFUNDED"
	case job.Event == "LEDGER_DRIFT_DETECTED":
		return "LEDGER_DRIFT_DETECTED"
	case job.Event == "SESSION_KEY_ROTATED":
		return "SESSION_KEY_ROTATED"
	case job.Event == "DRAIN_COMPLETE":
		return "DRAIN_COMPLETE"
	case job.Event == "SESSION_REVOKED" || job.Status == "BLOCKED_REVOKED":
		return "SESSION_REVOKED"
	case job.Status == "SETTLED":
		return "SETTLED"
	default:
		return ""
	}
}

func ValidateURL(raw string, allowPrivate bool) error {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return fmt.Errorf("webhook url must be an absolute http(s) url")
	}
	host := parsed.Hostname()
	if strings.EqualFold(host, "localhost") {
		if allowPrivate {
			return nil
		}
		return fmt.Errorf("webhook url targets a private address")
	}
	if ip := net.ParseIP(host); ip != nil {
		if !allowPrivate && isPrivate(ip) {
			return fmt.Errorf("webhook url targets a private address")
		}
		return nil
	}
	ips, err := net.LookupIP(host)
	if err != nil || len(ips) == 0 {
		return fmt.Errorf("webhook host could not be resolved")
	}
	if !allowPrivate {
		for _, ip := range ips {
			if isPrivate(ip) {
				return fmt.Errorf("webhook url targets a private address")
			}
		}
	}
	return nil
}

func isPrivate(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() || ip.IsMulticast()
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
