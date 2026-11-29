import { createHash } from 'node:crypto';

export const TUSD8_ADDRESS = '0x456569838f1d43009A91ebA4263147Afd7233483';
export const AEVUM_NETWORK = 'eip155:44005';

const SERVER_EXTENSIONS: Record<string, unknown> = {
  'nexus402-escrow': { network: AEVUM_NETWORK, asset: TUSD8_ADDRESS },
  'erc8004-passport': { standard: 'ERC-8004' },
  'erc8183-evaluator': { scheme: 'auth-capture' },
};

export type PaywallScheme = 'exact' | 'upto';

export type PaywallConfig = {
  facilitatorUrl: string;
  payTo: string;
  amountTusd8: string;
  scheme: PaywallScheme;
  serviceName: string;
  fetchImpl?: typeof fetch;
};

export type CachedSettlement = {
  body: string;
  contentType: string;
  paymentResponse: string;
};

export type PaywallDecision =
  | { kind: 'response'; status: number; headers: Record<string, string>; body: string }
  | { kind: 'proceed'; signature: Record<string, unknown>; idempotencyKey: string };

export function createCache() {
  return new Map<string, CachedSettlement>();
}

export async function beginPaywall(
  method: string,
  path: string,
  headers: Headers,
  config: PaywallConfig,
  cache: Map<string, CachedSettlement>,
): Promise<PaywallDecision> {
  const idempotencyKey = headers.get('idempotency-key') || '';
  if (idempotencyKey && cache.has(idempotencyKey)) {
    const cached = cache.get(idempotencyKey)!;
    return {
      kind: 'response',
      status: 200,
      headers: {
        'content-type': cached.contentType,
        'PAYMENT-RESPONSE': cached.paymentResponse,
        'x-nexus402-idempotent-replay': 'true',
      },
      body: cached.body,
    };
  }
  const encoded = headers.get('payment-signature');
  if (!encoded) {
    return {
      kind: 'response',
      status: 402,
      headers: {
        'content-type': 'application/json',
        'PAYMENT-REQUIRED': paymentRequired(config, path),
      },
      body: JSON.stringify({ error: 'Payment Required', service: config.serviceName }),
    };
  }
  let signature: Record<string, unknown>;
  try {
    signature = JSON.parse(Buffer.from(encoded, 'base64').toString('utf8')) as Record<string, unknown>;
    if (!signature || typeof signature.taskId !== 'string' || !signature.taskId) {
      throw new Error('missing taskId');
    }
  } catch {
    return {
      kind: 'response',
      status: 403,
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify({ error: 'tampered PAYMENT-SIGNATURE' }),
    };
  }
  const verified = await postJSON(config, '/facilitator/verify', {
    paymentSignature: { taskId: signature.taskId },
    paymentRequired: challengeFields(config, path),
  });
  if (verified.status === 403 || /tamper/i.test(verified.text)) {
    return {
      kind: 'response',
      status: 403,
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify({ error: 'tampered PAYMENT-SIGNATURE' }),
    };
  }
  const verdict = verified.json as { isValid?: boolean; error?: string; reason?: string };
  if (!verified.ok || verdict.isValid !== true) {
    return {
      kind: 'response',
      status: 402,
      headers: { 'content-type': 'application/json', 'PAYMENT-REQUIRED': paymentRequired(config, path) },
      body: JSON.stringify({ error: verdict.reason || verdict.error || 'escrow verification failed' }),
    };
  }
  return { kind: 'proceed', signature, idempotencyKey };
}

export async function finishPaywall(
  path: string,
  body: string,
  contentType: string,
  decision: Extract<PaywallDecision, { kind: 'proceed' }>,
  config: PaywallConfig,
  cache: Map<string, CachedSettlement>,
): Promise<{ status: number; headers: Record<string, string>; body: string }> {
  const resultHash = `0x${createHash('sha256').update(body).digest('hex')}`;
  const settled = await postJSON(config, '/facilitator/settle', {
    taskId: decision.signature.taskId,
    resultHash,
    actualAmount: config.amountTusd8,
    workerSignature: workerSignature(decision.signature, resultHash),
  });
  const receipt = settled.json as { settled?: boolean; txHash?: string; error?: string; explorerUrl?: string };
  if (!settled.ok || receipt.settled !== true || !receipt.txHash) {
    return {
      status: 502,
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify({ error: receipt.error || 'facilitator settlement failed' }),
    };
  }
  const paymentResponse = encodeHeader({
    x402Version: 2,
    success: true,
    transaction: receipt.txHash,
    claimTxHash: receipt.txHash,
    network: AEVUM_NETWORK,
    amount: config.amountTusd8,
    resultHash,
    explorerUrl: explorer(receipt),
    extensions: echoExtensions(decision.signature.extensions),
  });
  if (decision.idempotencyKey) {
    cache.set(decision.idempotencyKey, { body, contentType, paymentResponse });
  }
  return {
    status: 200,
    headers: { 'content-type': contentType, 'PAYMENT-RESPONSE': paymentResponse },
    body,
  };
}

export function paymentRequired(config: PaywallConfig, path: string) {
  return encodeHeader({
    x402Version: 2,
    accepts: [challengeFields(config, path)],
    extensions: { ...SERVER_EXTENSIONS },
  });
}

function challengeFields(config: PaywallConfig, path: string) {
  return {
    scheme: config.scheme,
    network: AEVUM_NETWORK,
    asset: TUSD8_ADDRESS,
    amount: config.amountTusd8,
    payTo: config.payTo,
    taskHash: taskHash(config.serviceName, path),
    timeoutBlocks: 50,
  };
}

function taskHash(serviceName: string, path: string) {
  return `0x${createHash('sha256').update(`${serviceName}\n${path}`).digest('hex')}`;
}

function echoExtensions(value: unknown) {
  const advertised = value && typeof value === 'object' ? (value as Record<string, unknown>) : {};
  return { ...SERVER_EXTENSIONS, ...advertised };
}

function workerSignature(signature: Record<string, unknown>, resultHash: string) {
  const provided = signature.workerSignature || signature.agentSignature || signature.signature;
  if (typeof provided === 'string' && provided.startsWith('0x') && provided.length > 2) return provided;
  return resultHash;
}

function explorer(receipt: { txHash?: string; explorerUrl?: string }) {
  if (receipt.explorerUrl) return receipt.explorerUrl;
  if (receipt.txHash && /^0x[0-9a-fA-F]{64}$/.test(receipt.txHash)) {
    return `https://explorer-test.qday.info/tx/${receipt.txHash}`;
  }
  return undefined;
}

function encodeHeader(value: unknown) {
  return Buffer.from(JSON.stringify(value)).toString('base64');
}

async function postJSON(config: PaywallConfig, path: string, body: unknown) {
  const fetchImpl = config.fetchImpl ?? fetch;
  const response = await fetchImpl(`${config.facilitatorUrl.replace(/\/$/, '')}${path}`, {
    method: 'POST',
    headers: { 'content-type': 'application/json' },
    body: JSON.stringify(body),
  });
  const text = await response.text();
  let json: unknown = {};
  try {
    json = text ? JSON.parse(text) : {};
  } catch {
    json = { error: text };
  }
  return { ok: response.ok, status: response.status, json, text };
}
