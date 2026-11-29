package replay

import (
	"context"
	"strings"
	"testing"

	"github.com/nexus402/agent-orchestrator/pkg/x402"
)

func TestValidReceiptPassesOffline(t *testing.T) {
	doc := sample(t, false)
	raw := mustJSON(t, doc)
	report, err := VerifyJSON(context.Background(), raw, "")
	if err != nil {
		t.Fatal(err)
	}
	if !report.Valid || !report.JCSDigestMatch || !report.ChainLinkValid || report.OnChainConfirmed {
		t.Fatalf("report = %+v", report)
	}
}

func TestTamperedAmountFailsDigest(t *testing.T) {
	doc := sample(t, true)
	doc.Receipt.PaymentIntent.Amount = "1"
	doc.Receipt.RefundClaim.Amount = "1"
	report := Verify(context.Background(), doc, "")
	if report.Valid || report.JCSDigestMatch {
		t.Fatalf("tampered amount was accepted: %+v", report)
	}
	if !report.ChainLinkValid {
		t.Fatalf("amount tamper should still leave the grant link intact: %+v", report)
	}
}

func TestBrokenParentDigestFailsLink(t *testing.T) {
	doc := sample(t, false)
	doc.Receipt.SettlementReceipt.GrantDigest = strings.Repeat("ab", 32)
	canonical, err := x402.Canonical(doc.Receipt)
	if err != nil {
		t.Fatal(err)
	}
	doc.Canonical = canonical
	doc.Digest = x402.DigestHex(canonical)
	report := Verify(context.Background(), doc, "")
	if !report.JCSDigestMatch || report.ChainLinkValid || report.Valid {
		t.Fatalf("broken parent link was not rejected: %+v", report)
	}
}

func sample(t *testing.T, refund bool) x402.ReceiptDocument {
	t.Helper()
	input := x402.ReceiptInput{
		Principal:    "0x1111111111111111111111111111111111111111",
		Agent:        "0x2222222222222222222222222222222222222222",
		ChainID:      44005,
		HourlyLimit:  "10000000",
		PerTaskLimit: "1000000",
		Nonce:        "intent-1",
		TaskID:       "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		Amount:       "300000",
		Scheme:       "exact",
		ResultHash:   "0xbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		LockTx:       "0xcccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc",
	}
	if refund {
		input.RefundTx = "0xdddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
		input.Reason = "quality reject"
	} else {
		input.SettleTx = "0xeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
	}
	doc, err := x402.BuildReceipt(input)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func mustJSON(t *testing.T, doc x402.ReceiptDocument) []byte {
	t.Helper()
	canonical, err := x402.Canonical(doc)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Replace(canonical, `"digest":"`+doc.Digest+`"`, `"receiptDigest":"`+doc.Digest+`"`, 1)
	return []byte(text)
}
