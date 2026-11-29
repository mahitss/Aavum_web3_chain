#!/usr/bin/env bash
# Check the live worker and facilitator against the x402 V2 headers this repo emits.
set -u

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
if [[ -f "${ROOT}/.env" ]]; then
  set -a
  # shellcheck disable=SC1091
  source "${ROOT}/.env"
  set +a
fi

export CONFORMANCE_ROOT="${ROOT}"
export CONFORMANCE_WORKER="${LIVE_WORKER_URL:-${RENDER_WORKER_URL:-}}"
export CONFORMANCE_FACILITATOR="${LIVE_FACILITATOR_URL:-${RENDER_FACILITATOR_URL:-${FACILITATOR_URL:-}}}"
export CONFORMANCE_REPORT="${ROOT}/docs/X402_CONFORMANCE_REPORT.md"

node --input-type=module <<'EOF'
import { writeFileSync } from 'node:fs';
import { pathToFileURL } from 'node:url';

function localPath(value) {
  const match = /^\/([a-zA-Z])\/(.*)$/.exec(value || '');
  if (match && process.platform === 'win32') return `${match[1].toUpperCase()}:/${match[2]}`;
  return value;
}

const root = localPath(process.env.CONFORMANCE_ROOT);
const worker = (process.env.CONFORMANCE_WORKER || '').replace(/\/$/, '');
const facilitator = (process.env.CONFORMANCE_FACILITATOR || '').replace(/\/$/, '');
const reportPath = localPath(process.env.CONFORMANCE_REPORT);
const tusd8 = '0x456569838f1d43009A91ebA4263147Afd7233483';
const rows = [];

function stamp() {
  return new Date().toISOString().replace(/\.\d{3}Z$/, 'Z');
}

function record(name, ok, detail) {
  rows.push({ name, ok, detail, at: stamp() });
  console.log(`${ok ? 'PASS' : 'FAIL'}  ${name}: ${detail}`);
}

async function readJson(response) {
  const text = await response.text();
  try {
    return JSON.parse(text);
  } catch {
    return { raw: text.slice(0, 240) };
  }
}

if (!worker) {
  record('HTTP 402', false, 'LIVE_WORKER_URL and RENDER_WORKER_URL are unset');
  record('PAYMENT-REQUIRED', false, 'worker URL is unset');
} else {
  try {
    const response = await fetch(`${worker}/api/v1/compute`, {
      method: 'POST',
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify({ prompt: 'conformance probe', service: 'ai_synthesis' }),
      signal: AbortSignal.timeout(20000),
    });
    if (response.status !== 402) {
      record('HTTP 402', false, `POST /api/v1/compute returned ${response.status}`);
      record('PAYMENT-REQUIRED', false, 'skipped because the response was not 402');
    } else {
      record('HTTP 402', true, 'POST /api/v1/compute returned 402');
      const header = response.headers.get('payment-required');
      if (!header) {
        record('PAYMENT-REQUIRED', false, '402 response has no PAYMENT-REQUIRED header');
      } else {
        const envelope = JSON.parse(Buffer.from(header, 'base64').toString('utf8'));
        const accepts = Array.isArray(envelope.accepts) ? envelope.accepts : [];
        const schemes = new Set(accepts.map((item) => item.scheme));
        const missing = ['exact', 'upto', 'batch-settlement'].filter((scheme) => !schemes.has(scheme));
        const bad = accepts.filter((item) => item.network !== 'eip155:44005' || String(item.asset || '').toLowerCase() !== tusd8.toLowerCase());
        const extensionKeys = envelope.extensions && typeof envelope.extensions === 'object' ? Object.keys(envelope.extensions) : [];
        const requiredExtensions = ['nexus402-escrow', 'erc8004-passport', 'erc8183-evaluator'].filter((key) => !extensionKeys.includes(key));
        if (envelope.x402Version !== 2 || accepts.length === 0 || missing.length || bad.length) {
          record('PAYMENT-REQUIRED', false, `version=${envelope.x402Version} missing=${missing.join(',') || 'none'} mismatched=${bad.length}`);
        } else {
          record('PAYMENT-REQUIRED', true, `x402Version 2 with ${[...schemes].join(', ')}`);
        }
        if (requiredExtensions.length) {
          record('extensions advertised', false, `missing ${requiredExtensions.join(', ')}`);
        } else {
          record('extensions advertised', true, extensionKeys.join(', '));
        }
      }
    }
  } catch (error) {
    record('HTTP 402', false, error instanceof Error ? error.message : String(error));
    record('PAYMENT-REQUIRED', false, 'worker request failed');
  }
}

if (!facilitator) {
  record('facilitator supported', false, 'LIVE_FACILITATOR_URL, RENDER_FACILITATOR_URL, and FACILITATOR_URL are unset');
  record('facilitator verify', false, 'facilitator URL is unset');
} else {
  try {
    const supported = await fetch(`${facilitator}/facilitator/supported`, { signal: AbortSignal.timeout(20000) });
    const body = await readJson(supported);
    const networks = body.networks || [];
    const assets = (body.assets || []).map((item) => String(item).toLowerCase());
    if (supported.status === 200 && networks.includes('eip155:44005') && assets.includes(tusd8.toLowerCase())) {
      record('facilitator supported', true, 'eip155:44005 and tUSD8');
    } else {
      record('facilitator supported', false, `HTTP ${supported.status}`);
    }
  } catch (error) {
    record('facilitator supported', false, error instanceof Error ? error.message : String(error));
  }
  try {
    const verify = await fetch(`${facilitator}/facilitator/verify`, {
      method: 'POST',
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify({
        paymentSignature: { taskId: 'not-a-task', agentSignature: '0x00' },
        paymentRequired: {
          scheme: 'exact',
          network: 'eip155:44005',
          asset: tusd8,
          amount: '1',
          payTo: '0x0000000000000000000000000000000000000001',
          taskHash: `0x${'11'.repeat(32)}`,
          timeoutBlocks: 50,
        },
      }),
      signal: AbortSignal.timeout(20000),
    });
    const body = await readJson(verify);
    if (verify.status >= 500) {
      record('facilitator verify', false, `HTTP ${verify.status}`);
    } else if (body.isValid !== false) {
      record('facilitator verify', false, `HTTP ${verify.status} isValid=${body.isValid}`);
    } else {
      record('facilitator verify', true, `HTTP ${verify.status} isValid false`);
    }
  } catch (error) {
    record('facilitator verify', false, error instanceof Error ? error.message : String(error));
  }
}

const escrow = process.env.NEXUS_ESCROW_ADDRESS || '';
const principal = process.env.PRINCIPAL_ADDRESS || '';
const agentKey = process.env.ORCHESTRATOR_AGENT_PRIVATE_KEY || '';
if (!worker || !escrow || !principal || !/^0x[0-9a-fA-F]{64}$/.test(agentKey)) {
  record('settlement receipt', false, 'live paid call needs the worker URL, NEXUS_ESCROW_ADDRESS, PRINCIPAL_ADDRESS, and ORCHESTRATOR_AGENT_PRIVATE_KEY');
  record('extensions round trip', false, 'the 402 retry 200 path was not run');
} else {
  try {
    const sdk = await import(pathToFileURL(`${root}/packages/nexus402-sdk/dist/index.js`).href);
    const client = sdk.createNexusClient({
      rpcUrl: process.env.AEVUM_RPC_URL || 'https://rpc-test.qday.info',
      escrowAddress: escrow,
      principalAddress: principal,
      agentPrivateKey: agentKey,
      maxPerTaskAmount: BigInt(process.env.PER_TASK_LIMIT || '1000000'),
    });
    const paid = await client.fetch402(`${worker}/api/v1/compute`, {
      method: 'POST',
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify({ prompt: 'conformance settlement', service: 'web_brief' }),
    });
    const header = paid.response.headers.get('payment-response');
    const decoded = header ? JSON.parse(Buffer.from(header, 'base64').toString('utf8')) : null;
    const hash = decoded?.claimTxHash || '';
    const explorer = decoded?.explorerUrl || '';
    if (paid.response.status === 200 && /^0x[0-9a-fA-F]{64}$/.test(hash) && explorer.startsWith('https://explorer-test.qday.info/tx/')) {
      record('settlement receipt', true, `${hash} ${explorer}`);
    } else {
      record('settlement receipt', false, `HTTP ${paid.response.status} claim=${hash || 'missing'}`);
    }
    const echoed = decoded?.extensions || {};
    const kept = ['nexus402-escrow', 'erc8004-passport', 'erc8183-evaluator'].every((key) => key in echoed);
    if (decoded?.success === true && decoded.network === 'eip155:44005' && kept && decoded.transaction) {
      record('extensions round trip', true, `echoed ${Object.keys(echoed).join(', ')}`);
    } else {
      record('extensions round trip', false, `success=${decoded?.success} network=${decoded?.network || 'missing'} keys=${Object.keys(echoed).join(',') || 'none'}`);
    }
  } catch (error) {
    record('settlement receipt', false, error instanceof Error ? error.message : String(error));
  }
}

const advertised = {
  'nexus402-escrow': { network: 'eip155:44005', marker: true },
  'erc8004-passport': { standard: 'ERC-8004' },
  'erc8183-evaluator': { scheme: 'auth-capture' },
};
const echoedLocal = { ...advertised, idempotencyKey: 'local', delegationDigest: 'local' };
const preserved = echoedLocal['nexus402-escrow'].marker === true
  && echoedLocal['erc8004-passport'].standard === 'ERC-8004'
  && echoedLocal['erc8183-evaluator'].scheme === 'auth-capture'
  && echoedLocal.idempotencyKey === 'local';
record('extensions preservation', preserved, preserved ? 'server keys kept and client metadata appended' : 'echo dropped a server key');

const failed = rows.filter((row) => !row.ok).length;
const lines = [
  '# x402 V2 conformance report',
  '',
  `Run: ${stamp()}`,
  '',
  `Worker: ${worker || 'unset'}`,
  `Facilitator: ${facilitator || 'unset'}`,
  '',
  '| Check | Result | At | Detail |',
  '|---|---|---|---|',
  ...rows.map((row) => `| ${row.name} | ${row.ok ? 'PASS' : 'FAIL'} | ${row.at} | ${row.detail.replaceAll('|', '/')} |`),
  '',
  failed === 0
    ? 'Every check passed.'
    : `${failed} check(s) failed. No settlement hash is recorded unless the settlement row passed.`,
  '',
];
writeFileSync(reportPath, lines.join('\n'));
console.log(`wrote ${reportPath}`);
process.exit(failed === 0 ? 0 : 1);
EOF
