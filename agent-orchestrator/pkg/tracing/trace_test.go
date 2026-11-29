package tracing

import (
	"strings"
	"testing"
	"time"
)

func TestTraceparentAndStitchedWorkerSpans(t *testing.T) {
	trace := New()
	header := trace.Header()
	parts := strings.Split(header, "-")
	if len(parts) != 4 || parts[0] != "00" || len(parts[1]) != 32 || len(parts[2]) != 16 || parts[3] != "01" {
		t.Fatalf("traceparent %s", header)
	}
	probe := trace.Begin("http_402_probe", "orchestrator")
	time.Sleep(time.Millisecond)
	probe.End("ok")
	paid := trace.Begin("worker_paid_retry", "orchestrator")
	trace.IngestWorker(paid.Started(), `[{"name":"escrow_rpc_verify","startOffsetUs":100,"durationUs":200,"status":"ok"},{"name":"compute_execution","startOffsetUs":400,"durationUs":800,"status":"ok"},{"name":"aevum_claim_settle","startOffsetUs":1300,"durationUs":500,"status":"ok"}]`)
	paid.End("ok")
	spans := trace.Snapshot()
	if len(spans) != 5 {
		t.Fatalf("spans %#v", spans)
	}
	if spans[0].Name != "http_402_probe" || spans[0].Service != "orchestrator" || spans[0].DurationMs <= 0 {
		t.Fatalf("probe %#v", spans[0])
	}
	var worker int
	for _, span := range spans {
		if span.Service == "worker" {
			worker++
			if span.DurationMs <= 0 {
				t.Fatalf("worker span %#v", span)
			}
		}
	}
	if worker != 3 {
		t.Fatalf("worker spans %d in %#v", worker, spans)
	}
}
