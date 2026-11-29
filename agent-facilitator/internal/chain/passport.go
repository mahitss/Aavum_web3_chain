package chain

import (
	"context"
	"fmt"
	"math/big"
	"strings"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
)

const identityABI = `[{"name":"isRegisteredAgent","type":"function","stateMutability":"view","inputs":[{"name":"wallet","type":"address"}],"outputs":[{"type":"bool"}]},{"name":"agentIdByWallet","type":"function","stateMutability":"view","inputs":[{"name":"wallet","type":"address"}],"outputs":[{"type":"uint256"}]}]`

const reputationABI = `[{"name":"getWorkerReputation","type":"function","stateMutability":"view","inputs":[{"name":"worker","type":"address"}],"outputs":[{"name":"stats","type":"tuple","components":[{"name":"tasksCompleted","type":"uint256"},{"name":"tasksRefunded","type":"uint256"},{"name":"totalVolumeSettled","type":"uint256"},{"name":"lastActiveBlock","type":"uint256"}]},{"name":"reliabilityBps","type":"uint256"}]}]`

type reputationStats struct {
	TasksCompleted     *big.Int
	TasksRefunded      *big.Int
	TotalVolumeSettled *big.Int
	LastActiveBlock    *big.Int
}

func (c *Client) CheckPassport(ctx context.Context, registryHex, walletHex string) (uint64, uint64, error) {
	if !common.IsHexAddress(registryHex) || common.HexToAddress(registryHex) == (common.Address{}) {
		return 0, 0, fmt.Errorf("identity registry is unset")
	}
	if c.escrow == (common.Address{}) {
		return 0, 0, fmt.Errorf("NEXUS_ESCROW_ADDRESS is unset")
	}
	if !common.IsHexAddress(walletHex) {
		return 0, 0, fmt.Errorf("worker is not an address")
	}
	wallet := common.HexToAddress(walletHex)
	registry := common.HexToAddress(registryHex)
	parsed, err := abi.JSON(strings.NewReader(identityABI))
	if err != nil {
		return 0, 0, err
	}
	data, err := parsed.Pack("isRegisteredAgent", wallet)
	if err != nil {
		return 0, 0, err
	}
	raw, err := c.ec.CallContract(ctx, ethereum.CallMsg{To: &registry, Data: data}, nil)
	if err != nil {
		return 0, 0, err
	}
	values, err := parsed.Unpack("isRegisteredAgent", raw)
	if err != nil || len(values) != 1 {
		return 0, 0, fmt.Errorf("identity registry returned an unexpected result")
	}
	registered, ok := values[0].(bool)
	if !ok || !registered {
		return 0, 0, fmt.Errorf("worker has no ERC-8004 passport")
	}
	idData, err := parsed.Pack("agentIdByWallet", wallet)
	if err != nil {
		return 0, 0, err
	}
	idRaw, err := c.ec.CallContract(ctx, ethereum.CallMsg{To: &registry, Data: idData}, nil)
	if err != nil {
		return 0, 0, err
	}
	idValues, err := parsed.Unpack("agentIdByWallet", idRaw)
	if err != nil || len(idValues) != 1 {
		return 0, 0, fmt.Errorf("agent id was not returned")
	}
	agentID, ok := idValues[0].(*big.Int)
	if !ok {
		return 0, 0, fmt.Errorf("agent id is not a uint256")
	}
	bps, err := c.reliability(ctx, wallet)
	if err != nil {
		return 0, 0, err
	}
	return agentID.Uint64(), bps, nil
}

func (c *Client) reliability(ctx context.Context, wallet common.Address) (uint64, error) {
	parsed, err := abi.JSON(strings.NewReader(reputationABI))
	if err != nil {
		return 0, err
	}
	data, err := parsed.Pack("getWorkerReputation", wallet)
	if err != nil {
		return 0, err
	}
	raw, err := c.ec.CallContract(ctx, ethereum.CallMsg{To: &c.escrow, Data: data}, nil)
	if err != nil {
		return 0, err
	}
	values, err := parsed.Unpack("getWorkerReputation", raw)
	if err != nil || len(values) != 2 {
		return 0, fmt.Errorf("reputation was not returned")
	}
	points, ok := values[1].(*big.Int)
	if !ok {
		return 0, fmt.Errorf("reliability is not a uint256")
	}
	_ = abi.ConvertType(values[0], new(reputationStats))
	return points.Uint64(), nil
}
