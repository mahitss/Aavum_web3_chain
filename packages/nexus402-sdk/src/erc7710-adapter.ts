import { decodeAbiParameters, encodeAbiParameters, isAddress, type Address, type Hex } from 'viem';
import { TUSD8_ADDRESS } from './client.js';

export const ERC7710_NETWORK = 'eip155:44005';

export const ERC7710_ENFORCERS = {
  asset: '0x0000000000000000000000000000000000007710',
  perTask: '0x0000000000000000000000000000000000007711',
  hourly: '0x0000000000000000000000000000000000007712',
  expiry: '0x0000000000000000000000000000000000007713',
  workers: '0x0000000000000000000000000000000000007714',
} as const satisfies Record<string, Address>;

export type Erc7710Caveat = {
  enforcer: Address;
  terms: Hex;
};

export type Erc7710Delegation = {
  delegate: Address;
  network: string;
  asset: Address;
  caveats: Erc7710Caveat[];
};

export type Erc7710SessionConfig = {
  agentKey: Address;
  hourlyLimit: bigint;
  perTaskLimit: bigint;
  expiresAt: bigint;
};

export type Erc7710Session = Erc7710SessionConfig & {
  allowedWorkers: Array<{ worker: Address; allowed: true }>;
};

export function buildErc7710CaveatsFromSession(
  sessionConfig: Erc7710SessionConfig,
  allowedWorkers: readonly string[],
): Erc7710Caveat[] {
  if (!isAddress(sessionConfig.agentKey)) throw new Error('agentKey is not an address');
  if (sessionConfig.perTaskLimit <= 0n) throw new Error('perTaskLimit is unbounded');
  if (sessionConfig.hourlyLimit <= 0n) throw new Error('hourlyLimit is unbounded');
  if (sessionConfig.expiresAt <= 0n) throw new Error('delegation does not expire');
  const workers = allowedWorkers.map((worker) => {
    if (!isAddress(worker)) throw new Error(`allowed worker is not an address: ${worker}`);
    return worker;
  });
  return [
    {
      enforcer: ERC7710_ENFORCERS.asset,
      terms: encodeAbiParameters(
        [{ type: 'string' }, { type: 'address' }],
        [ERC7710_NETWORK, TUSD8_ADDRESS],
      ),
    },
    {
      enforcer: ERC7710_ENFORCERS.perTask,
      terms: encodeAbiParameters([{ type: 'uint256' }], [sessionConfig.perTaskLimit]),
    },
    {
      enforcer: ERC7710_ENFORCERS.hourly,
      terms: encodeAbiParameters([{ type: 'uint256' }], [sessionConfig.hourlyLimit]),
    },
    {
      enforcer: ERC7710_ENFORCERS.expiry,
      terms: encodeAbiParameters([{ type: 'uint256' }], [sessionConfig.expiresAt]),
    },
    {
      enforcer: ERC7710_ENFORCERS.workers,
      terms: encodeAbiParameters([{ type: 'address[]' }], [workers]),
    },
  ];
}

export function parseErc7710DelegationToNexus(delegation: Erc7710Delegation): Erc7710Session {
  if (delegation.network !== ERC7710_NETWORK) {
    throw new Error(`unsupported network ${delegation.network}`);
  }
  if (delegation.asset.toLowerCase() !== TUSD8_ADDRESS.toLowerCase()) {
    throw new Error('unsupported settlement asset');
  }
  if (!isAddress(delegation.delegate)) throw new Error('delegate is not an address');
  const asset = caveat(delegation, ERC7710_ENFORCERS.asset);
  const [network, token] = decodeAbiParameters([{ type: 'string' }, { type: 'address' }], asset);
  if (network !== ERC7710_NETWORK || token.toLowerCase() !== TUSD8_ADDRESS.toLowerCase()) {
    throw new Error('caveat asset is not tUSD8 on eip155:44005');
  }
  const perTaskLimit = decodeAbiParameters([{ type: 'uint256' }], caveat(delegation, ERC7710_ENFORCERS.perTask))[0];
  const hourlyLimit = decodeAbiParameters([{ type: 'uint256' }], caveat(delegation, ERC7710_ENFORCERS.hourly))[0];
  const expiresAt = decodeAbiParameters([{ type: 'uint256' }], caveat(delegation, ERC7710_ENFORCERS.expiry))[0];
  if (perTaskLimit <= 0n || hourlyLimit <= 0n) throw new Error('missing spend cap');
  if (expiresAt <= 0n) throw new Error('delegation does not expire');
  const workers = decodeAbiParameters(
    [{ type: 'address[]' }],
    caveat(delegation, ERC7710_ENFORCERS.workers),
  )[0];
  return {
    agentKey: delegation.delegate,
    hourlyLimit,
    perTaskLimit,
    expiresAt,
    allowedWorkers: workers.map((worker) => ({ worker, allowed: true as const })),
  };
}

function caveat(delegation: Erc7710Delegation, enforcer: Address): Hex {
  const found = delegation.caveats.find((item) => item.enforcer.toLowerCase() === enforcer.toLowerCase());
  if (!found) throw new Error('missing spend cap');
  return found.terms;
}
