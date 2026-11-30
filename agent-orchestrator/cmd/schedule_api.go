package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"math/big"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/nexus402/agent-orchestrator/pkg/policy"
	"github.com/nexus402/agent-orchestrator/pkg/scheduler"
	"github.com/nexus402/agent-orchestrator/pkg/types"
)

func (s *Server) handleCreateSchedule(c *gin.Context) {
	if !s.scheduleAuthorized(c) {
		return
	}
	var item scheduler.Schedule
	if err := c.ShouldBindJSON(&item); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "schedule is required"})
		return
	}
	if item.ScheduleID == "" {
		item.ScheduleID = "sched_" + strings.ReplaceAll(item.Name, " ", "_")
	}
	created, err := s.scheduler.Create(item)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusCreated, created)
}

func (s *Server) handleListSchedules(c *gin.Context) {
	if s.scheduler == nil {
		c.JSON(http.StatusOK, gin.H{"schedules": []scheduler.Schedule{}})
		return
	}
	if !s.scheduleAuthorized(c) {
		return
	}
	c.JSON(http.StatusOK, gin.H{"schedules": s.scheduler.List()})
}

func (s *Server) handlePauseSchedule(c *gin.Context) {
	s.changeSchedule(c, func(id string) error { return s.scheduler.Pause(id) })
}

func (s *Server) handleResumeSchedule(c *gin.Context) {
	s.changeSchedule(c, func(id string) error { return s.scheduler.Resume(id) })
}

func (s *Server) handleTriggerSchedule(c *gin.Context) {
	s.changeSchedule(c, func(id string) error { return s.scheduler.Trigger(id) })
}

func (s *Server) changeSchedule(c *gin.Context, fn func(string) error) {
	if s.scheduler == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "scheduler is unset"})
		return
	}
	if !s.scheduleAuthorized(c) {
		return
	}
	if err := fn(c.Param("id")); err != nil {
		status := http.StatusConflict
		if strings.Contains(err.Error(), "not found") {
			status = http.StatusNotFound
		}
		c.JSON(status, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"schedules": s.scheduler.List()})
}

func (s *Server) scheduleAuthorized(c *gin.Context) bool {
	token := strings.TrimSpace(os.Getenv("ADMIN_API_TOKEN"))
	header := strings.TrimPrefix(c.GetHeader("Authorization"), "Bearer ")
	if token != "" && subtle.ConstantTimeCompare([]byte(header), []byte(token)) == 1 {
		return true
	}
	if key := strings.TrimSpace(c.GetHeader("X-Nexus402-Tenant-Key")); key != "" && s.tenants != nil {
		if _, err := s.tenants.Authorize(key, "", "", 0); err == nil {
			return true
		}
	}
	if token == "" && c.GetHeader("X-Nexus402-Tenant-Key") == "" {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "ADMIN_API_TOKEN is unset"})
		return false
	}
	c.JSON(http.StatusUnauthorized, gin.H{"error": "schedule token was rejected"})
	return false
}

func (s *Server) scheduleGate(item scheduler.Schedule) (string, bool) {
	if s.policy != nil && item.TargetType == "job" {
		var payload struct {
			Service string `json:"service"`
			Scheme  string `json:"scheme"`
		}
		_ = json.Unmarshal([]byte(item.PayloadJSON), &payload)
		if payload.Scheme == "" {
			payload.Scheme = "exact"
		}
		decision := s.policy.Evaluate(policyQuote(payload.Service, payload.Scheme, item.MaxRunBudgetTusd8))
		if !decision.Allowed {
			return "SCHEDULE_SKIPPED " + decision.Reason, false
		}
	}
	if item.TenantID != "" && s.tenants != nil {
		left, ok := s.tenants.Remaining(item.TenantID)
		if !ok {
			return "SCHEDULE_SKIPPED tenant is missing", false
		}
		for _, tenant := range s.tenants.List() {
			if tenant.TenantID == item.TenantID && tenant.Status != "ACTIVE" {
				return "SCHEDULE_SKIPPED tenant is frozen", false
			}
		}
		run, _ := parseUnits(item.MaxRunBudgetTusd8)
		if run > left {
			return "SCHEDULE_SKIPPED tenant hourly sub-quota would be exceeded", true
		}
	}
	return "", false
}

func (s *Server) recordScheduleSkip(item scheduler.Schedule, reason string, _ bool) {
	if s.auditLog == nil {
		return
	}
	entry, err := s.auditLog.Append("schedule.skipped", "orchestrator", item.ScheduleID, map[string]string{
		"event": "SCHEDULE_SKIPPED", "reason": reason, "tenantId": item.TenantID, "status": item.Status,
	})
	if err == nil && s.db != nil {
		if raw, marshalErr := json.Marshal(entry); marshalErr == nil {
			_ = s.db.Put("audit", entry.ID, string(raw))
		}
	}
}

func policyQuote(service, scheme, human string) policy.Request {
	units, _ := parseUnits(human)
	return policy.Request{
		Service: service, Scheme: scheme, Quote: big.NewInt(units),
		ReliabilityBps: 10000, ReliabilityKnown: true, HasPassport: true,
	}
}

func (s *Server) runSchedule(item scheduler.Schedule, key string) (int64, error) {
	if s.x402Client == nil || item.TargetType != "job" {
		return 0, errScheduleDeferred
	}
	var payload struct {
		Service string `json:"service"`
		Prompt  string `json:"prompt"`
		Scheme  string `json:"scheme"`
	}
	_ = json.Unmarshal([]byte(item.PayloadJSON), &payload)
	if payload.Scheme == "" {
		payload.Scheme = "exact"
	}
	job := &types.TaskJob{
		ID: key, IdempotencyKey: key, Prompt: payload.Prompt, Service: payload.Service, TaskType: payload.Service,
		Scheme: payload.Scheme, Status: "PENDING", CreatedAt: time.Now().UTC(), TenantID: item.TenantID,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	err := s.x402Client.ExecuteTask(ctx, job)
	s.publishJob(job)
	if err != nil {
		return 0, err
	}
	if job.Amount == nil {
		return 0, nil
	}
	return job.Amount.Int64(), nil
}

var errScheduleDeferred = scheduleError("scheduled workflow was not settled because no live escrow lock was created")

type scheduleError string

func (e scheduleError) Error() string { return string(e) }

func (s *Server) startScheduler() {
	if s.scheduler == nil {
		return
	}
	go func() {
		ticker := time.NewTicker(20 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-s.stop:
				return
			case <-ticker.C:
				s.scheduler.Tick()
			}
		}
	}()
}
