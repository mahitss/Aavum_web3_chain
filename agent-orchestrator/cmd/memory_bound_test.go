package main

import (
	"strconv"
	"testing"

	"github.com/nexus402/agent-orchestrator/pkg/types"
	"github.com/nexus402/agent-orchestrator/pkg/x402"
)

func TestJobHistoryCapsAtFiveHundred(t *testing.T) {
	server := &Server{}
	server.jobsMu.Lock()
	for i := 0; i < 520; i++ {
		server.pushJobLocked(&types.TaskJob{ID: strconv.Itoa(i)})
	}
	server.jobsMu.Unlock()
	if len(server.jobsHistory) != 500 {
		t.Fatalf("len = %d", len(server.jobsHistory))
	}
	if server.jobsHistory[0].ID != "20" || server.jobsHistory[len(server.jobsHistory)-1].ID != "519" {
		t.Fatalf("window = %s..%s", server.jobsHistory[0].ID, server.jobsHistory[len(server.jobsHistory)-1].ID)
	}
}

func TestReceiptCacheCapsAtFiveHundred(t *testing.T) {
	server := &Server{receipts: map[string]x402.ReceiptDocument{}}
	for i := 0; i < 510; i++ {
		server.storeReceipt(x402.ReceiptDocument{TaskID: "0x" + strconv.Itoa(i)})
	}
	if len(server.receipts) != 500 {
		t.Fatalf("receipts = %d", len(server.receipts))
	}
}
