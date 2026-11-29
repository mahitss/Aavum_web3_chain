package main

import (
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/nexus402/agent-orchestrator/pkg/reconcile"
	"github.com/nexus402/agent-orchestrator/pkg/types"
)

func (s *Server) handleReconcileReport(c *gin.Context) {
	if s.reconcileReport.LastRunAt.IsZero() {
		storage := "In-Memory"
		if s.db != nil {
			storage = "SQLite WAL"
		}
		c.JSON(http.StatusOK, gin.H{
			"status": "UNAVAILABLE", "blocksScanned": 0, "matchedCount": 0, "backfilledCount": 0,
			"driftCount": 0, "netVolumeTusd8": "0", "lastRunAt": "", "storage": storage,
		})
		return
	}
	c.JSON(http.StatusOK, s.reportBody())
}

func (s *Server) handleReconcileRun(c *gin.Context) {
	if !s.sandboxEnabled && !adminAuthorized(c) {
		return
	}
	chain := s.chainEvents()
	if s.reconcileStub != nil {
		chain = s.reconcileStub
	} else if !s.chainHydrated && s.aevumClient != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "Aevum ledger is not hydrated, so reconciliation was not invented"})
		return
	}
	report := reconcile.Diff(s.localLedger(), chain, time.Now().UTC())
	for _, row := range report.Backfill {
		s.remember(&types.TaskJob{
			ID: "backfill-" + strings.ToLower(row.TaskID), Status: row.Status, TaskId: row.TaskID,
			ClaimTxHash: row.TxHash, Result: row.Source, Event: "CHAIN_BACKFILL", CreatedAt: time.Now().UTC(),
		})
	}
	if report.DriftCount > 0 {
		s.publishJob(&types.TaskJob{
			ID: "drift-" + report.LastRunAt.Format(time.RFC3339Nano), Event: "LEDGER_DRIFT_DETECTED",
			Status: "DRIFT_DETECTED", CreatedAt: time.Now().UTC(), Result: "CRITICAL_DRIFT",
		})
	}
	s.jobsMu.Lock()
	s.reconcileReport = report
	s.jobsMu.Unlock()
	c.JSON(http.StatusOK, s.reportBody())
}

func (s *Server) reportBody() gin.H {
	storage := "In-Memory"
	if s.db != nil {
		storage = "SQLite WAL"
	}
	report := s.reconcileReport
	return gin.H{
		"status": report.Status, "blocksScanned": report.BlocksScanned, "matchedCount": report.MatchedCount,
		"backfilledCount": report.BackfilledCount, "driftCount": report.DriftCount,
		"netVolumeTusd8": report.NetVolumeTusd8, "lastRunAt": report.LastRunAt, "lastBlock": report.LastBlock,
		"storage": storage,
	}
}

func (s *Server) chainEvents() []reconcile.ChainEvent {
	var out []reconcile.ChainEvent
	for _, entry := range s.chainLedger {
		out = append(out, reconcile.ChainEvent{
			TaskID: entry.TaskID, Kind: entry.Event, Amount: entry.Amount, TxHash: entry.TxHash, Block: entry.BlockNumber,
		})
	}
	return out
}

func applyChainTask(job *types.TaskJob, code uint8) bool {
	if job == nil || (job.Status != "PENDING" && job.Status != "SUBMITTED") {
		return false
	}
	status, ok := reconcile.ChainStatus(code)
	if !ok {
		return false
	}
	job.Status = status
	return true
}
