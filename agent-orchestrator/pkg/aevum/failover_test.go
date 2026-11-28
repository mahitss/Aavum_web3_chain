package aevum

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestFailoverSwitchesAfterTwoTimeouts(t *testing.T) {
	var primaryHits atomic.Int32
	var fallbackHits atomic.Int32
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		primaryHits.Add(1)
		time.Sleep(200 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer primary.Close()
	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fallbackHits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "fallback")
	}))
	defer fallback.Close()

	transport := &failoverTransport{timeout: 40 * time.Millisecond, base: http.DefaultTransport}
	var err error
	transport.primary, err = url.Parse(primary.URL)
	if err != nil {
		t.Fatal(err)
	}
	transport.fallback, err = url.Parse(fallback.URL)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: transport}
	for i := 0; i < 2; i++ {
		response, err := client.Post(primary.URL, "application/json", strings.NewReader(`{"jsonrpc":"2.0"}`))
		if response != nil {
			response.Body.Close()
		}
		if i == 0 && err == nil {
			t.Fatal("first primary call should time out")
		}
		if i == 1 && err != nil {
			t.Fatalf("second timeout should retry on the fallback: %v", err)
		}
		if i == 1 && response == nil {
			t.Fatal("fallback response missing")
		}
	}
	if primaryHits.Load() != 2 {
		t.Fatalf("primary hits = %d", primaryHits.Load())
	}
	if fallbackHits.Load() != 1 {
		t.Fatalf("fallback hits = %d", fallbackHits.Load())
	}
	response, err := client.Post(primary.URL, "application/json", strings.NewReader(`{"jsonrpc":"2.0"}`))
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if fallbackHits.Load() != 2 {
		t.Fatalf("later calls should stay on the fallback, hits = %d", fallbackHits.Load())
	}
}
