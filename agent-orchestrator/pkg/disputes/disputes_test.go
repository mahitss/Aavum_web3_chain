package disputes

import "testing"

func TestDigestIsStableForTimeoutAndSlash(t *testing.T) {
	timeout := sample(TimeoutRefund)
	slash := sample(QualitySlash)
	slash.RejectTxHash = "0xreject"
	slash.EvaluatorSignature = "0xsig"
	first, err := Build(timeout)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Build(timeout)
	if err != nil || second.BundleDigest != first.BundleDigest || second.Canonical != first.Canonical {
		t.Fatalf("digest drifted")
	}
	if first.Bundle.PromptHash == "" || first.Bundle.PaymentRequired == "" || len(first.Bundle.Spans) != 1 {
		t.Fatalf("timeout bundle incomplete: %+v", first.Bundle)
	}
	slashed, err := Build(slash)
	if err != nil {
		t.Fatal(err)
	}
	if slashed.BundleDigest == first.BundleDigest || slashed.Bundle.EvaluatorSignature == "" || slashed.Bundle.RejectTxHash == "" {
		t.Fatal("slash bundle did not stay distinct and complete")
	}
	if _, err = Build(Bundle{DisputeReason: "OTHER"}); err == nil {
		t.Fatal("incomplete bundle was accepted")
	}
}

func sample(reason string) Bundle {
	return Bundle{
		TaskID: "task-1", TenantID: "research-agent", WorkerAddress: "0xworker",
		ERC8004AgentID: "7", DisputeReason: reason, PaymentRequired: "eyJwYXltZW50IjoicmVxdWlyZWQifQ",
		PromptHash: "abc", LockTxHash: "0xlock", RefundTxHash: "0xrefund",
		Spans: []Span{{Name: "worker_timeout", Service: "worker", DurationMs: 1200, Status: "ERROR"}},
	}
}
