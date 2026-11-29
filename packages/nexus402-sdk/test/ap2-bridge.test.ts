import { describe, expect, it } from 'vitest';
import { translateAp2MandateToSession } from '../src/ap2-bridge';

const now = 1_700_000_000;
const agent = '0x1000000000000000000000000000000000000001';
const merchant = '0x2000000000000000000000000000000000000002';

describe('AP2 intent mandate', () => {
  it('maps a tUSD8 mandate onto a session and allowlist', () => {
    const session = translateAp2MandateToSession(
      {
        maxAmount: '0.25',
        currency: 'tUSD8',
        validUntil: now + 86_400,
        allowedMerchants: [merchant],
        delegateAgent: agent,
      },
      now,
    );
    expect(session.agentKey).toBe(agent);
    expect(session.hourlyLimit).toBe(250_000n);
    expect(session.perTaskLimit).toBe(250_000n);
    expect(session.expiresAt).toBe(BigInt(now + 86_400));
    expect(session.allowedWorkers).toEqual([{ worker: merchant, allowed: true }]);
  });

  it('rejects an expired mandate and one past 30 days', () => {
    const base = {
      maxAmount: '250000',
      currency: 'tUSD8',
      allowedMerchants: [],
      delegateAgent: agent,
    };
    expect(() => translateAp2MandateToSession({ ...base, validUntil: now - 1 }, now)).toThrow(/expired/);
    expect(() => translateAp2MandateToSession({ ...base, validUntil: now + 31 * 24 * 60 * 60 }, now)).toThrow(/30 days/);
  });

  it('rejects an unsupported currency', () => {
    expect(() =>
      translateAp2MandateToSession(
        { maxAmount: '1', currency: 'USDC', validUntil: now + 60, delegateAgent: agent },
        now,
      ),
    ).toThrow(/unsupported currency/);
  });
});
