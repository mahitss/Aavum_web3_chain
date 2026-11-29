package webhooks

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nexus402/agent-orchestrator/pkg/types"
)

func TestFailedDeliveryLandsInDLQAndReplaySendsAgain(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer server.Close()

	registry := New(true)
	registry.backoff = time.Millisecond
	if err := registry.Register(server.URL, "test-secret", []string{"SETTLED"}); err != nil {
		t.Fatal(err)
	}
	registry.Dispatch(&types.TaskJob{ID: "job-dlq", Status: "SETTLED", TaskId: "0xabc"})
	deadline := time.Now().Add(2 * time.Second)
	for len(registry.DeadLetters()) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	letters := registry.DeadLetters()
	if len(letters) != 1 {
		t.Fatalf("dlq = %+v", letters)
	}
	if letters[0].Attempts != 3 || letters[0].LastStatus != http.StatusBadGateway || letters[0].TargetURL != server.URL {
		t.Fatalf("letter = %+v", letters[0])
	}
	if hits.Load() != 3 {
		t.Fatalf("hits = %d", hits.Load())
	}
	if err := registry.Replay(letters[0].ID); err == nil {
		t.Fatal("replay of a failing target succeeded")
	}
	if hits.Load() != 4 {
		t.Fatalf("replay hits = %d", hits.Load())
	}
	if len(registry.DeadLetters()) != 1 || registry.DeadLetters()[0].Attempts != 4 {
		t.Fatalf("after replay %+v", registry.DeadLetters())
	}
}

func TestReplayRemovesARecoveredDelivery(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) < 4 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	registry := New(true)
	registry.backoff = time.Millisecond
	if err := registry.Register(server.URL, "test-secret", []string{"REFUNDED"}); err != nil {
		t.Fatal(err)
	}
	registry.Dispatch(&types.TaskJob{ID: "job-ok", Status: "REFUNDED"})
	deadline := time.Now().Add(2 * time.Second)
	for len(registry.DeadLetters()) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	letters := registry.DeadLetters()
	if len(letters) != 1 {
		t.Fatal("expected a dead letter")
	}
	if err := registry.Replay(letters[0].ID); err != nil {
		t.Fatal(err)
	}
	if len(registry.DeadLetters()) != 0 {
		t.Fatalf("replay left %+v", registry.DeadLetters())
	}
}

func TestFormattersSignTheBytesOnTheWire(t *testing.T) {
	var mu sync.Mutex
	var gotBody, gotSignature string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		gotBody = string(body)
		gotSignature = r.Header.Get("X-Nexus402-Signature")
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	registry := New(true)
	if err := registry.RegisterFormatted(server.URL, "slack-secret", []string{"ORG_VAULT_PAUSED"}, "slack"); err != nil {
		t.Fatal(err)
	}
	registry.Dispatch(&types.TaskJob{ID: "job-slack", Event: "ORG_VAULT_PAUSED", Status: "PAUSED", LockTxHash: "0x" + hex.EncodeToString(bytes32())})
	deadline := time.Now().Add(2 * time.Second)
	var body, signature string
	for time.Now().Before(deadline) {
		mu.Lock()
		body = gotBody
		signature = gotSignature
		mu.Unlock()
		if body != "" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(body), &parsed); err != nil {
		t.Fatal(err)
	}
	if _, ok := parsed["blocks"]; !ok {
		t.Fatalf("slack body = %s", body)
	}
	if !strings.Contains(body, "https://explorer-test.qday.info/tx/0x") {
		t.Fatalf("missing explorer link: %s", body)
	}
	mac := hmac.New(sha256.New, []byte("slack-secret"))
	_, _ = mac.Write([]byte(body))
	want := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if signature != want {
		t.Fatalf("signature = %s", signature)
	}
	discord, err := FormatDiscord("EVALUATOR_SLASHED", map[string]string{"event": "EVALUATOR_SLASHED", "jobId": "job-1"})
	if err != nil {
		t.Fatal(err)
	}
	var embed map[string]any
	if err := json.Unmarshal([]byte(discord), &embed); err != nil {
		t.Fatal(err)
	}
	if _, ok := embed["embeds"]; !ok {
		t.Fatalf("discord body = %s", discord)
	}
}

func bytes32() []byte {
	raw := make([]byte, 32)
	for i := range raw {
		raw[i] = 0xab
	}
	return raw
}
