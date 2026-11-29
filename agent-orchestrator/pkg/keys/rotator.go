package keys

import (
	"crypto/ecdsa"
	"fmt"
	"strings"
	"sync"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
)

type keyState struct {
	key     *ecdsa.PrivateKey
	address common.Address
	pending map[string]struct{}
}

// Rotator keeps one signing key for new locks and one draining key until its tasks finish.
type Rotator struct {
	mu       sync.Mutex
	active   keyState
	draining *keyState
	OnDrain  func(common.Address)
}

func New(privateKeyHex string) (*Rotator, error) {
	state, err := parseKey(privateKeyHex)
	if err != nil {
		return nil, err
	}
	return &Rotator{active: state}, nil
}

func (r *Rotator) Active() (*ecdsa.PrivateKey, common.Address) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.active.key, r.active.address
}

func (r *Rotator) ActiveAddress() common.Address {
	_, addr := r.Active()
	return addr
}

func (r *Rotator) DrainingPending() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.draining == nil {
		return 0
	}
	return len(r.draining.pending)
}

// Track records a new in-flight task against the key that is active now.
func (r *Rotator) Track(taskID string) {
	taskID = strings.ToLower(strings.TrimSpace(taskID))
	if taskID == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.active.pending[taskID] = struct{}{}
}

// Finish removes a terminal task. drainComplete is true when the draining key reaches zero.
func (r *Rotator) Finish(taskID string) (found bool, drainComplete bool, drained common.Address) {
	taskID = strings.ToLower(strings.TrimSpace(taskID))
	r.mu.Lock()
	if _, ok := r.active.pending[taskID]; ok {
		delete(r.active.pending, taskID)
		found = true
	}
	if r.draining != nil {
		if _, ok := r.draining.pending[taskID]; ok {
			delete(r.draining.pending, taskID)
			found = true
			if len(r.draining.pending) == 0 {
				drainComplete = true
				drained = r.draining.address
				r.draining = nil
			}
		}
	}
	callback := r.OnDrain
	r.mu.Unlock()
	if drainComplete && callback != nil {
		callback(drained)
	}
	return found, drainComplete, drained
}

// Rotate promotes newKey and keeps the previous key until its pending set is empty.
// A second rotation is refused while the current draining key still has tasks.
func (r *Rotator) Rotate(privateKeyHex string) (common.Address, common.Address, error) {
	next, err := parseKey(privateKeyHex)
	if err != nil {
		return common.Address{}, common.Address{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if next.address == r.active.address {
		return common.Address{}, common.Address{}, fmt.Errorf("new key matches the active key")
	}
	if r.draining != nil && len(r.draining.pending) > 0 {
		return common.Address{}, common.Address{}, fmt.Errorf("draining key still has pending tasks")
	}
	previous := r.active.address
	old := r.active
	r.draining = &old
	r.active = next
	return previous, next.address, nil
}

func parseKey(hexKey string) (keyState, error) {
	raw := strings.TrimPrefix(strings.TrimSpace(hexKey), "0x")
	key, err := crypto.HexToECDSA(raw)
	if err != nil {
		return keyState{}, fmt.Errorf("invalid agent key")
	}
	return keyState{key: key, address: crypto.PubkeyToAddress(key.PublicKey), pending: map[string]struct{}{}}, nil
}
