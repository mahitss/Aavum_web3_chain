package replay

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/nexus402/agent-orchestrator/pkg/x402"
)

// Report is the offline audit of one exported receipt bundle.
type Report struct {
	Valid            bool     `json:"valid"`
	JCSDigestMatch   bool     `json:"jcsDigestMatch"`
	ChainLinkValid   bool     `json:"chainLinkValid"`
	OnChainConfirmed bool     `json:"onChainConfirmed"`
	Errors           []string `json:"errors,omitempty"`
}

// Verify re-canonicalizes a receipt, checks the grant-intent-settlement links,
// and asks rpcURL for transaction receipts when that URL is set and the bundle has hashes.
func Verify(ctx context.Context, doc x402.ReceiptDocument, rpcURL string) Report {
	report := Report{}
	var problems []string

	canonical, err := x402.Canonical(doc.Receipt)
	if err != nil {
		problems = append(problems, err.Error())
	} else {
		digest := x402.DigestHex(canonical)
		embedded := normalizeDigest(doc.Digest)
		report.JCSDigestMatch = embedded != "" && embedded == digest
		if !report.JCSDigestMatch {
			problems = append(problems, "receipt digest does not match the recomputed JCS form")
		}
		if doc.Canonical != "" && doc.Canonical != canonical {
			report.JCSDigestMatch = false
			problems = append(problems, "embedded canonical string does not match the recomputed JCS form")
		}
	}

	linked, linkErr := chainLinked(doc)
	report.ChainLinkValid = linked
	if linkErr != "" {
		problems = append(problems, linkErr)
	}

	rpcURL = strings.TrimSpace(rpcURL)
	hashes := txHashes(doc)
	switch {
	case rpcURL == "" || len(hashes) == 0:
		report.OnChainConfirmed = false
	default:
		confirmed, chainErr := confirmHashes(ctx, rpcURL, hashes)
		report.OnChainConfirmed = confirmed
		if chainErr != "" {
			problems = append(problems, chainErr)
		}
	}

	report.Valid = report.JCSDigestMatch && report.ChainLinkValid && (rpcURL == "" || len(hashes) == 0 || report.OnChainConfirmed)
	if len(problems) > 0 {
		report.Errors = problems
	}
	return report
}

// VerifyJSON accepts a ReceiptDocument, a receiptDigest alias, or a bare chain receipt.
func VerifyJSON(ctx context.Context, raw []byte, rpcURL string) (Report, error) {
	doc, err := Parse(raw)
	if err != nil {
		return Report{Errors: []string{err.Error()}}, err
	}
	return Verify(ctx, doc, rpcURL), nil
}

// Parse reads an exported bundle. digest and receiptDigest are both accepted.
func Parse(raw []byte) (x402.ReceiptDocument, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return x402.ReceiptDocument{}, fmt.Errorf("receipt bundle is empty")
	}
	var packed struct {
		x402.ReceiptDocument
		ReceiptDigest string          `json:"receiptDigest"`
		Receipt       json.RawMessage `json:"receipt"`
	}
	if err := json.Unmarshal(raw, &packed); err != nil {
		return x402.ReceiptDocument{}, fmt.Errorf("receipt bundle is not JSON")
	}
	doc := packed.ReceiptDocument
	if packed.ReceiptDigest != "" {
		doc.Digest = packed.ReceiptDigest
	}
	if len(bytes.TrimSpace(packed.Receipt)) > 0 && string(bytes.TrimSpace(packed.Receipt)) != "null" {
		if err := json.Unmarshal(packed.Receipt, &doc.Receipt); err != nil {
			return x402.ReceiptDocument{}, fmt.Errorf("receipt object is not JSON")
		}
	}
	if doc.Receipt.DelegationGrant.Kind == "" && doc.Receipt.PaymentIntent.Kind == "" {
		var bare x402.ChainReceipt
		if err := json.Unmarshal(raw, &bare); err != nil || bare.DelegationGrant.Kind == "" {
			return x402.ReceiptDocument{}, fmt.Errorf("receipt bundle is missing the receipt object")
		}
		doc.Receipt = bare
	}
	return doc, nil
}

func chainLinked(doc x402.ReceiptDocument) (bool, string) {
	grant := doc.Receipt.DelegationGrant
	stored := normalizeDigest(grant.Digest)
	grant.Digest = ""
	canonical, err := x402.Canonical(grant)
	if err != nil {
		return false, err.Error()
	}
	recomputed := x402.DigestHex(canonical)
	if stored == "" || stored != recomputed {
		return false, "delegation grant digest does not match the grant body"
	}
	intent := doc.Receipt.PaymentIntent
	if normalizeDigest(intent.GrantDigest) != recomputed {
		return false, "payment intent is not bound to the delegation grant"
	}
	if doc.TaskID != "" && !sameHex(doc.TaskID, intent.TaskID) {
		return false, "receipt task id does not match the payment intent"
	}
	settlement := doc.Receipt.SettlementReceipt
	refund := doc.Receipt.RefundClaim
	if settlement == nil && refund == nil {
		return false, "receipt has neither a settlement nor a refund claim"
	}
	if settlement != nil {
		if normalizeDigest(settlement.GrantDigest) != recomputed || settlement.IntentNonce != intent.Nonce || !sameHex(settlement.TaskID, intent.TaskID) {
			return false, "settlement receipt is not bound to the payment intent"
		}
	}
	if refund != nil {
		if normalizeDigest(refund.GrantDigest) != recomputed || refund.IntentNonce != intent.Nonce || !sameHex(refund.TaskID, intent.TaskID) {
			return false, "refund claim is not bound to the payment intent"
		}
		if refund.Amount != "" && intent.Amount != "" && refund.Amount != intent.Amount {
			return false, "refund amount does not match the payment intent"
		}
	}
	return true, ""
}

func txHashes(doc x402.ReceiptDocument) []string {
	var out []string
	add := func(value string) {
		value = strings.TrimSpace(value)
		if !txHashPattern(value) {
			return
		}
		for _, existing := range out {
			if strings.EqualFold(existing, value) {
				return
			}
		}
		out = append(out, value)
	}
	add(doc.LockTx)
	add(doc.SettleTx)
	add(doc.RefundTx)
	if doc.Receipt.SettlementReceipt != nil {
		add(doc.Receipt.SettlementReceipt.TxHash)
	}
	if doc.Receipt.RefundClaim != nil {
		add(doc.Receipt.RefundClaim.TxHash)
	}
	return out
}

func confirmHashes(ctx context.Context, rpcURL string, hashes []string) (bool, string) {
	client := &http.Client{Timeout: 8 * time.Second}
	for _, hash := range hashes {
		ok, err := receiptMined(ctx, client, rpcURL, hash)
		if err != nil {
			return false, err.Error()
		}
		if !ok {
			return false, "transaction " + hash + " is not a successful receipt"
		}
	}
	return true, ""
}

func receiptMined(ctx context.Context, client *http.Client, rpcURL, hash string) (bool, error) {
	body := []byte(`{"jsonrpc":"2.0","id":1,"method":"eth_getTransactionReceipt","params":["` + hash + `"]}`)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, rpcURL, bytes.NewReader(body))
	if err != nil {
		return false, err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return false, fmt.Errorf("rpc request failed: %w", err)
	}
	defer response.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return false, err
	}
	if response.StatusCode != http.StatusOK {
		return false, fmt.Errorf("rpc returned HTTP %d", response.StatusCode)
	}
	var decoded struct {
		Result *struct {
			Status string `json:"status"`
		} `json:"result"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(payload, &decoded); err != nil {
		return false, fmt.Errorf("rpc response is not JSON")
	}
	if decoded.Error != nil {
		return false, fmt.Errorf("rpc error: %s", decoded.Error.Message)
	}
	if decoded.Result == nil {
		return false, nil
	}
	return decoded.Result.Status == "0x1", nil
}

func normalizeDigest(value string) string {
	value = strings.TrimSpace(strings.ToLower(value))
	value = strings.TrimPrefix(value, "0x")
	return value
}

func sameHex(left, right string) bool {
	return strings.EqualFold(strings.TrimSpace(left), strings.TrimSpace(right))
}

func txHashPattern(value string) bool {
	if len(value) != 66 || (!strings.HasPrefix(value, "0x") && !strings.HasPrefix(value, "0X")) {
		return false
	}
	for _, char := range value[2:] {
		switch {
		case char >= '0' && char <= '9':
		case char >= 'a' && char <= 'f':
		case char >= 'A' && char <= 'F':
		default:
			return false
		}
	}
	return true
}
