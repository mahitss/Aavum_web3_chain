package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/nexus402/agent-orchestrator/pkg/disputes"
	"github.com/nexus402/agent-orchestrator/pkg/types"
)

func (s *Server) recordDispute(job *types.TaskJob) {
	if job == nil || s.disputeCases == nil {
		return
	}
	reason := ""
	switch job.Status {
	case "REFUNDED":
		reason = disputes.TimeoutRefund
	case "REJECTED":
		if job.Evaluator {
			reason = disputes.QualitySlash
		} else {
			reason = disputes.InvalidProof
		}
	default:
		return
	}
	taskID := job.TaskId
	if taskID == "" {
		taskID = job.ID
	}
	if taskID == "" {
		return
	}
	sum := sha256.Sum256([]byte(job.Prompt))
	worker := job.WorkerURL
	if worker == "" {
		worker = "unassigned"
	}
	spans := []disputes.Span{}
	if job.Trace != nil {
		for _, view := range job.Trace.Snapshot() {
			spans = append(spans, disputes.Span{Name: view.Name, Service: view.Service, DurationMs: int64(view.DurationMs), Status: view.Status})
		}
	}
	payment := job.PaymentRequired
	if payment == "" {
		payment = "{}"
	}
	signature := ""
	rejectTx := ""
	if reason != disputes.TimeoutRefund {
		signature = job.PaymentResponse
		rejectTx = job.ClaimTxHash
	}
	doc, err := disputes.Build(disputes.Bundle{
		TaskID: taskID, TenantID: job.TenantID, WorkerAddress: worker, ERC8004AgentID: "0",
		DisputeReason: reason, PaymentRequired: payment, PromptHash: hex.EncodeToString(sum[:]),
		Spans: spans, LockTxHash: job.LockTxHash, RefundTxHash: job.RefundTxHash,
		RejectTxHash: rejectTx, EvaluatorSignature: signature,
	})
	if err != nil {
		return
	}
	s.disputeMu.Lock()
	s.disputeCases[taskID] = doc
	s.disputeMu.Unlock()
	if s.db != nil {
		if raw, marshalErr := json.Marshal(doc); marshalErr == nil {
			_ = s.db.SaveDispute(string(raw))
		}
	}
}

func (s *Server) handleListDisputes(c *gin.Context) {
	s.disputeMu.Lock()
	defer s.disputeMu.Unlock()
	out := []gin.H{}
	for id, doc := range s.disputeCases {
		out = append(out, gin.H{
			"taskId": id, "workerAddress": doc.Bundle.WorkerAddress, "disputeReason": doc.Bundle.DisputeReason,
			"bundleDigest": doc.BundleDigest,
		})
	}
	c.JSON(http.StatusOK, gin.H{"disputes": out})
}

func (s *Server) handleDisputeEvidence(c *gin.Context) {
	s.disputeMu.Lock()
	doc, ok := s.disputeCases[c.Param("taskId")]
	s.disputeMu.Unlock()
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "dispute bundle was not generated"})
		return
	}
	c.Header("Content-Disposition", "attachment; filename=dispute-"+c.Param("taskId")+".json")
	c.JSON(http.StatusOK, doc)
}
