package backup

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/nexus402/agent-orchestrator/pkg/audit"
	"github.com/nexus402/agent-orchestrator/pkg/store"
)

func TestSnapshotRoundTripRestoresAnIntactChain(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "ledger.db")
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	chain := audit.New("")
	entry, err := chain.Append("session.rotated", "test", "", map[string]string{"n": "1"})
	if err != nil {
		t.Fatal(err)
	}
	raw := mustJSON(t, entry)
	if err := db.Put("audit", "1", raw); err != nil {
		t.Fatal(err)
	}
	result, err := Snapshot(db, "orchestrator", filepath.Join(dir, "backups"), "test-backup-key", entry.EntryHash)
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	if !result.Encrypted || result.SHA256 == "" {
		t.Fatalf("%+v", result)
	}
	if err := VerifyFile(result.SnapshotFile, "test-backup-key"); err != nil {
		t.Fatal(err)
	}
	blob, err := os.ReadFile(result.SnapshotFile)
	if err != nil {
		t.Fatal(err)
	}
	blob[len(blob)-1] ^= 0xff
	tampered := filepath.Join(dir, "tampered.nxbak")
	if err := os.WriteFile(tampered, blob, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := VerifyFile(tampered, "test-backup-key"); err == nil {
		t.Fatal("tampered snapshot was accepted")
	}
	dest := filepath.Join(dir, "swapped.db")
	if err := Restore(result.SnapshotFile, "test-backup-key", dest, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dest); err != nil {
		t.Fatal(err)
	}
}

func mustJSON(t *testing.T, entry audit.Entry) string {
	t.Helper()
	raw, err := json.Marshal(entry)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}
