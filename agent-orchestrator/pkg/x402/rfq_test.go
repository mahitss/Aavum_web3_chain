package x402

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSelectLowestPriceRespectsReliabilityFloor(t *testing.T) {
	cheap := bid("http://cheap", 220_000, 7000, true)
	steady := bid("http://steady", 250_000, 9000, true)
	chosen, err := SelectBids("lowest_price", []Bid{cheap, steady}, 8000, big.NewInt(1_000_000))
	if err != nil {
		t.Fatal(err)
	}
	if winnerOf(chosen) != "http://steady" {
		t.Fatalf("winner = %s", winnerOf(chosen))
	}
}

func TestSelectHighestSLA(t *testing.T) {
	low := bid("http://low", 100_000, 8100, true)
	high := bid("http://high", 200_000, 9900, true)
	over := bid("http://over", 2_000_000, 10000, true)
	chosen, err := SelectBids("highest_sla", []Bid{low, high, over}, 8000, big.NewInt(250_000))
	if err != nil {
		t.Fatal(err)
	}
	if winnerOf(chosen) != "http://high" {
		t.Fatalf("winner = %s", winnerOf(chosen))
	}
}

func TestSelectBalancedPrefersSavingsAndReliability(t *testing.T) {
	saver := bid("http://saver", 100, 8000, true)
	premium := bid("http://premium", 200, 10000, true)
	chosen, err := SelectBids("balanced", []Bid{premium, saver}, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if winnerOf(chosen) != "http://saver" {
		t.Fatalf("winner = %s", winnerOf(chosen))
	}
}

func TestProbeSelectsLowerQuoteAcrossTwoWorkers(t *testing.T) {
	cheap := quoteServer(t, "220000")
	defer cheap.Close()
	dear := quoteServer(t, "250000")
	defer dear.Close()
	bids := ProbeWorkers(context.Background(), []QuoteTarget{{URL: cheap.URL}, {URL: dear.URL}}, "ai_synthesis", "probe")
	chosen, err := SelectBids("lowest_price", bids, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if winnerOf(chosen) != cheap.URL {
		t.Fatalf("winner = %s bids=%+v", winnerOf(chosen), chosen)
	}
}

func TestCapacityPenaltyPrefersCoolerWorker(t *testing.T) {
	hot := bid("http://hot", 200_000, 9900, true)
	hot.CapacityPct = 90
	cool := bid("http://cool", 200_000, 9000, true)
	cool.CapacityPct = 10
	chosen, err := SelectBids("highest_sla", []Bid{hot, cool}, 8000, big.NewInt(1_000_000))
	if err != nil {
		t.Fatal(err)
	}
	if winnerOf(chosen) != "http://cool" {
		t.Fatalf("winner = %s", winnerOf(chosen))
	}
}

func bid(url string, units int64, bps uint64, known bool) Bid {
	amount := big.NewInt(units)
	return Bid{URL: url, units: amount, AmountUnits: amount.String(), ReliabilityBps: bps, ReputationKnown: known}
}

func winnerOf(bids []Bid) string {
	for _, bid := range bids {
		if bid.Winner {
			return bid.URL
		}
	}
	return ""
}

func quoteServer(t *testing.T, amount string) *httptest.Server {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"x402Version": 2,
		"accepts": []map[string]any{{
			"scheme":        "exact",
			"network":       "eip155:44005",
			"asset":         "0x456569838f1d43009A91ebA4263147Afd7233483",
			"amount":        amount,
			"payTo":         "0x3000000000000000000000000000000000000003",
			"taskHash":      "0x1111111111111111111111111111111111111111111111111111111111111111",
			"timeoutBlocks": 50,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	header := base64.StdEncoding.EncodeToString(payload)
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("PAYMENT-REQUIRED", header)
		w.WriteHeader(http.StatusPaymentRequired)
	}))
}
