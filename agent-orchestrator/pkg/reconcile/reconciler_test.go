package reconcile

import (
	"testing"
	"time"
)

func TestBalancedLedgerMatches(t *testing.T) {
	local := []LocalRecord{{TaskID: "0xabc", Status: "SETTLED", Amount: "250000", TxHash: "0x1"}}
	chain := []ChainEvent{{TaskID: "0xabc", Kind: "TaskCompleted", Amount: "250000", TxHash: "0x1", Block: 12}}
	report := Diff(local, chain, reportTime)
	if report.Status != "BALANCED" || report.MatchedCount != 1 || report.DriftCount != 0 || report.BlocksScanned != 12 {
		t.Fatalf("%+v", report)
	}
	if report.NetVolumeTusd8 != "0.250000" {
		t.Fatalf("volume %s", report.NetVolumeTusd8)
	}
}

func TestMissingLocalIsBackfilled(t *testing.T) {
	chain := []ChainEvent{{TaskID: "0xdef", Kind: "TaskRefunded", Amount: "100000", TxHash: "0x2", Block: 4}}
	report := Diff(nil, chain, reportTime)
	if report.BackfilledCount != 1 || report.Backfill[0].Source != "chain_backfill" || report.Backfill[0].Status != "REFUNDED" {
		t.Fatalf("%+v", report)
	}
	if report.Status != "BALANCED" {
		t.Fatalf("status %s", report.Status)
	}
}

func TestTamperedAmountIsDrift(t *testing.T) {
	local := []LocalRecord{{TaskID: "0xabc", Status: "COMPLETED", Amount: "1", TxHash: "0x1"}}
	chain := []ChainEvent{{TaskID: "0xabc", Kind: "TaskCompleted", Amount: "250000", TxHash: "0x1", Block: 9}}
	report := Diff(local, chain, reportTime)
	if report.Status != "DRIFT_DETECTED" || report.DriftCount != 1 || report.MatchedCount != 0 {
		t.Fatalf("%+v", report)
	}
}

var reportTime = time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
