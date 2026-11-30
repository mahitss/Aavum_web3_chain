package workflows

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const unitScale = 1_000_000

// Node is one paid step in a pipeline.
type Node struct {
	ID               string   `json:"id"`
	Service          string   `json:"service"`
	Scheme           string   `json:"scheme"`
	PromptTemplate   string   `json:"promptTemplate"`
	DependsOn        []string `json:"dependsOn"`
	RequireEvaluator bool     `json:"requireEvaluator,omitempty"`
}

// Spec is a declarative fan-out / fan-in pipeline.
type Spec struct {
	MaxTotalBudgetTusd8 string `json:"maxTotalBudgetTusd8"`
	Strategy            string `json:"strategy"`
	Nodes               []Node `json:"nodes"`
}

// NodeResult is the persisted state of one node.
type NodeResult struct {
	ID         string `json:"id"`
	Status     string `json:"status"`
	SpendTusd8 string `json:"spendTusd8"`
	Output     string `json:"output,omitempty"`
	Error      string `json:"error,omitempty"`
	LockTx     string `json:"lockTx,omitempty"`
	TaskID     string `json:"taskId,omitempty"`
}

// Run is the provenance tree for one pipeline execution.
type Run struct {
	WorkflowID  string       `json:"workflowId"`
	TenantID    string       `json:"tenantId,omitempty"`
	Status      string       `json:"status"`
	BudgetTusd8 string       `json:"budgetTusd8"`
	SpentTusd8  string       `json:"spentTusd8"`
	Remaining   string       `json:"remainingTusd8"`
	Nodes       []NodeResult `json:"nodes"`
	Receipt     string       `json:"receipt,omitempty"`
	CreatedAt   time.Time    `json:"createdAt"`
}

// ExecFunc runs one node after its dependencies have settled. Spend is tUSD8 base units.
type ExecFunc func(ctx context.Context, node Node, prompt string) (output string, spendUnits int64, err error)

// Engine executes a validated DAG without locking escrow itself.
type Engine struct {
	Pool int
	Exec ExecFunc
}

// Validate rejects empty graphs, unknown strategies, and cycles.
func Validate(spec Spec) error {
	switch spec.Strategy {
	case "lowest_price", "highest_sla", "balanced":
	default:
		return fmt.Errorf("strategy must be lowest_price, highest_sla, or balanced")
	}
	if _, err := ParseTusd8(spec.MaxTotalBudgetTusd8); err != nil {
		return err
	}
	if len(spec.Nodes) == 0 {
		return fmt.Errorf("workflow needs at least one node")
	}
	seen := map[string]Node{}
	for _, node := range spec.Nodes {
		if strings.TrimSpace(node.ID) == "" || strings.TrimSpace(node.Service) == "" {
			return fmt.Errorf("each node needs an id and a service")
		}
		if _, ok := seen[node.ID]; ok {
			return fmt.Errorf("duplicate node %s", node.ID)
		}
		seen[node.ID] = node
	}
	for _, node := range spec.Nodes {
		for _, dep := range node.DependsOn {
			if _, ok := seen[dep]; !ok {
				return fmt.Errorf("node %s depends on unknown node %s", node.ID, dep)
			}
		}
	}
	if _, err := order(spec.Nodes); err != nil {
		return err
	}
	return nil
}

// Preflight sums the quoted ceilings and refuses the run before any node starts.
func Preflight(spec Spec, quotes map[string]int64) error {
	if err := Validate(spec); err != nil {
		return err
	}
	budget, _ := ParseTusd8(spec.MaxTotalBudgetTusd8)
	var sum int64
	for _, node := range spec.Nodes {
		quote, ok := quotes[node.ID]
		if !ok || quote < 0 {
			return fmt.Errorf("node %s has no quote", node.ID)
		}
		sum += quote
	}
	if sum > budget {
		return fmt.Errorf("sum of node quotes exceeds maxTotalBudgetTusd8")
	}
	return nil
}

// Execute runs independent nodes together and cancels unstarted downstream nodes after a failure.
func (e *Engine) Execute(ctx context.Context, id, tenant string, spec Spec, quotes map[string]int64) (Run, error) {
	if err := Preflight(spec, quotes); err != nil {
		return Run{}, err
	}
	if e.Exec == nil {
		return Run{}, fmt.Errorf("workflow executor is unset")
	}
	budget, _ := ParseTusd8(spec.MaxTotalBudgetTusd8)
	run := Run{
		WorkflowID: id, TenantID: tenant, Status: "RUNNING",
		BudgetTusd8: formatTusd8(budget), SpentTusd8: "0.000000", Remaining: formatTusd8(budget),
		CreatedAt: time.Now().UTC(),
	}
	index := map[string]int{}
	for i, node := range spec.Nodes {
		index[node.ID] = i
		run.Nodes = append(run.Nodes, NodeResult{ID: node.ID, Status: "PENDING", SpendTusd8: "0.000000"})
	}
	pool := e.Pool
	if pool < 1 {
		pool = 4
	}
	var spent atomic.Int64
	var mu sync.Mutex
	done := map[string]string{}
	outputs := map[string]string{}
	pending := append([]Node(nil), spec.Nodes...)
	for len(pending) > 0 {
		ready, waiting, cancelled := partition(pending, done)
		mu.Lock()
		for _, node := range cancelled {
			mark(&run, index, node.ID, "CANCELLED", 0, "", "upstream node failed")
			done[node.ID] = "CANCELLED"
		}
		mu.Unlock()
		if len(ready) == 0 && len(waiting) > 0 {
			return run, fmt.Errorf("workflow could not schedule the remaining nodes")
		}
		sem := make(chan struct{}, pool)
		var group sync.WaitGroup
		for _, node := range ready {
			group.Add(1)
			go func(node Node) {
				defer group.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				mu.Lock()
				mark(&run, index, node.ID, "LOCKED", 0, "", "")
				prompt := render(node.PromptTemplate, outputs)
				mu.Unlock()
				output, units, err := e.Exec(ctx, node, prompt)
				mu.Lock()
				defer mu.Unlock()
				if err != nil {
					mark(&run, index, node.ID, "FAILED", 0, "", err.Error())
					done[node.ID] = "FAILED"
					return
				}
				next := spent.Add(units)
				if next > budget {
					spent.Add(-units)
					mark(&run, index, node.ID, "FAILED", 0, "", "runtime spend would exceed maxTotalBudgetTusd8")
					done[node.ID] = "FAILED"
					return
				}
				outputs[node.ID] = output
				mark(&run, index, node.ID, "SETTLED", units, output, "")
				done[node.ID] = "SETTLED"
			}(node)
		}
		group.Wait()
		pending = waiting
	}
	mu.Lock()
	defer mu.Unlock()
	run.SpentTusd8 = formatTusd8(spent.Load())
	run.Remaining = formatTusd8(budget - spent.Load())
	run.Status = "SETTLED"
	for _, node := range run.Nodes {
		if node.Status == "FAILED" || node.Status == "CANCELLED" {
			run.Status = "PARTIAL"
			break
		}
	}
	run.Receipt = receiptHash(run)
	return run, nil
}

func partition(pending []Node, done map[string]string) (ready, waiting, cancelled []Node) {
	for _, node := range pending {
		blocked := false
		failed := false
		for _, dep := range node.DependsOn {
			state, ok := done[dep]
			if !ok {
				blocked = true
				break
			}
			if state != "SETTLED" {
				failed = true
			}
		}
		switch {
		case blocked:
			waiting = append(waiting, node)
		case failed:
			cancelled = append(cancelled, node)
		default:
			ready = append(ready, node)
		}
	}
	return ready, waiting, cancelled
}

func mark(run *Run, index map[string]int, id, status string, units int64, output, errText string) {
	node := &run.Nodes[index[id]]
	node.Status = status
	if units > 0 {
		node.SpendTusd8 = formatTusd8(units)
	}
	if output != "" {
		node.Output = output
	}
	if errText != "" {
		node.Error = errText
	}
}

func render(template string, outputs map[string]string) string {
	out := template
	for id, value := range outputs {
		out = strings.ReplaceAll(out, "{{nodes."+id+".output}}", value)
	}
	return out
}

func order(nodes []Node) ([]string, error) {
	indegree := map[string]int{}
	next := map[string][]string{}
	for _, node := range nodes {
		if _, ok := indegree[node.ID]; !ok {
			indegree[node.ID] = 0
		}
		for _, dep := range node.DependsOn {
			indegree[node.ID]++
			next[dep] = append(next[dep], node.ID)
		}
	}
	var queue []string
	for id, degree := range indegree {
		if degree == 0 {
			queue = append(queue, id)
		}
	}
	var sorted []string
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		sorted = append(sorted, id)
		for _, child := range next[id] {
			indegree[child]--
			if indegree[child] == 0 {
				queue = append(queue, child)
			}
		}
	}
	if len(sorted) != len(nodes) {
		return nil, fmt.Errorf("workflow contains a cycle")
	}
	return sorted, nil
}

func receiptHash(run Run) string {
	copyRun := run
	copyRun.Receipt = ""
	raw, _ := json.Marshal(copyRun)
	sum := sha256.Sum256(raw)
	return "0x" + hex.EncodeToString(sum[:])
}

// ParseTusd8 converts a human tUSD8 amount into 6-decimal base units.
func ParseTusd8(value string) (int64, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, fmt.Errorf("budget is required")
	}
	whole, frac, _ := strings.Cut(value, ".")
	if whole == "" {
		whole = "0"
	}
	if len(frac) > 6 {
		return 0, fmt.Errorf("budget has more than 6 decimal places")
	}
	for len(frac) < 6 {
		frac += "0"
	}
	var n int64
	for _, ch := range whole + frac {
		if ch < '0' || ch > '9' {
			return 0, fmt.Errorf("budget is not a tUSD8 amount")
		}
		n = n*10 + int64(ch-'0')
	}
	if n <= 0 {
		return 0, fmt.Errorf("budget must be positive")
	}
	return n, nil
}

func formatTusd8(units int64) string {
	if units < 0 {
		units = 0
	}
	return fmt.Sprintf("%d.%06d", units/unitScale, units%unitScale)
}
