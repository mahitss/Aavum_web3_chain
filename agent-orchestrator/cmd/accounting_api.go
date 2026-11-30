package main

import (
	"math/big"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/nexus402/agent-orchestrator/pkg/accounting"
	"github.com/nexus402/agent-orchestrator/pkg/types"
)

func (s *Server) handleAccountingExport(c *gin.Context) {
	from, to := parseWindow(c.Query("from"), c.Query("to"))
	tenantFilter := strings.TrimSpace(c.Query("tenantId"))
	centerFilter := strings.TrimSpace(c.Query("costCenter"))
	format := strings.TrimSpace(c.DefaultQuery("format", "summary"))
	events := s.journalEvents(from, to, tenantFilter, centerFilter)
	lines, err := accounting.Journal(events)
	if err != nil {
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	}
	switch format {
	case "csv":
		c.Header("Content-Disposition", `attachment; filename="nexus402-journal.csv"`)
		c.Data(http.StatusOK, "text/csv; charset=utf-8", []byte(accounting.CSV(lines)))
	case "jsonl":
		c.Header("Content-Disposition", `attachment; filename="nexus402-journal.jsonl"`)
		c.Data(http.StatusOK, "application/x-ndjson", []byte(accounting.JSONL(lines)))
	case "summary":
		summary, err := accounting.Summarize(lines)
		if err != nil {
			c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, summary)
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "format must be csv, jsonl, or summary"})
	}
}

func (s *Server) journalEvents(from, to time.Time, tenantID, costCenter string) []accounting.Event {
	s.jobsMu.RLock()
	defer s.jobsMu.RUnlock()
	var events []accounting.Event
	for _, job := range s.jobsHistory {
		event, ok := journalEvent(job)
		if !ok || !inWindow(event.SettledAt, from, to) {
			continue
		}
		if tenantID != "" && event.TenantID != tenantID {
			continue
		}
		if costCenter != "" && event.CostCenter != costCenter {
			continue
		}
		events = append(events, event)
	}
	return events
}

func journalEvent(job *types.TaskJob) (accounting.Event, bool) {
	if job == nil {
		return accounting.Event{}, false
	}
	amount := unitsOf(job.Amount)
	actual := amount
	if job.ActualAmount != "" {
		actual, _ = parseUnits(job.ActualAmount)
	}
	refund, _ := parseUnits(job.RefundedChange)
	event := accounting.Event{
		Service: job.Service, Scheme: job.Scheme, Locked: amount, Settled: actual, Refund: refund,
		TenantID: job.TenantID, TaskID: job.TaskId, TxHash: job.ClaimTxHash, SettledAt: job.SettledAt,
		GasTqday: "0.000000",
	}
	if event.Scheme == "" {
		event.Scheme = "exact"
	}
	switch job.Status {
	case "SETTLED", "COMPLETED":
		event.Kind = "settlement"
		if event.Locked == 0 {
			event.Locked = actual + refund
		}
		if event.Settled+event.Refund != event.Locked {
			event.Locked = event.Settled + event.Refund
		}
	case "REFUNDED":
		event.Kind = "refund"
		event.RefundReason = "timeout refund"
		if event.Locked == 0 {
			event.Locked = amount
		}
	case "REJECTED":
		event.Kind = "slash"
		event.RefundReason = "ERC-8183 slash"
		if event.Locked == 0 {
			event.Locked = amount
		}
	default:
		return accounting.Event{}, false
	}
	if event.Locked == 0 && event.Settled == 0 {
		return accounting.Event{}, false
	}
	return event, true
}

func unitsOf(value *big.Int) int64 {
	if value == nil {
		return 0
	}
	return value.Int64()
}

func parseWindow(fromRaw, toRaw string) (time.Time, time.Time) {
	from, _ := time.Parse(time.RFC3339, fromRaw)
	to, _ := time.Parse(time.RFC3339, toRaw)
	return from, to
}

func inWindow(when, from, to time.Time) bool {
	if when.IsZero() {
		return from.IsZero() && to.IsZero()
	}
	if !from.IsZero() && when.Before(from) {
		return false
	}
	if !to.IsZero() && when.After(to) {
		return false
	}
	return true
}

func parseUnits(value string) (int64, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, nil
	}
	whole, frac, _ := strings.Cut(value, ".")
	if strings.Contains(value, ".") {
		for len(frac) < 6 {
			frac += "0"
		}
		if len(frac) > 6 {
			frac = frac[:6]
		}
		value = whole + frac
	}
	var n int64
	for _, ch := range value {
		if ch < '0' || ch > '9' {
			return 0, nil
		}
		n = n*10 + int64(ch-'0')
	}
	return n, nil
}
