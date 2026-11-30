package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/nexus402/agent-orchestrator/pkg/backup"
	"github.com/nexus402/agent-orchestrator/pkg/store"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: nexus-backup backup | restore <file> --verify-only")
		os.Exit(2)
	}
	key := os.Getenv("NEXUS_BACKUP_KEY")
	if key == "" {
		fmt.Fprintln(os.Stderr, "NEXUS_BACKUP_KEY is unset")
		os.Exit(1)
	}
	switch os.Args[1] {
	case "backup":
		dir := os.Getenv("NEXUS_BACKUP_DIR")
		if dir == "" {
			dir = "backups"
		}
		if err := snapshotOne("orchestrator", envOrEmpty("NEXUS_DB_PATH"), dir, key); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if err := snapshotOne("worker", envOrEmpty("NEXUS_WORKER_DB_PATH"), dir, key); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	case "restore":
		if len(os.Args) < 3 {
			fmt.Fprintln(os.Stderr, "usage: nexus-backup restore <encrypted-archive> [--verify-only]")
			os.Exit(2)
		}
		verifyOnly := len(os.Args) >= 4 && os.Args[3] == "--verify-only"
		if err := backup.Restore(os.Args[2], key, os.Getenv("NEXUS_DB_PATH"), !verifyOnly); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println("PRAGMA integrity_check == ok")
		fmt.Println("audit chain intact")
		if !verifyOnly {
			fmt.Println("restored database swapped into place")
		}
	default:
		fmt.Fprintln(os.Stderr, "unknown command")
		os.Exit(2)
	}
}

func snapshotOne(label, path, dir, key string) error {
	if path == "" {
		path = filepath.Join(dir, label+".db")
	}
	db, err := store.Open(path)
	if err != nil || db == nil {
		return fmt.Errorf("open %s: %v", path, err)
	}
	defer db.Close()
	result, err := backup.Snapshot(db, label, dir, key, "")
	if err != nil {
		return err
	}
	fmt.Printf("%s %s %s\n", label, result.SnapshotFile, result.SHA256)
	return nil
}

func envOrEmpty(name string) string {
	return os.Getenv(name)
}
