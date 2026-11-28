package aevum

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/rpc"
)

type failoverTransport struct {
	primary  *url.URL
	fallback *url.URL
	timeout  time.Duration
	base     http.RoundTripper
	mu       sync.Mutex
	misses   int
	switched bool
}

func dialEth(primaryURL, fallbackURL string) (*ethclient.Client, error) {
	if fallbackURL == "" || fallbackURL == primaryURL {
		return ethclient.Dial(primaryURL)
	}
	primary, err := url.Parse(primaryURL)
	if err != nil {
		return nil, err
	}
	fallback, err := url.Parse(fallbackURL)
	if err != nil {
		return nil, err
	}
	transport := &failoverTransport{
		primary:  primary,
		fallback: fallback,
		timeout:  12 * time.Second,
		base:     http.DefaultTransport,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	client, err := rpc.DialOptions(ctx, primaryURL, rpc.WithHTTPClient(&http.Client{Transport: transport}))
	if err != nil {
		return nil, err
	}
	return ethclient.NewClient(client), nil
}

func (f *failoverTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	body, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, err
	}
	_ = req.Body.Close()
	target := f.current()
	response, err := f.send(req, target, body)
	if err == nil {
		f.mu.Lock()
		if !f.switched {
			f.misses = 0
		}
		f.mu.Unlock()
		return response, nil
	}
	if !isTimeout(err) {
		return nil, err
	}
	f.mu.Lock()
	f.misses++
	switchNow := !f.switched && f.fallback != nil && f.misses >= 2
	if switchNow {
		f.switched = true
		log.Printf(`{"level":"warn","event":"rpc_failover","from":%q,"to":%q}`, f.primary.String(), f.fallback.String())
	}
	fallback := f.fallback
	f.mu.Unlock()
	if !switchNow || fallback == nil {
		return nil, err
	}
	return f.send(req, fallback, body)
}

func (f *failoverTransport) current() *url.URL {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.switched && f.fallback != nil {
		return f.fallback
	}
	return f.primary
}

func (f *failoverTransport) send(req *http.Request, target *url.URL, body []byte) (*http.Response, error) {
	ctx, cancel := context.WithTimeout(req.Context(), f.timeout)
	defer cancel()
	next := req.Clone(ctx)
	next.URL = target
	next.Host = target.Host
	next.Body = io.NopCloser(bytes.NewReader(body))
	next.ContentLength = int64(len(body))
	next.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(body)), nil
	}
	base := f.base
	if base == nil {
		base = http.DefaultTransport
	}
	return base.RoundTrip(next)
}

func isTimeout(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	type timeout interface{ Timeout() bool }
	if timed, ok := err.(timeout); ok && timed.Timeout() {
		return true
	}
	return false
}
