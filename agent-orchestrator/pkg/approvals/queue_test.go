package approvals

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestDoubleApproveLocksOnce(t *testing.T) {
	var grants atomic.Int32
	q := New(nil, func(event string, _ Request) {
		if event == "APPROVAL_GRANTED" {
			grants.Add(1)
		}
	})
	held := q.Hold(Request{Service: "chain_audit", QuotedMaxTusd8: "1.200000"}, time.Minute)
	start := make(chan struct{})
	var fresh atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, first, err := q.Approve(held.ApprovalID, "operator", "task-1")
			if err != nil {
				return
			}
			if first {
				fresh.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()
	if fresh.Load() != 1 || grants.Load() != 1 {
		t.Fatalf("fresh %d grants %d", fresh.Load(), grants.Load())
	}
	again, second, err := q.Approve(held.ApprovalID, "operator", "task-2")
	if err != nil || second || again.TaskID != "task-1" {
		t.Fatalf("second approve fresh=%v task=%s err=%v", second, again.TaskID, err)
	}
}

func TestExpiredApprovalCannotBeApproved(t *testing.T) {
	q := New(nil, nil)
	q.now = func() time.Time { return time.Unix(100, 0) }
	held := q.Hold(Request{Service: "chain_audit"}, time.Second)
	q.now = func() time.Time { return time.Unix(200, 0) }
	if _, fresh, err := q.Approve(held.ApprovalID, "operator", "task"); err == nil || fresh {
		t.Fatalf("expected expiry, fresh=%v err=%v", fresh, err)
	}
	item, _ := q.Get(held.ApprovalID)
	if item.Status != Expired {
		t.Fatalf("status %s", item.Status)
	}
}

func TestSweeperExpiresPendingRows(t *testing.T) {
	var audits []string
	q := New(nil, func(event string, _ Request) { audits = append(audits, event) })
	q.now = func() time.Time { return time.Unix(100, 0) }
	q.Hold(Request{Service: "web_brief"}, time.Second)
	q.now = func() time.Time { return time.Unix(200, 0) }
	expired := q.Expire()
	if len(expired) != 1 || expired[0].Status != Expired {
		t.Fatalf("%+v", expired)
	}
	if len(q.List(Pending)) != 0 {
		t.Fatal("pending remained")
	}
}
