import { isAddress, type Address } from 'viem';

export type IntentMandate = {
  maxAmount: string;
  currency: string;
  validUntil: string | number;
  allowedMerchants?: string[];
  delegateAgent: string;
};

export type SessionAuthorizationPayload = {
  agentKey: Address;
  hourlyLimit: bigint;
  perTaskLimit: bigint;
  expiresAt: bigint;
  allowedWorkers: Array<{ worker: Address; allowed: true }>;
};

const MAX_SESSION_SECONDS = 30 * 24 * 60 * 60;

export function translateAp2MandateToSession(
  mandate: IntentMandate,
  nowSeconds: number = Math.floor(Date.now() / 1000),
): SessionAuthorizationPayload {
  if (mandate.currency !== 'tUSD8') {
    throw new Error(`unsupported currency ${mandate.currency}`);
  }
  if (!isAddress(mandate.delegateAgent)) {
    throw new Error('delegateAgent is not an address');
  }
  const expiresAt = parseExpiry(mandate.validUntil);
  if (expiresAt <= BigInt(nowSeconds)) {
    throw new Error('mandate is already expired');
  }
  if (expiresAt > BigInt(nowSeconds) + BigInt(MAX_SESSION_SECONDS)) {
    throw new Error('mandate expiry is beyond 30 days');
  }
  const cap = parseTusd8(mandate.maxAmount);
  if (cap <= 0n) {
    throw new Error('maxAmount must be positive');
  }
  const allowedWorkers = (mandate.allowedMerchants ?? []).map((merchant) => {
    if (!isAddress(merchant)) throw new Error(`allowed merchant is not an address: ${merchant}`);
    return { worker: merchant, allowed: true as const };
  });
  return {
    agentKey: mandate.delegateAgent,
    hourlyLimit: cap,
    perTaskLimit: cap,
    expiresAt,
    allowedWorkers,
  };
}

function parseExpiry(value: string | number): bigint {
  if (typeof value === 'number' && Number.isFinite(value)) return BigInt(Math.trunc(value));
  if (typeof value === 'string' && /^\d+$/.test(value)) return BigInt(value);
  const parsed = Date.parse(typeof value === 'string' ? value : '');
  if (Number.isNaN(parsed)) throw new Error('validUntil is not a timestamp');
  return BigInt(Math.floor(parsed / 1000));
}

function parseTusd8(value: string): bigint {
  const trimmed = value.trim();
  if (/^\d+$/.test(trimmed)) return BigInt(trimmed);
  if (!/^\d+\.\d{1,6}$/.test(trimmed)) throw new Error('maxAmount is not a tUSD8 amount');
  const [whole, frac] = trimmed.split('.');
  return BigInt(whole) * 1_000_000n + BigInt(frac.padEnd(6, '0'));
}
