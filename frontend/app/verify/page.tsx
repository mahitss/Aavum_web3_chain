'use client';

import { useState } from 'react';
import { encodeFunctionData, encodePacked, keccak256, type Hex } from 'viem';
import { privateKeyToAccount } from 'viem/accounts';
import { canonicalJSON, sha256Hex } from '../../../packages/nexus402-sdk/src/jcs';
import { verifyReceiptOffline, type VerifyReport } from '../../../packages/nexus402-sdk/src/verifier';
import { NEXUS_ESCROW_ADDRESS } from '@/lib/contracts';

const RPC = 'https://rpc-test.qday.info';
const SAMPLE_ESCROW = '0x3333333333333333333333333333333333333333' as const;
const TASK = `0x${'ab'.repeat(32)}` as Hex;
const RESULT = `0x${'cd'.repeat(32)}` as Hex;

export default function VerifyPage() {
  const [text, setText] = useState('');
  const [taskId, setTaskId] = useState('');
  const [report, setReport] = useState<VerifyReport | null>(null);
  const [chainChecked, setChainChecked] = useState(false);
  const [note, setNote] = useState('Paste a receipt or load a local sample. The sample is not an Aevum settlement.');
  const [lookup, setLookup] = useState('');

  async function verify(raw = text) {
    setChainChecked(false);
    setNote('');
    try {
      const next = await verifyReceiptOffline(raw, { escrowAddress: SAMPLE_ESCROW });
      setReport(next);
    } catch (error) {
      setReport(null);
      setNote(error instanceof Error ? error.message : 'The receipt could not be checked');
    }
  }

  async function loadSample() {
    const principal = privateKeyToAccount(randomKey());
    const worker = privateKeyToAccount(randomKey());
    const grant = {
      kind: 'DelegationGrant',
      principal: principal.address,
      agent: worker.address,
      chainId: 44005,
      hourlyLimit: '10000000',
      perTaskLimit: '1000000',
    };
    const grantDigest = await sha256Hex(canonicalJSON(grant));
    const receipt = {
      delegationGrant: { ...grant, digest: grantDigest },
      paymentIntent: {
        kind: 'PaymentIntent',
        nonce: 'sample-1',
        taskId: TASK,
        amount: '250000',
        scheme: 'exact',
        grantDigest,
      },
      settlementReceipt: {
        kind: 'SettlementReceipt',
        taskId: TASK,
        txHash: `0x${'11'.repeat(32)}`,
        grantDigest,
        intentNonce: 'sample-1',
        resultHash: RESULT,
      },
    };
    const session = await principal.signTypedData({
      domain: { name: 'Nexus402 Protocol', version: '1', chainId: 44005, verifyingContract: SAMPLE_ESCROW },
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
    const workerSignature = await worker.signMessage({
      message: { raw: keccak256(encodePacked(['bytes32', 'bytes32'], [TASK, RESULT])) },
    });
    const bundle = {
      receipt,
      receiptDigest: await sha256Hex(canonicalJSON(receipt)),
      signatures: {
        escrow: SAMPLE_ESCROW,
        session: { expiresAt: '4000000000', nonce: '0', signature: session },
        worker: { address: worker.address, signature: workerSignature },
      },
    };
    const raw = JSON.stringify(bundle, null, 2);
    setText(raw);
    setNote('Local sample. No Aevum transaction was broadcast.');
    await verify(raw);
  }

  async function confirmChain() {
    if (!text.trim()) return;
    setChainChecked(true);
    const next = await verifyReceiptOffline(text, { rpcUrl: RPC, escrowAddress: SAMPLE_ESCROW });
    setReport(next);
    setNote('The chain step called the public Aevum RPC from this browser. The orchestrator was not called.');
  }

  async function lookupTask() {
    const id = taskId.trim();
    if (!/^0x[0-9a-fA-F]{64}$/.test(id)) {
      setLookup('Enter a 32-byte task id.');
      return;
    }
    if (!NEXUS_ESCROW_ADDRESS) {
      setLookup('NEXUS_ESCROW_ADDRESS is unset, so this browser cannot read getTask on Aevum.');
      return;
    }
    const data = encodeFunctionData({
      abi: [{ type: 'function', name: 'getTask', stateMutability: 'view', inputs: [{ name: 'taskId', type: 'bytes32' }], outputs: [{ name: 'status', type: 'uint8' }] }],
      functionName: 'getTask',
      args: [id as Hex],
    });
    const response = await fetch(RPC, {
      method: 'POST',
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify({
        jsonrpc: '2.0',
        id: 1,
        method: 'eth_call',
        params: [{ to: NEXUS_ESCROW_ADDRESS, data }, 'latest'],
      }),
    });
    const body = (await response.json()) as { result?: string; error?: { message?: string } };
    setLookup(body.error?.message || body.result || 'The RPC returned an empty result.');
  }

  return (
    <main className="mx-auto flex min-h-screen max-w-3xl flex-col gap-4 px-4 py-6">
      <header className="flex items-end justify-between gap-3 border-b border-line pb-4">
        <div>
          <p className="text-sm text-slate-400">Nexus402</p>
          <h1 className="text-2xl font-medium">Verify a receipt</h1>
        </div>
        <a href="/" className="text-sm text-cyan">Command Center</a>
      </header>
      <p className="rounded-full border border-emerald/40 px-3 py-1 text-sm text-emerald">Verified Client-Side (Zero Backend Trust)</p>
      <label className="block text-sm">
        Receipt JSON
        <textarea
          value={text}
          onChange={(event) => setText(event.target.value)}
          onDrop={(event) => {
            event.preventDefault();
            const file = event.dataTransfer.files?.[0];
            if (!file) return;
            void file.text().then((raw) => {
              setText(raw);
              void verify(raw);
            });
          }}
          onDragOver={(event) => event.preventDefault()}
          rows={12}
          placeholder="Drop a receipt JSON file here, or paste it."
          className="mt-1 w-full rounded-lg border border-line bg-black/30 px-3 py-2 font-mono text-xs"
        />
      </label>
      <div className="flex flex-wrap gap-2">
        <button type="button" onClick={() => void verify()} className="rounded-lg bg-emerald px-3 py-2 text-sm font-medium text-canvas">Verify offline</button>
        <button type="button" onClick={() => void loadSample()} className="rounded-lg border border-line px-3 py-2 text-sm">Load local sample</button>
        <button type="button" onClick={() => void confirmChain()} className="rounded-lg border border-line px-3 py-2 text-sm">Confirm on Aevum</button>
      </div>
      {note ? <p className="text-sm text-slate-300">{note}</p> : null}
      {report ? (
        <ul className="space-y-2 text-sm" aria-label="Receipt checklist">
          <Check label="JCS Digest" ok={report.jcsDigest} />
          <Check label="Lifecycle Chain" ok={report.lifecycleChain} />
          <Check label="Signatures" ok={report.signatures} />
          <Check label="Aevum Blockscout Confirmation" ok={report.onChain} pending={!chainChecked} />
        </ul>
      ) : null}
      {report && report.errors.length ? <p className="text-sm text-panic">{report.errors.join(' ')}</p> : null}
      <label className="block text-sm">
        Task id lookup
        <input value={taskId} onChange={(event) => setTaskId(event.target.value)} className="mt-1 w-full rounded-lg border border-line bg-black/30 px-3 py-2 font-mono text-xs" placeholder="0x… 32-byte task id" />
      </label>
      <button type="button" onClick={() => void lookupTask()} className="w-fit rounded-lg border border-line px-3 py-2 text-sm">Read task from Aevum</button>
      {lookup ? <p className="text-sm text-slate-300">{lookup}</p> : null}
    </main>
  );
}

function randomKey(): Hex {
  const bytes = new Uint8Array(32);
  crypto.getRandomValues(bytes);
  return `0x${[...bytes].map((byte) => byte.toString(16).padStart(2, '0')).join('')}`;
}

function Check({ label, ok, pending = false }: { label: string; ok: boolean; pending?: boolean }) {
  const tone = pending ? 'text-slate-300' : ok ? 'text-emerald' : 'text-panic';
  const state = pending ? 'Not checked' : ok ? 'Pass' : 'Fail';
  return (
    <li className={tone}>
      {state} · {label}
    </li>
  );
}
