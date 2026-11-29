package main

import (
	"context"
	"crypto/subtle"
	"net/http"
	"os"
	"strings"
	"time"

	"fmt"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/nexus402/agent-orchestrator/pkg/types"
)

func (s *Server) handleRotateKey(c *gin.Context) {
	if !adminAuthorized(c) {
		return
	}
	if s.rotator == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "key rotator is unset"})
		return
	}
	var body struct {
		AgentKey   string `json:"agentKey"`
		PrivateKey string `json:"privateKey"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || !common.IsHexAddress(body.AgentKey) || strings.TrimSpace(body.PrivateKey) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "agentKey and privateKey are required"})
		return
	}
	key, err := crypto.HexToECDSA(strings.TrimPrefix(strings.TrimSpace(body.PrivateKey), "0x"))
	if err != nil || crypto.PubkeyToAddress(key.PublicKey) != common.HexToAddress(body.AgentKey) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "privateKey does not match agentKey"})
		return
	}
	active, err := s.sessionActive(c.Request.Context(), common.HexToAddress(body.AgentKey))
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	if !active {
		c.JSON(http.StatusConflict, gin.H{"error": "new agent key has no active session"})
		return
	}
	previous, next, err := s.rotator.Rotate(body.PrivateKey)
	if err != nil {
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	}
	s.publishJob(rotationJob("SESSION_KEY_ROTATED", previous, next))
	if s.rotator.DrainingPending() == 0 {
		s.publishJob(rotationJob("DRAIN_COMPLETE", previous, next))
	}
	c.JSON(http.StatusOK, gin.H{"active": next.Hex(), "previous": previous.Hex(), "drainingPending": s.rotator.DrainingPending()})
}

func (s *Server) handleKeyStatus(c *gin.Context) {
	if !adminAuthorized(c) {
		return
	}
	if s.rotator == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "key rotator is unset"})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"active":          s.rotator.ActiveAddress().Hex(),
		"drainingPending": s.rotator.DrainingPending(),
		"drainComplete":   s.rotator.DrainingPending() == 0,
	})
}

func adminAuthorized(c *gin.Context) bool {
	token := strings.TrimSpace(os.Getenv("ADMIN_API_TOKEN"))
	if token == "" {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "ADMIN_API_TOKEN is unset"})
		return false
	}
	header := strings.TrimPrefix(c.GetHeader("Authorization"), "Bearer ")
	if subtle.ConstantTimeCompare([]byte(header), []byte(token)) != 1 {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "admin token was rejected"})
		return false
	}
	return true
}

func rotationJob(event string, previous, next common.Address) *types.TaskJob {
	return &types.TaskJob{
		ID:        uuid.NewString(),
		Event:     event,
		Status:    event,
		CreatedAt: time.Now().UTC(),
		Result:    previous.Hex() + "->" + next.Hex(),
	}
}

func (s *Server) sessionActive(ctx context.Context, agent common.Address) (bool, error) {
	if s.sessionCheck != nil {
		return s.sessionCheck(ctx, agent)
	}
	if s.aevumClient == nil {
		return false, fmt.Errorf("aevum client is unset")
	}
	return s.aevumClient.SessionActiveFor(ctx, agent)
}
