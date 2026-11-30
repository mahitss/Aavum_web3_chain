package accounting

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Event is one settled, refunded, or slashed task.
type Event struct {
	Kind          string
	Service       string
	Scheme        string
	Locked        int64
	Settled       int64
	Refund        int64
	GasTqday      string
	TenantID      string
	CostCenter    string
	TaskID        string
	TxHash        string
	ReceiptDigest string
	SettledAt     time.Time
	RefundReason  string
}

// Line is one balanced debit/credit pair.
type Line struct {
	DebitAccount     string `json:"debitAccount"`
	CreditAccount    string `json:"creditAccount"`
	AmountTusd8      string `json:"amountTusd8"`
	GasOverheadTqday string `json:"gasOverheadTqday"`
	TenantID         string `json:"tenantId"`
	CostCenter       string `json:"costCenter"`
	TaskID           string `json:"taskId"`
	Scheme           string `json:"scheme"`
	TxHash           string `json:"txHash"`
	JCSReceiptDigest string `json:"jcsReceiptDigest"`
	SettledAtUTC     string `json:"settledAtUtc"`
	RefundReason     string `json:"refundReason,omitempty"`
	units            int64
}

// Summary aggregates a balanced journal.
type Summary struct {
	Balanced     bool              `json:"balanced"`
	DebitTusd8   string            `json:"debitTusd8"`
	CreditTusd8  string            `json:"creditTusd8"`
	Rows         int               `json:"rows"`
	ByCostCenter map[string]string `json:"byCostCenter"`
	ByTenant     map[string]string `json:"byTenant"`
	ByService    map[string]string `json:"byService"`
	UptoSavings  string            `json:"uptoSavingsTusd8"`
}

// Journal builds double-entry lines and rejects an unbalanced set.
func Journal(events []Event) ([]Line, error) {
	var lines []Line
	for _, event := range events {
		built, err := linesFor(event)
		if err != nil {
			return nil, err
		}
		lines = append(lines, built...)
	}
	if err := TrialBalance(lines); err != nil {
		return nil, err
	}
	return lines, nil
}

func linesFor(event Event) ([]Line, error) {
	switch event.Scheme {
	case "exact", "upto", "batch-settlement", "auth-capture":
	default:
		return nil, fmt.Errorf("scheme %s is not an x402 settlement scheme", event.Scheme)
	}
	if event.Locked < 0 || event.Settled < 0 || event.Refund < 0 {
		return nil, fmt.Errorf("amounts cannot be negative")
	}
	kind := event.Kind
	if kind == "" {
		kind = "settlement"
	}
	var lines []Line
	if event.Locked > 0 {
		lines = append(lines, pair(event, "Assets:Escrow:Pending", "Assets:Treasury:tUSD8", event.Locked, ""))
	}
	switch kind {
	case "settlement":
		if event.Settled+event.Refund != event.Locked && event.Locked > 0 {
			return nil, fmt.Errorf("settlement does not consume the locked amount")
		}
		if event.Settled > 0 {
			service := event.Service
			if service == "" {
				service = "unspecified"
			}
			lines = append(lines, pair(event, "Expenses:AI-Compute:"+service, "Assets:Escrow:Pending", event.Settled, ""))
		}
		if event.Refund > 0 {
			lines = append(lines, pair(event, "Assets:Treasury:tUSD8", "Assets:Escrow:Pending", event.Refund, "upto change"))
		}
	case "refund", "slash":
		amount := event.Refund
		if amount == 0 {
			amount = event.Locked
		}
		reason := event.RefundReason
		if kind == "slash" && reason == "" {
			reason = "ERC-8183 slash"
		}
		if kind == "refund" && reason == "" {
			reason = "timeout refund"
		}
		lines = append(lines, pair(event, "Assets:Treasury:tUSD8", "Assets:Escrow:Pending", amount, reason))
	default:
		return nil, fmt.Errorf("unknown journal kind %s", kind)
	}
	return lines, nil
}

func pair(event Event, debit, credit string, units int64, reason string) Line {
	when := ""
	if !event.SettledAt.IsZero() {
		when = event.SettledAt.UTC().Format(time.RFC3339)
	}
	note := reason
	if note == "" {
		note = event.RefundReason
	}
	return Line{
		DebitAccount: debit, CreditAccount: credit, AmountTusd8: formatTusd8(units),
		GasOverheadTqday: event.GasTqday, TenantID: event.TenantID, CostCenter: event.CostCenter,
		TaskID: event.TaskID, Scheme: event.Scheme, TxHash: event.TxHash, JCSReceiptDigest: event.ReceiptDigest,
		SettledAtUTC: when, RefundReason: note, units: units,
	}
}

// TrialBalance fails when debits and credits diverge.
func TrialBalance(lines []Line) error {
	var debit, credit int64
	for _, line := range lines {
		units := line.units
		if units == 0 {
			parsed, err := parseTusd8(line.AmountTusd8)
			if err != nil {
				return err
			}
			units = parsed
		}
		if line.DebitAccount != "" {
			debit += units
		}
		if line.CreditAccount != "" {
			credit += units
		}
	}
	if debit != credit {
		return fmt.Errorf("trial balance drift: debits %s credits %s", formatTusd8(debit), formatTusd8(credit))
	}
	return nil
}

// Summarize groups a balanced journal.
func Summarize(lines []Line) (Summary, error) {
	if err := TrialBalance(lines); err != nil {
		return Summary{}, err
	}
	var total int64
	var savings int64
	byCost := map[string]int64{}
	byTenant := map[string]int64{}
	byService := map[string]int64{}
	for _, line := range lines {
		units := line.units
		if units == 0 {
			units, _ = parseTusd8(line.AmountTusd8)
		}
		total += units
		if strings.HasPrefix(line.DebitAccount, "Expenses:") {
			byCost[blank(line.CostCenter)] += units
			byTenant[blank(line.TenantID)] += units
			service := strings.TrimPrefix(line.DebitAccount, "Expenses:AI-Compute:")
			byService[service] += units
		}
		if line.RefundReason == "upto change" {
			savings += units
		}
	}
	return Summary{
		Balanced: true, DebitTusd8: formatTusd8(total), CreditTusd8: formatTusd8(total), Rows: len(lines),
		ByCostCenter: formatMap(byCost), ByTenant: formatMap(byTenant), ByService: formatMap(byService),
		UptoSavings: formatTusd8(savings),
	}, nil
}

// CSV renders QuickBooks-style columns.
func CSV(lines []Line) string {
	var b strings.Builder
	b.WriteString("Date,Debit Account,Credit Account,Amount,Gas Overhead tQDAY,Tenant,Cost Center,Task,Scheme,Tx Hash,Receipt Digest,Memo\n")
	for _, line := range lines {
		fmt.Fprintf(&b, "%s,%s,%s,%s,%s,%s,%s,%s,%s,%s,%s,%s\n",
			csv(line.SettledAtUTC), csv(line.DebitAccount), csv(line.CreditAccount), csv(line.AmountTusd8),
			csv(line.GasOverheadTqday), csv(line.TenantID), csv(line.CostCenter), csv(line.TaskID), csv(line.Scheme),
			csv(line.TxHash), csv(line.JCSReceiptDigest), csv(line.RefundReason))
	}
	return b.String()
}

// JSONL renders one journal object per line.
func JSONL(lines []Line) string {
	var b strings.Builder
	for _, line := range lines {
		line.units = 0
		raw, _ := json.Marshal(line)
		b.Write(raw)
		b.WriteByte('\n')
	}
	return b.String()
}

func formatMap(values map[string]int64) map[string]string {
	out := map[string]string{}
	for key, value := range values {
		out[key] = formatTusd8(value)
	}
	return out
}

func blank(value string) string {
	if strings.TrimSpace(value) == "" {
		return "unassigned"
	}
	return value
}

func csv(value string) string {
	if strings.ContainsAny(value, ",\"\n") {
		return `"` + strings.ReplaceAll(value, `"`, `""`) + `"`
	}
	return value
}

func parseTusd8(value string) (int64, error) {
	value = strings.TrimSpace(value)
	whole, frac, _ := strings.Cut(value, ".")
	if whole == "" {
		whole = "0"
	}
	for len(frac) < 6 {
		frac += "0"
	}
	if len(frac) > 6 {
		frac = frac[:6]
	}
	var n int64
	for _, ch := range whole + frac {
		if ch < '0' || ch > '9' {
			return 0, fmt.Errorf("amount is not tUSD8")
		}
		n = n*10 + int64(ch-'0')
	}
	return n, nil
}

func formatTusd8(units int64) string {
	if units < 0 {
		units = 0
	}
	return fmt.Sprintf("%d.%06d", units/1_000_000, units%1_000_000)
}
