package x402

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nexus402/agent-orchestrator/pkg/tracing"
)

const ProbeTimeout = 1500 * time.Millisecond

type QuoteTarget struct {
	URL             string
	ReliabilityBps  uint64
	ReputationKnown bool
	PassportID      uint64
	Worker          string
}

type Bid struct {
	URL             string `json:"url"`
	Amount          string `json:"amount"`
	AmountUnits     string `json:"amountUnits"`
	Scheme          string `json:"scheme"`
	TimeoutBlocks   uint64 `json:"timeoutBlocks"`
	ReliabilityBps  uint64 `json:"reliabilityBps"`
	ReputationKnown bool   `json:"reputationKnown"`
	PassportID      uint64 `json:"passportId"`
	Worker          string `json:"worker"`
	Winner          bool   `json:"winner"`
	CapacityPct     int    `json:"capacityPct,omitempty"`
	QueueDepth      int    `json:"queueDepth,omitempty"`
	Error           string `json:"error,omitempty"`
	units           *big.Int
}

func ProbeWorkers(ctx context.Context, targets []QuoteTarget, service string, prompt string) []Bid {
	bids := make([]Bid, len(targets))
	var group sync.WaitGroup
	for index, target := range targets {
		group.Add(1)
		go func(index int, target QuoteTarget) {
			defer group.Done()
			bids[index] = probeOne(ctx, target, service, prompt)
		}(index, target)
	}
	group.Wait()
	return bids
}

func SelectBids(strategy string, bids []Bid, minBps uint64, maxAmount *big.Int) ([]Bid, error) {
	candidates := make([]Bid, 0, len(bids))
	for _, bid := range bids {
		if bid.Error != "" || bid.units == nil {
			continue
		}
		candidates = append(candidates, bid)
	}
	if len(candidates) == 0 {
		return bids, fmt.Errorf("no worker returned a payable quote")
	}
	var winner Bid
	var err error
	switch strategy {
	case "lowest_price":
		winner, err = lowestPrice(candidates, minBps)
	case "highest_sla":
		winner, err = highestSLA(candidates, maxAmount)
	case "balanced":
		winner, err = balanced(candidates, maxAmount)
	default:
		return bids, fmt.Errorf("strategy must be lowest_price, highest_sla, or balanced")
	}
	if err != nil {
		return bids, err
	}
	marked := append([]Bid(nil), bids...)
	for index := range marked {
		marked[index].Winner = marked[index].URL == winner.URL && marked[index].Error == ""
	}
	return marked, nil
}

func lowestPrice(candidates []Bid, minBps uint64) (Bid, error) {
	eligible := make([]Bid, 0, len(candidates))
	for _, bid := range candidates {
		if bid.ReputationKnown && bid.ReliabilityBps < minBps {
			continue
		}
		eligible = append(eligible, bid)
	}
	if len(eligible) == 0 {
		return Bid{}, fmt.Errorf("no quote meets the reliability floor")
	}
	sort.Slice(eligible, func(i, j int) bool {
		cmp := eligible[i].units.Cmp(eligible[j].units)
		if cmp != 0 {
			return cmp < 0
		}
		if scoredBps(eligible[i]) != scoredBps(eligible[j]) {
			return scoredBps(eligible[i]) > scoredBps(eligible[j])
		}
		return eligible[i].URL < eligible[j].URL
	})
	return eligible[0], nil
}

func highestSLA(candidates []Bid, maxAmount *big.Int) (Bid, error) {
	eligible := underCap(candidates, maxAmount)
	if len(eligible) == 0 {
		return Bid{}, fmt.Errorf("no quote is within the per-task cap")
	}
	sort.Slice(eligible, func(i, j int) bool {
		if scoredBps(eligible[i]) != scoredBps(eligible[j]) {
			return scoredBps(eligible[i]) > scoredBps(eligible[j])
		}
		cmp := eligible[i].units.Cmp(eligible[j].units)
		if cmp != 0 {
			return cmp < 0
		}
		return eligible[i].URL < eligible[j].URL
	})
	return eligible[0], nil
}

func balanced(candidates []Bid, maxAmount *big.Int) (Bid, error) {
	eligible := underCap(candidates, maxAmount)
	if len(eligible) == 0 {
		return Bid{}, fmt.Errorf("no quote is within the per-task cap")
	}
	minUnits := new(big.Int).Set(eligible[0].units)
	maxUnits := new(big.Int).Set(eligible[0].units)
	for _, bid := range eligible[1:] {
		if bid.units.Cmp(minUnits) < 0 {
			minUnits = bid.units
		}
		if bid.units.Cmp(maxUnits) > 0 {
			maxUnits = bid.units
		}
	}
	span := new(big.Int).Sub(maxUnits, minUnits)
	best := eligible[0]
	bestScore := score(best, span, maxUnits)
	for _, bid := range eligible[1:] {
		value := score(bid, span, maxUnits)
		if value > bestScore || (value == bestScore && bid.URL < best.URL) {
			best = bid
			bestScore = value
		}
	}
	return best, nil
}

func score(bid Bid, span *big.Int, maxUnits *big.Int) float64 {
	reliability := float64(scoredBps(bid)) / 10_000
	savings := 1.0
	if span.Sign() > 0 {
		gap := new(big.Int).Sub(maxUnits, bid.units)
		part, _ := new(big.Float).SetInt(gap).Float64()
		whole, _ := new(big.Float).SetInt(span).Float64()
		if whole > 0 {
			savings = part / whole
		}
	}
	return 0.6*reliability + 0.4*savings
}

func underCap(candidates []Bid, maxAmount *big.Int) []Bid {
	if maxAmount == nil {
		return candidates
	}
	out := make([]Bid, 0, len(candidates))
	for _, bid := range candidates {
		if bid.units.Cmp(maxAmount) <= 0 {
			out = append(out, bid)
		}
	}
	return out
}

func probeOne(ctx context.Context, target QuoteTarget, service string, prompt string) Bid {
	bid := Bid{
		URL:             strings.TrimRight(target.URL, "/"),
		ReliabilityBps:  target.ReliabilityBps,
		ReputationKnown: target.ReputationKnown,
		PassportID:      target.PassportID,
		Worker:          target.Worker,
	}
	body, _ := json.Marshal(map[string]string{"prompt": prompt, "service": service})
	callCtx, cancel := context.WithTimeout(ctx, ProbeTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(callCtx, http.MethodPost, bid.URL+"/api/v1/compute", bytes.NewReader(body))
	if err != nil {
		bid.Error = err.Error()
		return bid
	}
	request.Header.Set("Content-Type", "application/json")
	tracing.Stamp(request, nil)
	client := &http.Client{Timeout: ProbeTimeout}
	response, err := client.Do(request)
	if err != nil {
		bid.Error = err.Error()
		return bid
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, response.Body)
	bid.CapacityPct = headerInt(response.Header.Get("X-Nexus402-Capacity-Pct"))
	bid.QueueDepth = headerInt(response.Header.Get("X-Nexus402-Queue-Depth"))
	if response.StatusCode != http.StatusPaymentRequired {
		bid.Error = fmt.Sprintf("HTTP %d", response.StatusCode)
		return bid
	}
	encoded := response.Header.Get("PAYMENT-REQUIRED")
	challenge, err := parsePaymentRequired(encoded, "")
	if err != nil {
		bid.Error = err.Error()
		return bid
	}
	bid.units = challenge.Amount
	bid.AmountUnits = challenge.Amount.String()
	bid.Amount = formatUnits(challenge.Amount)
	bid.Scheme = quotedScheme(encoded)
	bid.TimeoutBlocks = challenge.TimeoutBlocks
	if bid.Worker == "" {
		bid.Worker = challenge.Receiver.Hex()
	}
	return bid
}

func scoredBps(bid Bid) uint64 {
	if bid.CapacityPct > 80 {
		return bid.ReliabilityBps * 4 / 5
	}
	return bid.ReliabilityBps
}

func headerInt(value string) int {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}
	n := 0
	for _, ch := range value {
		if ch < '0' || ch > '9' {
			return 0
		}
		n = n*10 + int(ch-'0')
	}
	return n
}

func quotedScheme(encoded string) string {
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "exact"
	}
	var envelope struct {
		Accepts []struct {
			Scheme string `json:"scheme"`
		} `json:"accepts"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return "exact"
	}
	for _, accept := range envelope.Accepts {
		if accept.Scheme == "exact" || accept.Scheme == "nexus-escrow-v1" {
			return accept.Scheme
		}
	}
	if len(envelope.Accepts) > 0 {
		return envelope.Accepts[0].Scheme
	}
	return "exact"
}

func formatUnits(amount *big.Int) string {
	if amount == nil {
		return ""
	}
	whole := new(big.Int).Div(amount, big.NewInt(1_000_000))
	frac := new(big.Int).Mod(amount, big.NewInt(1_000_000))
	return fmt.Sprintf("%s.%06d", whole.String(), frac.Int64())
}
