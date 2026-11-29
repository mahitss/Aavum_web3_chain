import { getAddress } from 'viem';

const SERVICES = ['web_brief', 'ai_synthesis', 'chain_audit', 'deep_due_diligence'] as const;
const SCHEMES = new Set(['exact', 'upto', 'batch-settlement', 'auth-capture']);

type MapValue = Record<string, unknown>;

export function validatePolicy(text: string): string[] {
  let parsed: unknown;
  try {
    parsed = parseYaml(text);
  } catch (error) {
    return [error instanceof Error ? error.message : String(error)];
  }
  const errors: string[] = [];
  if (!isMap(parsed)) return ['policy must be a mapping'];
  const defaults = parsed.defaults;
  if (!isMap(defaults)) return ['defaults must be a mapping'];
  const maxPerTask = amount(defaults.maxPerTaskTusd8, 'defaults.maxPerTaskTusd8', errors);
  const floor = integer(defaults.minReliabilityBps, 'defaults.minReliabilityBps', errors);
  if (typeof defaults.requireErc8004Passport !== 'boolean') errors.push('defaults.requireErc8004Passport must be a boolean');
  const evaluatorAbove = amount(defaults.requireEvaluatorAboveTusd8, 'defaults.requireEvaluatorAboveTusd8', errors);
  if (floor !== null && (floor < 0 || floor > 10000)) errors.push('defaults.minReliabilityBps must be between 0 and 10000');
  const rules = parsed.serviceRules;
  if (!isMap(rules)) errors.push('serviceRules must be a mapping');
  const hourly = parsed.hourlyLimitTusd8 === undefined ? null : amount(parsed.hourlyLimitTusd8, 'hourlyLimitTusd8', errors);
  if (isMap(rules)) {
    const names = Object.keys(rules);
    for (const required of SERVICES) {
      if (!(required in rules)) errors.push(`serviceRules.${required} is required`);
    }
    for (const name of names) {
      if (!SERVICES.includes(name as (typeof SERVICES)[number])) errors.push(`serviceRules.${name} is not a known service`);
    }
    for (const name of SERVICES) {
      const rule = rules[name];
      if (!isMap(rule)) continue;
      const quote = amount(rule.maxQuoteTusd8, `serviceRules.${name}.maxQuoteTusd8`, errors);
      if (quote !== null && maxPerTask !== null && quote > maxPerTask) {
        errors.push(`serviceRules.${name}.maxQuoteTusd8 is above defaults.maxPerTaskTusd8`);
      }
      if (quote !== null && hourly !== null && quote > hourly) {
        errors.push(`serviceRules.${name}.maxQuoteTusd8 is above hourlyLimitTusd8`);
      }
      if (!Array.isArray(rule.allowedSchemes) || rule.allowedSchemes.length === 0) {
        errors.push(`serviceRules.${name}.allowedSchemes must be a non-empty list`);
      } else {
        for (const scheme of rule.allowedSchemes) {
          if (typeof scheme !== 'string' || !SCHEMES.has(scheme)) {
            errors.push(`serviceRules.${name}.allowedSchemes contains unsupported scheme ${String(scheme)}`);
          }
        }
      }
      if (typeof rule.requireEvaluator !== 'boolean') errors.push(`serviceRules.${name}.requireEvaluator must be a boolean`);
    }
  }
  checkIdentities(parsed.workerAllowlist, 'workerAllowlist', errors);
  checkIdentities(parsed.workerDenylist, 'workerDenylist', errors);
  const rates = parsed.rateLimits;
  if (!isMap(rates)) {
    errors.push('rateLimits must be a mapping');
  } else {
    const perMinute = rates.maxRequestsPerMinute;
    if (!isMap(perMinute)) errors.push('rateLimits.maxRequestsPerMinute must be a mapping');
    else {
      for (const name of SERVICES) {
        const limit = integer(perMinute[name], `rateLimits.maxRequestsPerMinute.${name}`, errors);
        if (limit !== null && limit < 1) errors.push(`rateLimits.maxRequestsPerMinute.${name} must be at least 1`);
      }
    }
    const concurrent = integer(rates.maxConcurrentEscrows, 'rateLimits.maxConcurrentEscrows', errors);
    if (concurrent !== null && concurrent < 1) errors.push('rateLimits.maxConcurrentEscrows must be at least 1');
  }
  if (maxPerTask !== null && maxPerTask <= 0n) errors.push('defaults.maxPerTaskTusd8 must be positive');
  if (evaluatorAbove !== null && evaluatorAbove < 0n) errors.push('defaults.requireEvaluatorAboveTusd8 must be zero or positive');
  return errors;
}

function checkIdentities(value: unknown, label: string, errors: string[]) {
  if (!Array.isArray(value)) {
    errors.push(`${label} must be a list`);
    return;
  }
  value.forEach((entry, index) => {
    if (typeof entry !== 'string') {
      errors.push(`${label}[${index}] must be a string`);
      return;
    }
    const message = identityError(entry);
    if (message) errors.push(`${label}[${index}] ${message}`);
  });
}

function identityError(value: string): string | null {
  if (value.startsWith('0x') || value.startsWith('0X')) {
    try {
      if (getAddress(value) !== value) return `${value} is not an EIP-55 checksum`;
      return null;
    } catch {
      return `${value} is not an EIP-55 checksum`;
    }
  }
  if (!/^(?:erc8004:|passport:)?[0-9]+$/.test(value)) return `${value} is not an EVM address or ERC-8004 passport ID`;
  return null;
}

function amount(value: unknown, label: string, errors: string[]): bigint | null {
  const text = typeof value === 'number' ? String(value) : typeof value === 'string' ? value : '';
  if (!text || !/^\d+(\.\d+)?$/.test(text)) {
    errors.push(`${label} must be a human tUSD8 amount`);
    return null;
  }
  const [whole, frac = ''] = text.split('.');
  if (frac.length > 6) {
    errors.push(`${label} has more than 6 decimals`);
    return null;
  }
  return BigInt(`${whole}${frac.padEnd(6, '0')}`);
}

function integer(value: unknown, label: string, errors: string[]): number | null {
  if (typeof value === 'number' && Number.isInteger(value)) return value;
  if (typeof value === 'string' && /^\d+$/.test(value)) return Number(value);
  errors.push(`${label} must be an integer`);
  return null;
}

function isMap(value: unknown): value is MapValue {
  return Boolean(value) && typeof value === 'object' && !Array.isArray(value);
}

export function parseYaml(source: string): unknown {
  const lines = source.split(/\r?\n/);
  let index = 0;
  const value = parseBlock(0);
  while (index < lines.length) {
    const line = stripComment(lines[index] ?? '');
    if (line.trim() !== '') throw new Error(`unexpected content at line ${index + 1}`);
    index += 1;
  }
  return value;

  function parseBlock(indent: number): unknown {
    const mapping: MapValue = {};
    const list: unknown[] = [];
    let mode: 'map' | 'list' | '' = '';
    while (index < lines.length) {
      const current = lines[index] ?? '';
      const stripped = stripComment(current);
      if (stripped.trim() === '') {
        index += 1;
        continue;
      }
      const pad = leadingSpaces(stripped, index);
      if (pad < indent) break;
      if (pad > indent) throw new Error(`bad indent at line ${index + 1}`);
      const trimmed = stripped.trim();
      if (trimmed.startsWith('- ')) {
        if (mode === 'map') throw new Error(`list and mapping mixed at line ${index + 1}`);
        mode = 'list';
        const rest = trimmed.slice(2).trim();
        index += 1;
        list.push(rest === '' ? parseBlock(indent + 2) : parseScalar(rest, index));
        continue;
      }
      if (mode === 'list') throw new Error(`list and mapping mixed at line ${index + 1}`);
      mode = 'map';
      const colon = trimmed.indexOf(':');
      if (colon <= 0) throw new Error(`expected a key at line ${index + 1}`);
      const key = trimmed.slice(0, colon).trim();
      const rest = trimmed.slice(colon + 1).trim();
      index += 1;
      mapping[key] = rest === '' ? parseBlock(indent + 2) : parseScalar(rest, index);
    }
    if (mode === 'list') return list;
    return mapping;
  }
}

function parseScalar(token: string, line: number): unknown {
  if (token === '[]') return [];
  if (token.startsWith('[') && token.endsWith(']')) {
    const inner = token.slice(1, -1).trim();
    if (inner === '') return [];
    return inner.split(',').map((part) => parseScalar(part.trim(), line));
  }
  if ((token.startsWith('"') && token.endsWith('"')) || (token.startsWith("'") && token.endsWith("'"))) {
    return token.slice(1, -1);
  }
  if (token === 'true') return true;
  if (token === 'false') return false;
  if (token === 'null') return null;
  if (/^\d+(\.\d+)?$/.test(token)) return token;
  if (/^[A-Za-z0-9_.:/-]+$/.test(token)) return token;
  throw new Error(`unsupported value ${token} at line ${line}`);
}

function stripComment(line: string): string {
  let quote = '';
  for (let i = 0; i < line.length; i += 1) {
    const char = line[i];
    if (quote) {
      if (char === quote) quote = '';
      continue;
    }
    if (char === '"' || char === "'") {
      quote = char;
      continue;
    }
    if (char === '#') return line.slice(0, i);
  }
  return line;
}

function leadingSpaces(line: string, index: number): number {
  let count = 0;
  for (const char of line) {
    if (char === ' ') count += 1;
    else if (char === '\t') throw new Error(`tabs are not allowed at line ${index + 1}`);
    else break;
  }
  return count;
}
