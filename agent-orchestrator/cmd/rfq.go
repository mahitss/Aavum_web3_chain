package main

import (
	"context"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/nexus402/agent-orchestrator/pkg/discovery"
	"github.com/nexus402/agent-orchestrator/pkg/types"
	"github.com/nexus402/agent-orchestrator/pkg/x402"
)

func (s *Server) handleRFQ(c *gin.Context) {
	var body struct {
		Service  string `json:"service"`
		Prompt   string `json:"prompt"`
		Strategy string `json:"strategy"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || strings.TrimSpace(body.Prompt) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "service, prompt, and strategy are required"})
		return
	}
	switch body.Service {
	case "ai_synthesis", "web_brief", "chain_audit":
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "service must be ai_synthesis, web_brief, or chain_audit"})
		return
	}
	if _, ok := s.bindTenant(c, body.Service, "exact"); !ok {
		return
	}
	ctx := c.Request.Context()
	s.directory.Refresh(ctx, getEnv("WORKER_URLS", getEnv("WORKER_URL", "http://localhost:8080")))
	s.refreshWorkerFacts(ctx)
	targets := make([]x402.QuoteTarget, 0)
	for _, worker := range s.directory.List() {
		if !worker.Healthy || !offersService(worker, body.Service) || !s.workerAllowed(worker.URL) {
			continue
		}
		targets = append(targets, x402.QuoteTarget{
			URL:             worker.URL,
			ReliabilityBps:  worker.ReliabilityBps,
			ReputationKnown: worker.ReputationKnown,
			PassportID:      worker.AgentID,
			Worker:          worker.Worker,
		})
	}
	bids := x402.ProbeWorkers(ctx, targets, body.Service, body.Prompt)
	for _, bid := range bids {
		failed := bid.Error != ""
		s.noteProbe(bid.URL, failed, bid.QueueDepth, bid.CapacityPct)
	}
	chosen, err := x402.SelectBids(body.Strategy, bids, uint64(envPositive("MIN_RELIABILITY_BPS", 8000)), s.perTaskCap)
	if err != nil {
		c.JSON(http.StatusConflict, gin.H{"strategy": body.Strategy, "bids": chosen, "error": err.Error()})
		return
	}
	winner := ""
	scheme := "exact"
	for _, bid := range chosen {
		if bid.Winner {
			winner = bid.URL
			if bid.Scheme != "" {
				scheme = bid.Scheme
			}
		}
	}
	job := &types.TaskJob{
		ID:        uuid.New().String(),
		Prompt:    body.Prompt,
		TaskType:  body.Service,
		Service:   body.Service,
		Status:    "PENDING",
		CreatedAt: time.Now().UTC(),
		Scheme:    scheme,
		WorkerURL: winner,
	}
	s.jobsMu.Lock()
	s.pushJobLocked(job)
	s.jobsMu.Unlock()
	settleErr := s.x402Client.ExecuteTask(ctx, job)
	s.publishJob(job)
	payload := gin.H{
		"strategy":      body.Strategy,
		"winner":        winner,
		"bids":          chosen,
		"job":           job,
		"lockExplorer":  explorerLink(job.LockTxHash),
		"claimExplorer": explorerLink(job.ClaimTxHash),
	}
	if settleErr != nil {
		payload["settlementError"] = settleErr.Error()
	}
	c.JSON(http.StatusOK, payload)
}

func (s *Server) refreshWorkerFacts(ctx context.Context) {
	for _, worker := range s.directory.List() {
		if !common.IsHexAddress(worker.Worker) {
			continue
		}
		completed, refunded, volume, bps, err := s.aevumClient.WorkerReputation(ctx, common.HexToAddress(worker.Worker))
		if err != nil {
			s.directory.SetReputation(worker.URL, 0, 0, "0", 0, false)
			continue
		}
		s.directory.SetReputation(worker.URL, completed, refunded, volume, bps, true)
	}
	identity := identityRegistry()
	if !common.IsHexAddress(identity) {
		return
	}
	registry := common.HexToAddress(identity)
	for _, worker := range s.directory.List() {
		if !common.IsHexAddress(worker.Worker) {
			continue
		}
		agentID, err := s.aevumClient.AgentPassport(ctx, registry, common.HexToAddress(worker.Worker))
		if err != nil {
			continue
		}
		s.directory.SetIdentity(worker.URL, agentID, registry.Hex())
	}
}

func offersService(worker discovery.Manifest, service string) bool {
	for _, offered := range worker.Services {
		if offered.Name == service {
			return true
		}
	}
	return false
}

func explorerLink(hash string) string {
	if len(hash) != 66 || !strings.HasPrefix(hash, "0x") {
		return ""
	}
	return "https://explorer-test.qday.info/tx/" + hash
}

func identityRegistry() string {
	if value := os.Getenv("NEXUS_IDENTITY_REGISTRY_ADDRESS"); common.IsHexAddress(value) {
		return value
	}
	if value := os.Getenv("NEXUS_IDENTITY_ADDRESS"); common.IsHexAddress(value) {
		return value
	}
	return ""
}
