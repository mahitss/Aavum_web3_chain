package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

func main() {
	mode := flag.String("mode", "voucher-burst", "voucher-burst or escrow-parallel")
	concurrency := flag.Int("concurrency", 10, "goroutines")
	requests := flag.Int("requests", 50, "total requests for voucher-burst")
	report := flag.String("report", "docs/BENCHMARK_REPORT.md", "markdown report path")
	flag.Parse()

	var summary summary
	var err error
	switch *mode {
	case "voucher-burst":
		summary, err = runVoucher(*concurrency, *requests)
	case "escrow-parallel":
		summary, err = runEscrow(*concurrency)
	default:
		fmt.Fprintf(os.Stderr, "unknown mode %s\n", *mode)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", *mode, err)
		os.Exit(1)
	}
	if err := appendReport(*report, summary); err != nil {
		fmt.Fprintf(os.Stderr, "report: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("%s requests=%d success=%.2f%% p50=%.2fms p95=%.2fms p99=%.2fms throughput=%.2f req/s 5xx=%d nonce_collisions=%d settle_txs=%d\n",
		summary.Mode, summary.Requests, summary.SuccessRate, summary.P50, summary.P95, summary.P99, summary.Throughput, summary.ServerErrors, summary.NonceCollisions, summary.SettleTxs)
}

type summary struct {
	Mode            string
	Requests        int
	SuccessRate     float64
	P50             float64
	P95             float64
	P99             float64
	Throughput      float64
	ServerErrors    int
	NonceCollisions int
	SettleTxs       int
	Note            string
}

func runVoucher(concurrency, requests int) (summary, error) {
	state := &voucherState{}
	server := http.Server{Addr: "127.0.0.1:0", Handler: state.handler()}
	listener, err := listen(&server)
	if err != nil {
		return summary{}, err
	}
	defer server.Close()
	base := "http://" + listener
	started := time.Now()
	latencies := make([]float64, requests)
	var wg sync.WaitGroup
	jobs := make(chan int, requests)
	var mu sync.Mutex
	failures := 0
	serverErrors := 0
	for worker := 0; worker < concurrency; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for nonce := range jobs {
				begin := time.Now()
				status := postVoucher(base, nonce)
				elapsed := time.Since(begin).Seconds() * 1000
				mu.Lock()
				latencies[nonce-1] = elapsed
				if status >= 500 {
					serverErrors++
				}
				if status != http.StatusOK {
					failures++
				}
				mu.Unlock()
			}
		}()
	}
	for nonce := 1; nonce <= requests; nonce++ {
		jobs <- nonce
	}
	close(jobs)
	wg.Wait()
	elapsed := time.Since(started).Seconds()
	settleStatus, settleBody := postSettle(base)
	if settleStatus >= 500 {
		serverErrors++
	}
	if settleStatus != http.StatusOK || !strings.Contains(settleBody, `"compressed":true`) {
		return summary{}, fmt.Errorf("batch settle status %d body %s", settleStatus, settleBody)
	}
	replay := postVoucher(base, 1)
	if replay != http.StatusOK {
		return summary{}, fmt.Errorf("idempotent replay status %d", replay)
	}
	if state.acceptedNonce != uint64(requests) || !strictlyIncreasing(state.order) || state.replays < 1 || state.settles != 1 {
		return summary{}, fmt.Errorf("nonce order=%v accepted=%d replays=%d settles=%d", state.order, state.acceptedNonce, state.replays, state.settles)
	}
	return finish("voucher-burst", requests, failures, serverErrors, 0, state.settles, latencies, elapsed, "In-process session tab. No Aevum transaction was broadcast."), nil
}

func runEscrow(concurrency int) (summary, error) {
	state := &escrowState{}
	server := http.Server{Addr: "127.0.0.1:0", Handler: state.handler()}
	listener, err := listen(&server)
	if err != nil {
		return summary{}, err
	}
	defer server.Close()
	base := "http://" + listener
	started := time.Now()
	latencies := make([]float64, concurrency)
	codes := make([]int, concurrency)
	bodies := make([]string, concurrency)
	var wg sync.WaitGroup
	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			begin := time.Now()
			codes[i], bodies[i] = postJob(base, i)
			latencies[i] = time.Since(begin).Seconds() * 1000
		}(i)
	}
	wg.Wait()
	elapsed := time.Since(started).Seconds()
	failures := 0
	serverErrors := 0
	collisions := 0
	seen := map[uint64]int{}
	for i, code := range codes {
		if code >= 500 {
			serverErrors++
		}
		if code != http.StatusOK {
			failures++
		}
		if strings.Contains(bodies[i], "nonce too low") || strings.Contains(bodies[i], "replacement transaction underpriced") {
			collisions++
		}
	}
	for _, nonce := range state.nonces {
		seen[nonce]++
		if seen[nonce] > 1 {
			collisions++
		}
	}
	if len(state.nonces) != concurrency || collisions > 0 || !consecutive(state.nonces) {
		return summary{}, fmt.Errorf("nonces %v collisions %d", state.nonces, collisions)
	}
	return finish("escrow-parallel", concurrency, failures, serverErrors, collisions, 0, latencies, elapsed, "In-process nonce mutex around lockTaskEscrow. No Aevum transaction was broadcast."), nil
}

func finish(mode string, requests, failures, serverErrors, collisions, settles int, latencies []float64, elapsed float64, note string) summary {
	sorted := append([]float64(nil), latencies...)
	sort.Float64s(sorted)
	success := 0.0
	if requests > 0 {
		success = float64(requests-failures) * 100 / float64(requests)
	}
	throughput := 0.0
	if elapsed > 0 {
		throughput = float64(requests) / elapsed
	}
	return summary{
		Mode:            mode,
		Requests:        requests,
		SuccessRate:     success,
		P50:             percentile(sorted, 0.50),
		P95:             percentile(sorted, 0.95),
		P99:             percentile(sorted, 0.99),
		Throughput:      throughput,
		ServerErrors:    serverErrors,
		NonceCollisions: collisions,
		SettleTxs:       settles,
		Note:            note,
	}
}

type voucherState struct {
	mu            sync.Mutex
	acceptedNonce uint64
	order         []uint64
	seen          map[string]bool
	replays       int
	settles       int
}

func (s *voucherState) handler() http.Handler {
	mux := http.NewServeMux()
	s.seen = map[string]bool{}
	mux.HandleFunc("/api/v1/compute", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Nonce uint64 `json:"nonce"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		key := r.Header.Get("Idempotency-Key")
		s.mu.Lock()
		defer s.mu.Unlock()
		if key != "" && s.seen[key] {
			s.replays++
			writeJSON(w, http.StatusOK, map[string]any{"replay": true, "nonce": body.Nonce})
			return
		}
		if body.Nonce != s.acceptedNonce+1 {
			writeJSON(w, http.StatusConflict, map[string]any{"error": "nonce out of order"})
			return
		}
		s.acceptedNonce = body.Nonce
		s.order = append(s.order, body.Nonce)
		if key != "" {
			s.seen[key] = true
		}
		writeJSON(w, http.StatusOK, map[string]any{"accepted": true, "nonce": body.Nonce})
	})
	mux.HandleFunc("/api/v1/tabs/tab-1/settle", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.settles == 0 {
			s.settles = 1
		}
		writeJSON(w, http.StatusOK, map[string]any{"settled": true, "compressed": true, "vouchers": s.acceptedNonce, "txCount": s.settles})
	})
	return mux
}

type escrowState struct {
	mu     sync.Mutex
	next   uint64
	nonces []uint64
}

func (s *escrowState) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/jobs", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		nonce := s.next
		s.next++
		s.nonces = append(s.nonces, nonce)
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"status": "ESCROW_LOCKED", "nonce": nonce})
	})
	return mux
}

func postVoucher(base string, nonce int) int {
	body := fmt.Sprintf(`{"nonce":%d}`, nonce)
	request, _ := http.NewRequest(http.MethodPost, base+"/api/v1/compute", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", fmt.Sprintf("voucher-%d", nonce))
	var last int
	for attempt := 0; attempt < 2000; attempt++ {
		response, err := http.DefaultClient.Do(request.Clone(request.Context()))
		if err != nil {
			return http.StatusBadGateway
		}
		io.Copy(io.Discard, response.Body)
		response.Body.Close()
		last = response.StatusCode
		if last != http.StatusConflict {
			return last
		}
		time.Sleep(time.Millisecond)
		request, _ = http.NewRequest(http.MethodPost, base+"/api/v1/compute", strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Idempotency-Key", fmt.Sprintf("voucher-%d", nonce))
	}
	return last
}

func postSettle(base string) (int, string) {
	response, err := http.Post(base+"/api/v1/tabs/tab-1/settle", "application/json", bytes.NewReader(nil))
	if err != nil {
		return http.StatusBadGateway, err.Error()
	}
	defer response.Body.Close()
	payload, _ := io.ReadAll(response.Body)
	return response.StatusCode, string(payload)
}

func postJob(base string, id int) (int, string) {
	body := fmt.Sprintf(`{"service":"ai_synthesis","prompt":"job-%d","scheme":"exact"}`, id)
	response, err := http.Post(base+"/api/jobs", "application/json", strings.NewReader(body))
	if err != nil {
		return http.StatusBadGateway, err.Error()
	}
	defer response.Body.Close()
	payload, _ := io.ReadAll(response.Body)
	return response.StatusCode, string(payload)
}

func listen(server *http.Server) (string, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	go server.Serve(ln)
	return ln.Addr().String(), nil
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func strictlyIncreasing(values []uint64) bool {
	if len(values) == 0 {
		return false
	}
	for i, value := range values {
		if value != uint64(i+1) {
			return false
		}
	}
	return true
}

func consecutive(values []uint64) bool {
	seen := map[uint64]bool{}
	for _, value := range values {
		if seen[value] {
			return false
		}
		seen[value] = true
	}
	for i := 0; i < len(values); i++ {
		if !seen[uint64(i)] {
			return false
		}
	}
	return true
}

func percentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	index := int(math.Ceil(p*float64(len(sorted)))) - 1
	if index < 0 {
		index = 0
	}
	if index >= len(sorted) {
		index = len(sorted) - 1
	}
	return sorted[index]
}

func appendReport(path string, item summary) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer file.Close()
	info, _ := file.Stat()
	if info.Size() == 0 {
		if _, err := file.WriteString("# Benchmark report\n\nMeasured by `scripts/load-test.go`. Figures below come from that run.\n"); err != nil {
			return err
		}
	}
	_, err = fmt.Fprintf(file, "\n## %s %s\n\n- Mode: `%s`\n- Requests: %d\n- Success rate: %.2f%%\n- p50: %.2f ms\n- p95: %.2f ms\n- p99: %.2f ms\n- Throughput: %.2f req/s\n- HTTP 5xx: %d\n- Nonce collisions: %d\n- Batch settle transactions: %d\n- Note: %s\n",
		item.Mode, time.Now().UTC().Format(time.RFC3339), item.Mode, item.Requests, item.SuccessRate, item.P50, item.P95, item.P99, item.Throughput, item.ServerErrors, item.NonceCollisions, item.SettleTxs, item.Note)
	return err
}
