package x402

import (
	"encoding/base64"
	"encoding/json"
	"testing"

	"github.com/nexus402/agent-orchestrator/pkg/types"
)

func TestDeterministicKeyIsStable(t *testing.T) {
	job := &types.TaskJob{ID: "job-22"}
	EnsureIdempotency(job)
	first := job.IdempotencyKey
	job.IdempotencyKey = ""
	EnsureIdempotency(job)
	if first == "" || first != job.IdempotencyKey {
		t.Fatalf("key %s then %s", first, job.IdempotencyKey)
	}
	if len(first) != 36 {
		t.Fatalf("key %s", first)
	}
}

func TestEchoKeepsServerExtensionValues(t *testing.T) {
	advertised := ServerExtensions()
	advertised["nexus402-escrow"] = map[string]any{"network": "eip155:44005", "asset": "0x456569838f1d43009A91ebA4263147Afd7233483", "locked": true}
	raw, err := json.Marshal(map[string]any{"x402Version": 2, "extensions": advertised})
	if err != nil {
		t.Fatal(err)
	}
	echoed := EchoExtensions(base64.StdEncoding.EncodeToString(raw), "key-1", "digest")
	escrow, ok := echoed["nexus402-escrow"].(map[string]any)
	if !ok || escrow["locked"] != true {
		t.Fatalf("escrow %#v", echoed["nexus402-escrow"])
	}
	if echoed["idempotencyKey"] != "key-1" || echoed["delegationDigest"] != "digest" {
		t.Fatalf("client fields %#v", echoed)
	}
	if _, ok := echoed["erc8004-passport"]; !ok {
		t.Fatal("passport extension was dropped")
	}
	if _, ok := echoed["erc8183-evaluator"]; !ok {
		t.Fatal("evaluator extension was dropped")
	}
}
