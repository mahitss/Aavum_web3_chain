package anomaly

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/big"
	"sort"
	"sync"
	"time"
)

const (
	window              = 60 * time.Second
	loopLimit           = 3
	estimatedLockWei    = 50_000_000_000_000_000
	defaultMultiplier   = 2.0
	baselineSampleCount = 3
)

type Guard struct {
	mu         sync.Mutex
	multiplier float64
	now        func() time.Time
	hits       []promptHit
	quotes     map[string][]*big.Int
	loops      uint64
	spikes     uint64
	gasSaved   *big.Int
}

type promptHit struct {
	service string
	digest  string
	at      time.Time
}

type Stats struct {
	BlockedLoops           uint64 `json:"blockedLoops"`
	BlockedPriceSpikes     uint64 `json:"blockedPriceSpikes"`
	EstimatedGasSavedWei   string `json:"estimatedGasSavedWei"`
	EstimatedGasSavedTqday string `json:"estimatedGasSavedTqday"`
}

func New(multiplier float64) *Guard {
	if multiplier <= 1 {
		multiplier = defaultMultiplier
	}
	return &Guard{
		multiplier: multiplier,
		now:        time.Now,
		quotes:     map[string][]*big.Int{},
		gasSaved:   big.NewInt(0),
	}
}

func (g *Guard) AllowPrompt(service, prompt string, override bool) error {
	if override {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	g.prune(now)
	digest := hashPrompt(prompt)
	count := 0
	for _, hit := range g.hits {
		if hit.service == service && hit.digest == digest {
			count++
		}
	}
	if count >= loopLimit {
		g.loops++
		g.gasSaved.Add(g.gasSaved, big.NewInt(estimatedLockWei))
		return fmt.Errorf("ANOMALY_LOOP_DETECTED")
	}
	g.hits = append(g.hits, promptHit{service: service, digest: digest, at: now})
	return nil
}

func (g *Guard) AllowPrice(service string, amount *big.Int) error {
	if amount == nil || amount.Sign() <= 0 {
		return fmt.Errorf("ANOMALY_PRICE_SPIKE")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	samples := g.quotes[service]
	if len(samples) < baselineSampleCount {
		g.quotes[service] = append(samples, new(big.Int).Set(amount))
		return nil
	}
	median := medianOf(samples)
	limit := scale(median, g.multiplier)
	if amount.Cmp(limit) > 0 {
		g.spikes++
		g.gasSaved.Add(g.gasSaved, big.NewInt(estimatedLockWei))
		return fmt.Errorf("ANOMALY_PRICE_SPIKE")
	}
	g.quotes[service] = append(samples, new(big.Int).Set(amount))
	return nil
}

func (g *Guard) Stats() Stats {
	g.mu.Lock()
	defer g.mu.Unlock()
	saved := new(big.Int).Set(g.gasSaved)
	return Stats{
		BlockedLoops:           g.loops,
		BlockedPriceSpikes:     g.spikes,
		EstimatedGasSavedWei:   saved.String(),
		EstimatedGasSavedTqday: formatTqday(saved),
	}
}

func (g *Guard) prune(now time.Time) {
	kept := g.hits[:0]
	for _, hit := range g.hits {
		if now.Sub(hit.at) <= window {
			kept = append(kept, hit)
		}
	}
	g.hits = kept
}

func hashPrompt(prompt string) string {
	sum := sha256.Sum256([]byte(prompt))
	return hex.EncodeToString(sum[:])
}

func medianOf(samples []*big.Int) *big.Int {
	ordered := make([]*big.Int, len(samples))
	for i, sample := range samples {
		ordered[i] = new(big.Int).Set(sample)
	}
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].Cmp(ordered[j]) < 0 })
	mid := len(ordered) / 2
	if len(ordered)%2 == 1 {
		return ordered[mid]
	}
	return new(big.Int).Rsh(new(big.Int).Add(ordered[mid-1], ordered[mid]), 1)
}

func scale(value *big.Int, multiplier float64) *big.Int {
	scaled := new(big.Float).Mul(new(big.Float).SetInt(value), big.NewFloat(multiplier))
	out, _ := scaled.Int(nil)
	return out
}

func formatTqday(wei *big.Int) string {
	micro := new(big.Int).Quo(new(big.Int).Set(wei), big.NewInt(1_000_000_000_000))
	whole := new(big.Int).Quo(micro, big.NewInt(1_000_000))
	frac := new(big.Int).Mod(micro, big.NewInt(1_000_000))
	return fmt.Sprintf("%s.%06d", whole.String(), frac.Int64())
}
