import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import { decodeFunctionData, parseAbi } from 'viem';
import { buildSafeBatch, type VaultPolicy } from './build-safe-batch.ts';

const abi = parseAbi([
  'function setOrgVaultLimits(uint256 globalHourlyLimit)',
  'function setEnforceAllowlist(bool enabled)',
  'function setWorkerAllowlist(address worker, bool allowed)',
  'function emergencyPauseAllAgents()',
  'function unpauseAllAgents()',
]);

test('example policy encodes a chain 44005 Safe batch', () => {
  const policy = JSON.parse(readFileSync(new URL('./example-policy.json', import.meta.url), 'utf8')) as VaultPolicy;
  const batch = buildSafeBatch(policy, 0);
  assert.equal(batch.version, '1.0');
  assert.equal(batch.chainId, '44005');
  assert.equal(batch.meta.createdFromSafeAddress, policy.principal);
  assert.equal(batch.transactions.length, 5);
  assert.deepEqual(
    batch.transactions.map((item) => item.to),
    [policy.escrow, policy.escrow, policy.escrow, policy.escrow, policy.escrow],
  );
  const names = batch.transactions.map((item) => decodeFunctionData({ abi, data: item.data }).functionName);
  assert.deepEqual(names, [
    'setOrgVaultLimits',
    'setEnforceAllowlist',
    'setWorkerAllowlist',
    'setWorkerAllowlist',
    'unpauseAllAgents',
  ]);
  const limit = decodeFunctionData({ abi, data: batch.transactions[0].data });
  assert.equal(limit.args?.[0], 10_000_000n);
  const firstWorker = decodeFunctionData({ abi, data: batch.transactions[2].data });
  assert.equal(String(firstWorker.args?.[0]).toLowerCase(), policy.allowedWorkers[0].toLowerCase());
  assert.equal(firstWorker.args?.[1], true);
  const paused = buildSafeBatch({ ...policy, globalPaused: true }, 0);
  const last = decodeFunctionData({ abi, data: paused.transactions.at(-1)!.data });
  assert.equal(last.functionName, 'emergencyPauseAllAgents');
});
