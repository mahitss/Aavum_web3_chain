'use client';

import { useEffect, useMemo, useState } from 'react';
import { explorerTx } from '@/config/chains';
import { API_URL, WORKER_URL } from '@/lib/contracts';
import { tusd } from '@/lib/format';
import { WorkflowRunner } from '@/components/playground/WorkflowRunner';

const FALLBACK_SERVICES = ['web_brief', 'ai_synthesis', 'chain_audit', 'deep_due_diligence'];
const SCHEMES = ['exact', 'upto', 'batch-settlement', 'auth-capture'] as const;

type PlaygroundJob = {
  id?: string;
  prompt?: string;
  status?: string;
  result?: string;
  error?: string;
  task_id?: string;
  lock_tx_hash?: string;
  claim_tx_hash?: string;
  refund_tx_hash?: string;
  payment_required?: string;
  payment_signature?: string;
  payment_response?: string;
};

export function ProtocolPlayground({ jobs, services }: { jobs: PlaygroundJob[]; services: string[] }) {
  const options = services.length ? services : FALLBACK_SERVICES;
  const [service, setService] = useState(options[0] || 'ai_synthesis');
  const [scheme, setScheme] = useState<(typeof SCHEMES)[number]>('exact');
  const [prompt, setPrompt] = useState('Summarize why a capped session key is safer than an unlimited approval.');
  const [evaluator, setEvaluator] = useState(false);
  const [notice, setNotice] = useState('');
  const [activeId, setActiveId] = useState('');
  const [wire, setWire] = useState<'PAYMENT-REQUIRED' | 'PAYMENT-SIGNATURE' | 'PAYMENT-RESPONSE'>('PAYMENT-REQUIRED');
  const [rfq, setRfq] = useState(false);
  const [strategy, setStrategy] = useState<'lowest_price' | 'highest_sla' | 'balanced'>('balanced');
  const [bids, setBids] = useState<RfqBid[]>([]);
  const [rfqLinks, setRfqLinks] = useState<{ lock?: string; claim?: string }>({});
  const [stream, setStream] = useState(false);
  const [streamText, setStreamText] = useState('');
  const [accrued, setAccrued] = useState('0.00');
  const [streamSettlement, setStreamSettlement] = useState<{ actual?: string; refund?: string; explorer?: string } | null>(null);
  const [estimate, setEstimate] = useState<PreflightEstimate | null>(null);
  const [estimateNote, setEstimateNote] = useState('Reading the worker quote.');
  const [mode, setMode] = useState<'request' | 'dag'>('request');

  const job = useMemo(() => jobs.find((item) => item.id === activeId) || null, [jobs, activeId]);

  useEffect(() => {
    const controller = new AbortController();
    setEstimate(null);
    setEstimateNote('Reading the worker quote.');
    const callCount = scheme === 'batch-settlement' ? 4 : 1;
    fetch(`${API_URL}/api/estimate`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ service, scheme, callCount }),
      signal: controller.signal,
    })
      .then(async (response) => {
        const body = await response.json();
        if (!response.ok) throw new Error(body.error || 'Estimate was not returned');
        setEstimate(body as PreflightEstimate);
        setEstimateNote('');
      })
      .catch((error: unknown) => {
        if (error instanceof DOMException && error.name === 'AbortError') return;
        setEstimate(null);
        setEstimateNote('Estimate unavailable until the orchestrator answers.');
      });
    return () => controller.abort();
  }, [service, scheme]);

  async function run() {
    setNotice(stream ? 'Opening the metered token stream...' : rfq ? 'Requesting quotes from configured workers...' : 'Sending custom x402 request...');
    setBids([]);
    setRfqLinks({});
    setStreamText('');
    setAccrued('0.00');
    setStreamSettlement(null);
    try {
      if (stream) {
        await readTokenStream(prompt, setStreamText, setAccrued, setStreamSettlement, setNotice);
        return;
      }
      if (rfq) {
        const response = await fetch(`${API_URL}/api/rfq/route`, {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ prompt, service, strategy }),
        });
        const body = await response.json();
        setBids(Array.isArray(body.bids) ? body.bids : []);
        setRfqLinks({ lock: body.lockExplorer || '', claim: body.claimExplorer || '' });
        if (!response.ok) {
          setNotice(body.error || body.settlementError || 'RFQ was not accepted');
          return;
        }
        setActiveId(body.job?.id || '');
        setNotice(body.settlementError ? `Winner ${body.winner}. Settlement: ${body.settlementError}` : `Winner ${body.winner || 'selected'}.`);
        return;
      }
      const response = await fetch(`${API_URL}/api/jobs`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          prompt,
          service,
          task_type: service,
          scheme: evaluator ? 'auth-capture' : scheme,
          evaluator,
        }),
      });
      const body = await response.json();
      if (!response.ok) {
        setNotice(body.error || 'Request was not accepted');
        return;
      }
      setActiveId(body.id || '');
      setNotice(`Accepted ${body.id || 'job'}. Wire headers appear as the orchestrator reports them.`);
    } catch (error) {
      setNotice(error instanceof Error ? error.message : 'Orchestrator unreachable');
    }
  }

  const encoded = job ? { 'PAYMENT-REQUIRED': job.payment_required, 'PAYMENT-SIGNATURE': job.payment_signature, 'PAYMENT-RESPONSE': job.payment_response }[wire] : '';

  return (
    <section className="panel space-y-3 rounded-2xl p-5" aria-label="Interactive x402 Playground">
      <div>
        <p className="text-xs uppercase tracking-[0.16em] text-slate-500">Interactive x402 Playground</p>
        <h2 className="text-lg font-medium">{mode === 'dag' ? 'Multi-Agent DAG' : 'Compose a live request'}</h2>
      </div>
      <div className="flex gap-2">
        <button type="button" onClick={() => setMode('request')} className="rounded-lg border border-line px-3 py-1 text-sm">Single request</button>
        <button type="button" onClick={() => setMode('dag')} className="rounded-lg border border-line px-3 py-1 text-sm">Multi-Agent DAG</button>
      </div>
      {mode === 'dag' ? <WorkflowRunner /> : null}
      {mode === 'request' ? (<>
      <label className="block text-sm">
        Service
        <select value={service} onChange={(event) => setService(event.target.value)} className="mt-1 w-full rounded-lg border border-line bg-black/30 px-3 py-2 text-sm">
          {options.map((name) => (
            <option key={name} value={name}>{name}</option>
          ))}
        </select>
      </label>
      <label className="block text-sm">
        Payment scheme
        <select value={scheme} onChange={(event) => setScheme(event.target.value as (typeof SCHEMES)[number])} className="mt-1 w-full rounded-lg border border-line bg-black/30 px-3 py-2 text-sm">
          {SCHEMES.map((name) => (
            <option key={name} value={name}>{name}</option>
          ))}
        </select>
      </label>
      <label className="block text-sm">
        Prompt, target URL, or Aevum address
        <textarea value={prompt} onChange={(event) => setPrompt(event.target.value)} rows={3} className="mt-1 w-full rounded-lg border border-line bg-black/30 px-3 py-2 text-sm" />
      </label>
      <label className="flex items-center gap-2 text-sm">
        <input type="checkbox" checked={evaluator} onChange={(event) => setEvaluator(event.target.checked)} />
        Evaluator gate (ERC-8183)
      </label>
      <label className="flex items-center gap-2 text-sm">
        <input type="checkbox" checked={rfq} onChange={(event) => setRfq(event.target.checked)} />
        Auto-Route via RFQ
      </label>
      <label className="flex items-center gap-2 text-sm">
        <input type="checkbox" checked={stream} onChange={(event) => setStream(event.target.checked)} />
        Stream Live Output (Pay-Per-Token)
      </label>
      {stream ? (
        <div className="space-y-2 rounded-lg border border-line bg-black/30 p-3">
          <p className="text-xs uppercase tracking-[0.16em] text-slate-500">Live token stream</p>
          <pre className="min-h-16 whitespace-pre-wrap font-mono text-sm text-slate-200">{streamText || 'Waiting for tokens.'}</pre>
          <p className="text-sm">Accrued Cost Ticker <span className="font-medium text-emerald">{accrued} tUSD8</span></p>
          {streamSettlement ? (
            <p className="text-sm text-slate-300">
              Settled {formatTusd8(streamSettlement.actual)} tUSD8. Change refund {formatTusd8(streamSettlement.refund)} tUSD8.
              {streamSettlement.explorer ? (
                <>
                  {' '}
                  <a className="text-cyan underline-offset-2 hover:underline" href={streamSettlement.explorer} target="_blank" rel="noreferrer">Settlement transaction</a>
                </>
              ) : null}
            </p>
          ) : null}
        </div>
      ) : null}
      {rfq ? (
        <label className="block text-sm">
          Strategy
          <select value={strategy} onChange={(event) => setStrategy(event.target.value as typeof strategy)} className="mt-1 w-full rounded-lg border border-line bg-black/30 px-3 py-2 text-sm">
            <option value="lowest_price">Lowest Price</option>
            <option value="highest_sla">Highest SLA</option>
            <option value="balanced">Balanced</option>
          </select>
        </label>
      ) : null}
      {bids.length ? (
        <div className="overflow-x-auto">
          <p className="mb-2 text-xs uppercase tracking-[0.16em] text-slate-500">Live Provider Bid Table</p>
          <table className="w-full text-left text-sm">
            <thead className="text-xs text-slate-500">
              <tr>
                <th className="py-1 pr-3">Passport</th>
                <th className="py-1 pr-3">Quote</th>
                <th className="py-1 pr-3">reliabilityBps</th>
                <th className="py-1">Route</th>
              </tr>
            </thead>
            <tbody>
              {bids.map((bid) => (
                <tr key={bid.url} className="border-t border-line">
                  <td className="py-2 pr-3">{bid.passportId ? bid.passportId : 'unregistered'}</td>
                  <td className="py-2 pr-3">{bid.amount ? `${bid.amount} tUSD8` : bid.error || 'no quote'}</td>
                  <td className="py-2 pr-3">{bid.reputationKnown ? bid.reliabilityBps : 'unread'}</td>
                  <td className="py-2">{bid.winner ? <span className="rounded-full bg-emerald/20 px-2 py-1 text-xs text-emerald">WINNER SELECTED</span> : bid.url}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : null}
      <div className="rounded-lg border border-line bg-black/30 px-3 py-2 text-sm" aria-label="Pre-Flight Estimate">
        <p className="text-xs uppercase tracking-[0.16em] text-slate-500">Pre-Flight Estimate</p>
        {estimate ? (
          <div className="mt-1 space-y-1">
            <p>Quoted max <span className="font-medium">{tusd(estimate.quotedMaxTusd8)} tUSD8</span></p>
            <p>Estimated gas <span className="font-medium">{estimate.estimatedGasTqday} tQDAY</span></p>
            <p>Hourly headroom <span className="font-medium">{tusd(estimate.remainingHourlyHeadroomTusd8)} tUSD8</span></p>
            <p className={estimate.willPassCaps ? 'text-emerald' : 'text-panic'}>{estimate.willPassCaps ? 'Within caps' : 'Would exceed caps'}</p>
            {scheme === 'batch-settlement' ? <p>Batch gas savings {estimate.estimatedBatchGasSavingsPct}% versus {4} separate locks</p> : null}
          </div>
        ) : (
          <p className="mt-1 text-slate-300">{estimateNote}</p>
        )}
      </div>
      <button type="button" onClick={run} className="rounded-lg bg-emerald px-3 py-2 text-sm font-medium text-canvas">Execute live request</button>
      <p className="text-sm text-slate-300">{notice}</p>
      <div>
        <div className="flex flex-wrap gap-2 text-xs">
          {(['PAYMENT-REQUIRED', 'PAYMENT-SIGNATURE', 'PAYMENT-RESPONSE'] as const).map((name) => (
            <button key={name} type="button" onClick={() => setWire(name)} className={`rounded-full border px-2 py-1 ${wire === name ? 'border-cyan text-cyan' : 'border-line text-slate-400'}`}>{name}</button>
          ))}
        </div>
        <pre className="mt-2 max-h-40 overflow-auto rounded-lg bg-black/40 p-3 font-mono text-xs text-slate-300">{encoded ? decodeWire(encoded) : 'No wire header yet.'}</pre>
      </div>
      {job?.result ? <p className="text-sm">{job.result}</p> : null}
      {job?.error ? <p className="text-sm text-panic">{job.error}</p> : null}
      <div className="space-y-1 text-sm">
        {job?.lock_tx_hash ? <a className="block text-cyan underline-offset-2 hover:underline" href={explorerTx(job.lock_tx_hash)} target="_blank" rel="noreferrer">Lock transaction</a> : null}
        {job?.claim_tx_hash ? <a className="block text-cyan underline-offset-2 hover:underline" href={explorerTx(job.claim_tx_hash)} target="_blank" rel="noreferrer">Settlement transaction</a> : null}
        {job?.refund_tx_hash ? <a className="block text-cyan underline-offset-2 hover:underline" href={explorerTx(job.refund_tx_hash)} target="_blank" rel="noreferrer">Refund transaction</a> : null}
        {rfqLinks.lock ? <a className="block text-cyan underline-offset-2 hover:underline" href={rfqLinks.lock} target="_blank" rel="noreferrer">RFQ lock transaction</a> : null}
        {rfqLinks.claim ? <a className="block text-cyan underline-offset-2 hover:underline" href={rfqLinks.claim} target="_blank" rel="noreferrer">RFQ settlement transaction</a> : null}
      </div>
      </>) : null}
    </section>
  );
}

type PreflightEstimate = {
  quotedMaxTusd8: string;
  estimatedGasTqday: string;
  remainingHourlyHeadroomTusd8: string;
  willPassCaps: boolean;
  estimatedBatchGasSavingsPct: number;
};

type RfqBid = {
  url: string;
  amount?: string;
  reliabilityBps?: number;
  reputationKnown?: boolean;
  passportId?: number;
  winner?: boolean;
  error?: string;
};

async function readTokenStream(
  prompt: string,
  setStreamText: (value: string) => void,
  setAccrued: (value: string) => void,
  setStreamSettlement: (value: { actual?: string; refund?: string; explorer?: string } | null) => void,
  setNotice: (value: string) => void,
) {
  const response = await fetch(`${WORKER_URL}/api/v1/compute/stream`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', Accept: 'text/event-stream' },
    body: JSON.stringify({ prompt, service: 'ai_synthesis', scheme: 'upto' }),
  });
  if (response.status === 402) {
    setNotice('Worker returned HTTP 402 with an upto ceiling. Retry with PAYMENT-SIGNATURE after the escrow lock.');
    return;
  }
  if (!response.ok || !response.body) {
    setNotice(`Stream was not accepted (${response.status})`);
    return;
  }
  const reader = response.body.getReader();
  const decoder = new TextDecoder();
  let buffer = '';
  let text = '';
  while (true) {
    const step = await reader.read();
    if (step.done) break;
    buffer += decoder.decode(step.value, { stream: true });
    const frames = buffer.split('\n\n');
    buffer = frames.pop() || '';
    for (const frame of frames) {
      const event = /event:\s*(\S+)/.exec(frame)?.[1] || 'message';
      const data = frame
        .split('\n')
        .filter((line) => line.startsWith('data:'))
        .map((line) => line.slice(5).trim())
        .join('\n');
      if (!data) continue;
      const body = JSON.parse(data) as { chunk?: string; accruedTusd8?: string; actualAmount?: string; refundedChange?: string; explorerUrl?: string; error?: string };
      if (event === 'token') {
        text += body.chunk || '';
        setStreamText(text);
        if (body.accruedTusd8) setAccrued(body.accruedTusd8);
      } else if (event === 'settled') {
        setStreamSettlement({ actual: body.actualAmount, refund: body.refundedChange, explorer: body.explorerUrl });
        setNotice('Stream settled at the metered amount.');
      } else if (event === 'error') {
        setNotice(body.error || 'The stream did not settle.');
      }
    }
  }
}

function formatTusd8(units?: string) {
  if (!units || !/^\d+$/.test(units)) return '0.00';
  const whole = units.padStart(7, '0');
  const head = whole.slice(0, -6).replace(/^0+(?=\d)/, '');
  const fraction = whole.slice(-6, -4);
  return `${head || '0'}.${fraction}`;
}

function decodeWire(value: string) {
  try {
    const parsed = JSON.parse(atob(value));
    return JSON.stringify(parsed, null, 2);
  } catch {
    return value;
  }
}
