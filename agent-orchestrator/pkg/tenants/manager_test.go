package tenants

import (
	"sync"
	"sync/atomic"
	"testing"
)

func TestTenantsCannotCrossQuotasOrReceipts(t *testing.T) {
	manager := New()
	research, researchKey, err := manager.Create("agent_research_01", "research-bot", "1.00", []string{"web_brief"}, []string{"exact"})
	if err != nil {
		t.Fatal(err)
	}
	audit, auditKey, err := manager.Create("agent_audit_01", "audit-bot", "1.00", []string{"chain_audit"}, []string{"exact"})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var researchOK, auditOK atomic.Int32
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			if _, err := manager.Authorize(researchKey, "web_brief", "exact", 600_000); err == nil {
				researchOK.Add(1)
			}
		}()
		go func() {
			defer wg.Done()
			if _, err := manager.Authorize(auditKey, "chain_audit", "exact", 600_000); err == nil {
				auditOK.Add(1)
			}
		}()
	}
	wg.Wait()
	if researchOK.Load() != 1 || auditOK.Load() != 1 {
		t.Fatalf("research accepts %d audit accepts %d", researchOK.Load(), auditOK.Load())
	}
	if _, err := manager.Authorize(researchKey, "chain_audit", "exact", 1); err == nil {
		t.Fatal("research tenant used an audit service")
	}
	manager.PutReceipt(research.TenantID, "0xaaa", "research-receipt")
	manager.PutReceipt(audit.TenantID, "0xbbb", "audit-receipt")
	if _, ok := manager.Receipt(research.TenantID, "0xbbb"); ok {
		t.Fatal("research tenant read the audit receipt")
	}
	body, ok := manager.Receipt(audit.TenantID, "0xbbb")
	if !ok || body != "audit-receipt" {
		t.Fatalf("audit receipt %q ok=%v", body, ok)
	}
	if err := manager.SetStatus(research.TenantID, "FROZEN"); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Authorize(researchKey, "web_brief", "exact", 1); err == nil {
		t.Fatal("frozen tenant was authorized")
	}
}
