package reconcile

import (
	"strings"
	"time"
)

// ChainEvent is one decoded NexusEscrow log.
type ChainEvent struct {
	TaskID string
	Kind   string
	Amount string
	TxHash string
	Block  uint64
}

// LocalRecord is one off-chain ledger row.
type LocalRecord struct {
	TaskID string
	Status string
	Amount string
	TxHash string
	Source string
}

// Report is the public reconciliation result.
type Report struct {
	Status          string    `json:"status"`
	BlocksScanned   uint64    `json:"blocksScanned"`
	MatchedCount    int       `json:"matchedCount"`
	BackfilledCount int       `json:"backfilledCount"`
	DriftCount      int       `json:"driftCount"`
	NetVolumeTusd8  string    `json:"netVolumeTusd8"`
	LastRunAt       time.Time `json:"lastRunAt"`
	LastBlock       uint64    `json:"lastBlock"`
	Backfill        []LocalRecord
	Drift           []LocalRecord
}

// Diff compares local rows with chain logs. It does not talk to a network.
func Diff(local []LocalRecord, chain []ChainEvent, now time.Time) Report {
	report := Report{Status: "BALANCED", LastRunAt: now, NetVolumeTusd8: "0"}
	terminals := map[string]ChainEvent{}
	var volume uint64
	for _, event := range chain {
		if event.Block > report.BlocksScanned {
			report.BlocksScanned = event.Block
			report.LastBlock = event.Block
		}
		status, ok := terminalStatus(event.Kind)
		if !ok {
			continue
		}
		terminals[strings.ToLower(event.TaskID)] = ChainEvent{
			TaskID: event.TaskID, Kind: status, Amount: event.Amount, TxHash: event.TxHash, Block: event.Block,
		}
		if status == "COMPLETED" {
			volume += parseUnits(event.Amount)
		}
	}
	report.NetVolumeTusd8 = formatUnits(volume)
	seen := map[string]bool{}
	for _, row := range local {
		id := strings.ToLower(row.TaskID)
		seen[id] = true
		onChain, ok := terminals[id]
		if !ok {
			if row.Status == "COMPLETED" || row.Status == "SETTLED" || row.Status == "REFUNDED" || row.Status == "REJECTED" {
				report.DriftCount++
				report.Drift = append(report.Drift, row)
			}
			continue
		}
		if !sameMoney(row, onChain) {
			report.DriftCount++
			report.Drift = append(report.Drift, row)
			continue
		}
		report.MatchedCount++
	}
	for id, event := range terminals {
		if seen[id] {
			continue
		}
		report.BackfilledCount++
		report.Backfill = append(report.Backfill, LocalRecord{
			TaskID: event.TaskID, Status: event.Kind, Amount: event.Amount, TxHash: event.TxHash, Source: "chain_backfill",
		})
	}
	if report.DriftCount > 0 {
		report.Status = "DRIFT_DETECTED"
	}
	return report
}

func terminalStatus(kind string) (string, bool) {
	switch strings.ToLower(kind) {
	case "taskcompleted", "taskcompletedmetered", "voucherbatchsettled", "completed", "settled":
		return "COMPLETED", true
	case "taskrefunded", "refunded":
		return "REFUNDED", true
	case "taskrejected", "rejected":
		return "REJECTED", true
	default:
		return "", false
	}
}

func sameMoney(local LocalRecord, chain ChainEvent) bool {
	if !statusAgrees(local.Status, chain.Kind) {
		return false
	}
	if local.Amount != "" && chain.Amount != "" && local.Amount != chain.Amount {
		return false
	}
	if local.TxHash != "" && chain.TxHash != "" && !strings.EqualFold(local.TxHash, chain.TxHash) {
		return false
	}
	return true
}

func statusAgrees(local, chain string) bool {
	local = strings.ToUpper(local)
	if chain == "COMPLETED" && (local == "COMPLETED" || local == "SETTLED") {
		return true
	}
	return local == chain
}

func parseUnits(raw string) uint64 {
	var n uint64
	for _, ch := range raw {
		if ch < '0' || ch > '9' {
			return 0
		}
		n = n*10 + uint64(ch-'0')
	}
	return n
}

func formatUnits(n uint64) string {
	if n == 0 {
		return "0"
	}
	whole := n / 1_000_000
	frac := n % 1_000_000
	return itoa(whole) + "." + leftPad(itoa(frac), 6)
}

func itoa(n uint64) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

func leftPad(value string, width int) string {
	for len(value) < width {
		value = "0" + value
	}
	return value
}

// ChainStatus maps a getTask status byte onto a terminal job status.
func ChainStatus(code uint8) (string, bool) {
	switch code {
	case 2:
		return "COMPLETED", true
	case 3:
		return "REFUNDED", true
	case 6:
		return "REJECTED", true
	default:
		return "", false
	}
}
