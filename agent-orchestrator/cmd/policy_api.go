package main

import (
	"context"
	"fmt"
	"log"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
	"github.com/nexus402/agent-orchestrator/pkg/approvals"
	"github.com/nexus402/agent-orchestrator/pkg/audit"
	"github.com/nexus402/agent-orchestrator/pkg/policy"
	"github.com/nexus402/agent-orchestrator/pkg/types"
	"github.com/nexus402/agent-orchestrator/pkg/webhooks"
)

func loadPolicy() *policy.Engine {
	return policy.Open(os.Getenv("NEXUS_POLICY_PATH"), []string{
		"nexus402.policy.yaml",
		filepath.Join("..", "nexus402.policy.yaml"),
	})
}

func (s *Server) beforeLock(job *types.TaskJob, challenge *types.PaymentChallenge) error {
	if s.policy == nil {
		decision := policy.Decision{Allowed: false, MatchedRule: "policy", Reason: "policy engine is unset"}
		s.auditPolicyDeny(job, decision)
		return fmt.Errorf("policy denied: %s", decision.Reason)
	}
	orgPaused := false
	if s.aevumClient != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		headroom, err := s.aevumClient.SpendHeadroom(ctx)
		cancel()
		if err != nil {
			decision := policy.Decision{Allowed: false, MatchedRule: "orgPause", Reason: "org vault pause could not be read: " + err.Error()}
			s.auditPolicyDeny(job, decision)
			return fmt.Errorf("policy denied: %s", decision.Reason)
		}
		orgPaused = headroom.Paused
	}
	service := job.Service
	if service == "" {
		service = job.TaskType
	}
	scheme := job.Scheme
	worker := ""
	var quote *big.Int
	reliability := job.ReliabilityBps
	known := job.ReliabilityBps > 0
	hasPassport := false
	if challenge != nil {
		worker = challenge.Receiver.Hex()
		quote = challenge.Amount
		if scheme == "" {
			scheme = "exact"
		}
		if s.directory != nil {
			for _, candidate := range s.directory.List() {
				if strings.EqualFold(candidate.Worker, worker) {
					if candidate.ReputationKnown {
						reliability = candidate.ReliabilityBps
						known = true
					}
					hasPassport = candidate.AgentID > 0
				}
			}
		}
	}
	decision := s.policy.Evaluate(policy.Request{
		Service:          service,
		Quote:            quote,
		Scheme:           scheme,
		Worker:           worker,
		ReliabilityBps:   reliability,
		ReliabilityKnown: known,
		OrgPaused:        orgPaused,
		HasPassport:      hasPassport,
		Consume:          true,
		SkipApproval:     job != nil && job.SkipApproval,
	})
	if decision.Action == "REQUIRE_APPROVAL" {
		if job != nil {
			job.ReliabilityBps = reliability
		}
		s.holdApproval(job, decision, quote, worker, reliability)
		return approvals.ErrHeld
	}
	if !decision.Allowed {
		s.auditPolicyDeny(job, decision)
		return fmt.Errorf("policy denied: %s", decision.Reason)
	}
	if decision.EffectiveEvaluator {
		job.Evaluator = true
	}
	if job.TenantID != "" && s.tenants != nil && quote != nil && quote.Sign() > 0 {
		if err := s.tenants.Reserve(job.TenantID, quote.Int64()); err != nil {
			return err
		}
	}
	job.PolicyHold = true
	return nil
}

func (s *Server) auditPolicyDeny(job *types.TaskJob, decision policy.Decision) {
	if s.auditLog == nil {
		return
	}
	taskID := ""
	if job != nil {
		taskID = job.TaskId
	}
	_, _ = s.auditLog.Append("policy.deny", "orchestrator", taskID, map[string]string{
		"matchedRule": decision.MatchedRule,
		"reason":      decision.Reason,
	})
}

func (s *Server) releasePolicyHold(job *types.TaskJob) {
	if job == nil || !job.PolicyHold || s.policy == nil {
		return
	}
	job.PolicyHold = false
	s.policy.Release()
}

func (s *Server) handlePolicyEvaluate(c *gin.Context) {
	var body struct {
		Service        string `json:"service"`
		AmountTusd8    string `json:"amountTusd8"`
		Scheme         string `json:"scheme"`
		Worker         string `json:"worker"`
		ReliabilityBps uint64 `json:"reliabilityBps"`
		OrgPaused      bool   `json:"orgPaused"`
		HasPassport    bool   `json:"hasPassport"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	engine := s.policy
	if engine == nil {
		engine = policy.FailClosed("policy engine is unset")
	}
	quote, err := policy.ParseTUSD8(body.AmountTusd8)
	if err != nil {
		c.JSON(http.StatusOK, policy.Decision{
			Allowed:     false,
			MatchedRule: "request",
			Reason:      err.Error(),
			Steps:       []policy.Step{{Name: policy.StepDenylist, Status: "DENY", Detail: err.Error()}},
		})
		return
	}
	c.JSON(http.StatusOK, engine.Evaluate(policy.Request{
		Service:          body.Service,
		Quote:            quote,
		Scheme:           body.Scheme,
		Worker:           body.Worker,
		ReliabilityBps:   body.ReliabilityBps,
		ReliabilityKnown: true,
		OrgPaused:        body.OrgPaused,
		HasPassport:      body.HasPassport,
		Consume:          false,
	}))
}

func (s *Server) handlePolicyActive(c *gin.Context) {
	if s.policy == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "policy engine is unset"})
		return
	}
	active, err := s.policy.Active()
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, active)
}

func (s *Server) handleWebhookDLQ(c *gin.Context) {
	if s.webhooks == nil {
		c.JSON(http.StatusOK, gin.H{"entries": []webhooks.DeadLetter{}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"entries": s.webhooks.DeadLetters()})
}

func (s *Server) handleWebhookReplay(c *gin.Context) {
	if !adminAuthorized(c) {
		return
	}
	if s.webhooks == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "webhook registry is unset"})
		return
	}
	if err := s.webhooks.Replay(c.Param("id")); err != nil {
		status := http.StatusBadGateway
		if strings.Contains(err.Error(), "not found") {
			status = http.StatusNotFound
		}
		c.JSON(status, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"replayed": true})
}

func runPolicyStandalone() {
	gin.SetMode(gin.ReleaseMode)
	port := getEnv("ORCHESTRATOR_PORT", "8081")
	server := &Server{
		events:   newEventHub(),
		stop:     make(chan struct{}),
		webhooks: webhooks.New(true),
		auditLog: audit.New(os.Getenv("AUDIT_LOG_PATH")),
		policy:   loadPolicy(),
	}
	router := gin.Default()
	router.Use(cors.New(cors.Config{
		AllowOrigins:     allowedOrigins(),
		AllowMethods:     []string{"GET", "POST", "OPTIONS"},
		AllowHeaders:     []string{"Origin", "Content-Type", "Accept", "Authorization"},
		ExposeHeaders:    []string{"Content-Length"},
		AllowCredentials: false,
		MaxAge:           12 * time.Hour,
	}))
	router.GET("/health", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "policy-standalone", "settlement": false})
	})
	router.POST("/api/webhooks/register", server.handleRegisterWebhook)
	router.GET("/api/webhooks/dlq", server.handleWebhookDLQ)
	router.POST("/api/webhooks/dlq/:id/replay", server.handleWebhookReplay)
	router.GET("/api/policy/active", server.handlePolicyActive)
	router.POST("/api/policy/evaluate", server.handlePolicyEvaluate)
	log.Printf("Policy standalone listening on http://0.0.0.0:%s (no settlement)", port)
	if err := router.Run(":" + port); err != nil {
		log.Fatal(err)
	}
}
