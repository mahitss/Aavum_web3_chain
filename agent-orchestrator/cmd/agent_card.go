package main

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

func (s *Server) handleAgentCard(c *gin.Context) {
	scheme := "http"
	if c.Request.TLS != nil {
		scheme = "https"
	}
	c.JSON(http.StatusOK, gin.H{
		"protocolVersion": "0.3.0",
		"name":            "Nexus402 Orchestrator",
		"description":     "Routes paid agent work through x402 V2 escrow on QDay Aevum Testnet.",
		"url":             scheme + "://" + c.Request.Host,
		"version":         "1.0.0",
		"capabilities": gin.H{
			"streaming": true,
			"extensions": []gin.H{{
				"uri":         "x402-v2",
				"description": "PAYMENT-REQUIRED, PAYMENT-SIGNATURE, and PAYMENT-RESPONSE",
				"required":    false,
			}},
		},
		"defaultInputModes":  []string{"text/plain", "application/json"},
		"defaultOutputModes": []string{"text/plain", "application/json"},
		"skills": []gin.H{
			{"id": "ai_synthesis", "name": "AI synthesis", "tags": []string{"x402-v2", "eip155:44005"}},
			{"id": "web_brief", "name": "Web brief", "tags": []string{"x402-v2", "eip155:44005"}},
			{"id": "chain_audit", "name": "Chain audit", "tags": []string{"x402-v2", "eip155:44005"}},
			{"id": "rfq", "name": "Multi-provider RFQ", "tags": []string{"lowest_price", "highest_sla", "balanced"}},
		},
		"payment": gin.H{
			"protocol": "x402-v2",
			"network":  "eip155:44005",
			"asset":    "0x456569838f1d43009A91ebA4263147Afd7233483",
			"symbol":   "tUSD8",
		},
	})
}
