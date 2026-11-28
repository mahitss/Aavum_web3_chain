import { createPublicClient, defineChain, http, isAddress, type Address } from 'viem';

export const AEVUM_RPC = process.env.AEVUM_RPC_URL || 'https://rpc-test.qday.info';
export const EXPLORER = 'https://explorer-test.qday.info';

const aevum = defineChain({
  id: 44005,
  name: 'QDay Aevum Testnet',
  nativeCurrency: { name: 'tQDAY', symbol: 'tQDAY', decimals: 18 },
  rpcUrls: { default: { http: [AEVUM_RPC] } },
});

export const reputationAbi = [
  {
    type: 'function',
    name: 'getWorkerReputation',
    stateMutability: 'view',
    inputs: [{ name: 'worker', type: 'address' }],
    outputs: [
      {
        name: 'stats',
        type: 'tuple',
        components: [
          { name: 'tasksCompleted', type: 'uint256' },
          { name: 'tasksRefunded', type: 'uint256' },
          { name: 'totalVolumeSettled', type: 'uint256' },
          { name: 'lastActiveBlock', type: 'uint256' },
        ],
      },
      { name: 'reliabilityBps', type: 'uint256' },
    ],
  },
] as const;

export const identityAbi = [
  {
    type: 'function',
    name: 'agentIdByWallet',
    stateMutability: 'view',
    inputs: [{ name: 'wallet', type: 'address' }],
    outputs: [{ name: 'agentId', type: 'uint256' }],
  },
] as const;

export function publicClient() {
  return createPublicClient({ chain: aevum, transport: http(AEVUM_RPC) });
}

export function escrowAddress(): Address | null {
  const value = process.env.NEXUS_ESCROW_ADDRESS || '';
  return isAddress(value) ? value : null;
}

export function identityAddress(): Address | null {
  const value = process.env.NEXUS_IDENTITY_REGISTRY_ADDRESS || process.env.NEXUS_IDENTITY_ADDRESS || '';
  return isAddress(value) ? value : null;
}
