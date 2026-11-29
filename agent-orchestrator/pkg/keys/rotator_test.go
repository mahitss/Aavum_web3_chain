package keys

import (
	"crypto/ecdsa"
	"encoding/hex"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/ethereum/go-ethereum/crypto"
)

func TestMidFlightRotationDropsNothing(t *testing.T) {
	first := newKey(t)
	second := newKey(t)
	rotator, err := New(hex.EncodeToString(crypto.FromECDSA(first)))
	if err != nil {
		t.Fatal(err)
	}
	var found atomic.Int64
	var dropped atomic.Int64
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			if i == 15 {
				if _, _, err := rotator.Rotate(hex.EncodeToString(crypto.FromECDSA(second))); err != nil {
					t.Errorf("rotate: %v", err)
				}
			}
			id := fmt.Sprintf("0x%064x", i)
			rotator.Track(id)
			ok, _, _ := rotator.Finish(id)
			if ok {
				found.Add(1)
			} else {
				dropped.Add(1)
			}
		}(i)
	}
	close(start)
	wg.Wait()
	if found.Load() != 40 || dropped.Load() != 0 {
		t.Fatalf("found %d dropped %d", found.Load(), dropped.Load())
	}
	if rotator.DrainingPending() != 0 {
		t.Fatalf("draining pending = %d", rotator.DrainingPending())
	}
	if _, addr := rotator.Active(); addr != crypto.PubkeyToAddress(second.PublicKey) {
		t.Fatalf("active key = %s", addr.Hex())
	}
}

func newKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	return key
}
