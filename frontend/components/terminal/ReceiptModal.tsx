'use client';

import { useEffect, useState } from 'react';
import { useAccount, useSignMessage } from 'wagmi';
import { explorerTx } from '@/config/chains';
import { API_URL, WORKER_URL } from '@/lib/contracts';
import { canonicalJSON, sha256Hex } from '@/lib/jcs';

type TraceSpan = {
  name: string;
  service: string;
  startOffsetMs: number;
  durationMs: number;
  status: string;
};

const SPAN_LABELS: Record<string, string> = {
  http_402_probe: '402 Probe',
  aevum_escrow_lock: 'Aevum Lock',
  worker_paid_retry: 'Paid Retry',
  evaluator_verdict: 'Quality Audit',
  escrow_rpc_verify: 'Escrow Verify',
  compute_execution: 'Compute / LLM',
  aevum_claim_settle: 'Aevum Settle',
};

const LAYER_COLOR: Record<string, string> = {
  orchestrator: '#3b82f6',
  worker: '#f97316',
  evaluator: '#a855f7',
};

const ON_CHAIN = new Set(['aevum_escrow_lock', 'escrow_rpc_verify', 'aevum_claim_settle', 'evaluator_verdict']);

type ReceiptDocument = {
  taskId?: string;
  canonical?: string;
  digest?: string;
  receipt?: unknown;
  lockTx?: string;
  settleTx?: string;
  refundTx?: string;
  error?: string;
};

export function ReceiptModal({
  taskId,
  txHash,
  status = '',
  onClose,
}: {
  taskId?: string;
  txHash: string;
  status?: string;
  onClose: () => void;
}) {
  const [document, setDocument] = useState<ReceiptDocument | null>(null);
  const [verdict, setVerdict] = useState('');
  const [error, setError] = useState('');
  const [refetched, setRefetched] = useState('');
  const [tab, setTab] = useState<'receipt' | 'waterfall'>('receipt');
  const [spans, setSpans] = useState<TraceSpan[]>([]);
  const [traceError, setTraceError] = useState('');
  const { address } = useAccount();
  const { signMessageAsync } = useSignMessage();

  useEffect(() => {
    void load();
    // The row that opened the inspector is the receipt to fetch.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [taskId]);

  async function load() {
    if (!taskId) {
      setError('This row has no task id, so the receipt chain cannot be loaded.');
      return;
    }
    setError('');
    const response = await fetch(`${API_URL}/api/receipts/${taskId}`);
    const body = (await response.json()) as ReceiptDocument;
    if (!response.ok) {
      setError(body.error || 'Receipt not found');
      setDocument(null);
      return;
    }
    setDocument(body);
    setVerdict('');
    const traceResponse = await fetch(`${API_URL}/api/traces/${taskId}`);
    if (!traceResponse.ok) {
      setSpans([]);
      setTraceError('No settlement trace for this task yet.');
      return;
    }
    const trace = (await traceResponse.json()) as { spans?: TraceSpan[] };
    setSpans(trace.spans ?? []);
    setTraceError(trace.spans?.length ? '' : 'No settlement trace for this task yet.');
  }

  async function verify() {
    if (!document?.receipt || !document.digest) return;
    const again = canonicalJSON(document.receipt);
    const digest = await sha256Hex(again);
    setVerdict(digest === document.digest && again === document.canonical ? 'VERIFIED' : 'MISMATCH');
  }

  async function refetch() {
    if (!taskId) {
      setError('This row has no task id.');
      return;
    }
    if (!address) {
      setError('Connect the paying wallet to sign the entitlement proof.');
      return;
    }
    setError('');
    const timestamp = Math.floor(Date.now() / 1000);
    const signature = await signMessageAsync({ message: `Nexus402 entitlement\n${taskId}\n${timestamp}` });
    const proof = btoa(JSON.stringify({ wallet: address, timestamp, signature }));
    const response = await fetch(`${WORKER_URL}/api/v1/entitlements/${taskId}`, {
      headers: { 'X-Nexus402-Auth': proof },
    });
    const body = (await response.json()) as { result?: string; error?: string };
    if (!response.ok) {
      setError(body.error || 'Entitlement was not returned');
      return;
    }
    setRefetched(body.result || '');
  }

  const disputed = status === 'REFUNDED' || status === 'REJECTED';

  async function downloadDispute() {
    if (!taskId) {
      setError('This row has no task id, so no dispute bundle can be downloaded.');
      return;
    }
    try {
      const response = await fetch(`${API_URL}/api/disputes/${encodeURIComponent(taskId)}/evidence`);
      if (!response.ok) {
        const body = (await response.json().catch(() => ({}))) as { error?: string };
        setError(body.error || 'Dispute bundle was not generated. No file was saved.');
        return;
      }
      const blob = await response.blob();
      const url = URL.createObjectURL(blob);
      const link = window.document.createElement('a');
      link.href = url;
      link.download = `dispute-${taskId}.json`;
      link.click();
      URL.revokeObjectURL(url);
    } catch {
      setError('Orchestrator unavailable. The dispute bundle was not downloaded.');
    }
  }

  function download() {
    if (!document) return;
    const blob = new Blob([JSON.stringify(document, null, 2)], { type: 'application/json' });
    const url = URL.createObjectURL(blob);
    const link = window.document.createElement('a');
    link.href = url;
    link.download = `${taskId || 'receipt'}.json`;
    link.click();
    URL.revokeObjectURL(url);
  }

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/70 p-4" role="dialog" aria-modal="true" aria-label="Cryptographic Receipt Inspector">
      <section className="panel max-h-[80vh] w-full max-w-2xl overflow-auto rounded-2xl p-5">
        <header className="flex items-center justify-between gap-3">
          <h2 className="text-lg font-medium">Cryptographic Receipt Inspector</h2>
          <button type="button" onClick={onClose} className="text-sm text-slate-400">Close</button>
        </header>
        <p className="mt-2 text-xs text-slate-400">DelegationGrant → PaymentIntent → SettlementReceipt / RefundClaim</p>
        <div className="mt-3 flex gap-2">
          <button type="button" onClick={() => setTab('receipt')} className={`rounded-lg px-3 py-1 text-sm ${tab === 'receipt' ? 'bg-white/10' : 'text-slate-400'}`}>Receipt</button>
          <button type="button" onClick={() => setTab('waterfall')} className={`rounded-lg px-3 py-1 text-sm ${tab === 'waterfall' ? 'bg-white/10' : 'text-slate-400'}`}>Latency Waterfall</button>
        </div>
        {tab === 'waterfall' ? <Waterfall spans={spans} error={traceError} /> : null}
        {tab === 'receipt' ? (
        <>
        {!document && !error ? (
          <button type="button" onClick={load} className="mt-4 rounded-lg bg-emerald px-3 py-2 text-sm font-medium text-canvas">Load receipt</button>
        ) : null}
        {error ? <p className="mt-3 text-sm text-panic">{error}</p> : null}
        {disputed ? (
          <div className="mt-3 flex flex-wrap gap-2">
            <button type="button" onClick={() => void downloadDispute()} className="rounded-lg border border-amber/50 px-3 py-2 text-sm">Download SLA Dispute Bundle</button>
            <a className="rounded-lg border border-cyan/50 px-3 py-2 text-sm text-cyan" href="/verify">Verify bundle</a>
          </div>
        ) : null}
        {document?.canonical ? (
          <>
            <pre className="mt-3 overflow-auto rounded-lg bg-black/40 p-3 font-mono text-xs text-slate-300">{document.canonical}</pre>
            <p className="mt-2 font-mono text-xs text-slate-400">sha256 {document.digest}</p>
            <div className="mt-3 flex flex-wrap gap-2">
              <button type="button" onClick={verify} className="rounded-lg border border-emerald/50 px-3 py-2 text-sm">Verify Digest Locally</button>
              <button type="button" onClick={download} className="rounded-lg border border-cyan/50 px-3 py-2 text-sm">Download Receipt (.json)</button>
              <button type="button" onClick={refetch} className="rounded-lg border border-emerald/50 px-3 py-2 text-sm">Re-Fetch via Wallet Sign-In</button>
              {verdict === 'VERIFIED' ? <span className="rounded-full border border-emerald/50 px-2 py-1 text-xs text-emerald">VERIFIED</span> : null}
              {verdict === 'MISMATCH' ? <span className="rounded-full border border-panic/50 px-2 py-1 text-xs text-panic">MISMATCH</span> : null}
            </div>
            {refetched ? <p className="mt-3 text-sm">Re-fetched at 0 tUSD8. {refetched}</p> : null}
            <div className="mt-3 space-y-1 text-sm">
              {document.lockTx ? <a className="block text-cyan underline-offset-2 hover:underline" href={explorerTx(document.lockTx)} target="_blank" rel="noreferrer">open lock</a> : null}
              {document.settleTx ? <a className="block text-cyan underline-offset-2 hover:underline" href={explorerTx(document.settleTx)} target="_blank" rel="noreferrer">settlement</a> : null}
              {document.refundTx ? <a className="block text-cyan underline-offset-2 hover:underline" href={explorerTx(document.refundTx)} target="_blank" rel="noreferrer">refund</a> : null}
              {!document.lockTx && !document.settleTx && !document.refundTx ? (
                <a className="block text-cyan underline-offset-2 hover:underline" href={explorerTx(txHash)} target="_blank" rel="noreferrer">Aevum Explorer</a>
              ) : null}
            </div>
          </>
        ) : null}
        </>
        ) : null}
      </section>
    </div>
  );
}

function Waterfall({ spans, error }: { spans: TraceSpan[]; error: string }) {
  const timeline = spans.reduce((end, span) => Math.max(end, span.startOffsetMs + span.durationMs), 0);
  const onChain = spans.filter((span) => ON_CHAIN.has(span.name)).reduce((sum, span) => sum + span.durationMs, 0);
  const compute = spans.filter((span) => span.name === 'compute_execution').reduce((sum, span) => sum + span.durationMs, 0);
  return (
    <div className="mt-4 space-y-3" aria-label="Latency Waterfall">
      <div className="flex flex-wrap gap-3 text-xs text-slate-400">
        <span><i className="mr-1 inline-block h-2 w-2 rounded-full" style={{ background: LAYER_COLOR.orchestrator }} />Go Orchestrator</span>
        <span><i className="mr-1 inline-block h-2 w-2 rounded-full" style={{ background: LAYER_COLOR.worker }} />Rust Worker</span>
        <span><i className="mr-1 inline-block h-2 w-2 rounded-full" style={{ background: LAYER_COLOR.evaluator }} />ERC-8183 Evaluator</span>
      </div>
      {spans.length === 0 ? <p className="text-sm text-slate-400">{error || 'No settlement trace for this task yet.'}</p> : null}
      {spans.map((span) => (
        <div key={`${span.service}-${span.name}-${span.startOffsetMs}`} className="grid grid-cols-[9rem_1fr_4.5rem] items-center gap-2 text-xs">
          <span>{SPAN_LABELS[span.name] || span.name}</span>
          <div className="relative h-3 rounded bg-white/5">
            <div
              className="absolute top-0 h-3 rounded"
              style={{
                background: LAYER_COLOR[span.service] || '#94a3b8',
                left: `${timeline ? (span.startOffsetMs / timeline) * 100 : 0}%`,
                width: `${timeline ? Math.max((span.durationMs / timeline) * 100, 1) : 0}%`,
              }}
            />
          </div>
          <span className="font-mono text-slate-400">{span.durationMs.toFixed(1)} ms</span>
        </div>
      ))}
      {timeline > 0 ? (
        <p className="text-sm">On-chain {percent(onChain, timeline)}% · off-chain compute {percent(compute, timeline)}%</p>
      ) : null}
    </div>
  );
}

function percent(part: number, total: number) {
  return Math.round((part / total) * 100);
}
