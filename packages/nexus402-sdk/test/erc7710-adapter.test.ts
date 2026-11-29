import { encodeAbiParameters, type Address } from 'viem';
import { describe, expect, it } from 'vitest';
import { TUSD8_ADDRESS } from '../src/client.js';
import {
  ERC7710_ENFORCERS,
  ERC7710_NETWORK,
  buildErc7710CaveatsFromSession,
  parseErc7710DelegationToNexus,
} from '../src/erc7710-adapter.js';

const agent = '0x1111111111111111111111111111111111111111' as Address;
const worker = '0x2222222222222222222222222222222222222222' as Address;

describe('ERC-7710 caveats', () => {
  it('round-trips a capped tUSD8 session', () => {
    const caveats = buildErc7710CaveatsFromSession(
      { agentKey: agent, hourlyLimit: 1_000_000n, perTaskLimit: 250_000n, expiresAt: 1_700_000_000n },
      [worker],
    );
    const parsed = parseErc7710DelegationToNexus({
      delegate: agent,
      network: ERC7710_NETWORK,
      asset: TUSD8_ADDRESS,
      caveats,
    });
    expect(parsed.agentKey).toBe(agent);
    expect(parsed.perTaskLimit).toBe(250_000n);
    expect(parsed.hourlyLimit).toBe(1_000_000n);
    expect(parsed.expiresAt).toBe(1_700_000_000n);
    expect(parsed.allowedWorkers).toEqual([{ worker, allowed: true }]);
  });

  it('rejects a delegation that omits the spend cap', () => {
    const caveats = buildErc7710CaveatsFromSession(
      { agentKey: agent, hourlyLimit: 1_000_000n, perTaskLimit: 250_000n, expiresAt: 1_700_000_000n },
      [],
    ).filter((item) => item.enforcer !== ERC7710_ENFORCERS.perTask);
    expect(() =>
      parseErc7710DelegationToNexus({
        delegate: agent,
        network: ERC7710_NETWORK,
        asset: TUSD8_ADDRESS,
        caveats,
      }),
    ).toThrow(/missing spend cap/);
  });

  it('rejects unbounded, unexpired, and foreign-asset delegations', () => {
    expect(() =>
      buildErc7710CaveatsFromSession(
        { agentKey: agent, hourlyLimit: 0n, perTaskLimit: 1n, expiresAt: 10n },
        [],
      ),
    ).toThrow(/unbounded/);
    expect(() =>
      buildErc7710CaveatsFromSession(
        { agentKey: agent, hourlyLimit: 1n, perTaskLimit: 1n, expiresAt: 0n },
        [],
      ),
    ).toThrow(/does not expire/);
    const caveats = buildErc7710CaveatsFromSession(
      { agentKey: agent, hourlyLimit: 1n, perTaskLimit: 1n, expiresAt: 10n },
      [],
    );
    expect(() =>
      parseErc7710DelegationToNexus({
        delegate: agent,
        network: 'eip155:1',
        asset: TUSD8_ADDRESS,
        caveats,
      }),
    ).toThrow(/unsupported network/);
    expect(() =>
      parseErc7710DelegationToNexus({
        delegate: agent,
        network: ERC7710_NETWORK,
        asset: '0x3333333333333333333333333333333333333333',
        caveats,
      }),
    ).toThrow(/unsupported settlement asset/);
    const zeroed = caveats.map((item) =>
      item.enforcer === ERC7710_ENFORCERS.hourly
        ? { ...item, terms: encodeAbiParameters([{ type: 'uint256' }], [0n]) }
        : item,
    );
    expect(() =>
      parseErc7710DelegationToNexus({
        delegate: agent,
        network: ERC7710_NETWORK,
        asset: TUSD8_ADDRESS,
        caveats: zeroed,
      }),
    ).toThrow(/missing spend cap/);
  });
});
