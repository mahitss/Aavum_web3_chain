package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/gin-gonic/gin"
	"github.com/nexus402/agent-orchestrator/pkg/audit"
	"github.com/nexus402/agent-orchestrator/pkg/keys"
)

func TestRotatePromotesTheNewKey(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("ADMIN_API_TOKEN", "rotate-token")
	current, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	next, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	rotator, err := keys.New(hex.EncodeToString(crypto.FromECDSA(current)))
	if err != nil {
		t.Fatal(err)
	}
	rotator.Track("0x01")
	server := &Server{
		rotator:  rotator,
		auditLog: audit.New(""),
		events:   newEventHub(),
		sessionCheck: func(context.Context, common.Address) (bool, error) {
			return true, nil
		},
	}
	router := gin.New()
	router.POST("/api/admin/keys/rotate", server.handleRotateKey)
	body := `{"agentKey":"` + crypto.PubkeyToAddress(next.PublicKey).Hex() + `","privateKey":"` + hex.EncodeToString(crypto.FromECDSA(next)) + `"}`
	request := httptest.NewRequest(http.MethodPost, "/api/admin/keys/rotate", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer rotate-token")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status %d %s", response.Code, response.Body.String())
	}
	if rotator.ActiveAddress() != crypto.PubkeyToAddress(next.PublicKey) {
		t.Fatalf("active = %s", rotator.ActiveAddress().Hex())
	}
	if rotator.DrainingPending() != 1 {
		t.Fatalf("pending = %d", rotator.DrainingPending())
	}
	verified := server.auditLog.Verify()
	if !verified.Intact || verified.EntriesVerified < 1 {
		t.Fatalf("audit = %+v", verified)
	}
	var payload map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["drainingPending"] != float64(1) {
		t.Fatalf("response = %s", response.Body.String())
	}
}
