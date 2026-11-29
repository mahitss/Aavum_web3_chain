import { keccak256, type Hex } from 'viem';
import { privateKeyToAccount } from 'viem/accounts';
import { describe, expect, it } from 'vitest';
import { canonicalJSON } from '../src/jcs.js';
import { verifyReceiptOffline } from '../src/verifier.js';

const GO_CANONICAL =
  '{"delegationGrant":{"agent":"0x2222222222222222222222222222222222222222","chainId":44005,"digest":"a484dfd4ca2cdd7e34f59619fc2709d50a670d85945f96f0e8ec2aded1e267d8","hourlyLimit":"10000000","kind":"DelegationGrant","perTaskLimit":"1000000","principal":"0x1111111111111111111111111111111111111111"},"paymentIntent":{"amount":"300000","grantDigest":"a484dfd4ca2cdd7e34f59619fc2709d50a670d85945f96f0e8ec2aded1e267d8","kind":"PaymentIntent","nonce":"intent-1","scheme":"exact","taskId":"0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},"settlementReceipt":{"grantDigest":"a484dfd4ca2cdd7e34f59619fc2709d50a670d85945f96f0e8ec2aded1e267d8","intentNonce":"intent-1","kind":"SettlementReceipt","resultHash":"0xbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","taskId":"0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","txHash":"0xeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"}}';
const GO_DIGEST = '34aac49b38d7e31eb19a2d71eb4724ccc9de12b993567004714b5bd5743c1160';
const ESCROW = '0x3333333333333333333333333333333333333333' as const;
const TASK_ID = '0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa' as const;

describe('verifyReceiptOffline', () => {
  it('matches the Go RFC 8785 digest', async () => {
    const { sha256Hex } = await import('../src/jcs.js');
    expect(canonicalJSON(JSON.parse(GO_CANONICAL))).toBe(GO_CANONICAL);
    expect(await sha256Hex(GO_CANONICAL)).toBe(GO_DIGEST);
  });

  it('accepts a signed local receipt and rejects a forged signature or altered amount', async () => {
    const principal = privateKeyToAccount(randomKey());
    const worker = privateKeyToAccount(randomKey());
    const evaluator = privateKeyToAccount(randomKey());
    const receipt = JSON.parse(GO_CANONICAL) as Record<string, Record<string, string>>;
    receipt.delegationGrant.principal = principal.address;
    receipt.delegationGrant.agent = worker.address;
    delete receipt.delegationGrant.digest;
    const { canonicalJSON: canon, sha256Hex } = await import('../src/jcs.js');
    const grantDigest = await sha256Hex(canon(receipt.delegationGrant));
    receipt.delegationGrant.digest = grantDigest;
    receipt.paymentIntent.grantDigest = grantDigest;
    receipt.settlementReceipt.grantDigest = grantDigest;
    const digest = await sha256Hex(canon(receipt));
    const sessionSignature = await principal.signTypedData({
      domain: { name: 'Nexus402 Protocol', version: '1', chainId: 44005, verifyingContract: ESCROW },
      types: {
        SessionAuthorization: [
          { name: 'principal', type: 'address' },
          { name: 'agentKey', type: 'address' },
          { name: 'hourlyLimit', type: 'uint256' },
          { name: 'perTaskLimit', type: 'uint256' },
          { name: 'expiresAt', type: 'uint256' },
          { name: 'nonce', type: 'uint256' },
        ],
      },
      primaryType: 'SessionAuthorization',
      message: {
        principal: principal.address,
        agentKey: worker.address,
        hourlyLimit: 10_000_000n,
        perTaskLimit: 1_000_000n,
        expiresAt: 4_000_000_000n,
        nonce: 0n,
      },
    });
    const { encodePacked } = await import('viem');
    const inner = keccak256(encodePacked(['bytes32', 'bytes32'], [TASK_ID, receipt.settlementReceipt.resultHash as `0x${string}`]));
    const signedWorker = await worker.signMessage({ message: { raw: inner } });
    const evalInner = keccak256(
      encodePacked(['bytes32', 'bool', 'bytes32'], [TASK_ID, true, `0x${'cd'.repeat(32)}` as `0x${string}`]),
    );
    const signedEvaluator = await evaluator.signMessage({ message: { raw: evalInner } });
    const bundle = {
      receipt,
      receiptDigest: digest,
      signatures: {
        escrow: ESCROW,
        session: { expiresAt: '4000000000', nonce: '0', signature: sessionSignature },
        worker: { address: worker.address, signature: signedWorker },
        evaluator: {
          address: evaluator.address,
          approved: true,
          evaluationHash: `0x${'cd'.repeat(32)}`,
          signature: signedEvaluator,
        },
      },
    };
    const ok = await verifyReceiptOffline(JSON.stringify(bundle), { escrowAddress: ESCROW });
    expect(ok.jcsDigest).toBe(true);
    expect(ok.lifecycleChain).toBe(true);
    expect(ok.signatures).toBe(true);
    expect(ok.onChain).toBe(false);
    expect(ok.valid).toBe(true);

    const forged = structuredClone(bundle);
    const original = forged.signatures.worker.signature;
    forged.signatures.worker.signature = `0x${original.slice(2, 4) === '00' ? 'ff' : '00'}${original.slice(4)}` as `0x${string}`;
    const badSig = await verifyReceiptOffline(JSON.stringify(forged), { escrowAddress: ESCROW });
    expect(badSig.signatures).toBe(false);
    expect(badSig.valid).toBe(false);

    const tampered = structuredClone(bundle);
    tampered.receipt.paymentIntent.amount = '1';
    const badAmount = await verifyReceiptOffline(JSON.stringify(tampered), { escrowAddress: ESCROW });
    expect(badAmount.jcsDigest).toBe(false);
    expect(badAmount.valid).toBe(false);
  });

  it('rejects a successful receipt whose log task id does not match', async () => {
    const bundle = {
      receipt: JSON.parse(GO_CANONICAL),
      receiptDigest: GO_DIGEST,
      signatures: {
        session: { expiresAt: '1', nonce: '0', signature: `0x${'11'.repeat(65)}` },
      },
    };
    const calls: string[] = [];
    const fetchImpl = (async (url: string) => {
      calls.push(url);
      return new Response(
        JSON.stringify({
          jsonrpc: '2.0',
          id: 1,
          result: { status: '0x1', logs: [{ topics: [keccak256(new TextEncoder().encode('TaskCompleted(bytes32,address,bytes32,uint256)')), `0x${'12'.repeat(32)}`] }] },
        }),
      );
    }) as typeof fetch;
    const report = await verifyReceiptOffline(JSON.stringify(bundle), {
      rpcUrl: 'https://rpc-test.qday.info',
      fetchImpl,
    });
    expect(calls).toEqual(['https://rpc-test.qday.info']);
    expect(report.onChain).toBe(false);
    expect(report.errors.some((error) => error.includes('matching'))).toBe(true);
  });
});

function randomKey(): Hex {
  const bytes = new Uint8Array(32);
  crypto.getRandomValues(bytes);
  return `0x${[...bytes].map((byte) => byte.toString(16).padStart(2, '0')).join('')}`;
}
