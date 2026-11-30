package main

import (
	"context"
	"encoding/json"
	"math/big"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/nexus402/agent-orchestrator/pkg/aevum"
	"github.com/nexus402/agent-orchestrator/pkg/approvals"
	"github.com/nexus402/agent-orchestrator/pkg/policy"
	"github.com/nexus402/agent-orchestrator/pkg/types"
	"github.com/nexus402/agent-orchestrator/pkg/workflows"
)

func (s *Server) handleWorkflowRun(c *gin.Context) {
	var spec workflows.Spec
	if err := c.ShouldBindJSON(&spec); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "workflow spec is required"})
		return
	}
	if err := workflows.Validate(spec); err != nil {
		status := http.StatusBadRequest
		c.JSON(status, gin.H{"error": err.Error()})
		return
	}
	tenantID := ""
	for _, node := range spec.Nodes {
		scheme := node.Scheme
		if scheme == "" {
			scheme = "exact"
		}
		id, ok := s.bindTenant(c, node.Service, scheme)
		if !ok {
			return
		}
		if id != "" {
			tenantID = id
		}
	}
	workerURL := strings.TrimRight(getEnv("WORKER_URL", "http://localhost:8080"), "/")
	if s.circuits != nil && !s.circuits.Allow(workerURL) {
		c.JSON(http.StatusConflict, gin.H{"error": "worker circuit is open"})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 20*time.Second)
	defer cancel()
	quotes := map[string]int64{}
	var sum int64
	for _, node := range spec.Nodes {
		scheme := node.Scheme
		if scheme == "" {
			scheme = "exact"
		}
		quoted, err := s.quoteService(ctx, node.Service, scheme)
		if err != nil {
			s.noteProbe(workerURL, true, 0, 0)
			c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
			return
		}
		if quoted == nil {
			c.JSON(http.StatusBadGateway, gin.H{"error": "worker did not quote " + node.ID})
			return
		}
		quotes[node.ID] = quoted.Int64()
		sum += quoted.Int64()
	}
	s.noteProbe(workerURL, false, 0, 0)
	if err := workflows.Preflight(spec, quotes); err != nil {
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	}
	if tenantID != "" && s.tenants != nil {
		if left, ok := s.tenants.Remaining(tenantID); ok && sum > left {
			c.JSON(http.StatusConflict, gin.H{"error": "tenant hourly sub-quota would be exceeded"})
			return
		}
	}
	headroom, _, chainErr := s.readEstimateChain(ctx, big.NewInt(sum))
	if chainErr != nil && headroom.HourlyLimit == nil && headroom.OrgHourlyLimit == nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": chainErr.Error()})
		return
	}
	if err := workflowHeadroom(headroom, big.NewInt(sum)); err != nil {
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	}
	if held, ok := s.holdWorkflow(spec, quotes, tenantID, sum); ok {
		c.JSON(http.StatusAccepted, gin.H{"approvalId": held.ApprovalID, "status": held.Status, "expiresAt": held.ExpiresAt})
		return
	}
	engine := workflows.Engine{Pool: 4, Exec: s.executeWorkflowNode}
	run, err := engine.Execute(ctx, uuid.NewString(), tenantID, spec, quotes)
	if err != nil {
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	}
	s.saveWorkflow(run)
	c.JSON(http.StatusOK, run)
}

func (s *Server) holdWorkflow(spec workflows.Spec, quotes map[string]int64, tenantID string, sum int64) (approvals.Request, bool) {
	if s.policy == nil || s.approvals == nil {
		return approvals.Request{}, false
	}
	for _, node := range spec.Nodes {
		scheme := node.Scheme
		if scheme == "" {
			scheme = "exact"
		}
		decision := s.policy.Evaluate(policy.Request{
			Service: node.Service, Quote: big.NewInt(quotes[node.ID]), Scheme: scheme,
			ReliabilityBps: 10000, ReliabilityKnown: true,
		})
		if decision.Action != "REQUIRE_APPROVAL" {
			continue
		}
		raw, err := json.Marshal(heldWork{Kind: "workflow", Workflow: &spec, Quotes: quotes, TenantID: tenantID})
		if err != nil {
			return approvals.Request{}, false
		}
		held := s.approvals.Hold(approvals.Request{
			TenantID: tenantID, Service: node.Service, Scheme: scheme, QuotedMaxTusd8: strconv.FormatInt(sum, 10),
			MatchedRule: decision.MatchedRule, WorkerReliability: 10000, RequestPayloadJSON: string(raw),
		}, time.Duration(decision.ApprovalTTLSeconds)*time.Second)
		return held, true
	}
	return approvals.Request{}, false
}

func (s *Server) handleWorkflowGet(c *gin.Context) {
	id := c.Param("workflowId")
	if s.db != nil {
		if body, err := s.db.LoadWorkflow(id); err == nil && body != "" {
			c.Data(http.StatusOK, "application/json", []byte(body))
			return
		}
	}
	s.workflowMu.RLock()
	run, ok := s.workflows[id]
	s.workflowMu.RUnlock()
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "workflow was not found"})
		return
	}
	c.JSON(http.StatusOK, run)
}

func (s *Server) executeWorkflowNode(ctx context.Context, node workflows.Node, prompt string) (string, int64, error) {
	workerURL := strings.TrimRight(getEnv("WORKER_URL", "http://localhost:8080"), "/")
	if s.circuits != nil && !s.circuits.Allow(workerURL) {
		return "", 0, errCircuitOpen
	}
	scheme := node.Scheme
	if scheme == "" {
		scheme = "exact"
	}
	if node.RequireEvaluator {
		scheme = "auth-capture"
	}
	job := &types.TaskJob{
		ID: uuid.NewString(), Prompt: prompt, TaskType: node.Service, Service: node.Service,
		Status: "PENDING", CreatedAt: time.Now().UTC(), Scheme: scheme, WorkerURL: workerURL,
		SkipApproval: ctx.Value(approvalBypassKey{}) != nil,
	}
	if s.x402Client == nil {
		return "", 0, errNoSettlement
	}
	err := s.x402Client.ExecuteTask(ctx, job)
	s.publishJob(job)
	if err != nil || job.Status == "REJECTED" || strings.Contains(strings.ToLower(job.Error), "slash") {
		s.noteProbe(workerURL, true, 0, 0)
		if err == nil {
			err = errNodeFailed
		}
		return "", 0, err
	}
	s.noteProbe(workerURL, false, 0, 0)
	units := int64(0)
	if job.Amount != nil {
		units = job.Amount.Int64()
	}
	return job.Result, units, nil
}

func (s *Server) saveWorkflow(run workflows.Run) {
	raw, err := json.Marshal(run)
	if err != nil {
		return
	}
	s.workflowMu.Lock()
	if s.workflows == nil {
		s.workflows = map[string]workflows.Run{}
	}
	s.workflows[run.WorkflowID] = run
	s.workflowMu.Unlock()
	if s.db != nil {
		_ = s.db.SaveWorkflow(run.WorkflowID, run.Status, run.SpentTusd8, string(raw))
	}
	if s.auditLog != nil {
		entry, appendErr := s.auditLog.Append("workflow.run", "orchestrator", run.WorkflowID, map[string]string{
			"status": run.Status, "spent": run.SpentTusd8, "tenantId": run.TenantID, "receipt": run.Receipt,
		})
		if appendErr == nil && s.db != nil {
			if line, marshalErr := json.Marshal(entry); marshalErr == nil {
				_ = s.db.Put("audit", entry.ID, string(line))
			}
		}
	}
}

func (s *Server) noteProbe(worker string, failed bool, queue, capacity int) {
	if s.circuits == nil || worker == "" {
		return
	}
	if queue > 0 || capacity > 0 {
		s.circuits.NoteLoad(worker, queue, capacity)
	}
	s.circuits.Record(worker, failed, false)
}

func workflowHeadroom(head aevum.SpendHeadroom, sum *big.Int) error {
	if head.Paused {
		return errOrgPaused
	}
	if exceeds(head.OrgHourlyLimit, head.OrgSpentInWindow, sum) || exceeds(head.HourlyLimit, head.SpentInWindow, sum) {
		return errHeadroom
	}
	return nil
}

func exceeds(limit, spent, sum *big.Int) bool {
	if limit == nil || limit.Sign() == 0 || sum == nil {
		return false
	}
	if spent == nil {
		spent = big.NewInt(0)
	}
	left := new(big.Int).Sub(limit, spent)
	return sum.Cmp(left) > 0
}

type workflowError string

func (e workflowError) Error() string { return string(e) }

const (
	errCircuitOpen  workflowError = "worker circuit is open"
	errNoSettlement workflowError = "settlement client is unset"
	errNodeFailed   workflowError = "node failed"
	errOrgPaused    workflowError = "org vault is paused"
	errHeadroom     workflowError = "org vault headroom is below the pipeline ceiling"
)
