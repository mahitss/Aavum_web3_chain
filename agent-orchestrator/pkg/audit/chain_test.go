package audit

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestTamperBreaksAtThatSequence(t *testing.T) {
	chain := New("")
	for i, event := range []string{"anomaly.loop", "anomaly.price", "session.rotated"} {
		if _, err := chain.Append(event, "guard", "", map[string]int{"n": i}); err != nil {
			t.Fatal(err)
		}
	}
	ok := chain.Verify()
	if !ok.Intact || ok.EntriesVerified != 3 || ok.HeadHash == "" {
		t.Fatalf("intact chain = %+v", ok)
	}
	lines := make([]string, 3)
	entries := chain.Entries(0)
	for i, entry := range entries {
		raw, err := json.Marshal(entry)
		if err != nil {
			t.Fatal(err)
		}
		lines[i] = string(raw)
	}
	lines[1] = strings.Replace(lines[1], entries[1].PayloadHash, strings.Repeat("ab", 32), 1)
	broken := VerifyLines(lines)
	if broken.Intact || broken.BrokenAt != 2 {
		t.Fatalf("modified line = %+v", broken)
	}
	deleted := []string{lines[0], lines[2]}
	gap := VerifyLines(deleted)
	if gap.Intact || gap.BrokenAt != 2 {
		t.Fatalf("deleted line = %+v", gap)
	}
}
