package disputes

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
)

const (
	TimeoutRefund = "TIMEOUT_AUTO_REFUND"
	QualitySlash  = "EVALUATOR_QUALITY_SLASH"
	InvalidProof  = "INVALID_PROOF"
)

// Span is one W3C-style timing row stored with integer milliseconds.
type Span struct {
	Name       string `json:"name"`
	Service    string `json:"service"`
	DurationMs int64  `json:"durationMs"`
	Status     string `json:"status"`
}

// Bundle is the evidence object whose canonical form is hashed.
type Bundle struct {
	TaskID             string `json:"taskId"`
	TenantID           string `json:"tenantId"`
	WorkerAddress      string `json:"workerAddress"`
	ERC8004AgentID     string `json:"erc8004AgentId"`
	DisputeReason      string `json:"disputeReason"`
	PaymentRequired    string `json:"paymentRequired"`
	PromptHash         string `json:"promptHash"`
	Spans              []Span `json:"spans"`
	LockTxHash         string `json:"lockTxHash"`
	RefundTxHash       string `json:"refundTxHash"`
	RejectTxHash       string `json:"rejectTxHash"`
	EvaluatorSignature string `json:"evaluatorSignature"`
}

// Document is the downloadable packet.
type Document struct {
	Bundle       Bundle `json:"bundle"`
	Canonical    string `json:"canonical"`
	BundleDigest string `json:"bundleDigest"`
}

// Build checks completeness and returns a packet with a stable digest.
func Build(bundle Bundle) (Document, error) {
	if bundle.TaskID == "" || bundle.DisputeReason == "" || bundle.WorkerAddress == "" {
		return Document{}, errors.New("dispute bundle is incomplete")
	}
	switch bundle.DisputeReason {
	case TimeoutRefund, QualitySlash, InvalidProof:
	default:
		return Document{}, fmt.Errorf("unknown dispute reason %s", bundle.DisputeReason)
	}
	if bundle.Spans == nil {
		bundle.Spans = []Span{}
	}
	canonical, digest, err := Digest(bundle)
	if err != nil {
		return Document{}, err
	}
	return Document{Bundle: bundle, Canonical: canonical, BundleDigest: digest}, nil
}

// Digest returns the RFC 8785 form and its SHA-256 hex digest.
func Digest(bundle Bundle) (string, string, error) {
	raw, err := canonical(bundleMap(bundle))
	if err != nil {
		return "", "", err
	}
	sum := sha256.Sum256(raw)
	return string(raw), hex.EncodeToString(sum[:]), nil
}

func bundleMap(bundle Bundle) map[string]any {
	spans := make([]any, 0, len(bundle.Spans))
	for _, span := range bundle.Spans {
		spans = append(spans, map[string]any{
			"durationMs": span.DurationMs,
			"name":       span.Name,
			"service":    span.Service,
			"status":     span.Status,
		})
	}
	return map[string]any{
		"disputeReason":      bundle.DisputeReason,
		"erc8004AgentId":     bundle.ERC8004AgentID,
		"evaluatorSignature": bundle.EvaluatorSignature,
		"lockTxHash":         bundle.LockTxHash,
		"paymentRequired":    bundle.PaymentRequired,
		"promptHash":         bundle.PromptHash,
		"refundTxHash":       bundle.RefundTxHash,
		"rejectTxHash":       bundle.RejectTxHash,
		"spans":              spans,
		"taskId":             bundle.TaskID,
		"tenantId":           bundle.TenantID,
		"workerAddress":      bundle.WorkerAddress,
	}
}

func canonical(value any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(value); err != nil {
		return nil, err
	}
	raw := bytes.TrimRight(buf.Bytes(), "\n")
	return raw, nil
}
