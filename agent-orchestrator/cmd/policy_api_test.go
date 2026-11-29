package main

import (
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/gin-gonic/gin"
	"github.com/nexus402/agent-orchestrator/pkg/audit"
	"github.com/nexus402/agent-orchestrator/pkg/policy"
	"github.com/nexus402/agent-orchestrator/pkg/types"
	"github.com/nexus402/agent-orchestrator/pkg/webhooks"
)

func TestPolicyDryRunHasNoSideEffects(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine, err := policy.Load("../nexus402.policy.yaml")
	if err != nil {
		engine, err = policy.Load("../../nexus402.policy.yaml")
	}
	if err != nil {
		t.Fatal(err)
	}
	log := audit.New("")
	server := &Server{policy: engine, auditLog: log, webhooks: webhooks.New(true)}
	router := gin.New()
	router.POST("/api/policy/evaluate", server.handlePolicyEvaluate)
	router.POST("/api/webhooks/dlq/:id/replay", server.handleWebhookReplay)
	body := `{"service":"web_brief","amountTusd8":"0.10","scheme":"exact","reliabilityBps":9000}`
	for i := 0; i < 3; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/policy/evaluate", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"allowed":true`) {
			t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
		}
	}
	if got := log.Entries(10); len(got) != 0 {
		t.Fatalf("dry-run wrote %d audit entries", len(got))
	}
	if engine.Inflight() != 0 {
		t.Fatalf("dry-run held %d escrows", engine.Inflight())
	}

	err = server.beforeLock(&types.TaskJob{Service: "chain_audit", Scheme: "upto"}, &types.PaymentChallenge{
		Amount:   big.NewInt(1000),
		Receiver: common.HexToAddress("0x52908400098527886e0f7030069857d2e4169ee7"),
	})
	if err == nil || !strings.Contains(err.Error(), "policy denied") {
		t.Fatal(err)
	}
	if got := log.Entries(10); len(got) != 1 || got[0].EventType != "policy.deny" {
		t.Fatalf("audit = %+v", got)
	}

	t.Setenv("ADMIN_API_TOKEN", "")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/webhooks/dlq/missing/replay", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unset token status %d", rec.Code)
	}
	t.Setenv("ADMIN_API_TOKEN", "admin-token")
	req := httptest.NewRequest(http.MethodPost, "/api/webhooks/dlq/missing/replay", nil)
	req.Header.Set("Authorization", "Bearer wrong")
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad token status %d", rec.Code)
	}
}
