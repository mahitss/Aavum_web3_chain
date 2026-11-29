import { readFileSync } from 'node:fs';
import { encodeFunctionData, isAddress, parseAbi, type Address } from 'viem';

const abi = parseAbi([
  'function setOrgVaultLimits(uint256 globalHourlyLimit)',
  'function setEnforceAllowlist(bool enabled)',
  'function setWorkerAllowlist(address worker, bool allowed)',
  'function emergencyPauseAllAgents()',
  'function unpauseAllAgents()',
]);

export type VaultPolicy = {
  escrow: Address;
  principal: Address;
  globalHourlyLimit: string;
  allowedWorkers: Address[];
  globalPaused: boolean;
};

export type SafeBatch = {
  version: '1.0';
  chainId: '44005';
  createdAt: number;
  meta: {
    name: string;
    description: string;
    txBuilderVersion: string;
    createdFromSafeAddress: Address;
  };
  transactions: SafeTransaction[];
};

type SafeTransaction = {
  to: Address;
  value: '0';
  data: `0x${string}`;
  contractMethod: {
    inputs: { name: string; type: string; internalType: string }[];
    name: string;
    payable: false;
  };
  contractInputsValues: Record<string, string> | null;
};

export function buildSafeBatch(policy: VaultPolicy, createdAt = 0): SafeBatch {
  assertPolicy(policy);
  const transactions: SafeTransaction[] = [
    call(policy.escrow, 'setOrgVaultLimits', [BigInt(policy.globalHourlyLimit)], {
      globalHourlyLimit: policy.globalHourlyLimit,
    }),
    call(policy.escrow, 'setEnforceAllowlist', [true], { enabled: 'true' }),
  ];
  for (const worker of policy.allowedWorkers) {
    transactions.push(
      call(policy.escrow, 'setWorkerAllowlist', [worker, true], { worker, allowed: 'true' }),
    );
  }
  transactions.push(
    policy.globalPaused
      ? call(policy.escrow, 'emergencyPauseAllAgents', [], null)
      : call(policy.escrow, 'unpauseAllAgents', [], null),
  );
  return {
    version: '1.0',
    chainId: '44005',
    createdAt,
    meta: {
      name: 'Nexus402 org vault',
      description:
        'Set the shared hourly ceiling, require the worker allowlist, and set the treasury pause. Execute this batch from the principal Safe. It does not broadcast a transaction.',
      txBuilderVersion: '1.16.1',
      createdFromSafeAddress: policy.principal,
    },
    transactions,
  };
}

function call(
  to: Address,
  name: string,
  args: readonly unknown[],
  values: Record<string, string> | null,
): SafeTransaction {
  const method = abi.find((item) => item.type === 'function' && item.name === name);
  if (!method || method.type !== 'function') throw new Error(`missing ${name}`);
  return {
    to,
    value: '0',
    data: encodeFunctionData({ abi, functionName: name, args: args as never }),
    contractMethod: {
      inputs: method.inputs.map((input) => ({
        name: input.name ?? '',
        type: input.type,
        internalType: input.type,
      })),
      name,
      payable: false,
    },
    contractInputsValues: values,
  };
}

function assertPolicy(policy: VaultPolicy) {
  if (!isAddress(policy.escrow) || !isAddress(policy.principal)) {
    throw new Error('escrow and principal must be addresses');
  }
  if (!/^[0-9]+$/.test(policy.globalHourlyLimit) || BigInt(policy.globalHourlyLimit) <= 0n) {
    throw new Error('globalHourlyLimit must be a positive base-unit integer');
  }
  if (!Array.isArray(policy.allowedWorkers) || policy.allowedWorkers.length === 0) {
    throw new Error('allowedWorkers must list at least one worker');
  }
  for (const worker of policy.allowedWorkers) {
    if (!isAddress(worker)) throw new Error(`worker is not an address: ${worker}`);
  }
}

const entry = process.argv[1]?.replace(/\\/g, '/');
if (entry && import.meta.url.endsWith(entry.slice(entry.lastIndexOf('/')))) {
  const file = process.argv[2];
  if (!file) {
    console.error('usage: build-safe-batch <policy.json>');
    process.exit(2);
  }
  const policy = JSON.parse(readFileSync(file, 'utf8')) as VaultPolicy;
  process.stdout.write(`${JSON.stringify(buildSafeBatch(policy), null, 2)}\n`);
}
