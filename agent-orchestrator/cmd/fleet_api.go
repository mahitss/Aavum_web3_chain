package main

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/nexus402/agent-orchestrator/pkg/backup"
	"github.com/nexus402/agent-orchestrator/pkg/tenants"
)

func (s *Server) handleCreateTenant(c *gin.Context) {
	if !adminAuthorized(c) {
		return
	}
	var body struct {
		TenantID            string   `json:"tenantId"`
		Name                string   `json:"name"`
		HourlySubLimitTusd8 string   `json:"hourlySubLimitTusd8"`
		AllowedServices     []string `json:"allowedServices"`
		AllowedSchemes      []string `json:"allowedSchemes"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	tenant, key, err := s.tenants.Create(body.TenantID, body.Name, body.HourlySubLimitTusd8, body.AllowedServices, body.AllowedSchemes)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusCreated, gin.H{"tenant": tenant, "X-Nexus402-Tenant-Key": key})
}

func (s *Server) handleListTenants(c *gin.Context) {
	if !adminAuthorized(c) {
		return
	}
	c.JSON(http.StatusOK, gin.H{"tenants": s.tenants.List()})
}

func (s *Server) handleFleet(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"tenants": s.tenants.List(), "lastSnapshot": s.lastSnapshot})
}

func (s *Server) handleFreezeTenant(c *gin.Context) {
	s.setTenantStatus(c, "FROZEN")
}

func (s *Server) handleUnfreezeTenant(c *gin.Context) {
	s.setTenantStatus(c, "ACTIVE")
}

func (s *Server) setTenantStatus(c *gin.Context, status string) {
	if !adminAuthorized(c) {
		return
	}
	if err := s.tenants.SetStatus(c.Param("tenantId"), status); err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"tenantId": c.Param("tenantId"), "status": status})
}

func (s *Server) handleBackupSnapshot(c *gin.Context) {
	if !adminAuthorized(c) {
		return
	}
	if s.db == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "NEXUS_DB_PATH is unset"})
		return
	}
	head := ""
	if s.auditLog != nil {
		head = s.auditLog.Verify().HeadHash
	}
	result, err := backup.Snapshot(s.db, "orchestrator", "backups", getEnv("NEXUS_BACKUP_KEY", ""), head)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	s.lastSnapshot = result.CreatedAt + " " + result.SHA256
	c.JSON(http.StatusOK, result)
}

func (s *Server) bindTenant(c *gin.Context, service, scheme string) (string, bool) {
	if !envBool("MULTI_TENANT_MODE") || s.tenants == nil {
		return "", true
	}
	tenant, err := s.tenants.Authorize(c.GetHeader("X-Nexus402-Tenant-Key"), service, scheme, 0)
	if err != nil {
		status := http.StatusForbidden
		if strings.Contains(err.Error(), "rejected") {
			status = http.StatusUnauthorized
		}
		c.JSON(status, gin.H{"error": err.Error()})
		return "", false
	}
	return tenant.TenantID, true
}

func seedFleet(fleet *tenants.Manager) {
	fleet.Seed("research-agent", "research-agent", "5.00", []string{"web_brief", "ai_synthesis"}, []string{"exact", "upto"})
	fleet.Seed("audit-agent", "audit-agent", "5.00", []string{"chain_audit"}, []string{"exact", "auth-capture"})
	fleet.Seed("due-diligence-agent", "due-diligence-agent", "5.00", []string{"deep_due_diligence"}, []string{"exact"})
}
