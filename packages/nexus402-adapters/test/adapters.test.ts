import { describe, expect, it, vi } from 'vitest';
import type { NexusClient } from '@nexus402/sdk';
import { createNexusDynamicTools } from '../src/langchain.js';
import { createNexusOpenAITools } from '../src/openai.js';
import { createNexusTools } from '../src/vercel-ai.js';

const catalog = {
  services: [
    { name: 'web_brief', price: '0.15', priceUnits: '150000', input: 'public https URL' },
    { name: 'ai_synthesis', price: '0.25', priceUnits: '250000', input: 'prompt text' },
  ],
};

function catalogFetch() {
  return vi.fn(async (url: string) => {
    if (String(url).endsWith('/.well-known/nexus402.json')) {
      return new Response(JSON.stringify(catalog), { status: 200 });
    }
    throw new Error(`unexpected ${url}`);
  }) as unknown as typeof fetch;
}

function client(fetch402: NexusClient['fetch402']): NexusClient {
  return { fetch402, fetchEntitlement: vi.fn() };
}

describe('framework adapters', () => {
  it('builds schemas and sends an idempotency key', async () => {
    const seen: string[] = [];
    const fetch402 = vi.fn(async (_url: string, init?: RequestInit) => {
      seen.push(new Headers(init?.headers).get('Idempotency-Key') || '');
      return {
        response: new Response(JSON.stringify({ result: 'ok' }), { status: 200 }),
        payment: {
          taskId: `0x${'ab'.repeat(32)}` as const,
          lockTxHash: `0x${'11'.repeat(32)}` as const,
          claimTxHash: null,
          explorerUrl: 'https://explorer-test.qday.info/tx/0x' + '11'.repeat(32),
        },
      };
    });
    const tools = await createNexusTools(client(fetch402), 'http://worker.example', catalogFetch());
    expect(tools.web_brief?.parameters.safeParse({ prompt: 'https://example.com' }).success).toBe(true);
    const paid = await tools.web_brief!.execute({ prompt: 'https://example.com' });
    expect(paid.payment.amountTusd8).toBe('0.15');
    expect(paid.payment.taskId).toMatch(/^0x/);
    expect(seen[0]).toMatch(/^[0-9a-f-]{36}$/);

    const langchain = await createNexusDynamicTools(client(fetch402), 'http://worker.example', catalogFetch());
    expect(langchain[1]?.schema.safeParse({ prompt: '' }).success).toBe(false);
    const openai = await createNexusOpenAITools(client(fetch402), 'http://worker.example', catalogFetch());
    expect(openai.tools[0]?.function.parameters.required).toEqual(['prompt']);
    await openai.handleNexusToolCall({ name: 'ai_synthesis', arguments: '{"prompt":"hello"}' });
    expect(seen).toHaveLength(2);
    expect(new Set(seen).size).toBe(2);
  });

  it('surfaces a spend cap failure without a payment result', async () => {
    const fetch402 = vi.fn(async () => {
      throw new Error('amount 9000000 exceeds maxPerTaskAmount 1000000');
    });
    const tools = await createNexusTools(client(fetch402), 'http://worker.example', catalogFetch());
    await expect(tools.ai_synthesis!.execute({ prompt: 'loop' })).rejects.toThrow(/spend cap exceeded/);
  });
});
