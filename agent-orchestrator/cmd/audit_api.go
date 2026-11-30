package main

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/nexus402/agent-orchestrator/pkg/types"
)

func (s *Server) handleAuditLog(c *gin.Context) {
	if s.auditLog == nil {
		c.JSON(http.StatusOK, gin.H{"entries": []any{}})
		return
	}
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "100"))
	if limit <= 0 || limit > 100 {
		limit = 100
	}
	c.JSON(http.StatusOK, gin.H{"entries": s.auditLog.Entries(limit)})
}

func (s *Server) handleAuditVerify(c *gin.Context) {
	if s.auditLog == nil {
		c.JSON(http.StatusOK, gin.H{"intact": true, "entriesVerified": 0, "headHash": ""})
		return
	}
	c.JSON(http.StatusOK, s.auditLog.Verify())
}

func (s *Server) recordAudit(job *types.TaskJob) {
	if s.auditLog == nil || job == nil {
		return
	}
	event := auditEvent(job)
	if event == "" {
		return
	}
	entry, err := s.auditLog.Append(event, "orchestrator", job.TaskId, map[string]string{
		"event":    job.Event,
		"status":   job.Status,
		"id":       job.ID,
		"tenantId": job.TenantID,
	})
	if err == nil && s.db != nil {
		if raw, marshalErr := json.Marshal(entry); marshalErr == nil {
			_ = s.db.Put("audit", entry.ID, string(raw))
		}
	}
}

func auditEvent(job *types.TaskJob) string {
	switch {
	case strings.Contains(job.Event, "ANOMALY_LOOP") || strings.Contains(job.Error, "ANOMALY_LOOP"):
		return "anomaly.loop"
	case strings.Contains(job.Event, "ANOMALY_PRICE") || strings.Contains(job.Error, "ANOMALY_PRICE"):
		return "anomaly.price"
	case job.Event == "SESSION_KEY_ROTATED":
		return "session.rotated"
	case job.Event == "DRAIN_COMPLETE":
		return "drain.complete"
	case job.Event == "LEDGER_DRIFT_DETECTED":
		return "ledger.drift"
	case job.Event == "SESSION_REVOKED" || job.Status == "BLOCKED_REVOKED":
		return "session.revoked"
	case job.Status == "SETTLED" || job.Status == "REFUNDED" || job.Status == "REJECTED":
		return "webhook.dispatch"
	default:
		return ""
	}
}

func terminalJob(job *types.TaskJob) bool {
	if job == nil || job.TaskId == "" {
		return false
	}
	switch job.Status {
	case "SETTLED", "COMPLETED", "REFUNDED", "REJECTED":
		return true
	default:
		return job.Event == "EVALUATOR_REJECTED"
	}
}
