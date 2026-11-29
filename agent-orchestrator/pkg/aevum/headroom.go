package aevum

import (
	"context"
	"fmt"
	"math/big"
	"strings"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
)

const headroomABI = `[
	{"name":"getSession","type":"function","stateMutability":"view","inputs":[{"name":"principal","type":"address"},{"name":"agentKey","type":"address"}],"outputs":[{"name":"","type":"tuple","components":[
		{"name":"agentKey","type":"address"},
		{"name":"hourlyLimit","type":"uint256"},
		{"name":"perTaskLimit","type":"uint256"},
		{"name":"expiresAt","type":"uint256"},
		{"name":"currentWindow","type":"uint256"},
		{"name":"spentInWindow","type":"uint256"},
		{"name":"isActive","type":"bool"}
	]}]},
	{"name":"getOrgVault","type":"function","stateMutability":"view","inputs":[{"name":"principal","type":"address"}],"outputs":[{"name":"","type":"tuple","components":[
		{"name":"globalHourlyLimit","type":"uint256"},
		{"name":"globalCurrentWindow","type":"uint256"},
		{"name":"globalSpentInWindow","type":"uint256"},
		{"name":"globalPaused","type":"bool"}
	]}]}
]`

// SpendHeadroom is the session and org-vault ceiling the next lock would face.
type SpendHeadroom struct {
	HourlyLimit      *big.Int
	SpentInWindow    *big.Int
	PerTaskLimit     *big.Int
	OrgHourlyLimit   *big.Int
	OrgSpentInWindow *big.Int
	Active           bool
	Paused           bool
}

type sessionTuple struct {
	AgentKey      common.Address
	HourlyLimit   *big.Int
	PerTaskLimit  *big.Int
	ExpiresAt     *big.Int
	CurrentWindow *big.Int
	SpentInWindow *big.Int
	IsActive      bool
}

type orgTuple struct {
	GlobalHourlyLimit   *big.Int
	GlobalCurrentWindow *big.Int
	GlobalSpentInWindow *big.Int
	GlobalPaused        bool
}

func (c *Client) SessionActiveFor(ctx context.Context, agent common.Address) (bool, error) {
	parsed, err := abi.JSON(strings.NewReader(headroomABI))
	if err != nil {
		return false, err
	}
	raw, err := c.call(ctx, parsed, "getSession", c.principal, agent)
	if err != nil {
		return false, err
	}
	var session sessionTuple
	if err := parsed.UnpackIntoInterface(&session, "getSession", raw); err != nil {
		return false, err
	}
	return session.IsActive, nil
}

func (c *Client) SpendHeadroom(ctx context.Context) (SpendHeadroom, error) {
	parsed, err := abi.JSON(strings.NewReader(headroomABI))
	if err != nil {
		return SpendHeadroom{}, err
	}
	sessionRaw, err := c.call(ctx, parsed, "getSession", c.principal, c.AgentAddress())
	if err != nil {
		return SpendHeadroom{}, fmt.Errorf("getSession: %w", err)
	}
	var session sessionTuple
	if err := parsed.UnpackIntoInterface(&session, "getSession", sessionRaw); err != nil {
		return SpendHeadroom{}, err
	}
	orgRaw, err := c.call(ctx, parsed, "getOrgVault", c.principal)
	if err != nil {
		return SpendHeadroom{}, fmt.Errorf("getOrgVault: %w", err)
	}
	var org orgTuple
	if err := parsed.UnpackIntoInterface(&org, "getOrgVault", orgRaw); err != nil {
		return SpendHeadroom{}, err
	}
	return SpendHeadroom{
		HourlyLimit:      nz(session.HourlyLimit),
		SpentInWindow:    nz(session.SpentInWindow),
		PerTaskLimit:     nz(session.PerTaskLimit),
		OrgHourlyLimit:   nz(org.GlobalHourlyLimit),
		OrgSpentInWindow: nz(org.GlobalSpentInWindow),
		Active:           session.IsActive,
		Paused:           org.GlobalPaused,
	}, nil
}

// EstimateLockGas asks the node for lockTaskEscrow gas and the current gas price.
// The returned wei is gas multiplied by price for one transaction. It does not send one.
func (c *Client) EstimateLockGas(ctx context.Context, worker common.Address, amount *big.Int) (*big.Int, error) {
	data, err := c.contractABI.Pack("lockTaskEscrow", c.principal, worker, amount, big.NewInt(50), [32]byte{})
	if err != nil {
		return nil, err
	}
	gas, err := c.ec.EstimateGas(ctx, ethereum.CallMsg{From: c.AgentAddress(), To: &c.escrowAddress, Data: data})
	if err != nil {
		return nil, err
	}
	price, err := c.ec.SuggestGasPrice(ctx)
	if err != nil || price == nil || price.Sign() <= 0 {
		price = big.NewInt(1_000_000_000)
	}
	return new(big.Int).Mul(new(big.Int).SetUint64(gas), price), nil
}

func (c *Client) call(ctx context.Context, parsed abi.ABI, method string, args ...any) ([]byte, error) {
	data, err := parsed.Pack(method, args...)
	if err != nil {
		return nil, err
	}
	return c.ec.CallContract(ctx, ethereum.CallMsg{To: &c.escrowAddress, Data: data}, nil)
}

func nz(value *big.Int) *big.Int {
	if value == nil {
		return big.NewInt(0)
	}
	return value
}
