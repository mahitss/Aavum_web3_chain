package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestAgentCardNamesAevumSettlement(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	server := &Server{}
	router.GET("/.well-known/agent.json", server.handleAgentCard)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/.well-known/agent.json", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("status %d", response.Code)
	}
	var card map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &card); err != nil {
		t.Fatal(err)
	}
	payment, _ := card["payment"].(map[string]any)
	if payment["network"] != "eip155:44005" || payment["symbol"] != "tUSD8" {
		t.Fatalf("payment = %#v", payment)
	}
	if payment["asset"] != "0x456569838f1d43009A91ebA4263147Afd7233483" {
		t.Fatalf("asset = %v", payment["asset"])
	}
}
