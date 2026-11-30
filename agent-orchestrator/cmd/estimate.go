package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/gin-gonic/gin"
	"github.com/nexus402/agent-orchestrator/pkg/aevum"
)

type estimateResult struct {
	QuotedMaxTusd8               string `json:"quotedMaxTusd8"`
	EstimatedGasTqday            string `json:"estimatedGasTqday"`
	RemainingHourlyHeadroomTusd8 string `json:"remainingHourlyHeadroomTusd8"`
	WillPassCaps                 bool   `json:"willPassCaps"`
	EstimatedBatchGasSavingsPct  int    `json:"estimatedBatchGasSavingsPct"`
	GasNote                      string `json:"gasNote,omitempty"`
}

type estimateStub struct {
	quoted   *big.Int
	headroom aevum.SpendHeadroom
	perTxWei *big.Int
	probeErr error
	chainErr error
}

func (s *Server) handleEstimate(c *gin.Context) {
	var body struct {
		Service   string `json:"service"`
		Scheme    string `json:"scheme"`
		CallCount int    `json:"callCount"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "service, scheme, and callCount are required"})
		return
	}
	body.Service = strings.TrimSpace(body.Service)
	body.Scheme = strings.TrimSpace(body.Scheme)
	if body.Service == "" || !knownScheme(body.Scheme) || body.CallCount < 1 || body.CallCount > 10 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "service, scheme, and callCount are required"})
		return
	}
	if _, ok := s.bindTenant(c, body.Service, body.Scheme); !ok {
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 8*time.Second)
	defer cancel()

	quoted, err := s.quoteService(ctx, body.Service, body.Scheme)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	headroom, perTx, chainErr := s.readEstimateChain(ctx, quoted)
	if chainErr != nil && headroom.HourlyLimit == nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": chainErr.Error()})
		return
	}
	c.JSON(http.StatusOK, buildEstimate(quoted, body.Scheme, body.CallCount, headroom, perTx, chainErr))
}

func (s *Server) quoteService(ctx context.Context, service, scheme string) (*big.Int, error) {
	if s.estimateStub != nil {
		if s.estimateStub.probeErr != nil {
			return nil, s.estimateStub.probeErr
		}
		if s.estimateStub.quoted == nil {
			return nil, fmt.Errorf("worker did not quote %s", scheme)
		}
		return s.estimateStub.quoted, nil
	}
	worker := strings.TrimRight(getEnv("WORKER_URL", "http://localhost:8080"), "/")
	payload, _ := json.Marshal(map[string]string{"prompt": "estimate", "service": service})
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, worker+"/api/v1/compute", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return nil, fmt.Errorf("worker quote failed: %w", err)
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, response.Body)
	if response.StatusCode != http.StatusPaymentRequired {
		return nil, fmt.Errorf("worker returned HTTP %d instead of a PAYMENT-REQUIRED quote", response.StatusCode)
	}
	return quotedAmount(response.Header.Get("PAYMENT-REQUIRED"), scheme)
}

func (s *Server) readEstimateChain(ctx context.Context, quoted *big.Int) (aevum.SpendHeadroom, *big.Int, error) {
	if s.estimateStub != nil {
		return s.estimateStub.headroom, s.estimateStub.perTxWei, s.estimateStub.chainErr
	}
	if s.aevumClient == nil {
		return aevum.SpendHeadroom{}, nil, fmt.Errorf("aevum client is unset")
	}
	headroom, err := s.aevumClient.SpendHeadroom(ctx)
	if err != nil {
		return aevum.SpendHeadroom{}, nil, err
	}
	worker := common.Address{}
	gas, gasErr := s.aevumClient.EstimateLockGas(ctx, worker, quoted)
	return headroom, gas, gasErr
}

func buildEstimate(quoted *big.Int, scheme string, calls int, headroom aevum.SpendHeadroom, perTxWei *big.Int, gasErr error) estimateResult {
	if quoted == nil {
		quoted = big.NewInt(0)
	}
	total := new(big.Int).Mul(new(big.Int).Set(quoted), big.NewInt(int64(calls)))
	head := remaining(headroom.HourlyLimit, headroom.SpentInWindow)
	if headroom.OrgHourlyLimit != nil && headroom.OrgHourlyLimit.Sign() > 0 {
		org := remaining(headroom.OrgHourlyLimit, headroom.OrgSpentInWindow)
		if org.Cmp(head) < 0 {
			head = org
		}
	}
	perCallOK := headroom.PerTaskLimit != nil && quoted.Cmp(headroom.PerTaskLimit) <= 0
	if scheme == "batch-settlement" {
		perCallOK = headroom.PerTaskLimit != nil && total.Cmp(headroom.PerTaskLimit) <= 0
	}
	pass := headroom.Active && !headroom.Paused && perCallOK && total.Cmp(head) <= 0
	txs := calls
	savings := 0
	if scheme == "batch-settlement" {
		txs = 1
		if calls > 1 {
			txs = 2
			savings = (calls - txs) * 100 / calls
		}
	}
	gasText := "unavailable"
	note := ""
	if perTxWei != nil && perTxWei.Sign() > 0 {
		gasText = formatTqday(new(big.Int).Mul(perTxWei, big.NewInt(int64(txs))))
	} else if gasErr != nil {
		note = "gas estimate was not returned by the RPC"
	}
	return estimateResult{
		QuotedMaxTusd8:               quoted.String(),
		EstimatedGasTqday:            gasText,
		RemainingHourlyHeadroomTusd8: head.String(),
		WillPassCaps:                 pass,
		EstimatedBatchGasSavingsPct:  savings,
		GasNote:                      note,
	}
}

func quotedAmount(header, scheme string) (*big.Int, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(header))
	if err != nil {
		return nil, fmt.Errorf("PAYMENT-REQUIRED is not base64")
	}
	var envelope struct {
		Accepts []struct {
			Scheme string `json:"scheme"`
			Amount string `json:"amount"`
		} `json:"accepts"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, fmt.Errorf("PAYMENT-REQUIRED is not JSON")
	}
	for _, accept := range envelope.Accepts {
		if accept.Scheme == scheme {
			amount, ok := new(big.Int).SetString(accept.Amount, 10)
			if !ok || amount.Sign() <= 0 {
				return nil, fmt.Errorf("quoted amount is not a positive integer")
			}
			return amount, nil
		}
	}
	return nil, fmt.Errorf("worker did not offer scheme %s", scheme)
}

func knownScheme(scheme string) bool {
	switch scheme {
	case "exact", "upto", "batch-settlement", "auth-capture":
		return true
	default:
		return false
	}
}

func remaining(limit, spent *big.Int) *big.Int {
	if limit == nil {
		return big.NewInt(0)
	}
	if spent == nil || spent.Sign() < 0 {
		spent = big.NewInt(0)
	}
	if spent.Cmp(limit) >= 0 {
		return big.NewInt(0)
	}
	return new(big.Int).Sub(limit, spent)
}

func formatTqday(wei *big.Int) string {
	if wei == nil || wei.Sign() < 0 {
		return "0.000000"
	}
	scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil)
	whole := new(big.Int).Quo(wei, scale)
	frac := new(big.Int).Rem(wei, scale)
	frac = new(big.Int).Quo(frac, new(big.Int).Exp(big.NewInt(10), big.NewInt(12), nil))
	return fmt.Sprintf("%s.%06d", whole.String(), frac.Int64())
}
