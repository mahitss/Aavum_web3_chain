import {
  encodePacked,
  keccak256,
  recoverMessageAddress,
  recoverTypedDataAddress,
  type Address,
  type Hex,
} from 'viem';
import { canonicalJSON, sha256Hex } from './jcs';

const TASK_COMPLETED = keccak256(new TextEncoder().encode('TaskCompleted(bytes32,address,bytes32,uint256)'));
const TASK_COMPLETED_METERED = keccak256(
  new TextEncoder().encode('TaskCompletedMetered(bytes32,address,bytes32,uint256,uint256)'),
);
const TASK_REFUNDED = keccak256(new TextEncoder().encode('TaskRefunded(bytes32,address,uint256)'));

export type VerifyOptions = {
  rpcUrl?: string;
  escrowAddress?: Address;
  fetchImpl?: typeof fetch;
};

export type VerifyReport = {
  valid: boolean;
  jcsDigest: boolean;
  lifecycleChain: boolean;
  signatures: boolean;
  onChain: boolean;
  errors: string[];
};

type ReceiptBundle = {
  receipt?: Record<string, unknown>;
  digest?: string;
  receiptDigest?: string;
  canonical?: string;
  lockTx?: string;
  settleTx?: string;
  refundTx?: string;
  signatures?: {
    escrow?: Address;
    session?: {
      expiresAt: string | number;
      nonce: string | number;
      signature: Hex;
    };
    worker?: { address: Address; signature: Hex };
    evaluator?: { address: Address; approved: boolean; evaluationHash: Hex; signature: Hex };
  };
};

export async function verifyDisputeBundle(packetJson: string): Promise<{ valid: boolean; digest: string; errors: string[] }> {
  const errors: string[] = [];
  let packet: { bundle?: Record<string, unknown>; canonical?: string; bundleDigest?: string };
  try {
    packet = JSON.parse(packetJson) as { bundle?: Record<string, unknown>; canonical?: string; bundleDigest?: string };
  } catch {
    return { valid: false, digest: '', errors: ['dispute packet is not JSON'] };
  }
  if (!packet.bundle || typeof packet.bundle !== 'object') {
    return { valid: false, digest: '', errors: ['dispute bundle is missing'] };
  }
  const canonical = canonicalJSON(packet.bundle);
  const digest = await sha256Hex(canonical);
  const embedded = (packet.bundleDigest || '').replace(/^0x/, '').toLowerCase();
  if (embedded === '' || embedded !== digest) errors.push('bundle digest does not match the recomputed JCS form');
  if (typeof packet.canonical === 'string' && packet.canonical !== canonical) errors.push('embedded canonical string does not match the recomputed JCS form');
  return { valid: errors.length === 0, digest, errors };
}

export async function verifyReceiptOffline(receiptJson: string, options: VerifyOptions = {}): Promise<VerifyReport> {
  const errors: string[] = [];
  let bundle: ReceiptBundle;
  try {
    bundle = JSON.parse(receiptJson) as ReceiptBundle;
  } catch {
    return { valid: false, jcsDigest: false, lifecycleChain: false, signatures: false, onChain: false, errors: ['receipt is not JSON'] };
  }
  const receipt = bundle.receipt;
  if (!receipt || typeof receipt !== 'object') {
    return { valid: false, jcsDigest: false, lifecycleChain: false, signatures: false, onChain: false, errors: ['receipt object is missing'] };
  }

  const canonical = canonicalJSON(receipt);
  const digest = await sha256Hex(canonical);
  const embedded = normalizeHex(bundle.receiptDigest || bundle.digest || '');
  let jcsDigest = embedded !== '' && embedded === digest;
  if (!jcsDigest) errors.push('receipt digest does not match the recomputed JCS form');
  if (typeof bundle.canonical === 'string' && bundle.canonical !== canonical) {
    jcsDigest = false;
    errors.push('embedded canonical string does not match the recomputed JCS form');
  }

  const lifecycleChain = await chainLinked(receipt, errors);
  const signatures = await signaturesMatch(receipt, bundle.signatures, options.escrowAddress, errors);
  let onChain = false;
  if (options.rpcUrl) {
    onChain = await confirmChain(bundle, receipt, options, errors);
  }

  const valid = jcsDigest && lifecycleChain && signatures && (!options.rpcUrl || onChain);
  return { valid, jcsDigest, lifecycleChain, signatures, onChain, errors };
}

async function chainLinked(receipt: Record<string, unknown>, errors: string[]): Promise<boolean> {
  const grant = asRecord(receipt.delegationGrant);
  const intent = asRecord(receipt.paymentIntent);
  if (!grant || !intent) {
    errors.push('delegation grant or payment intent is missing');
    return false;
  }
  const stored = normalizeHex(String(grant.digest ?? ''));
  const body = { ...grant };
  delete body.digest;
  const recomputed = await sha256Hex(canonicalJSON(body));
  if (!stored || stored !== recomputed) {
    errors.push('delegation grant digest does not match the grant body');
    return false;
  }
  if (normalizeHex(String(intent.grantDigest ?? '')) !== recomputed) {
    errors.push('payment intent is not bound to the delegation grant');
    return false;
  }
  const settlement = asRecord(receipt.settlementReceipt);
  const refund = asRecord(receipt.refundClaim);
  if (!settlement && !refund) {
    errors.push('receipt has neither a settlement nor a refund claim');
    return false;
  }
  if (settlement && !linked(settlement, recomputed, String(intent.nonce ?? ''), String(intent.taskId ?? ''))) {
    errors.push('settlement receipt is not bound to the payment intent');
    return false;
  }
  if (refund && !linked(refund, recomputed, String(intent.nonce ?? ''), String(intent.taskId ?? ''))) {
    errors.push('refund claim is not bound to the payment intent');
    return false;
  }
  return true;
}

function linked(claim: Record<string, unknown>, grantDigest: string, nonce: string, taskId: string): boolean {
  return (
    normalizeHex(String(claim.grantDigest ?? '')) === grantDigest &&
    String(claim.intentNonce ?? '') === nonce &&
    String(claim.taskId ?? '').toLowerCase() === taskId.toLowerCase()
  );
}

async function signaturesMatch(
  receipt: Record<string, unknown>,
  signatures: ReceiptBundle['signatures'],
  escrow: Address | undefined,
  errors: string[],
): Promise<boolean> {
  if (!signatures?.session && !signatures?.worker && !signatures?.evaluator) {
    errors.push('receipt has no signatures to recover');
    return false;
  }
  const grant = asRecord(receipt.delegationGrant);
  const intent = asRecord(receipt.paymentIntent);
  const settlement = asRecord(receipt.settlementReceipt);
  const contract = escrow ?? signatures?.escrow;
  try {
    if (signatures.session) {
      if (!grant || !intent || !contract) {
        errors.push('session signature needs the grant and an escrow address');
        return false;
      }
      const signer = await recoverTypedDataAddress({
        domain: { name: 'Nexus402 Protocol', version: '1', chainId: Number(grant.chainId), verifyingContract: contract },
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
          principal: grant.principal as Address,
          agentKey: grant.agent as Address,
          hourlyLimit: BigInt(String(grant.hourlyLimit)),
          perTaskLimit: BigInt(String(grant.perTaskLimit)),
          expiresAt: BigInt(signatures.session.expiresAt),
          nonce: BigInt(signatures.session.nonce),
        },
        signature: signatures.session.signature,
      });
      if (signer.toLowerCase() !== String(grant.principal).toLowerCase()) {
        errors.push('session signature was not made by the principal');
        return false;
      }
    }
    if (signatures.worker) {
      if (!settlement) {
        errors.push('worker signature needs a settlement receipt');
        return false;
      }
      const inner = keccak256(
        encodePacked(['bytes32', 'bytes32'], [settlement.taskId as Hex, settlement.resultHash as Hex]),
      );
      const signer = await recoverMessageAddress({ message: { raw: inner }, signature: signatures.worker.signature });
      if (signer.toLowerCase() !== signatures.worker.address.toLowerCase()) {
        errors.push('worker signature does not recover the claimed worker');
        return false;
      }
    }
    if (signatures.evaluator) {
      const taskId = String(settlement?.taskId ?? intent?.taskId ?? '') as Hex;
      const inner = keccak256(
        encodePacked(
          ['bytes32', 'bool', 'bytes32'],
          [taskId, signatures.evaluator.approved, signatures.evaluator.evaluationHash],
        ),
      );
      const signer = await recoverMessageAddress({ message: { raw: inner }, signature: signatures.evaluator.signature });
      if (signer.toLowerCase() !== signatures.evaluator.address.toLowerCase()) {
        errors.push('evaluator signature does not recover the claimed evaluator');
        return false;
      }
    }
  } catch {
    errors.push('a signature could not be recovered');
    return false;
  }
  return true;
}

async function confirmChain(
  bundle: ReceiptBundle,
  receipt: Record<string, unknown>,
  options: VerifyOptions,
  errors: string[],
): Promise<boolean> {
  const settlement = asRecord(receipt.settlementReceipt);
  const refund = asRecord(receipt.refundClaim);
  const checks: { hash: string; topics: Hex[]; taskId: string }[] = [];
  if (settlement && isTx(String(settlement.txHash ?? bundle.settleTx ?? ''))) {
    checks.push({
      hash: String(settlement.txHash ?? bundle.settleTx),
      topics: [TASK_COMPLETED, TASK_COMPLETED_METERED],
      taskId: String(settlement.taskId ?? ''),
    });
  }
  if (refund && isTx(String(refund.txHash ?? bundle.refundTx ?? ''))) {
    checks.push({ hash: String(refund.txHash ?? bundle.refundTx), topics: [TASK_REFUNDED], taskId: String(refund.taskId ?? '') });
  }
  if (checks.length === 0) {
    errors.push('on-chain check needs a settlement or refund transaction hash');
    return false;
  }
  const fetcher = options.fetchImpl ?? fetch;
  for (const check of checks) {
    const mined = await ethReceipt(fetcher, options.rpcUrl!, check.hash);
    if (!mined || mined.status !== '0x1') {
      errors.push(`transaction ${check.hash} is not a successful receipt`);
      return false;
    }
    const wanted = check.taskId.toLowerCase();
    const matched = (mined.logs ?? []).some((log) => {
      const topics = (log.topics ?? []).map((topic) => topic.toLowerCase());
      return check.topics.some((topic) => topics[0] === topic.toLowerCase()) && topics[1] === wanted;
    });
    if (!matched) {
      errors.push(`transaction ${check.hash} has no matching TaskCompleted or TaskRefunded log`);
      return false;
    }
  }
  return true;
}

type RpcReceipt = { status?: string; logs?: { topics?: string[] }[] };

async function ethReceipt(fetcher: typeof fetch, rpcUrl: string, hash: string): Promise<RpcReceipt | null> {
  const response = await fetcher(rpcUrl, {
    method: 'POST',
    headers: { 'content-type': 'application/json' },
    body: JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'eth_getTransactionReceipt', params: [hash] }),
  });
  const body = (await response.json()) as { result?: RpcReceipt | null };
  return body.result ?? null;
}

function asRecord(value: unknown): Record<string, unknown> | null {
  return value && typeof value === 'object' ? (value as Record<string, unknown>) : null;
}

function normalizeHex(value: string): string {
  return value.trim().toLowerCase().replace(/^0x/, '');
}

function isTx(value: string): boolean {
  return /^0x[0-9a-fA-F]{64}$/.test(value);
}
