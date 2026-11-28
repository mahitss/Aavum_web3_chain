import {
  createPublicClient,
  decodeEventLog,
  defineChain,
  encodeAbiParameters,
  encodeFunctionData,
  http,
  keccak256,
  toHex,
  type Address,
  type Hex,
} from 'viem';
import { privateKeyToAccount } from 'viem/accounts';
import { createNexusClient, type NexusClient, type NexusClientConfig, type PaymentChallenge } from './client.js';

/** Canonical ERC-4337 EntryPoint v0.7. This address has code on Aevum chain id 44005. */
export const ENTRYPOINT_V07 = '0x0000000071727De22E5E9d8BAf0edAc6f37da032' as const;
/** QDay bundler. `eth_supportedEntryPoints` lists {@link ENTRYPOINT_V07}. */
export const DEFAULT_BUNDLER_URL = 'https://bundler.qday.info';

const escrowAbi = [
  {
    type: 'function',
    name: 'lockTaskEscrow',
    stateMutability: 'nonpayable',
    inputs: [
      { name: 'principal', type: 'address' },
      { name: 'worker', type: 'address' },
      { name: 'amount', type: 'uint256' },
      { name: 'durationBlocks', type: 'uint256' },
      { name: 'taskHash', type: 'bytes32' },
    ],
    outputs: [{ name: 'taskId', type: 'bytes32' }],
  },
  {
    type: 'function',
    name: 'openSessionTab',
    stateMutability: 'nonpayable',
    inputs: [
      { name: 'principal', type: 'address' },
      { name: 'worker', type: 'address' },
      { name: 'depositAmount', type: 'uint256' },
      { name: 'durationBlocks', type: 'uint256' },
    ],
    outputs: [{ name: 'tabId', type: 'bytes32' }],
  },
  {
    type: 'event',
    name: 'TaskEscrowLocked',
    inputs: [
      { name: 'taskId', type: 'bytes32', indexed: true },
      { name: 'principal', type: 'address', indexed: true },
      { name: 'worker', type: 'address', indexed: true },
      { name: 'amount', type: 'uint256', indexed: false },
      { name: 'deadline', type: 'uint256', indexed: false },
    ],
  },
] as const;

const accountAbi = [
  {
    type: 'function',
    name: 'execute',
    stateMutability: 'nonpayable',
    inputs: [
      { name: 'dest', type: 'address' },
      { name: 'value', type: 'uint256' },
      { name: 'func', type: 'bytes' },
    ],
    outputs: [],
  },
] as const;

const entryPointAbi = [
  {
    type: 'function',
    name: 'getNonce',
    stateMutability: 'view',
    inputs: [
      { name: 'sender', type: 'address' },
      { name: 'key', type: 'uint192' },
    ],
    outputs: [{ name: 'nonce', type: 'uint256' }],
  },
] as const;

export type UserOperationV07 = {
  sender: Address;
  nonce: bigint;
  callData: Hex;
  callGasLimit: bigint;
  verificationGasLimit: bigint;
  preVerificationGas: bigint;
  maxFeePerGas: bigint;
  maxPriorityFeePerGas: bigint;
  signature: Hex;
};

export type GaslessNexusConfig = {
  rpcUrl: string;
  bundlerUrl: string;
  escrowAddress: Address;
  principalAddress: Address;
  agentPrivateKey: Hex;
  maxPerTaskAmount?: bigint;
};

const aevumChain = defineChain({
  id: 44005,
  name: 'QDay Aevum Testnet',
  nativeCurrency: { name: 'tQDAY', symbol: 'tQDAY', decimals: 18 },
  rpcUrls: { default: { http: ['https://rpc-test.qday.info'] } },
});

export function encodeLockTaskEscrowCall(args: {
  principal: Address;
  worker: Address;
  amount: bigint;
  durationBlocks: bigint;
  taskHash: Hex;
}): Hex {
  return encodeFunctionData({
    abi: escrowAbi,
    functionName: 'lockTaskEscrow',
    args: [args.principal, args.worker, args.amount, args.durationBlocks, args.taskHash],
  });
}

export function encodeOpenSessionTabCall(args: {
  principal: Address;
  worker: Address;
  depositAmount: bigint;
  durationBlocks: bigint;
}): Hex {
  return encodeFunctionData({
    abi: escrowAbi,
    functionName: 'openSessionTab',
    args: [args.principal, args.worker, args.depositAmount, args.durationBlocks],
  });
}

export function wrapAccountExecute(escrowAddress: Address, innerCallData: Hex): Hex {
  return encodeFunctionData({
    abi: accountAbi,
    functionName: 'execute',
    args: [escrowAddress, 0n, innerCallData],
  });
}

export function buildLockTaskEscrowUserOperation(input: {
  sender: Address;
  nonce: bigint;
  escrowAddress: Address;
  principal: Address;
  worker: Address;
  amount: bigint;
  durationBlocks: bigint;
  taskHash: Hex;
  callGasLimit?: bigint;
  verificationGasLimit?: bigint;
  preVerificationGas?: bigint;
  maxFeePerGas?: bigint;
  maxPriorityFeePerGas?: bigint;
  signature?: Hex;
}): UserOperationV07 {
  const inner = encodeLockTaskEscrowCall(input);
  return operation(input.sender, input.nonce, wrapAccountExecute(input.escrowAddress, inner), input);
}

export function buildOpenSessionTabUserOperation(input: {
  sender: Address;
  nonce: bigint;
  escrowAddress: Address;
  principal: Address;
  worker: Address;
  depositAmount: bigint;
  durationBlocks: bigint;
  callGasLimit?: bigint;
  verificationGasLimit?: bigint;
  preVerificationGas?: bigint;
  maxFeePerGas?: bigint;
  maxPriorityFeePerGas?: bigint;
  signature?: Hex;
}): UserOperationV07 {
  const inner = encodeOpenSessionTabCall(input);
  return operation(input.sender, input.nonce, wrapAccountExecute(input.escrowAddress, inner), input);
}

/** EntryPoint v0.7 `getUserOpHash` for an unsigned user operation with empty init and paymaster data. */
export function userOpHash(op: UserOperationV07): Hex {
  const accountGasLimits = packUint128(op.verificationGasLimit, op.callGasLimit);
  const gasFees = packUint128(op.maxPriorityFeePerGas, op.maxFeePerGas);
  const packed = encodeAbiParameters(
    [
      { type: 'address' },
      { type: 'uint256' },
      { type: 'bytes32' },
      { type: 'bytes32' },
      { type: 'bytes32' },
      { type: 'uint256' },
      { type: 'bytes32' },
      { type: 'bytes32' },
    ],
    [
      op.sender,
      op.nonce,
      keccak256('0x'),
      keccak256(op.callData),
      accountGasLimits,
      op.preVerificationGas,
      gasFees,
      keccak256('0x'),
    ],
  );
  return keccak256(
    encodeAbiParameters(
      [{ type: 'bytes32' }, { type: 'address' }, { type: 'uint256' }],
      [keccak256(packed), ENTRYPOINT_V07, BigInt(aevumChain.id)],
    ),
  );
}

export function createGaslessNexusClient(config: GaslessNexusConfig): NexusClient {
  const nexus: NexusClientConfig = {
    rpcUrl: config.rpcUrl,
    escrowAddress: config.escrowAddress,
    principalAddress: config.principalAddress,
    agentPrivateKey: config.agentPrivateKey,
    maxPerTaskAmount: config.maxPerTaskAmount ?? 1_000_000n,
    lockEscrow: (challenge) => lockThroughBundler(config, challenge),
  };
  return createNexusClient(nexus);
}

function operation(
  sender: Address,
  nonce: bigint,
  callData: Hex,
  gas: {
    callGasLimit?: bigint;
    verificationGasLimit?: bigint;
    preVerificationGas?: bigint;
    maxFeePerGas?: bigint;
    maxPriorityFeePerGas?: bigint;
    signature?: Hex;
  },
): UserOperationV07 {
  return {
    sender,
    nonce,
    callData,
    callGasLimit: gas.callGasLimit ?? 500_000n,
    verificationGasLimit: gas.verificationGasLimit ?? 150_000n,
    preVerificationGas: gas.preVerificationGas ?? 60_000n,
    maxFeePerGas: gas.maxFeePerGas ?? 1_000_000_000n,
    maxPriorityFeePerGas: gas.maxPriorityFeePerGas ?? 1_000_000_000n,
    signature: gas.signature ?? '0x',
  };
}

function packUint128(high: bigint, low: bigint): Hex {
  return toHex((high << 128n) | low, { size: 32 });
}

async function lockThroughBundler(config: GaslessNexusConfig, challenge: PaymentChallenge) {
  const account = privateKeyToAccount(config.agentPrivateKey);
  const publicClient = createPublicClient({ chain: aevumChain, transport: http(config.rpcUrl) });
  const nonce = await publicClient.readContract({
    address: ENTRYPOINT_V07,
    abi: entryPointAbi,
    functionName: 'getNonce',
    args: [account.address, 0n],
  });
  const gasPrice = await publicClient.getGasPrice();
  const unsigned = buildLockTaskEscrowUserOperation({
    sender: account.address,
    nonce,
    escrowAddress: config.escrowAddress,
    principal: config.principalAddress,
    worker: challenge.payTo,
    amount: challenge.amount,
    durationBlocks: challenge.timeoutBlocks,
    taskHash: challenge.taskHash,
    maxFeePerGas: gasPrice,
    maxPriorityFeePerGas: gasPrice,
  });
  const signature = await account.signMessage({ message: { raw: userOpHash(unsigned) } });
  const userOp = { ...unsigned, signature };
  const userOpHashFromBundler = await bundler(config.bundlerUrl, 'eth_sendUserOperation', [
    serializeUserOperation(userOp),
    ENTRYPOINT_V07,
  ]);
  if (typeof userOpHashFromBundler !== 'string') throw new Error('bundler did not return a user operation hash');
  const receipt = await waitForUserOperation(config.bundlerUrl, userOpHashFromBundler);
  const txHash = receiptHash(receipt);
  const logs = receiptLogs(receipt);
  for (const log of logs) {
    if (String(log.address ?? '').toLowerCase() !== config.escrowAddress.toLowerCase()) continue;
    try {
      const decoded = decodeEventLog({
        abi: escrowAbi,
        data: log.data as Hex,
        topics: log.topics as [Hex, ...Hex[]],
      });
      if (decoded.eventName === 'TaskEscrowLocked') {
        return { taskId: decoded.args.taskId, lockTxHash: txHash };
      }
    } catch {
      continue;
    }
  }
  throw new Error('TaskEscrowLocked was not found in the user operation receipt');
}

function serializeUserOperation(op: UserOperationV07) {
  return {
    sender: op.sender,
    nonce: toHex(op.nonce),
    callData: op.callData,
    callGasLimit: toHex(op.callGasLimit),
    verificationGasLimit: toHex(op.verificationGasLimit),
    preVerificationGas: toHex(op.preVerificationGas),
    maxFeePerGas: toHex(op.maxFeePerGas),
    maxPriorityFeePerGas: toHex(op.maxPriorityFeePerGas),
    signature: op.signature,
  };
}

async function waitForUserOperation(bundlerUrl: string, hash: string) {
  const deadline = Date.now() + 90_000;
  while (Date.now() < deadline) {
    const receipt = await bundler(bundlerUrl, 'eth_getUserOperationReceipt', [hash]);
    if (receipt) return receipt;
    await new Promise((resolve) => setTimeout(resolve, 1500));
  }
  throw new Error(`user operation ${hash} was not included`);
}

async function bundler(url: string, method: string, params: unknown[]) {
  const response = await fetch(url, {
    method: 'POST',
    headers: { 'content-type': 'application/json' },
    body: JSON.stringify({ jsonrpc: '2.0', id: 1, method, params }),
  });
  const body = (await response.json()) as { result?: unknown; error?: { message?: string } };
  if (!response.ok || body.error) {
    throw new Error(body.error?.message || `bundler ${method} HTTP ${response.status}`);
  }
  return body.result;
}

function receiptHash(receipt: unknown): Hex {
  const record = receipt as { receipt?: { transactionHash?: string } };
  const hash = record.receipt?.transactionHash;
  if (!hash || !/^0x[0-9a-fA-F]{64}$/.test(hash)) throw new Error('user operation receipt has no transaction hash');
  return hash as Hex;
}

function receiptLogs(receipt: unknown): Array<{ address?: string; data?: string; topics?: string[] }> {
  const record = receipt as { receipt?: { logs?: Array<{ address?: string; data?: string; topics?: string[] }> } };
  return record.receipt?.logs ?? [];
}
