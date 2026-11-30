package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	_ "modernc.org/sqlite"
)

// DB is a crash-safe SQLite ledger. A nil DB means the process stays in memory.
type DB struct {
	mu sync.Mutex
	db *sql.DB
}

func Open(path string) (*DB, error) {
	if path == "" {
		return nil, nil
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(`PRAGMA journal_mode=WAL; PRAGMA synchronous=NORMAL;
CREATE TABLE IF NOT EXISTS records (
  kind TEXT NOT NULL,
  id TEXT NOT NULL,
  body TEXT NOT NULL,
  PRIMARY KEY (kind, id)
);
CREATE TABLE IF NOT EXISTS tenants (
  tenant_id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  api_key_hash TEXT NOT NULL,
  hourly_sub_limit_tusd8 TEXT NOT NULL,
  allowed_services TEXT NOT NULL,
  allowed_schemes TEXT NOT NULL,
  status TEXT NOT NULL,
  created_at TEXT NOT NULL,
  body TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS workflows (
  workflow_id TEXT PRIMARY KEY,
  status TEXT NOT NULL,
  spent_tusd8 TEXT NOT NULL,
  body TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS schedules (
  schedule_id TEXT PRIMARY KEY,
  tenant_id TEXT NOT NULL,
  name TEXT NOT NULL,
  cron_expr TEXT NOT NULL,
  target_type TEXT NOT NULL,
  payload_json TEXT NOT NULL,
  max_run_budget_tusd8 TEXT NOT NULL,
  max_period_budget_tusd8 TEXT NOT NULL,
  cost_center TEXT NOT NULL,
  status TEXT NOT NULL,
  last_run_at TEXT NOT NULL,
  next_run_at TEXT NOT NULL,
  body TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS approval_requests (
  approval_id TEXT PRIMARY KEY,
  tenant_id TEXT NOT NULL,
  service TEXT NOT NULL,
  scheme TEXT NOT NULL,
  quoted_max_tusd8 TEXT NOT NULL,
  status TEXT NOT NULL,
  expires_at TEXT NOT NULL,
  body TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS dispute_cases (
  task_id TEXT PRIMARY KEY,
  worker_address TEXT NOT NULL,
  dispute_reason TEXT NOT NULL,
  bundle_digest TEXT NOT NULL,
  body TEXT NOT NULL
);`); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &DB{db: db}, nil
}

func (d *DB) Close() error {
	if d == nil || d.db == nil {
		return nil
	}
	return d.db.Close()
}

func (d *DB) SaveTenant(body string) error {
	if d == nil {
		return nil
	}
	var row struct {
		TenantID string   `json:"tenantId"`
		Name     string   `json:"name"`
		Hash     string   `json:"apiKeyHash"`
		Hourly   string   `json:"hourlySubLimitTusd8"`
		Services []string `json:"allowedServices"`
		Schemes  []string `json:"allowedSchemes"`
		Status   string   `json:"status"`
		Created  string   `json:"createdAt"`
	}
	if err := json.Unmarshal([]byte(body), &row); err != nil || row.TenantID == "" {
		return fmt.Errorf("tenant record is incomplete")
	}
	services, _ := json.Marshal(row.Services)
	schemes, _ := json.Marshal(row.Schemes)
	d.mu.Lock()
	defer d.mu.Unlock()
	_, err := d.db.Exec(`INSERT INTO tenants(tenant_id, name, api_key_hash, hourly_sub_limit_tusd8, allowed_services, allowed_schemes, status, created_at, body)
VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(tenant_id) DO UPDATE SET
  name=excluded.name, api_key_hash=excluded.api_key_hash, hourly_sub_limit_tusd8=excluded.hourly_sub_limit_tusd8,
  allowed_services=excluded.allowed_services, allowed_schemes=excluded.allowed_schemes, status=excluded.status,
  created_at=excluded.created_at, body=excluded.body`,
		row.TenantID, row.Name, row.Hash, row.Hourly, string(services), string(schemes), row.Status, row.Created, body)
	return err
}

func (d *DB) LoadTenants() ([]string, error) {
	if d == nil {
		return nil, nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	rows, err := d.db.Query(`SELECT body FROM tenants ORDER BY tenant_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		out = append(out, body)
	}
	return out, rows.Err()
}

func (d *DB) SaveWorkflow(id, status, spent, body string) error {
	if d == nil {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	_, err := d.db.Exec(`INSERT INTO workflows(workflow_id, status, spent_tusd8, body)
VALUES(?, ?, ?, ?)
ON CONFLICT(workflow_id) DO UPDATE SET status=excluded.status, spent_tusd8=excluded.spent_tusd8, body=excluded.body`,
		id, status, spent, body)
	return err
}

func (d *DB) LoadWorkflow(id string) (string, error) {
	if d == nil {
		return "", nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	var body string
	err := d.db.QueryRow(`SELECT body FROM workflows WHERE workflow_id=?`, id).Scan(&body)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return body, err
}

func (d *DB) SaveSchedule(body string) error {
	if d == nil {
		return nil
	}
	var row struct {
		ID       string `json:"scheduleId"`
		TenantID string `json:"tenantId"`
		Name     string `json:"name"`
		Cron     string `json:"cronExpr"`
		Target   string `json:"targetType"`
		Payload  string `json:"payloadJson"`
		Run      string `json:"maxRunBudgetTusd8"`
		Period   string `json:"maxPeriodBudgetTusd8"`
		Center   string `json:"costCenter"`
		Status   string `json:"status"`
		Last     string `json:"lastRunAt"`
		Next     string `json:"nextRunAt"`
	}
	if err := json.Unmarshal([]byte(body), &row); err != nil || row.ID == "" {
		return fmt.Errorf("schedule record is incomplete")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	_, err := d.db.Exec(`INSERT INTO schedules(schedule_id, tenant_id, name, cron_expr, target_type, payload_json, max_run_budget_tusd8, max_period_budget_tusd8, cost_center, status, last_run_at, next_run_at, body)
VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(schedule_id) DO UPDATE SET
 tenant_id=excluded.tenant_id, name=excluded.name, cron_expr=excluded.cron_expr, target_type=excluded.target_type,
 payload_json=excluded.payload_json, max_run_budget_tusd8=excluded.max_run_budget_tusd8,
 max_period_budget_tusd8=excluded.max_period_budget_tusd8, cost_center=excluded.cost_center,
 status=excluded.status, last_run_at=excluded.last_run_at, next_run_at=excluded.next_run_at, body=excluded.body`,
		row.ID, row.TenantID, row.Name, row.Cron, row.Target, row.Payload, row.Run, row.Period, row.Center, row.Status, row.Last, row.Next, body)
	return err
}

func (d *DB) LoadSchedules() ([]string, error) {
	if d == nil {
		return nil, nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	rows, err := d.db.Query(`SELECT body FROM schedules ORDER BY schedule_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		out = append(out, body)
	}
	return out, rows.Err()
}

func (d *DB) Put(kind, id, body string) error {
	if d == nil {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	_, err := d.db.Exec(`INSERT INTO records(kind, id, body) VALUES(?, ?, ?)
ON CONFLICT(kind, id) DO UPDATE SET body=excluded.body`, kind, id, body)
	return err
}

func (d *DB) Get(kind, id string) (string, bool, error) {
	if d == nil {
		return "", false, nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	var body string
	err := d.db.QueryRow(`SELECT body FROM records WHERE kind=? AND id=?`, kind, id).Scan(&body)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return body, true, nil
}

func (d *DB) List(kind string) ([]string, error) {
	if d == nil {
		return nil, nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	rows, err := d.db.Query(`SELECT body FROM records WHERE kind=? ORDER BY id`, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		out = append(out, body)
	}
	return out, rows.Err()
}

func (d *DB) Integrity() (string, error) {
	if d == nil || d.db == nil {
		return "", fmt.Errorf("sqlite store is unset")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	var result string
	err := d.db.QueryRow(`PRAGMA integrity_check`).Scan(&result)
	return result, err
}

func (d *DB) VacuumInto(dest string) error {
	if d == nil || d.db == nil {
		return fmt.Errorf("sqlite store is unset")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	escaped := strings.ReplaceAll(dest, `'`, `''`)
	_, err := d.db.Exec(`VACUUM INTO '` + escaped + `'`)
	return err
}

func (d *DB) SaveApproval(body string) error {
	if d == nil {
		return nil
	}
	var row struct {
		ApprovalID     string `json:"approvalId"`
		TenantID       string `json:"tenantId"`
		Service        string `json:"service"`
		Scheme         string `json:"scheme"`
		QuotedMaxTusd8 string `json:"quotedMaxTusd8"`
		Status         string `json:"status"`
		ExpiresAt      string `json:"expiresAt"`
	}
	if err := json.Unmarshal([]byte(body), &row); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	_, err := d.db.Exec(`INSERT INTO approval_requests(approval_id, tenant_id, service, scheme, quoted_max_tusd8, status, expires_at, body)
VALUES(?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(approval_id) DO UPDATE SET status=excluded.status, expires_at=excluded.expires_at, body=excluded.body`,
		row.ApprovalID, row.TenantID, row.Service, row.Scheme, row.QuotedMaxTusd8, row.Status, row.ExpiresAt, body)
	return err
}

func (d *DB) LoadApprovals() ([]string, error) {
	if d == nil {
		return nil, nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	rows, err := d.db.Query(`SELECT body FROM approval_requests`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		out = append(out, body)
	}
	return out, rows.Err()
}

func (d *DB) SaveDispute(body string) error {
	if d == nil {
		return nil
	}
	var row struct {
		Bundle struct {
			TaskID        string `json:"taskId"`
			WorkerAddress string `json:"workerAddress"`
			DisputeReason string `json:"disputeReason"`
		} `json:"bundle"`
		BundleDigest string `json:"bundleDigest"`
	}
	if err := json.Unmarshal([]byte(body), &row); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	_, err := d.db.Exec(`INSERT INTO dispute_cases(task_id, worker_address, dispute_reason, bundle_digest, body)
VALUES(?, ?, ?, ?, ?)
ON CONFLICT(task_id) DO UPDATE SET body=excluded.body, bundle_digest=excluded.bundle_digest`,
		row.Bundle.TaskID, row.Bundle.WorkerAddress, row.Bundle.DisputeReason, row.BundleDigest, body)
	return err
}

func (d *DB) LoadDisputes() ([]string, error) {
	if d == nil {
		return nil, nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	rows, err := d.db.Query(`SELECT body FROM dispute_cases`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		out = append(out, body)
	}
	return out, rows.Err()
}

func (d *DB) Delete(kind, id string) error {
	if d == nil {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	_, err := d.db.Exec(`DELETE FROM records WHERE kind=? AND id=?`, kind, id)
	if err != nil {
		return fmt.Errorf("delete %s %s: %w", kind, id, err)
	}
	return nil
}
