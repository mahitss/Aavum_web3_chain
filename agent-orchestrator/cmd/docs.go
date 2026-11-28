package main

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/nexus402/agent-orchestrator/openapi"
)

func registerDocs(router *gin.Engine) {
	router.GET("/openapi.yaml", func(c *gin.Context) {
		c.Data(http.StatusOK, "application/yaml; charset=utf-8", openapi.Spec)
	})
	router.GET("/docs", func(c *gin.Context) {
		c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(openapi.Page))
	})
}
