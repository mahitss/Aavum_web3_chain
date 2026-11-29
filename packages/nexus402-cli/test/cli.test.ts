import { createServer, type Server } from 'node:http';
import { mkdtempSync, readFileSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';
import { program } from '../src/index';
import { canonicalJSON, sha256Hex } from '../src/jcs';
import { validatePolicy } from '../src/policy';

let server: Server;
let base = '';

beforeAll(async () => {
  server = createServer((request, response) => {
    if (request.url === '/.well-known/nexus402.json') {
      response.writeHead(200, { 'content-type': 'application/json' });
      response.end(JSON.stringify({
        worker: '0x3000000000000000000000000000000000000003',
        network: 'eip155:44005',
        protocol: 'x402-v2',
        services: [{ name: 'web_brief' }],
      }));
      return;
    }
    if (request.url === '/api/v1/compute') {
      const wire = Buffer.from(JSON.stringify({
        x402Version: 2,
        accepts: [{
          scheme: 'exact',
          network: 'eip155:44005',
          asset: '0x456569838f1d43009A91ebA4263147Afd7233483',
          amount: '150000',
          payTo: '0x3000000000000000000000000000000000000003',
          taskHash: `0x${'ab'.repeat(32)}`,
          timeoutBlocks: 50,
        }],
      })).toString('base64');
      response.writeHead(402, { 'PAYMENT-REQUIRED': wire });
      response.end('{}');
      return;
    }
    response.writeHead(404);
    response.end();
  });
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve));
  const address = server.address();
  if (!address || typeof address === 'string') throw new Error('test server did not bind');
  base = `http://127.0.0.1:${address.port}`;
});

afterAll(async () => {
  await new Promise<void>((resolve, reject) => server.close((error) => (error ? reject(error) : resolve())));
});

describe('nexus402 cli', () => {
  it('prints the catalog when the escrow address is unset', async () => {
    delete process.env.NEXUS_ESCROW_ADDRESS;
    delete process.env.NEXUS_IDENTITY_REGISTRY_ADDRESS;
    const lines: string[] = [];
    const log = console.log;
    console.log = (...args: unknown[]) => lines.push(args.join(' '));
    try {
      await program.parseAsync(['node', 'nexus402', 'inspect', base]);
    } finally {
      console.log = log;
    }
    expect(lines.join('\n')).toContain('web_brief');
    expect(lines.join('\n')).toContain('NEXUS_ESCROW_ADDRESS is unset');
  });

  it('decodes a 402 challenge without paying', async () => {
    const lines: string[] = [];
    const log = console.log;
    console.log = (...args: unknown[]) => lines.push(args.join(' '));
    try {
      await program.parseAsync(['node', 'nexus402', 'challenge', base, '--service', 'web_brief', '--prompt', 'hello']);
    } finally {
      console.log = log;
    }
    const text = lines.join('\n');
    expect(text).toContain('x402Version 2');
    expect(text).toContain('exact');
    expect(text).toContain('150000');
  });

  it('accepts a JCS receipt with no transaction hash', async () => {
    const receipt = { kind: 'PaymentIntent', amount: '150000', scheme: 'exact' };
    const canonical = canonicalJSON(receipt);
    const file = join(mkdtempSync(join(tmpdir(), 'nexus402-')), 'receipt.json');
    writeFileSync(file, JSON.stringify({ receipt, canonical, digest: sha256Hex(canonical) }));
    const lines: string[] = [];
    const log = console.log;
    console.log = (...args: unknown[]) => lines.push(args.join(' '));
    try {
      await program.parseAsync(['node', 'nexus402', 'verify-receipt', file]);
    } finally {
      console.log = log;
    }
    expect(lines.join('\n')).toContain('on-chain check skipped');
  });

  it('accepts the repo policy and rejects a contradictory one', () => {
    const root = fileURLToPath(new URL('../../../nexus402.policy.yaml', import.meta.url));
    const good = validatePolicy(readFileSync(root, 'utf8'));
    expect(good).toEqual([]);
    const badPath = fileURLToPath(new URL('./fixtures/contradictory.policy.yaml', import.meta.url));
    const bad = validatePolicy(readFileSync(badPath, 'utf8'));
    expect(bad.join('\n')).toMatch(/above defaults.maxPerTaskTusd8/);
    expect(bad.join('\n')).toMatch(/hourlyLimitTusd8/);
    expect(bad.join('\n')).toMatch(/unsupported scheme/);
    expect(bad.join('\n')).toMatch(/EIP-55/);
  });

  it('refuses to pay without a session key', async () => {
    delete process.env.NEXUS_ESCROW_ADDRESS;
    await expect(program.parseAsync(['node', 'nexus402', 'pay', base, '--service', 'web_brief', '--prompt', 'hello'])).rejects.toThrow(/NEXUS_ESCROW_ADDRESS/);
  });
});
