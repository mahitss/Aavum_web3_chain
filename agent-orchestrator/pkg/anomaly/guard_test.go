package anomaly

import (
	"math/big"
	"testing"
	"time"
)

func TestFourthIdenticalPromptIsBlocked(t *testing.T) {
	guard := New(2)
	now := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)
	guard.now = func() time.Time { return now }
	for i := 0; i < 3; i++ {
		if err := guard.AllowPrompt("ai_synthesis", "same prompt", false); err != nil {
			t.Fatalf("prompt %d: %v", i, err)
		}
	}
	if err := guard.AllowPrompt("ai_synthesis", "same prompt", false); err == nil || err.Error() != "ANOMALY_LOOP_DETECTED" {
		t.Fatalf("expected loop block, got %v", err)
	}
	if err := guard.AllowPrompt("ai_synthesis", "same prompt", true); err != nil {
		t.Fatalf("override: %v", err)
	}
	stats := guard.Stats()
	if stats.BlockedLoops != 1 || stats.EstimatedGasSavedWei != "50000000000000000" {
		t.Fatalf("stats %#v", stats)
	}
}

func TestPriceAboveTwiceMedianIsBlocked(t *testing.T) {
	guard := New(2)
	base := big.NewInt(250_000)
	for i := 0; i < 3; i++ {
		if err := guard.AllowPrice("ai_synthesis", base); err != nil {
			t.Fatal(err)
		}
	}
	if err := guard.AllowPrice("ai_synthesis", big.NewInt(500_000)); err != nil {
		t.Fatalf("2x quote should pass: %v", err)
	}
	if err := guard.AllowPrice("web_brief", big.NewInt(1_000_000)); err != nil {
		t.Fatalf("new service has no baseline: %v", err)
	}
	if err := guard.AllowPrice("ai_synthesis", big.NewInt(500_001)); err == nil || err.Error() != "ANOMALY_PRICE_SPIKE" {
		t.Fatalf("expected price spike, got %v", err)
	}
	if guard.Stats().BlockedPriceSpikes != 1 {
		t.Fatalf("spikes %d", guard.Stats().BlockedPriceSpikes)
	}
}
