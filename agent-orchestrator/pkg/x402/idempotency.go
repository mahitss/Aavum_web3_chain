package x402

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/nexus402/agent-orchestrator/pkg/types"
)

func EnsureIdempotency(job *types.TaskJob) {
	if job == nil || job.IdempotencyKey != "" {
		return
	}
	job.IdempotencyKey = DeterministicKey(job.ID)
}

func DeterministicKey(jobID string) string {
	sum := sha256.Sum256([]byte("nexus402-idempotency:" + jobID))
	raw := sum[:16]
	raw[6] = (raw[6] & 0x0f) | 0x50
	raw[8] = (raw[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", raw[0:4], raw[4:6], raw[6:8], raw[8:10], raw[10:16])
}

func AttachIdempotency(request *http.Request, job *types.TaskJob) {
	EnsureIdempotency(job)
	if job != nil && job.IdempotencyKey != "" {
		request.Header.Set("Idempotency-Key", job.IdempotencyKey)
	}
}

func ServerExtensions() map[string]any {
	return map[string]any{
		"nexus402-escrow":   map[string]any{"network": "eip155:44005", "asset": "0x456569838f1d43009A91ebA4263147Afd7233483"},
		"erc8004-passport":  map[string]any{"standard": "ERC-8004"},
		"erc8183-evaluator": map[string]any{"scheme": "auth-capture"},
	}
}

func EchoExtensions(requiredHeader, idempotencyKey, delegationDigest string) map[string]any {
	out := map[string]any{}
	if raw, err := base64.StdEncoding.DecodeString(requiredHeader); err == nil {
		var envelope struct {
			Extensions map[string]any `json:"extensions"`
		}
		if json.Unmarshal(raw, &envelope) == nil {
			for key, value := range envelope.Extensions {
				out[key] = value
			}
		}
	}
	for key, value := range ServerExtensions() {
		if _, exists := out[key]; !exists {
			out[key] = value
		}
	}
	if _, exists := out["idempotencyKey"]; !exists && idempotencyKey != "" {
		out["idempotencyKey"] = idempotencyKey
	}
	if _, exists := out["delegationDigest"]; !exists && delegationDigest != "" {
		out["delegationDigest"] = delegationDigest
	}
	return out
}

func DelegationDigest(taskID string) string {
	sum := sha256.Sum256([]byte(taskID))
	return fmt.Sprintf("%x", sum[:])
}
