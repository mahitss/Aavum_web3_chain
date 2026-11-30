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
