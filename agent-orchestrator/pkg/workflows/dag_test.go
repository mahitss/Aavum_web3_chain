package workflows

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func researchSpec() Spec {
	return Spec{
		MaxTotalBudgetTusd8: "0.85",
		Strategy:            "balanced",
		Nodes: []Node{
			{ID: "research", Service: "web_brief", Scheme: "exact", PromptTemplate: "Research the topic"},
			{ID: "audit", Service: "chain_audit", Scheme: "exact", PromptTemplate: "Audit the topic"},
			{ID: "synthesis", Service: "ai_synthesis", Scheme: "exact", PromptTemplate: "Write from {{nodes.research.output}} and {{nodes.audit.output}}", DependsOn: []string{"research", "audit"}},
		},
	}
}

func TestCycleIsRejected(t *testing.T) {
	spec := Spec{
		MaxTotalBudgetTusd8: "1.00",
		Strategy:            "lowest_price",
		Nodes: []Node{
			{ID: "a", Service: "web_brief", Scheme: "exact", DependsOn: []string{"b"}},
			{ID: "b", Service: "chain_audit", Scheme: "exact", DependsOn: []string{"a"}},
		},
	}
	if err := Validate(spec); err == nil || !contains(err.Error(), "cycle") {
		t.Fatalf("err = %v", err)
	}
}

func TestParallelFanOutThenFanIn(t *testing.T) {
	var entered atomic.Int32
	release := make(chan struct{})
	var late atomic.Int32
	engine := Engine{Pool: 2, Exec: func(_ context.Context, node Node, prompt string) (string, int64, error) {
		if node.ID == "synthesis" {
			if !contains(prompt, "notes") || !contains(prompt, "findings") {
				return "", 0, errSlash()
			}
			return "brief", 250_000, nil
		}
		if entered.Add(1) == 2 {
			close(release)
		}
		select {
		case <-release:
		case <-time.After(2 * time.Second):
			late.Add(1)
		}
		if node.ID == "research" {
			return "notes", 150_000, nil
		}
		return "findings", 200_000, nil
	}}
	run, err := engine.Execute(context.Background(), "wf-1", "", researchSpec(), map[string]int64{
		"research": 150_000, "audit": 200_000, "synthesis": 250_000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if late.Load() != 0 {
		t.Fatal("fan-out nodes did not run together")
	}
	if run.Status != "SETTLED" || run.SpentTusd8 != "0.600000" || run.Receipt == "" {
		t.Fatalf("run = %+v", run)
	}
}

func TestBudgetCeilingStopsBeforeExecution(t *testing.T) {
	var calls atomic.Int32
	spec := researchSpec()
	spec.MaxTotalBudgetTusd8 = "0.10"
	engine := Engine{Exec: func(context.Context, Node, string) (string, int64, error) {
		calls.Add(1)
		return "nope", 1, nil
	}}
	_, err := engine.Execute(context.Background(), "wf-budget", "", spec, map[string]int64{
		"research": 150_000, "audit": 200_000, "synthesis": 250_000,
	})
	if err == nil || !contains(err.Error(), "maxTotalBudgetTusd8") {
		t.Fatalf("err = %v", err)
	}
	if calls.Load() != 0 {
		t.Fatalf("calls = %d", calls.Load())
	}
}

func TestUpstreamFailureCancelsDownstream(t *testing.T) {
	var calls atomic.Int32
	engine := Engine{Pool: 2, Exec: func(_ context.Context, node Node, _ string) (string, int64, error) {
		calls.Add(1)
		if node.ID == "research" {
			return "", 0, errSlash()
		}
		return "findings", 100_000, nil
	}}
	run, err := engine.Execute(context.Background(), "wf-fail", "agent_research_01", researchSpec(), map[string]int64{
		"research": 150_000, "audit": 200_000, "synthesis": 250_000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls = %d", calls.Load())
	}
	status := map[string]string{}
	for _, node := range run.Nodes {
		status[node.ID] = node.Status
	}
	if status["research"] != "FAILED" || status["synthesis"] != "CANCELLED" || status["audit"] != "SETTLED" {
		t.Fatalf("status = %v", status)
	}
	if run.Status != "PARTIAL" {
		t.Fatalf("status = %s", run.Status)
	}
}

type slashError struct{}

func (slashError) Error() string { return "ERC-8183 slash" }
func errSlash() error            { return slashError{} }

func contains(value, part string) bool {
	return len(value) >= len(part) && (value == part || len(part) == 0 || (len(value) > 0 && (stringIndex(value, part) >= 0)))
}

func stringIndex(value, part string) int {
	for i := 0; i+len(part) <= len(value); i++ {
		if value[i:i+len(part)] == part {
			return i
		}
	}
	return -1
}
