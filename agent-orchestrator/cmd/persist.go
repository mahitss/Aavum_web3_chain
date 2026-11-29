package main

import (
	"encoding/json"
	"strings"

	"github.com/nexus402/agent-orchestrator/pkg/audit"
	"github.com/nexus402/agent-orchestrator/pkg/reconcile"
	"github.com/nexus402/agent-orchestrator/pkg/store"
	"github.com/nexus402/agent-orchestrator/pkg/types"
	"github.com/nexus402/agent-orchestrator/pkg/x402"
)

func (s *Server) saveJob(job *types.TaskJob) {
	if s.db == nil || job == nil || job.ID == "" {
		return
	}
	raw, err := json.Marshal(job)
	if err != nil {
		return
	}
	_ = s.db.Put("job", job.ID, string(raw))
	if job.Trace != nil && job.TaskId != "" {
		if trace, err := json.Marshal(job.Trace); err == nil {
			_ = s.db.Put("trace", strings.ToLower(job.TaskId), string(trace))
		}
	}
}

func (s *Server) saveReceipt(doc x402.ReceiptDocument) {
	if s.db == nil || doc.TaskID == "" {
		return
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		return
	}
	_ = s.db.Put("receipt", strings.ToLower(doc.TaskID), string(raw))
}

func (s *Server) loadDurable() {
	if s.db == nil {
		return
	}
	rows, err := s.db.List("job")
	if err == nil {
		for _, row := range rows {
			var job types.TaskJob
			if json.Unmarshal([]byte(row), &job) == nil && job.ID != "" {
				s.jobsHistory = append(s.jobsHistory, &job)
			}
		}
	}
	rows, err = s.db.List("receipt")
	if err == nil {
		for _, row := range rows {
			var doc x402.ReceiptDocument
			if json.Unmarshal([]byte(row), &doc) == nil && doc.TaskID != "" {
				s.receipts[strings.ToLower(doc.TaskID)] = doc
				s.receiptOrder = append(s.receiptOrder, strings.ToLower(doc.TaskID))
			}
		}
	}
	rows, err = s.db.List("audit")
	if err == nil && s.auditLog != nil {
		var entries []audit.Entry
		for _, row := range rows {
			var entry audit.Entry
			if json.Unmarshal([]byte(row), &entry) == nil && entry.Seq > 0 {
				entries = append(entries, entry)
			}
		}
		s.auditLog.Restore(entries)
	}
}

func (s *Server) localLedger() []reconcile.LocalRecord {
	s.jobsMu.RLock()
	defer s.jobsMu.RUnlock()
	var rows []reconcile.LocalRecord
	for _, job := range s.jobsHistory {
		if job == nil || job.TaskId == "" {
			continue
		}
		amount := ""
		if job.Amount != nil {
			amount = job.Amount.String()
		}
		tx := job.ClaimTxHash
		if tx == "" {
			tx = job.LockTxHash
		}
		rows = append(rows, reconcile.LocalRecord{TaskID: job.TaskId, Status: job.Status, Amount: amount, TxHash: tx})
	}
	return rows
}

func storageLabel(db *store.DB) string {
	if db == nil {
		return "In-Memory"
	}
	return "SQLite WAL"
}

func openLedger(path string) *store.DB {
	db, err := store.Open(path)
	if err != nil {
		return nil
	}
	return db
}
