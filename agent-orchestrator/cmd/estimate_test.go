package main

import (
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/nexus402/agent-orchestrator/pkg/aevum"
)

func TestEstimateDecodesQuoteAndCaps(t *testing.T) {
	header := paymentRequired(t, "exact", "250000")
	quoted, err := quotedAmount(header, "exact")
	if err != nil || quoted.String() != "250000" {
		t.Fatalf("quote = %v %v", quoted, err)
	}
	headroom := aevum.SpendHeadroom{
		HourlyLimit:      big.NewInt(1_000_000),
		SpentInWindow:    big.NewInt(100_000),
		PerTaskLimit:     big.NewInt(1_000_000),
		OrgHourlyLimit:   big.NewInt(800_000),
		OrgSpentInWindow: big.NewInt(100_000),
		Active:           true,
	}
	perTx := big.NewInt(100_000_000_000_000) // 0.0001 tQDAY
	ok := buildEstimate(quoted, "exact", 2, headroom, perTx, nil)
	if ok.QuotedMaxTusd8 != "250000" || ok.RemainingHourlyHeadroomTusd8 != "700000" || !ok.WillPassCaps {
		t.Fatalf("within caps = %+v", ok)
	}
	if ok.EstimatedGasTqday != "0.000200" || ok.EstimatedBatchGasSavingsPct != 0 {
		t.Fatalf("gas = %+v", ok)
	}
	over := buildEstimate(quoted, "exact", 4, headroom, perTx, nil)
	if over.WillPassCaps {
		t.Fatalf("4 calls of 250000 should miss the 700000 org headroom: %+v", over)
	}
	batch := buildEstimate(quoted, "batch-settlement", 4, headroom, perTx, nil)
	if batch.EstimatedBatchGasSavingsPct != 50 || batch.EstimatedGasTqday != "0.000200" {
		t.Fatalf("batch = %+v", batch)
	}
	_, err = quotedAmount(header, "upto")
	if err == nil || !strings.Contains(err.Error(), "upto") {
		t.Fatalf("missing scheme error = %v", err)
	}
}

func TestEstimateEndpointUsesTheWorkerQuote(t *testing.T) {
	gin.SetMode(gin.TestMode)
	server := &Server{estimateStub: &estimateStub{
		quoted: big.NewInt(250_000),
		headroom: aevum.SpendHeadroom{
			HourlyLimit:   big.NewInt(10_000_000),
			SpentInWindow: big.NewInt(0),
			PerTaskLimit:  big.NewInt(1_000_000),
			Active:        true,
		},
		perTxWei: big.NewInt(50_000_000_000_000_000),
	}}
	router := gin.New()
	router.POST("/api/estimate", server.handleEstimate)
	request := httptest.NewRequest(http.MethodPost, "/api/estimate", strings.NewReader(`{"service":"ai_synthesis","scheme":"exact","callCount":1}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status %d %s", response.Code, response.Body.String())
	}
	var body estimateResult
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.QuotedMaxTusd8 != "250000" || !body.WillPassCaps || body.EstimatedGasTqday != "0.050000" {
		t.Fatalf("body = %+v", body)
	}
}

func paymentRequired(t *testing.T, scheme, amount string) string {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"x402Version": 2,
		"accepts": []map[string]string{{
			"scheme": scheme, "network": "eip155:44005", "amount": amount,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(raw)
}
