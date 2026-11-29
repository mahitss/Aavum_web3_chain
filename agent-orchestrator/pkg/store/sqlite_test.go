package store

import (
	"path/filepath"
	"testing"
)

func TestWALSurvivesReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "orchestrator.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Put("job", "job-1", `{"id":"job-1","status":"PENDING"}`); err != nil {
		t.Fatal(err)
	}
	if err := db.Put("audit", "1", `{"seq":1}`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	body, ok, err := reopened.Get("job", "job-1")
	if err != nil || !ok || body == "" {
		t.Fatalf("job reload ok=%v err=%v body=%s", ok, err, body)
	}
	rows, err := reopened.List("audit")
	if err != nil || len(rows) != 1 {
		t.Fatalf("audit rows=%v err=%v", rows, err)
	}
}

func TestUnsetPathStaysMemory(t *testing.T) {
	db, err := Open("")
	if err != nil || db != nil {
		t.Fatalf("db=%v err=%v", db, err)
	}
}
