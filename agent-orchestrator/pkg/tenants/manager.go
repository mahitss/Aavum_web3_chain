package tenants

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
)

const unitScale = 1_000_000

// Tenant is one agent sharing the orchestrator. The raw API key is never stored.
type Tenant struct {
	TenantID            string    `json:"tenantId"`
	Name                string    `json:"name"`
	APIKeyHash          string    `json:"-"`
	HourlySubLimitTusd8 string    `json:"hourlySubLimitTusd8"`
	AllowedServices     []string  `json:"allowedServices"`
	AllowedSchemes      []string  `json:"allowedSchemes"`
	Status              string    `json:"status"`
	CreatedAt           time.Time `json:"createdAt"`
	SpentInWindowTusd8  string    `json:"spentInWindowTusd8"`
	TaskCount           int       `json:"taskCount"`
	limitUnits          int64
	spentUnits          int64
	windowStart         time.Time
}

// Manager isolates spend and receipts per agent.
type Manager struct {
	mu       sync.Mutex
	byID     map[string]*Tenant
	byHash   map[string]*Tenant
	receipts map[string]map[string]string
	persist  func(id, body string)
}

func New() *Manager {
	return &Manager{byID: map[string]*Tenant{}, byHash: map[string]*Tenant{}, receipts: map[string]map[string]string{}}
}

func (m *Manager) SetPersist(fn func(id, body string)) {
	m.persist = fn
}

// Create provisions a tenant and returns the one-time raw key.
func (m *Manager) Create(id, name, hourlyTusd8 string, services, schemes []string) (Tenant, string, error) {
	id = strings.TrimSpace(id)
	if id == "" || name == "" {
		return Tenant{}, "", fmt.Errorf("tenant id and name are required")
	}
	limit, err := parseTusd8(hourlyTusd8)
	if err != nil || limit <= 0 {
		return Tenant{}, "", fmt.Errorf("hourly sub-limit must be a positive tUSD8 amount")
	}
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		return Tenant{}, "", err
	}
	key := "nx402_live_" + hex.EncodeToString(raw)
	tenant := &Tenant{
		TenantID: id, Name: name, APIKeyHash: hashKey(key),
		HourlySubLimitTusd8: formatTusd8(limit), AllowedServices: copyList(services), AllowedSchemes: copyList(schemes),
		Status: "ACTIVE", CreatedAt: time.Now().UTC(), SpentInWindowTusd8: "0.000000",
		limitUnits: limit, windowStart: time.Now().UTC(),
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.byID[id]; exists {
		return Tenant{}, "", fmt.Errorf("tenant already exists")
	}
	m.byID[id] = tenant
	m.byHash[tenant.APIKeyHash] = tenant
	m.saveLocked(tenant)
	return tenant.public(), key, nil
}

func (m *Manager) Seed(id, name, hourlyTusd8 string, services, schemes []string) {
	if _, _, err := m.Create(id, name, hourlyTusd8, services, schemes); err != nil && !strings.Contains(err.Error(), "already") {
		return
	}
}

func (m *Manager) List() []Tenant {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Tenant, 0, len(m.byID))
	for _, tenant := range m.byID {
		m.rollLocked(tenant, time.Now().UTC())
		out = append(out, tenant.public())
	}
	return out
}

func (m *Manager) SetStatus(id, status string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	tenant, ok := m.byID[id]
	if !ok {
		return fmt.Errorf("tenant not found")
	}
	if status != "ACTIVE" && status != "FROZEN" {
		return fmt.Errorf("status must be ACTIVE or FROZEN")
	}
	tenant.Status = status
	m.saveLocked(tenant)
	return nil
}

// Authorize checks the key, freeze state, service, scheme, and sub-quota. Amount 0 only checks the key.
func (m *Manager) Authorize(rawKey, service, scheme string, amountUnits int64) (Tenant, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	tenant, ok := m.byHash[hashKey(strings.TrimSpace(rawKey))]
	if !ok {
		return Tenant{}, fmt.Errorf("tenant key was rejected")
	}
	if tenant.Status != "ACTIVE" {
		return Tenant{}, fmt.Errorf("tenant is frozen")
	}
	if service != "" && !allowed(tenant.AllowedServices, service) {
		return Tenant{}, fmt.Errorf("service is not allowed for this tenant")
	}
	if scheme != "" && !allowed(tenant.AllowedSchemes, scheme) {
		return Tenant{}, fmt.Errorf("scheme is not allowed for this tenant")
	}
	now := time.Now().UTC()
	m.rollLocked(tenant, now)
	if amountUnits > 0 && tenant.spentUnits+amountUnits > tenant.limitUnits {
		return Tenant{}, fmt.Errorf("tenant hourly sub-quota would be exceeded")
	}
	if amountUnits > 0 {
		tenant.spentUnits += amountUnits
		tenant.SpentInWindowTusd8 = formatTusd8(tenant.spentUnits)
		tenant.TaskCount++
		m.saveLocked(tenant)
	}
	return tenant.public(), nil
}

// Remaining returns unused hourly units for one tenant.
func (m *Manager) Remaining(id string) (int64, bool) {
	if m == nil {
		return 0, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	tenant, ok := m.byID[id]
	if !ok {
		return 0, false
	}
	m.rollLocked(tenant, time.Now().UTC())
	left := tenant.limitUnits - tenant.spentUnits
	if left < 0 {
		left = 0
	}
	return left, true
}

func (m *Manager) Reserve(id string, amountUnits int64) error {
	if amountUnits <= 0 {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	tenant, ok := m.byID[id]
	if !ok {
		return fmt.Errorf("tenant not found")
	}
	if tenant.Status != "ACTIVE" {
		return fmt.Errorf("tenant is frozen")
	}
	m.rollLocked(tenant, time.Now().UTC())
	if tenant.spentUnits+amountUnits > tenant.limitUnits {
		return fmt.Errorf("tenant hourly sub-quota would be exceeded")
	}
	tenant.spentUnits += amountUnits
	tenant.SpentInWindowTusd8 = formatTusd8(tenant.spentUnits)
	tenant.TaskCount++
	m.saveLocked(tenant)
	return nil
}

func (m *Manager) PutReceipt(tenantID, taskID, body string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.receipts[tenantID] == nil {
		m.receipts[tenantID] = map[string]string{}
	}
	m.receipts[tenantID][strings.ToLower(taskID)] = body
}

func (m *Manager) Receipt(tenantID, taskID string) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	body, ok := m.receipts[tenantID][strings.ToLower(taskID)]
	return body, ok
}

func (m *Manager) MetricLines() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var b strings.Builder
	b.WriteString("# HELP nexus402_tenant_tasks_total Tasks recorded for one agent tenant.\n")
	b.WriteString("# TYPE nexus402_tenant_tasks_total counter\n")
	for _, tenant := range m.byID {
		fmt.Fprintf(&b, "nexus402_tenant_tasks_total{tenant_id=%q} %d\n", tenant.TenantID, tenant.TaskCount)
	}
	return b.String()
}

func (m *Manager) Restore(raw string) {
	var stored storedTenant
	if json.Unmarshal([]byte(raw), &stored) != nil || stored.TenantID == "" {
		return
	}
	limit, err := parseTusd8(stored.HourlySubLimitTusd8)
	if err != nil {
		return
	}
	spent, _ := parseTusd8(stored.SpentInWindowTusd8)
	stored.APIKeyHash = stored.Hash
	stored.limitUnits = limit
	stored.spentUnits = spent
	stored.windowStart = stored.CreatedAt
	tenant := stored.Tenant
	m.mu.Lock()
	m.byID[tenant.TenantID] = &tenant
	if tenant.APIKeyHash != "" {
		m.byHash[tenant.APIKeyHash] = &tenant
	}
	m.mu.Unlock()
}

func (m *Manager) rollLocked(tenant *Tenant, now time.Time) {
	if tenant.windowStart.IsZero() || now.Sub(tenant.windowStart) >= time.Hour {
		tenant.windowStart = now
		tenant.spentUnits = 0
		tenant.SpentInWindowTusd8 = "0.000000"
	}
}

func (m *Manager) saveLocked(tenant *Tenant) {
	if m.persist == nil {
		return
	}
	raw, err := json.Marshal(storedTenant{Tenant: *tenant, Hash: tenant.APIKeyHash})
	if err != nil {
		return
	}
	m.persist(tenant.TenantID, string(raw))
}

func (t Tenant) public() Tenant {
	t.APIKeyHash = ""
	return t
}

type storedTenant struct {
	Tenant
	Hash string `json:"apiKeyHash"`
}

func hashKey(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func allowed(list []string, value string) bool {
	if len(list) == 0 {
		return true
	}
	for _, item := range list {
		if strings.EqualFold(item, value) {
			return true
		}
	}
	return false
}

func copyList(in []string) []string {
	out := make([]string, len(in))
	copy(out, in)
	return out
}

func parseTusd8(raw string) (int64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, fmt.Errorf("empty amount")
	}
	whole, frac, _ := strings.Cut(raw, ".")
	if frac == "" {
		frac = "0"
	}
	if len(frac) > 6 {
		frac = frac[:6]
	}
	for len(frac) < 6 {
		frac += "0"
	}
	var n int64
	for _, ch := range whole + frac {
		if ch < '0' || ch > '9' {
			return 0, fmt.Errorf("invalid tUSD8 amount")
		}
		n = n*10 + int64(ch-'0')
	}
	return n, nil
}

func formatTusd8(units int64) string {
	sign := ""
	if units < 0 {
		sign = "-"
		units = -units
	}
	return fmt.Sprintf("%s%d.%06d", sign, units/unitScale, units%unitScale)
}
