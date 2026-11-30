package main

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/nexus402/agent-orchestrator/pkg/approvals"
	"github.com/nexus402/agent-orchestrator/pkg/policy"
	"github.com/nexus402/agent-orchestrator/pkg/types"
	"github.com/nexus402/agent-orchestrator/pkg/workflows"
)

type heldWork struct {
	Kind     string           `json:"kind"`
	Job      *types.TaskJob   `json:"job,omitempty"`
	Workflow *workflows.Spec  `json:"workflow,omitempty"`
	Quotes   map[string]int64 `json:"quotes,omitempty"`
	TenantID string           `json:"tenantId,omitempty"`
}

type approvalBypassKey struct{}

func (s *Server) holdApproval(job *types.TaskJob, decision policy.Decision, quote *big.Int, worker string, reliability uint64) {
	if s.approvals == nil || job == nil {
		return
	}
	raw, err := json.Marshal(heldWork{Kind: "job", Job: job, TenantID: job.TenantID})
	if err != nil {
		return
	}
	quoted := "0"
	if quote != nil {
		quoted = quote.String()
	}
	ttl := time.Duration(decision.ApprovalTTLSeconds) * time.Second
	s.approvals.Hold(approvals.Request{
		TenantID: job.TenantID, Service: job.Service, Scheme: job.Scheme, QuotedMaxTusd8: quoted,
		WorkerAddress: worker, WorkerReliability: reliability, MatchedRule: decision.MatchedRule,
		RequestPayloadJSON: string(raw),
	}, ttl)
}

func (s *Server) onApproval(event string, item approvals.Request) {
	amount, _ := new(big.Int).SetString(item.QuotedMaxTusd8, 10)
	notice := &types.TaskJob{
		ID: item.ApprovalID, Event: event, Status: item.Status, Service: item.Service, Scheme: item.Scheme,
		Amount: amount, TenantID: item.TenantID, ReliabilityBps: item.WorkerReliability, TaskId: item.TaskID,
	}
	if s.events != nil {
		s.events.broadcast(notice)
	}
	if s.webhooks != nil {
		s.webhooks.Dispatch(notice)
	}
	if s.auditLog == nil {
		return
	}
	if event != "APPROVAL_GRANTED" && event != "APPROVAL_REJECTED" {
		return
	}
	entry, err := s.auditLog.Append(event, item.DecidedBy, item.TaskID, map[string]string{
		"approvalId": item.ApprovalID, "status": item.Status, "reason": item.Reason,
	})
	if err == nil && s.db != nil {
		if raw, marshalErr := json.Marshal(entry); marshalErr == nil {
			_ = s.db.Put("audit", entry.ID, string(raw))
		}
	}
}

func (s *Server) persistApproval(item approvals.Request) {
	if s.db == nil {
		return
	}
	if raw, err := json.Marshal(item); err == nil {
		_ = s.db.SaveApproval(string(raw))
	}
}

func (s *Server) approvalAuthorized(c *gin.Context) bool {
	if s.sandboxEnabled {
		return true
	}
	return adminAuthorized(c)
}

func (s *Server) handleListApprovals(c *gin.Context) {
	if s.approvals == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "approval queue is unset"})
		return
	}
	if !s.approvalAuthorized(c) {
		return
	}
	c.JSON(http.StatusOK, gin.H{"approvals": s.approvals.List(c.Query("status"))})
}

func (s *Server) handleApprove(c *gin.Context) {
	if s.approvals == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "approval queue is unset"})
		return
	}
	if !s.approvalAuthorized(c) {
		return
	}
	item, ok := s.approvals.Get(c.Param("id"))
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "approval was not found"})
		return
	}
	if item.Status == approvals.Pending {
		var payload heldWork
		if err := approvals.Payload(item, &payload); err != nil {
			c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
			return
		}
		if err := s.approvalHeadroom(payload); err != nil {
			c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
			return
		}
	}
	taskID := item.TaskID
	if taskID == "" {
		taskID = uuid.NewString()
	}
	updated, fresh, err := s.approvals.Approve(c.Param("id"), "operator", taskID)
	if err != nil {
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "status": updated.Status})
		return
	}
	if fresh {
		if dispatchErr := s.dispatchApproved(updated); dispatchErr != nil {
			c.JSON(http.StatusBadGateway, gin.H{"approvalId": updated.ApprovalID, "status": updated.Status, "taskId": updated.TaskID, "error": dispatchErr.Error()})
			return
		}
	}
	c.JSON(http.StatusOK, gin.H{"approvalId": updated.ApprovalID, "status": updated.Status, "taskId": updated.TaskID, "dispatched": fresh})
}

func (s *Server) handleRejectApproval(c *gin.Context) {
	if s.approvals == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "approval queue is unset"})
		return
	}
	if !s.approvalAuthorized(c) {
		return
	}
	var body struct {
		Reason string `json:"reason"`
	}
	_ = c.ShouldBindJSON(&body)
	updated, err := s.approvals.Reject(c.Param("id"), "operator", body.Reason)
	if err != nil {
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"approvalId": updated.ApprovalID, "status": updated.Status})
}

func (s *Server) approvalHeadroom(payload heldWork) error {
	if s.policy == nil {
		return nil
	}
	if payload.Kind == "workflow" && payload.Workflow != nil {
		for _, node := range payload.Workflow.Nodes {
			scheme := node.Scheme
			if scheme == "" {
				scheme = "exact"
			}
			decision := s.policy.Evaluate(policy.Request{
				Service: node.Service, Quote: big.NewInt(payload.Quotes[node.ID]), Scheme: scheme,
				ReliabilityBps: 10000, ReliabilityKnown: true, SkipApproval: true,
			})
			if !decision.Allowed {
				return errors.New(decision.Reason)
			}
		}
		return nil
	}
	if payload.Job == nil {
		return errors.New("approval payload is empty")
	}
	quote := payload.Job.Amount
	decision := s.policy.Evaluate(policy.Request{
		Service: payload.Job.Service, Quote: quote, Scheme: payload.Job.Scheme,
		ReliabilityBps: payload.Job.ReliabilityBps, ReliabilityKnown: payload.Job.ReliabilityBps > 0,
		SkipApproval: true,
	})
	if !decision.Allowed {
		return errors.New(decision.Reason)
	}
	return nil
}

func (s *Server) dispatchApproved(item approvals.Request) error {
	var payload heldWork
	if err := approvals.Payload(item, &payload); err != nil {
		return err
	}
	if payload.Kind == "workflow" && payload.Workflow != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		ctx = context.WithValue(ctx, approvalBypassKey{}, true)
		engine := workflows.Engine{Pool: 4, Exec: s.executeWorkflowNode}
		run, err := engine.Execute(ctx, item.TaskID, payload.TenantID, *payload.Workflow, payload.Quotes)
		if err != nil {
			return err
		}
		s.saveWorkflow(run)
		return nil
	}
	if payload.Job == nil {
		return errors.New("approval payload is empty")
	}
	payload.Job.SkipApproval = true
	payload.Job.Status = "PENDING"
	payload.Job.Error = ""
	payload.Job.Event = "APPROVAL_GRANTED"
	s.enqueue(payload.Job)
	return nil
}

func (s *Server) startApprovalSweep() {
	if s.approvals == nil {
		return
	}
	go func() {
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-s.stop:
				return
			case <-ticker.C:
				s.approvals.Expire()
			}
		}
	}()
}
