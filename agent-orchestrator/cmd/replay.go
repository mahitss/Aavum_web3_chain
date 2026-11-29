package main

import (
	"io"
	"net/http"
	"os"

	"github.com/gin-gonic/gin"
	"github.com/nexus402/agent-orchestrator/pkg/replay"
)

func (s *Server) handleReplay(c *gin.Context) {
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, 1<<20))
	if err != nil {
		c.JSON(http.StatusBadRequest, replay.Report{Errors: []string{"unreadable body"}})
		return
	}
	rpc := ""
	if c.Query("onchain") == "1" {
		rpc = os.Getenv("AEVUM_RPC_URL")
	}
	report, err := replay.VerifyJSON(c.Request.Context(), body, rpc)
	if err != nil {
		c.JSON(http.StatusBadRequest, report)
		return
	}
	c.JSON(http.StatusOK, report)
}
