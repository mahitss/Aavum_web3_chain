package discovery

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

type fakeCheck struct {
	id  uint64
	bps uint64
	err error
}

func (f fakeCheck) Check(context.Context, string) (uint64, uint64, error) {
	return f.id, f.bps, f.err
}

func TestCrawlKeepsRegisteredUptoQuote(t *testing.T) {
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/.well-known/nexus402.json" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"worker":"0x1111111111111111111111111111111111111111",
			"network":"eip155:44005",
			"schemes":["exact"],
			"services":[
				{"name":"ai_synthesis","priceUnits":"250000","schemes":["exact","upto"],"uptoUnits":"500000","input":"prompt text"},
				{"name":"chain_audit","priceUnits":"900000","schemes":["exact"],"input":"address"}
			]
		}`))
	}))
	defer worker.Close()

	catalog := New(worker.URL, fakeCheck{id: 7, bps: 9100})
	catalog.now = func() time.Time { return time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC) }
	catalog.Crawl(context.Background())

	listed := catalog.List("eip155:44005", "upto", "500000", "8500")
	if len(listed) != 1 {
		t.Fatalf("resources %#v", listed)
	}
	got := listed[0]
	if got.Service != "ai_synthesis" || got.ERC8004AgentID != 7 || got.ReliabilityBps != 9100 {
		t.Fatalf("resource %#v", got)
	}
	if got.Accepts[0].Amount != "500000" || got.Accepts[0].Asset == "" || got.Accepts[0].PayTo == "" {
		t.Fatalf("accept %#v", got.Accepts)
	}
	if got.LastVerifiedAt != "2026-11-29T00:00:00Z" {
		t.Fatalf("verified %s", got.LastVerifiedAt)
	}
	if len(catalog.List("eip155:1", "upto", "500000", "8500")) != 0 {
		t.Fatal("other networks must be filtered out")
	}
}

func TestRegisterRejectsUnmintedPassport(t *testing.T) {
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"worker":"0x2222222222222222222222222222222222222222","network":"eip155:44005","services":[{"name":"web_brief","priceUnits":"150000"}]}`))
	}))
	defer worker.Close()
	catalog := New("", fakeCheck{err: ErrUnregistered})
	if _, err := catalog.Register(context.Background(), worker.URL); err == nil {
		t.Fatal("expected passport rejection")
	}
}
