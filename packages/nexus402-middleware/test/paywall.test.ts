import { describe, expect, it, vi } from 'vitest';
import { nexusPaywall, type ExpressResponse } from '../src/express.js';
import { nexusHonoPaywall } from '../src/hono.js';
import { withNexusPaywall } from '../src/nextjs.js';

const config = {
  facilitatorUrl: 'http://facilitator.test',
  payTo: '0x1111111111111111111111111111111111111111',
  amountTusd8: '250000',
  scheme: 'exact' as const,
  serviceName: 'web_brief',
};

function signature(extra: Record<string, unknown> = {}) {
  return Buffer.from(JSON.stringify({
    x402Version: 2,
    taskId: `0x${'ab'.repeat(32)}`,
    lockTxHash: `0x${'11'.repeat(32)}`,
    extensions: { marker: 'keep', 'nexus402-escrow': { network: 'eip155:44005', asset: '0x456569838f1d43009A91ebA4263147Afd7233483' } },
    ...extra,
  })).toString('base64');
}

function facilitator(verifyStatus = 200, valid = true) {
  const calls: string[] = [];
  const fetchImpl = vi.fn(async (url: string) => {
    calls.push(url);
    if (String(url).endsWith('/facilitator/verify')) {
      if (verifyStatus === 403) return new Response(JSON.stringify({ error: 'tampered signature' }), { status: 403 });
      return new Response(JSON.stringify({ isValid: valid, reason: valid ? '' : 'escrow is not pending' }), { status: verifyStatus });
    }
    return new Response(JSON.stringify({
      settled: true,
      txHash: `0x${'22'.repeat(32)}`,
      explorerUrl: `https://explorer-test.qday.info/tx/${'22'.repeat(32)}`,
    }), { status: 200 });
  }) as unknown as typeof fetch;
  return { fetchImpl, calls };
}

function expressRes() {
  const headers: Record<string, string> = {};
  let status = 200;
  let body: unknown;
  const res: ExpressResponse = {
    status(code) {
      status = code;
      return res;
    },
    set(name, value) {
      headers[name.toLowerCase()] = value;
      return res;
    },
    json(payload) {
      body = payload;
    },
    send(payload) {
      body = payload;
    },
    end(payload) {
      body = payload;
    },
  };
  return { res, read: () => ({ status, headers, body }) };
}

describe('express paywall', () => {
  it('returns a 402 challenge before any facilitator call', async () => {
    const { fetchImpl, calls } = facilitator();
    const gate = nexusPaywall({ ...config, fetchImpl });
    const { res, read } = expressRes();
    await gate({ method: 'POST', path: '/search', header: () => undefined }, res, () => undefined);
    const seen = read();
    expect(seen.status).toBe(402);
    const challenge = JSON.parse(Buffer.from(seen.headers['payment-required'], 'base64').toString());
    expect(challenge.x402Version).toBe(2);
    expect(challenge.accepts[0].network).toBe('eip155:44005');
    expect(challenge.accepts[0].asset.toLowerCase()).toBe('0x456569838f1d43009a91eba4263147afd7233483');
    expect(challenge.extensions['erc8004-passport']).toEqual({ standard: 'ERC-8004' });
    expect(calls).toEqual([]);
  });

  it('settles through the facilitator and replays the idempotency key', async () => {
    const { fetchImpl, calls } = facilitator();
    const gate = nexusPaywall({ ...config, fetchImpl });
    const header = (name: string) => {
      const lowered = name.toLowerCase();
      if (lowered === 'payment-signature') return signature();
      if (lowered === 'idempotency-key') return 'job-1';
      return undefined;
    };
    const first = expressRes();
    await gate({ method: 'POST', path: '/search', header }, first.res, () => {
      first.res.json({ ok: true });
    });
    const paid = first.read();
    expect(paid.status).toBe(200);
    const receipt = JSON.parse(Buffer.from(paid.headers['payment-response'], 'base64').toString());
    expect(receipt.success).toBe(true);
    expect(receipt.extensions.marker).toBe('keep');
    expect(receipt.network).toBe('eip155:44005');

    const second = expressRes();
    await gate({ method: 'POST', path: '/search', header }, second.res, () => {
      throw new Error('handler should not run on replay');
    });
    expect(second.read().headers['x-nexus402-idempotent-replay']).toBe('true');
    expect(calls.filter((url) => url.endsWith('/facilitator/verify'))).toHaveLength(1);
    expect(calls.filter((url) => url.endsWith('/facilitator/settle'))).toHaveLength(1);
  });

  it('rejects a tampered signature with 403 and an invalid lock with 402', async () => {
    const tamper = facilitator();
    const gate = nexusPaywall({ ...config, fetchImpl: tamper.fetchImpl });
    const denied = expressRes();
    await gate({
      method: 'POST',
      path: '/search',
      header: (name) => (name.toLowerCase() === 'payment-signature' ? Buffer.from('{}').toString('base64') : undefined),
    }, denied.res, () => undefined);
    expect(denied.read().status).toBe(403);
    expect(tamper.calls).toEqual([]);

    const invalid = facilitator(200, false);
    const again = nexusPaywall({ ...config, fetchImpl: invalid.fetchImpl });
    const unpaid = expressRes();
    await again({
      method: 'POST',
      path: '/search',
      header: (name) => (name.toLowerCase() === 'payment-signature' ? signature() : undefined),
    }, unpaid.res, () => undefined);
    expect(unpaid.read().status).toBe(402);
  });
});

describe('next.js and hono paywalls', () => {
  it('wraps a Next.js route handler', async () => {
    const { fetchImpl, calls } = facilitator();
    const POST = withNexusPaywall(async () => Response.json({ answer: 'brief' }), { ...config, fetchImpl });
    const response = await POST(new Request('http://seller.test/search', {
      method: 'POST',
      headers: { 'payment-signature': signature(), 'idempotency-key': 'next-1' },
    }));
    expect(response.status).toBe(200);
    expect(await response.json()).toEqual({ answer: 'brief' });
    expect(calls).toHaveLength(2);
  });

  it('wraps a Hono handler on a Web Request', async () => {
    const { fetchImpl } = facilitator();
    const paywall = nexusHonoPaywall({ ...config, scheme: 'upto', fetchImpl });
    const request = new Request('http://seller.test/search', {
      method: 'POST',
      headers: { 'payment-signature': signature() },
    });
    const response = await paywall({ req: { raw: request }, res: Response.json({ streamed: true }) }, async () => undefined);
    expect(response.status).toBe(200);
    const receipt = JSON.parse(Buffer.from(response.headers.get('PAYMENT-RESPONSE') || '', 'base64').toString());
    expect(receipt.amount).toBe('250000');
    expect(await response.json()).toEqual({ streamed: true });
  });
});
