package policy

import (
	"math/big"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
)

func TestQuoteAboveThresholdRequiresApprovalWithoutConsuming(t *testing.T) {
	raw := strings.Replace(fixture("", ""), "requireEvaluatorAboveTusd8: 0.15", "requireEvaluatorAboveTusd8: 0.15\n  requireApprovalAboveTusd8: 0.30\n  approvalTtlSeconds: 120", 1)
	engine := mustPolicy(t, raw)
	held := engine.Evaluate(consuming("chain_audit", "0.40", "exact", 9000))
	if held.Action != "REQUIRE_APPROVAL" || held.Allowed || held.ApprovalTTLSeconds != 120 || engine.Inflight() != 0 {
		t.Fatalf("%+v inflight %d", held, engine.Inflight())
	}
	denied := engine.Evaluate(consuming("chain_audit", "1.80", "exact", 9000))
	if denied.Action != "DENY" || denied.Allowed {
		t.Fatalf("over cap = %+v", denied)
	}
}

func TestRepoPolicyLoads(t *testing.T) {
	if _, err := Load("../../../nexus402.policy.yaml"); err != nil {
		t.Fatal(err)
	}
}

func TestDenylistBeatsEveryLaterRule(t *testing.T) {
	worker := common.HexToAddress("0x52908400098527886e0f7030069857d2e4169ee7").Hex()
	engine := mustPolicy(t, fixture(worker, worker))
	decision := engine.Evaluate(Request{
		Service:          "web_brief",
		Quote:            tusd("0.10"),
		Scheme:           "exact",
		Worker:           worker,
		ReliabilityBps:   10000,
		ReliabilityKnown: true,
		HasPassport:      true,
		Consume:          true,
	})
	if decision.Allowed || decision.MatchedRule != "workerDenylist" {
		t.Fatalf("decision = %+v", decision)
	}
	if decision.Steps[0].Name != StepDenylist || decision.Steps[0].Status != "DENY" {
		t.Fatalf("steps = %+v", decision.Steps)
	}
	for _, step := range decision.Steps[1:] {
		if step.Status != "SKIP" {
			t.Fatalf("later step was evaluated: %+v", decision.Steps)
		}
	}
	if engine.Inflight() != 0 {
		t.Fatalf("denylist consumed an escrow slot: %d", engine.Inflight())
	}
}

func TestOrgPauseDeniesBeforeRateAndService(t *testing.T) {
	engine := mustPolicy(t, fixture("", ""))
	decision := engine.Evaluate(pausedRequest())
	if decision.Allowed || decision.MatchedRule != "orgPause" {
		t.Fatalf("decision = %+v", decision)
	}
	if decision.Steps[0].Status != "ALLOW" || decision.Steps[1].Name != StepOrgPause || decision.Steps[1].Status != "DENY" {
		t.Fatalf("steps = %+v", decision.Steps)
	}
}

func TestRateLimitAndInflightCaps(t *testing.T) {
	engine := mustPolicy(t, rateFixture(2, 1))
	first := engine.Evaluate(consuming("web_brief", "0.10", "exact", 9000))
	if !first.Allowed {
		t.Fatal(first.Reason)
	}
	second := engine.Evaluate(consuming("web_brief", "0.10", "exact", 9000))
	if second.Allowed || second.MatchedRule != "rateLimits.maxConcurrentEscrows" {
		t.Fatalf("second = %+v", second)
	}
	engine.Release()
	third := engine.Evaluate(consuming("web_brief", "0.10", "exact", 9000))
	if !third.Allowed {
		t.Fatal(third.Reason)
	}
	fourth := engine.Evaluate(consuming("web_brief", "0.10", "exact", 9000))
	if fourth.Allowed || fourth.MatchedRule != "rateLimits.maxRequestsPerMinute" {
		t.Fatalf("fourth = %+v", fourth)
	}
	before := engine.Inflight()
	peek := engine.Evaluate(Request{
		Service: "web_brief", Quote: tusd("0.10"), Scheme: "exact",
		ReliabilityBps: 9000, ReliabilityKnown: true,
	})
	if peek.Allowed || engine.Inflight() != before {
		t.Fatalf("dry peek mutated inflight or allowed: %+v inflight %d", peek, engine.Inflight())
	}
}

func TestSchemeMismatchReliabilityAndEvaluator(t *testing.T) {
	engine := mustPolicy(t, fixture("", ""))
	scheme := engine.Evaluate(Request{
		Service: "chain_audit", Quote: tusd("0.40"), Scheme: "upto",
		ReliabilityBps: 9000, ReliabilityKnown: true,
	})
	if scheme.Allowed || scheme.MatchedRule != "serviceRules.chain_audit" || scheme.Steps[3].Name != StepServiceRule || scheme.Steps[3].Status != "DENY" {
		t.Fatalf("scheme = %+v", scheme)
	}
	floor := engine.Evaluate(Request{
		Service: "web_brief", Quote: tusd("0.10"), Scheme: "exact",
		ReliabilityBps: 7999, ReliabilityKnown: true,
	})
	if floor.Allowed || floor.MatchedRule != "defaults.minReliabilityBps" {
		t.Fatalf("floor = %+v", floor)
	}
	triggered := engine.Evaluate(Request{
		Service: "web_brief", Quote: tusd("0.20"), Scheme: "exact",
		ReliabilityBps: 9000, ReliabilityKnown: true,
	})
	if !triggered.Allowed || !triggered.EffectiveEvaluator {
		t.Fatalf("expected evaluator trigger, got %+v", triggered)
	}
	required := engine.Evaluate(Request{
		Service: "deep_due_diligence", Quote: tusd("0.10"), Scheme: "exact",
		ReliabilityBps: 9000, ReliabilityKnown: true,
	})
	if !required.Allowed || !required.EffectiveEvaluator || required.MatchedRule != "serviceRules.deep_due_diligence" {
		t.Fatalf("required evaluator = %+v", required)
	}
}

func TestRejectsContradictoryQuote(t *testing.T) {
	raw := strings.Replace(fixture("", ""), "maxQuoteTusd8: 0.50", "maxQuoteTusd8: 3.00", 1)
	if _, err := LoadBytes([]byte(raw)); err == nil {
		t.Fatal("quote above the default cap was accepted")
	}
}

func TestHotReloadSeesMtime(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "policy.yaml")
	if err := os.WriteFile(path, []byte(fixture("", "")), 0o644); err != nil {
		t.Fatal(err)
	}
	engine, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	engine.interval = 0
	engine.modTime = time.Unix(0, 0)
	updated := strings.Replace(fixture("", ""), "maxQuoteTusd8: 0.50", "maxQuoteTusd8: 0.05", 1)
	if err := os.WriteFile(path, []byte(updated), 0o644); err != nil {
		t.Fatal(err)
	}
	decision := engine.Evaluate(Request{
		Service: "web_brief", Quote: tusd("0.10"), Scheme: "exact",
		ReliabilityBps: 9000, ReliabilityKnown: true,
	})
	if decision.Allowed {
		t.Fatal("reload kept the old service cap")
	}
}

func TestFailClosedWhenFileMissing(t *testing.T) {
	decision := FailClosed("").Evaluate(baseRequest())
	if decision.Allowed || decision.MatchedRule != "policy" {
		t.Fatalf("decision = %+v", decision)
	}
}

func TestEvaluateRace(t *testing.T) {
	engine := mustPolicy(t, rateFixture(64, 8))
	var wg sync.WaitGroup
	var allowed int64
	var mu sync.Mutex
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			decision := engine.Evaluate(consuming("ai_synthesis", "0.20", "exact", 9000))
			if decision.Allowed {
				mu.Lock()
				allowed++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if allowed != 8 || engine.Inflight() != 8 {
		t.Fatalf("allowed %d inflight %d", allowed, engine.Inflight())
	}
}

func mustPolicy(t *testing.T, raw string) *Engine {
	t.Helper()
	engine, err := LoadBytes([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return engine
}

func baseRequest() Request {
	return Request{
		Service: "web_brief", Quote: tusd("0.10"), Scheme: "exact",
		ReliabilityBps: 9000, ReliabilityKnown: true,
	}
}

func pausedRequest() Request {
	req := baseRequest()
	req.OrgPaused = true
	return req
}

func consuming(service, amount, scheme string, bps uint64) Request {
	return Request{
		Service: service, Quote: tusd(amount), Scheme: scheme,
		ReliabilityBps: bps, ReliabilityKnown: true, Consume: true,
	}
}

func tusd(raw string) *big.Int {
	amount, err := ParseTUSD8(raw)
	if err != nil {
		panic(err)
	}
	return amount
}

func fixture(allow, deny string) string {
	return strings.TrimSpace(`
defaults:
  maxPerTaskTusd8: 2.00
  minReliabilityBps: 8000
  requireErc8004Passport: false
  requireEvaluatorAboveTusd8: 0.15
serviceRules:
  web_brief:
    maxQuoteTusd8: 0.50
    allowedSchemes: [exact, upto]
    requireEvaluator: false
  ai_synthesis:
    maxQuoteTusd8: 1.00
    allowedSchemes: [exact, upto, auth-capture]
    requireEvaluator: false
  chain_audit:
    maxQuoteTusd8: 1.50
    allowedSchemes: [exact, auth-capture]
    requireEvaluator: false
  deep_due_diligence:
    maxQuoteTusd8: 2.00
    allowedSchemes: [exact, upto, batch-settlement, auth-capture]
    requireEvaluator: true
workerAllowlist: `+list(allow)+`
workerDenylist: `+list(deny)+`
rateLimits:
  maxRequestsPerMinute:
    web_brief: 30
    ai_synthesis: 30
    chain_audit: 30
    deep_due_diligence: 30
  maxConcurrentEscrows: 4
hourlyLimitTusd8: 10.00
`) + "\n"
}

func rateFixture(perMinute, concurrent int) string {
	raw := fixture("", "")
	raw = strings.Replace(raw, "web_brief: 30", "web_brief: "+itoa(perMinute), 1)
	raw = strings.Replace(raw, "maxConcurrentEscrows: 4", "maxConcurrentEscrows: "+itoa(concurrent), 1)
	return raw
}

func list(entry string) string {
	if entry == "" {
		return "[]"
	}
	return "\n  - " + entry
}

func itoa(value int) string {
	return strconv.Itoa(value)
}
