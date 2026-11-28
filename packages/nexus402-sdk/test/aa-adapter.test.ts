import { decodeFunctionData, type Address, type Hex } from 'viem';
import { describe, expect, it } from 'vitest';
import {
  ENTRYPOINT_V07,
  buildLockTaskEscrowUserOperation,
  buildOpenSessionTabUserOperation,
  encodeLockTaskEscrowCall,
  userOpHash,
} from '../src/aa-adapter';

const sender = '0x1000000000000000000000000000000000000001' as Address;
const escrow = '0x2000000000000000000000000000000000000002' as Address;
const principal = '0x3000000000000000000000000000000000000003' as Address;
const worker = '0x4000000000000000000000000000000000000004' as Address;
const taskHash = `0x${'ab'.repeat(32)}` as Hex;

const executeAbi = [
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

const lockAbi = [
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
] as const;

describe('EntryPoint v0.7 user operation', () => {
  it('wraps lockTaskEscrow calldata in account execute()', () => {
    const inner = encodeLockTaskEscrowCall({
      principal,
      worker,
      amount: 250_000n,
      durationBlocks: 50n,
      taskHash,
    });
    const op = buildLockTaskEscrowUserOperation({
      sender,
      nonce: 7n,
      escrowAddress: escrow,
      principal,
      worker,
      amount: 250_000n,
      durationBlocks: 50n,
      taskHash,
    });
    const outer = decodeFunctionData({ abi: executeAbi, data: op.callData });
    expect(outer.functionName).toBe('execute');
    expect(outer.args[0].toLowerCase()).toBe(escrow.toLowerCase());
    expect(outer.args[1]).toBe(0n);
    expect(outer.args[2].toLowerCase()).toBe(inner.toLowerCase());
    const decoded = decodeFunctionData({ abi: lockAbi, data: outer.args[2] });
    expect(decoded.functionName).toBe('lockTaskEscrow');
    expect(decoded.args[0].toLowerCase()).toBe(principal.toLowerCase());
    expect(decoded.args[1].toLowerCase()).toBe(worker.toLowerCase());
    expect(decoded.args[2]).toBe(250_000n);
    expect(decoded.args[3]).toBe(50n);
    expect(decoded.args[4].toLowerCase()).toBe(taskHash.toLowerCase());
    expect(op.sender).toBe(sender);
    expect(op.nonce).toBe(7n);
    expect(userOpHash(op)).toMatch(/^0x[0-9a-f]{64}$/);
    expect(ENTRYPOINT_V07).toBe('0x0000000071727De22E5E9d8BAf0edAc6f37da032');
  });

  it('wraps openSessionTab calldata the same way', () => {
    const op = buildOpenSessionTabUserOperation({
      sender,
      nonce: 1n,
      escrowAddress: escrow,
      principal,
      worker,
      depositAmount: 1_000_000n,
      durationBlocks: 50n,
    });
    const outer = decodeFunctionData({ abi: executeAbi, data: op.callData });
    const tabAbi = [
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
    ] as const;
    const decoded = decodeFunctionData({ abi: tabAbi, data: outer.args[2] });
    expect(decoded.functionName).toBe('openSessionTab');
    expect(decoded.args[2]).toBe(1_000_000n);
    expect(outer.args[0].toLowerCase()).toBe(escrow.toLowerCase());
  });
});
