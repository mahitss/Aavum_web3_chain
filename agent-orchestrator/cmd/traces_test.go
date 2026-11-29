package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/nexus402/agent-orchestrator/pkg/tracing"
	"github.com/nexus402/agent-orchestrator/pkg/types"
)

func TestTraceEndpointReturnsStitchedSpans(t *testing.T) {
	gin.SetMode(gin.TestMode)
	trace := tracing.New()
	probe := trace.Begin("http_402_probe", "orchestrator")
	probe.End("ok")
	paid := trace.Begin("worker_paid_retry", "orchestrator")
	trace.IngestWorker(paid.Started(), `[{"name":"escrow_rpc_verify","startOffsetUs":10,"durationUs":20,"status":"ok"},{"name":"compute_execution","startOffsetUs":40,"durationUs":80,"status":"ok"},{"name":"aevum_claim_settle","startOffsetUs":130,"durationUs":50,"status":"ok"}]`)
	paid.End("ok")
	taskID := "0x" + strings.Repeat("ab", 32)
	server := &Server{jobsHistory: []*types.TaskJob{{TaskId: taskID, Trace: trace}}}
	router := gin.New()
	router.GET("/api/traces/:taskId", server.handleTrace)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/traces/"+taskID, nil))
	if response.Code != http.StatusOK {
		t.Fatalf("status %d %s", response.Code, response.Body.String())
	}
	var body struct {
		Traceparent string         `json:"traceparent"`
		Spans       []tracing.View `json:"spans"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(body.Traceparent, "00-") || len(body.Spans) != 5 {
		t.Fatalf("body %#v", body)
	}
	services := map[string]int{}
	for _, span := range body.Spans {
		services[span.Service]++
	}
	if services["orchestrator"] != 2 || services["worker"] != 3 {
		t.Fatalf("services %#v", services)
	}
}
