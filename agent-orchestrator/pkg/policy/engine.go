package policy

import (
	"fmt"
	"math/big"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"gopkg.in/yaml.v3"
)

const (
	StepDenylist    = "Denylist Check"
	StepOrgPause    = "Org Pause"
	StepRateLimit   = "Rate Limit"
	StepServiceRule = "Service Rule"
	StepReliability = "Reliability Floor"
	StepEvaluator   = "Auto-Evaluator Trigger"
	reloadInterval  = 2 * time.Second
)

var requiredServices = []string{"web_brief", "ai_synthesis", "chain_audit", "deep_due_diligence"}

var allowedSchemes = map[string]bool{
	"exact":            true,
	"upto":             true,
	"batch-settlement": true,
	"auth-capture":     true,
}

// Decision is the result of one policy evaluation.
type Decision struct {
	Allowed            bool   `json:"allowed"`
	Action             string `json:"action,omitempty"`
	MatchedRule        string `json:"matchedRule"`
	Reason             string `json:"reason"`
	EffectiveEvaluator bool   `json:"effectiveEvaluator"`
	ApprovalTTLSeconds int    `json:"approvalTtlSeconds,omitempty"`
	Steps              []Step `json:"steps"`
}

// Step is one precedence stage, in evaluation order.
type Step struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
}

// Request is the dry-run or pre-lock input. Quote is tUSD8 base units (6 decimals).
type Request struct {
	Service          string
	Quote            *big.Int
	Scheme           string
	Worker           string
	ReliabilityBps   uint64
	ReliabilityKnown bool
	OrgPaused        bool
	HasPassport      bool
	Consume          bool
	SkipApproval     bool
}

type amount struct {
	Raw  string
	Base *big.Int
}

func (a *amount) UnmarshalYAML(value *yaml.Node) error {
	if value.Kind != yaml.ScalarNode || value.Tag == "!!bool" || value.Tag == "!!null" {
		return fmt.Errorf("amount must be a human tUSD8 number")
	}
	base, err := ParseTUSD8(value.Value)
	if err != nil {
		return err
	}
	a.Raw = value.Value
	a.Base = base
	return nil
}

type defaultsFile struct {
	MaxPerTaskTusd8            amount  `yaml:"maxPerTaskTusd8"`
	MinReliabilityBps          uint64  `yaml:"minReliabilityBps"`
	RequireErc8004Passport     bool    `yaml:"requireErc8004Passport"`
	RequireEvaluatorAboveTusd8 amount  `yaml:"requireEvaluatorAboveTusd8"`
	RequireApprovalAboveTusd8  *amount `yaml:"requireApprovalAboveTusd8,omitempty"`
	ApprovalTtlSeconds         int     `yaml:"approvalTtlSeconds,omitempty"`
}

type serviceFile struct {
	MaxQuoteTusd8             amount   `yaml:"maxQuoteTusd8"`
	AllowedSchemes            []string `yaml:"allowedSchemes"`
	RequireEvaluator          bool     `yaml:"requireEvaluator"`
	RequireApprovalAboveTusd8 *amount  `yaml:"requireApprovalAboveTusd8,omitempty"`
	ApprovalTtlSeconds        *int     `yaml:"approvalTtlSeconds,omitempty"`
}

type rateFile struct {
	MaxRequestsPerMinute map[string]uint64 `yaml:"maxRequestsPerMinute"`
	MaxConcurrentEscrows uint64            `yaml:"maxConcurrentEscrows"`
}

type document struct {
	Defaults         defaultsFile           `yaml:"defaults"`
	ServiceRules     map[string]serviceFile `yaml:"serviceRules"`
	WorkerAllowlist  []string               `yaml:"workerAllowlist"`
	WorkerDenylist   []string               `yaml:"workerDenylist"`
	RateLimits       rateFile               `yaml:"rateLimits"`
	HourlyLimitTusd8 *amount                `yaml:"hourlyLimitTusd8,omitempty"`
}

// Active is the loaded policy in human tUSD8 units.
type Active struct {
	Defaults struct {
		MaxPerTaskTusd8            string `json:"maxPerTaskTusd8"`
		MinReliabilityBps          uint64 `json:"minReliabilityBps"`
		RequireErc8004Passport     bool   `json:"requireErc8004Passport"`
		RequireEvaluatorAboveTusd8 string `json:"requireEvaluatorAboveTusd8"`
	} `json:"defaults"`
	ServiceRules    map[string]ActiveService `json:"serviceRules"`
	WorkerAllowlist []string                 `json:"workerAllowlist"`
	WorkerDenylist  []string                 `json:"workerDenylist"`
	RateLimits      struct {
		MaxRequestsPerMinute map[string]uint64 `json:"maxRequestsPerMinute"`
		MaxConcurrentEscrows uint64            `json:"maxConcurrentEscrows"`
	} `json:"rateLimits"`
	HourlyLimitTusd8 string `json:"hourlyLimitTusd8,omitempty"`
	Source           string `json:"source,omitempty"`
}

type ActiveService struct {
	MaxQuoteTusd8    string   `json:"maxQuoteTusd8"`
	AllowedSchemes   []string `json:"allowedSchemes"`
	RequireEvaluator bool     `json:"requireEvaluator"`
}

// Engine evaluates a loaded policy. A missing file fails closed.
type Engine struct {
	mu           sync.Mutex
	path         string
	modTime      time.Time
	lastCheck    time.Time
	interval     time.Duration
	clock        func() time.Time
	doc          *document
	failClosed   bool
	closedReason string
	windows      map[string][]time.Time
	inflight     int
}

// ParseTUSD8 converts a human tUSD8 amount into 6-decimal base units.
func ParseTUSD8(raw string) (*big.Int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.HasPrefix(raw, "+") || strings.HasPrefix(raw, "-") {
		return nil, fmt.Errorf("invalid tUSD8 amount %q", raw)
	}
	parts := strings.Split(raw, ".")
	if len(parts) > 2 || !digits(parts[0]) {
		return nil, fmt.Errorf("invalid tUSD8 amount %q", raw)
	}
	frac := ""
	if len(parts) == 2 {
		frac = parts[1]
		if !digits(frac) || len(frac) > 6 {
			return nil, fmt.Errorf("tUSD8 amount %q has more than 6 decimals", raw)
		}
	}
	frac += strings.Repeat("0", 6-len(frac))
	whole := parts[0]
	if whole == "" {
		whole = "0"
	}
	base, ok := new(big.Int).SetString(whole+frac, 10)
	if !ok {
		return nil, fmt.Errorf("invalid tUSD8 amount %q", raw)
	}
	return base, nil
}

func digits(value string) bool {
	if value == "" {
		return false
	}
	for _, r := range value {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// Load reads and strictly validates a policy file.
func Load(path string) (*Engine, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("policy file: %w", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	engine, err := LoadBytes(raw)
	if err != nil {
		return nil, err
	}
	engine.path = path
	engine.modTime = info.ModTime()
	return engine, nil
}

// LoadBytes validates a policy document. Tests use this with a fixture.
func LoadBytes(raw []byte) (*Engine, error) {
	dec := yaml.NewDecoder(strings.NewReader(string(raw)))
	dec.KnownFields(true)
	var doc document
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("policy schema: %w", err)
	}
	if err := validate(&doc); err != nil {
		return nil, err
	}
	return &Engine{
		doc:      &doc,
		interval: reloadInterval,
		clock:    time.Now,
		windows:  map[string][]time.Time{},
	}, nil
}

// FailClosed denies every real lock until a valid policy is loaded.
func FailClosed(reason string) *Engine {
	if strings.TrimSpace(reason) == "" {
		reason = "policy file is missing"
	}
	return &Engine{failClosed: true, closedReason: reason, clock: time.Now, interval: reloadInterval, windows: map[string][]time.Time{}}
}

// Open loads path, or the first existing candidate. A missing or invalid file fails closed.
func Open(explicit string, candidates []string) *Engine {
	path := strings.TrimSpace(explicit)
	if path == "" {
		for _, candidate := range candidates {
			info, err := os.Stat(candidate)
			if err == nil && !info.IsDir() {
				path = candidate
				break
			}
		}
	}
	if path == "" {
		return FailClosed("policy file is missing")
	}
	engine, err := Load(path)
	if err != nil {
		return FailClosed(err.Error())
	}
	return engine
}

func validate(doc *document) error {
	if doc.Defaults.MaxPerTaskTusd8.Base == nil || doc.Defaults.MaxPerTaskTusd8.Base.Sign() <= 0 {
		return fmt.Errorf("defaults.maxPerTaskTusd8 must be a positive human tUSD8 amount")
	}
	if doc.Defaults.RequireEvaluatorAboveTusd8.Base == nil || doc.Defaults.RequireEvaluatorAboveTusd8.Base.Sign() < 0 {
		return fmt.Errorf("defaults.requireEvaluatorAboveTusd8 must be a human tUSD8 amount")
	}
	if doc.Defaults.MinReliabilityBps > 10000 {
		return fmt.Errorf("defaults.minReliabilityBps must be between 0 and 10000")
	}
	if len(doc.ServiceRules) != len(requiredServices) {
		return fmt.Errorf("serviceRules must define web_brief, ai_synthesis, chain_audit, and deep_due_diligence")
	}
	for _, name := range requiredServices {
		rule, ok := doc.ServiceRules[name]
		if !ok {
			return fmt.Errorf("serviceRules.%s is required", name)
		}
		if rule.MaxQuoteTusd8.Base == nil || rule.MaxQuoteTusd8.Base.Sign() <= 0 {
			return fmt.Errorf("serviceRules.%s.maxQuoteTusd8 must be a positive human tUSD8 amount", name)
		}
		if rule.MaxQuoteTusd8.Base.Cmp(doc.Defaults.MaxPerTaskTusd8.Base) > 0 {
			return fmt.Errorf("serviceRules.%s.maxQuoteTusd8 %s is above defaults.maxPerTaskTusd8 %s", name, rule.MaxQuoteTusd8.Raw, doc.Defaults.MaxPerTaskTusd8.Raw)
		}
		if doc.HourlyLimitTusd8 != nil && rule.MaxQuoteTusd8.Base.Cmp(doc.HourlyLimitTusd8.Base) > 0 {
			return fmt.Errorf("serviceRules.%s.maxQuoteTusd8 %s is above hourlyLimitTusd8 %s", name, rule.MaxQuoteTusd8.Raw, doc.HourlyLimitTusd8.Raw)
		}
		if len(rule.AllowedSchemes) == 0 {
			return fmt.Errorf("serviceRules.%s.allowedSchemes is empty", name)
		}
		seen := map[string]bool{}
		for _, scheme := range rule.AllowedSchemes {
			if !allowedSchemes[scheme] {
				return fmt.Errorf("serviceRules.%s.allowedSchemes contains unsupported scheme %s", name, scheme)
			}
			if seen[scheme] {
				return fmt.Errorf("serviceRules.%s.allowedSchemes repeats %s", name, scheme)
			}
			seen[scheme] = true
		}
	}
	if doc.HourlyLimitTusd8 != nil && doc.Defaults.MaxPerTaskTusd8.Base.Cmp(doc.HourlyLimitTusd8.Base) > 0 {
		return fmt.Errorf("defaults.maxPerTaskTusd8 is above hourlyLimitTusd8")
	}
	if doc.WorkerAllowlist == nil || doc.WorkerDenylist == nil {
		return fmt.Errorf("workerAllowlist and workerDenylist are required")
	}
	for _, entry := range doc.WorkerAllowlist {
		if err := ValidateIdentity(entry); err != nil {
			return fmt.Errorf("workerAllowlist: %w", err)
		}
	}
	for _, entry := range doc.WorkerDenylist {
		if err := ValidateIdentity(entry); err != nil {
			return fmt.Errorf("workerDenylist: %w", err)
		}
	}
	if doc.RateLimits.MaxConcurrentEscrows < 1 {
		return fmt.Errorf("rateLimits.maxConcurrentEscrows must be at least 1")
	}
	if len(doc.RateLimits.MaxRequestsPerMinute) != len(requiredServices) {
		return fmt.Errorf("rateLimits.maxRequestsPerMinute must set every service")
	}
	for _, name := range requiredServices {
		limit, ok := doc.RateLimits.MaxRequestsPerMinute[name]
		if !ok || limit < 1 {
			return fmt.Errorf("rateLimits.maxRequestsPerMinute.%s must be at least 1", name)
		}
	}
	return nil
}

// ValidateIdentity accepts an EIP-55 address or an ERC-8004 passport ID.
func ValidateIdentity(raw string) error {
	value := strings.TrimSpace(raw)
	if strings.HasPrefix(value, "0x") || strings.HasPrefix(value, "0X") {
		if !common.IsHexAddress(value) {
			return fmt.Errorf("%s is not an EVM address", raw)
		}
		checksum := common.HexToAddress(value).Hex()
		if value != checksum {
			return fmt.Errorf("%s is not an EIP-55 checksum", raw)
		}
		return nil
	}
	body := value
	switch {
	case strings.HasPrefix(body, "erc8004:"):
		body = strings.TrimPrefix(body, "erc8004:")
	case strings.HasPrefix(body, "passport:"):
		body = strings.TrimPrefix(body, "passport:")
	}
	if body == "" || !digits(body) {
		return fmt.Errorf("%s is not an EVM address or ERC-8004 passport ID", raw)
	}
	return nil
}

func (e *Engine) now() time.Time {
	if e.clock != nil {
		return e.clock()
	}
	return time.Now()
}

// Reload reads the file immediately. Hot reload also runs from Evaluate when the mtime changes.
func (e *Engine) Reload() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.reload()
}

func (e *Engine) reload() error {
	if e.path == "" {
		return fmt.Errorf("policy has no file path")
	}
	info, err := os.Stat(e.path)
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(e.path)
	if err != nil {
		return err
	}
	next, err := LoadBytes(raw)
	if err != nil {
		return err
	}
	e.doc = next.doc
	e.failClosed = false
	e.closedReason = ""
	e.modTime = info.ModTime()
	e.lastCheck = e.now()
	return nil
}

func (e *Engine) maybeReload() {
	if e.path == "" {
		return
	}
	now := e.now()
	if !e.lastCheck.IsZero() && e.interval > 0 && now.Sub(e.lastCheck) < e.interval {
		return
	}
	e.lastCheck = now
	info, err := os.Stat(e.path)
	if err != nil {
		return
	}
	if !info.ModTime().After(e.modTime) {
		return
	}
	_ = e.reload()
}

// Inflight is the number of admitted escrows that have not been released.
func (e *Engine) Inflight() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.inflight
}

// Release returns one in-flight escrow slot.
func (e *Engine) Release() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.inflight > 0 {
		e.inflight--
	}
}

// Active returns the loaded policy. A fail-closed engine reports an error.
func (e *Engine) Active() (Active, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.maybeReload()
	if e.failClosed || e.doc == nil {
		reason := e.closedReason
		if reason == "" {
			reason = "policy is not loaded"
		}
		return Active{}, fmt.Errorf("%s", reason)
	}
	return snapshot(e.doc, e.path), nil
}

func snapshot(doc *document, source string) Active {
	var out Active
	out.Defaults.MaxPerTaskTusd8 = doc.Defaults.MaxPerTaskTusd8.Raw
	out.Defaults.MinReliabilityBps = doc.Defaults.MinReliabilityBps
	out.Defaults.RequireErc8004Passport = doc.Defaults.RequireErc8004Passport
	out.Defaults.RequireEvaluatorAboveTusd8 = doc.Defaults.RequireEvaluatorAboveTusd8.Raw
	out.ServiceRules = map[string]ActiveService{}
	for name, rule := range doc.ServiceRules {
		schemes := append([]string(nil), rule.AllowedSchemes...)
		out.ServiceRules[name] = ActiveService{MaxQuoteTusd8: rule.MaxQuoteTusd8.Raw, AllowedSchemes: schemes, RequireEvaluator: rule.RequireEvaluator}
	}
	out.WorkerAllowlist = append([]string{}, doc.WorkerAllowlist...)
	out.WorkerDenylist = append([]string{}, doc.WorkerDenylist...)
	out.RateLimits.MaxRequestsPerMinute = map[string]uint64{}
	for name, limit := range doc.RateLimits.MaxRequestsPerMinute {
		out.RateLimits.MaxRequestsPerMinute[name] = limit
	}
	out.RateLimits.MaxConcurrentEscrows = doc.RateLimits.MaxConcurrentEscrows
	if doc.HourlyLimitTusd8 != nil {
		out.HourlyLimitTusd8 = doc.HourlyLimitTusd8.Raw
	}
	out.Source = source
	return out
}

// RequiresPassport reports the loaded default. Fail-closed engines report false.
func (e *Engine) RequiresPassport() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.doc == nil {
		return false
	}
	return e.doc.Defaults.RequireErc8004Passport
}

// Evaluate applies Denylist, OrgPause, RateLimit, ServiceRule, then Defaults.
// Consume records a per-minute hit and an in-flight escrow only when the decision allows.
func (e *Engine) Evaluate(req Request) Decision {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.maybeReload()
	if e.failClosed || e.doc == nil {
		reason := e.closedReason
		if reason == "" {
			reason = "policy file is missing"
		}
		return blocked("policy", reason, nil, StepDenylist, reason)
	}
	return e.evaluate(req)
}

func (e *Engine) evaluate(req Request) Decision {
	doc := e.doc
	steps := make([]Step, 0, 6)
	if listed(doc.WorkerDenylist, req.Worker) {
		return blocked("workerDenylist", "worker is on the denylist", steps, StepDenylist, "worker is on the denylist")
	}
	if len(doc.WorkerAllowlist) > 0 && !listed(doc.WorkerAllowlist, req.Worker) {
		return blocked("workerAllowlist", "worker is not on the allowlist", steps, StepDenylist, "worker is not on the allowlist")
	}
	steps = append(steps, pass(StepDenylist, "worker is not denied"))
	if req.OrgPaused {
		return blocked("orgPause", "org vault is paused", steps, StepOrgPause, "org vault is paused")
	}
	steps = append(steps, pass(StepOrgPause, "org vault is active"))

	now := e.now()
	if limit, ok := doc.RateLimits.MaxRequestsPerMinute[req.Service]; ok {
		e.prune(req.Service, now)
		if uint64(len(e.windows[req.Service])) >= limit {
			return blocked("rateLimits.maxRequestsPerMinute", fmt.Sprintf("%s exceeded %d requests per minute", req.Service, limit), steps, StepRateLimit, "per-minute cap reached")
		}
	}
	if uint64(e.inflight) >= doc.RateLimits.MaxConcurrentEscrows {
		return blocked("rateLimits.maxConcurrentEscrows", fmt.Sprintf("%d escrows are already in flight", e.inflight), steps, StepRateLimit, "in-flight escrow cap reached")
	}
	steps = append(steps, pass(StepRateLimit, "within per-minute and in-flight caps"))

	rule, ok := doc.ServiceRules[req.Service]
	if !ok {
		return blocked("serviceRules", "service is not in the policy", steps, StepServiceRule, "unknown service")
	}
	scheme := strings.TrimSpace(req.Scheme)
	if !contains(rule.AllowedSchemes, scheme) {
		return blocked("serviceRules."+req.Service, fmt.Sprintf("scheme %s is not allowed for %s", scheme, req.Service), steps, StepServiceRule, "scheme is not allowed")
	}
	if req.Quote == nil || req.Quote.Sign() < 0 {
		return blocked("serviceRules."+req.Service, "quote is missing", steps, StepServiceRule, "quote is missing")
	}
	quote := new(big.Int).Set(req.Quote)
	if quote.Cmp(rule.MaxQuoteTusd8.Base) > 0 {
		return blocked("serviceRules."+req.Service, fmt.Sprintf("quote exceeds %s tUSD8 for %s", rule.MaxQuoteTusd8.Raw, req.Service), steps, StepServiceRule, "quote is above the service cap")
	}
	steps = append(steps, pass(StepServiceRule, "quote and scheme match serviceRules."+req.Service))

	if quote.Cmp(doc.Defaults.MaxPerTaskTusd8.Base) > 0 {
		return blocked("defaults.maxPerTaskTusd8", fmt.Sprintf("quote exceeds the default cap of %s tUSD8", doc.Defaults.MaxPerTaskTusd8.Raw), steps, StepReliability, "quote is above the default cap")
	}
	if !req.ReliabilityKnown {
		return blocked("defaults.minReliabilityBps", "worker reliability is unknown", steps, StepReliability, "reliability is unknown")
	}
	if req.ReliabilityBps < doc.Defaults.MinReliabilityBps {
		return blocked("defaults.minReliabilityBps", fmt.Sprintf("reliability %d bps is below the floor of %d", req.ReliabilityBps, doc.Defaults.MinReliabilityBps), steps, StepReliability, "reliability is below the floor")
	}
	if doc.Defaults.RequireErc8004Passport && !req.HasPassport {
		return blocked("defaults.requireErc8004Passport", "ERC-8004 passport is required", steps, StepReliability, "ERC-8004 passport is required")
	}
	steps = append(steps, pass(StepReliability, "reliability meets the floor"))

	effective := rule.RequireEvaluator || quote.Cmp(doc.Defaults.RequireEvaluatorAboveTusd8.Base) > 0
	detail := "evaluator not required"
	if effective {
		detail = "evaluator required"
	}
	steps = append(steps, pass(StepEvaluator, detail))
	if approval, ttl := approvalThreshold(doc, rule); approval != nil && quote.Cmp(approval) > 0 && !req.SkipApproval {
		steps = append(steps, Step{Name: "Approval", Status: "REQUIRE_APPROVAL", Detail: "quote is above the approval threshold"})
		return Decision{
			Allowed: false, Action: "REQUIRE_APPROVAL", MatchedRule: "serviceRules." + req.Service,
			Reason: "quote requires operator approval", EffectiveEvaluator: effective, ApprovalTTLSeconds: ttl, Steps: steps,
		}
	}
	if req.Consume {
		e.windows[req.Service] = append(e.windows[req.Service], now)
		e.inflight++
	}
	return Decision{
		Allowed: true, Action: "ALLOW", MatchedRule: "serviceRules." + req.Service,
		Reason: "allowed by serviceRules." + req.Service, EffectiveEvaluator: effective, Steps: steps,
	}
}

func approvalThreshold(doc *document, rule serviceFile) (*big.Int, int) {
	ttl := doc.Defaults.ApprovalTtlSeconds
	if ttl <= 0 {
		ttl = 300
	}
	if rule.ApprovalTtlSeconds != nil && *rule.ApprovalTtlSeconds > 0 {
		ttl = *rule.ApprovalTtlSeconds
	}
	if rule.RequireApprovalAboveTusd8 != nil && rule.RequireApprovalAboveTusd8.Base != nil && rule.RequireApprovalAboveTusd8.Base.Sign() > 0 {
		return rule.RequireApprovalAboveTusd8.Base, ttl
	}
	if doc.Defaults.RequireApprovalAboveTusd8 != nil && doc.Defaults.RequireApprovalAboveTusd8.Base != nil && doc.Defaults.RequireApprovalAboveTusd8.Base.Sign() > 0 {
		return doc.Defaults.RequireApprovalAboveTusd8.Base, ttl
	}
	return nil, ttl
}

func (e *Engine) prune(service string, now time.Time) {
	cutoff := now.Add(-time.Minute)
	kept := e.windows[service][:0]
	for _, stamp := range e.windows[service] {
		if stamp.After(cutoff) {
			kept = append(kept, stamp)
		}
	}
	e.windows[service] = kept
}

func listed(entries []string, worker string) bool {
	for _, entry := range entries {
		if sameIdentity(entry, worker) {
			return true
		}
	}
	return false
}

func sameIdentity(left, right string) bool {
	left = strings.TrimSpace(left)
	right = strings.TrimSpace(right)
	if left == "" || right == "" {
		return false
	}
	if common.IsHexAddress(left) && common.IsHexAddress(right) {
		return common.HexToAddress(left) == common.HexToAddress(right)
	}
	return strings.EqualFold(left, right)
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func pass(name, detail string) Step {
	return Step{Name: name, Status: "ALLOW", Detail: detail}
}

func blocked(rule, reason string, prior []Step, failed, detail string) Decision {
	order := []string{StepDenylist, StepOrgPause, StepRateLimit, StepServiceRule, StepReliability, StepEvaluator}
	steps := append([]Step{}, prior...)
	seen := map[string]bool{}
	for _, step := range steps {
		seen[step.Name] = true
	}
	skip := false
	for _, name := range order {
		if seen[name] {
			continue
		}
		if name == failed {
			steps = append(steps, Step{Name: name, Status: "DENY", Detail: detail})
			skip = true
			continue
		}
		if skip {
			steps = append(steps, Step{Name: name, Status: "SKIP"})
		}
	}
	return Decision{Allowed: false, Action: "DENY", MatchedRule: rule, Reason: reason, Steps: steps}
}
