package main

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/nexus402/agent-orchestrator/pkg/circuit"
)

func (s *Server) handleWorkerHealth(c *gin.Context) {
	if s.circuits == nil {
		c.JSON(http.StatusOK, gin.H{"workers": []circuit.Health{}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"workers": s.circuits.Report()})
}

func (s *Server) workerAllowed(url string) bool {
	if s.circuits == nil {
		return true
	}
	return s.circuits.Allow(strings.TrimRight(url, "/"))
}
