package main

import (
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/nexus402/agent-orchestrator/pkg/audit"
	"github.com/nexus402/agent-orchestrator/pkg/reconcile"
	"github.com/nexus402/agent-orchestrator/pkg/types"
)

func TestReconcileRunFlagsTamperedAmount(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("ADMIN_API_TOKEN", "ledger-token")
	server := &Server{
		jobsHistory: []*types.TaskJob{{
			ID: "job-1", Status: "COMPLETED", TaskId: "0xabc", Amount: big.NewInt(1), ClaimTxHash: "0x1",
		}},
		events:   newEventHub(),
		auditLog: audit.New(""),
		reconcileStub: []reconcile.ChainEvent{{
			TaskID: "0xabc", Kind: "TaskCompleted", Amount: "250000", TxHash: "0x1", Block: 9,
		}},
	}
	router := gin.New()
	router.POST("/api/reconcile/run", server.handleReconcileRun)
	request := httptest.NewRequest(http.MethodPost, "/api/reconcile/run", nil)
	request.Header.Set("Authorization", "Bearer ledger-token")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusOK || server.reconcileReport.Status != "DRIFT_DETECTED" {
		t.Fatalf("status %d report %+v body %s", response.Code, server.reconcileReport, response.Body.String())
	}
	if server.auditLog.Verify().EntriesVerified < 1 {
		t.Fatal("drift was not written to the audit chain")
	}
}

func TestPendingJobFollowsChainStatus(t *testing.T) {
	job := &types.TaskJob{Status: "PENDING", TaskId: "0xabc"}
	if !applyChainTask(job, 2) || job.Status != "COMPLETED" {
		t.Fatalf("status %s", job.Status)
	}
	open := &types.TaskJob{Status: "PENDING"}
	if applyChainTask(open, 1) {
		t.Fatal("pending chain status should stay open")
	}
}
