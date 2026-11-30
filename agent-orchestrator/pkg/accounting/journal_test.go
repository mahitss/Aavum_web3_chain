package accounting

import (
	"strings"
	"testing"
	"time"
)

func TestSchemesStayBalanced(t *testing.T) {
	when := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	events := []Event{
		{Kind: "settlement", Service: "web_brief", Scheme: "exact", Locked: 150_000, Settled: 150_000, TenantID: "research", CostCenter: "research", TaskID: "t1", TxHash: "0xabc", ReceiptDigest: "0x11", SettledAt: when, GasTqday: "0.050000"},
		{Kind: "settlement", Service: "ai_synthesis", Scheme: "upto", Locked: 500_000, Settled: 200_000, Refund: 300_000, TenantID: "research", CostCenter: "research", TaskID: "t2", SettledAt: when},
		{Kind: "settlement", Service: "chain_audit", Scheme: "batch-settlement", Locked: 400_000, Settled: 400_000, CostCenter: "security", TaskID: "t3", SettledAt: when},
		{Kind: "settlement", Service: "deep_due_diligence", Scheme: "auth-capture", Locked: 600_000, Settled: 600_000, CostCenter: "legal", TaskID: "t4", SettledAt: when},
		{Kind: "refund", Service: "web_brief", Scheme: "exact", Locked: 150_000, Refund: 150_000, RefundReason: "timeout refund", TaskID: "t5", SettledAt: when},
		{Kind: "slash", Service: "ai_synthesis", Scheme: "auth-capture", Locked: 250_000, RefundReason: "ERC-8183 slash", TaskID: "t6", SettledAt: when},
	}
	lines, err := Journal(events)
	if err != nil {
		t.Fatal(err)
	}
	if err := TrialBalance(lines); err != nil {
		t.Fatal(err)
	}
	summary, err := Summarize(lines)
	if err != nil || !summary.Balanced {
		t.Fatalf("summary = %+v err=%v", summary, err)
	}
	if summary.UptoSavings != "0.300000" {
		t.Fatalf("savings = %s", summary.UptoSavings)
	}
	csvBody := CSV(lines)
	if !strings.Contains(csvBody, "Debit Account") || !strings.Contains(csvBody, "Expenses:AI-Compute:web_brief") {
		t.Fatalf("csv = %s", csvBody)
	}
	if !strings.Contains(JSONL(lines), "Assets:Escrow:Pending") {
		t.Fatal("jsonl missing escrow account")
	}
}

func TestTamperedLineFailsTrialBalance(t *testing.T) {
	lines, err := Journal([]Event{{
		Kind: "settlement", Service: "web_brief", Scheme: "exact", Locked: 150_000, Settled: 150_000,
	}})
	if err != nil {
		t.Fatal(err)
	}
	lines[0].CreditAccount = ""
	if err := TrialBalance(lines); err == nil {
		t.Fatal("drift was accepted")
	}
}
