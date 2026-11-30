'use client';

import { FormEvent, useEffect, useState } from 'react';
import { API_URL } from '@/lib/contracts';

const STEPS = ['Denylist Check', 'Org Pause', 'Rate Limit', 'Service Rule', 'Reliability Floor', 'Auto-Evaluator Trigger'];

type TraceStep = { name: string; status: string; detail?: string };

type Decision = {
  allowed: boolean;
  matchedRule: string;
  reason: string;
  effectiveEvaluator: boolean;
  steps: TraceStep[];
};

type DeadLetter = { id: string; targetUrl: string; error: string; attempts: number; lastStatus: number };

const offlineDecision = (): Decision => ({
  allowed: false,
  matchedRule: 'orchestrator',
  reason: 'Orchestrator unavailable. This is not an allow.',
  effectiveEvaluator: false,
  steps: STEPS.map((name) => ({ name, status: 'UNAVAILABLE', detail: 'Orchestrator offline' })),
});

export function OperatorHeader() {
  const [count, setCount] = useState<number | null>(null);
  const [pending, setPending] = useState<number | null>(null);
  const [entries, setEntries] = useState<DeadLetter[]>([]);
  const [token, setToken] = useState('');
  const [notice, setNotice] = useState('');

  useEffect(() => {
    let stop = false;
    async function load() {
      try {
        const response = await fetch(`${API_URL}/api/webhooks/dlq`);
        if (!response.ok) throw new Error(`HTTP ${response.status}`);
        const body = (await response.json()) as { entries?: DeadLetter[] };
        if (stop) return;
        const list = Array.isArray(body.entries) ? body.entries : [];
        setEntries(list);
        setCount(list.length);
      } catch {
        if (!stop) {
          setCount(null);
          setEntries([]);
        }
      }
    }
    void load();
    const timer = setInterval(() => void load(), 8000);
    return () => {
      stop = true;
      clearInterval(timer);
    };
  }, []);

  useEffect(() => {
    let stop = false;
    async function loadPending() {
      try {
        const response = await fetch(`${API_URL}/api/approvals?status=PENDING`);
        if (!response.ok) throw new Error(`HTTP ${response.status}`);
        const body = (await response.json()) as { approvals?: unknown[] };
        if (!stop) setPending(Array.isArray(body.approvals) ? body.approvals.length : 0);
      } catch {
        if (!stop) setPending(null);
      }
    }
    void loadPending();
    const source = new EventSource(`${API_URL}/api/events`);
    source.onmessage = (message) => {
      try {
        const body = JSON.parse(message.data) as { event?: string };
        if (body.event === 'APPROVAL_REQUIRED' || body.event === 'APPROVAL_GRANTED' || body.event === 'APPROVAL_REJECTED') {
          void loadPending();
        }
      } catch {
        // A heartbeat or a non-JSON frame is not an approval.
      }
    };
    return () => {
      stop = true;
      source.close();
    };
  }, []);

  async function replay(id: string) {
    setNotice('');
    try {
      const response = await fetch(`${API_URL}/api/webhooks/dlq/${encodeURIComponent(id)}/replay`, {
        method: 'POST',
        headers: { Authorization: `Bearer ${token.trim()}` },
      });
      const body = (await response.json().catch(() => ({}))) as { error?: string };
      if (!response.ok) {
        setNotice(body.error || `Replay failed with HTTP ${response.status}`);
        return;
      }
      setNotice(`Replayed ${id}`);
      setEntries((current) => current.filter((entry) => entry.id !== id));
      setCount((current) => (current === null ? null : Math.max(0, current - 1)));
    } catch {
      setNotice('Orchestrator unavailable. Replay was not sent.');
    }
  }

  const badge = count === null ? 'DLQ unavailable' : `DLQ ${count}`;

  return (
    <header className="panel rounded-2xl p-5" aria-label="Operator Panel">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <p className="text-xs uppercase tracking-[0.16em] text-slate-500">Operator Panel</p>
          <h2 className="text-lg font-medium">Controls</h2>
        </div>
        <div className="flex gap-2">
          <p data-testid="approval-badge" className="rounded-full border border-line px-3 py-1 font-mono text-xs text-cyan">
            {pending === null ? 'Approvals unavailable' : `Approvals ${pending}`}
          </p>
          <p data-testid="dlq-badge" className="rounded-full border border-line px-3 py-1 font-mono text-xs text-amber">
            {badge}
          </p>
        </div>
      </div>
      <label className="mt-3 block text-sm">
        Admin token for replay
        <input
          value={token}
          onChange={(event) => setToken(event.target.value)}
          type="password"
          autoComplete="off"
          placeholder="Paste ADMIN_API_TOKEN to enable replay"
          className="mt-1 w-full rounded-lg border border-line bg-black/30 px-3 py-2 text-sm"
        />
      </label>
      {token.trim() && count !== null ? (
        <ul className="mt-3 space-y-2">
          {entries.length === 0 ? <li className="text-sm text-slate-400">No failed deliveries to replay.</li> : null}
          {entries.slice(0, 5).map((entry) => (
            <li key={entry.id} className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-line px-3 py-2 text-xs">
              <span className="truncate">{entry.targetUrl} · HTTP {entry.lastStatus} · {entry.attempts} attempts</span>
              <button type="button" onClick={() => void replay(entry.id)} className="rounded-lg border border-line px-2 py-1">
                Replay
              </button>
            </li>
          ))}
        </ul>
      ) : null}
      {notice ? <p className="mt-2 text-sm text-slate-300">{notice}</p> : null}
    </header>
  );
}

export function PolicySimulator() {
  const [service, setService] = useState('web_brief');
  const [amount, setAmount] = useState('0.15');
  const [scheme, setScheme] = useState('exact');
  const [worker, setWorker] = useState('');
  const [reliability, setReliability] = useState('9000');
  const [decision, setDecision] = useState<Decision | null>(null);
  const [pending, setPending] = useState(false);

  async function evaluate(event: FormEvent) {
    event.preventDefault();
    setPending(true);
    try {
      const response = await fetch(`${API_URL}/api/policy/evaluate`, {
        method: 'POST',
        headers: { 'content-type': 'application/json' },
        body: JSON.stringify({
          service,
          amountTusd8: amount.trim(),
          scheme,
          worker: worker.trim(),
          reliabilityBps: Number(reliability),
        }),
      });
      if (!response.ok) {
        setDecision({
          ...offlineDecision(),
          reason: `Policy evaluate returned HTTP ${response.status}. This is not an allow.`,
        });
        return;
      }
      const body = (await response.json()) as Partial<Decision>;
      if (!Array.isArray(body.steps) || typeof body.allowed !== 'boolean') {
        setDecision(offlineDecision());
        return;
      }
      setDecision({
        allowed: body.allowed,
        matchedRule: body.matchedRule || 'policy',
        reason: body.reason || '',
        effectiveEvaluator: Boolean(body.effectiveEvaluator),
        steps: body.steps,
      });
    } catch {
      setDecision(offlineDecision());
    } finally {
      setPending(false);
    }
  }

  return (
    <form onSubmit={(event) => void evaluate(event)} data-testid="policy-simulator" className="panel space-y-3 rounded-2xl p-5">
      <div>
        <p className="text-xs uppercase tracking-[0.16em] text-slate-500">Policy simulator</p>
        <h2 className="text-lg font-medium">Dry-run a quote</h2>
      </div>
      <label className="block text-sm">
        Service
        <select value={service} onChange={(event) => setService(event.target.value)} className="mt-1 w-full rounded-lg border border-line bg-black/30 px-3 py-2 text-sm">
          <option value="web_brief">web_brief</option>
          <option value="ai_synthesis">ai_synthesis</option>
          <option value="chain_audit">chain_audit</option>
          <option value="deep_due_diligence">deep_due_diligence</option>
        </select>
      </label>
      <label className="block text-sm">
        Quoted tUSD8
        <input value={amount} onChange={(event) => setAmount(event.target.value)} className="mt-1 w-full rounded-lg border border-line bg-black/30 px-3 py-2 text-sm" />
      </label>
      <label className="block text-sm">
        Scheme
        <select value={scheme} onChange={(event) => setScheme(event.target.value)} className="mt-1 w-full rounded-lg border border-line bg-black/30 px-3 py-2 text-sm">
          <option value="exact">exact</option>
          <option value="upto">upto</option>
          <option value="batch-settlement">batch-settlement</option>
          <option value="auth-capture">auth-capture</option>
        </select>
      </label>
      <label className="block text-sm">
        Worker address or passport ID
        <input value={worker} onChange={(event) => setWorker(event.target.value)} placeholder="optional" className="mt-1 w-full rounded-lg border border-line bg-black/30 px-3 py-2 text-sm" />
      </label>
      <label className="block text-sm">
        Reliability bps
        <input value={reliability} onChange={(event) => setReliability(event.target.value)} className="mt-1 w-full rounded-lg border border-line bg-black/30 px-3 py-2 text-sm" />
      </label>
      <button className="rounded-lg bg-emerald px-4 py-2 text-sm font-medium text-canvas" disabled={pending}>
        {pending ? 'Evaluating' : 'Evaluate policy'}
      </button>
      <div data-testid="policy-trace" className="space-y-2">
        {decision ? (
          <>
            <p className={decision.allowed ? 'text-sm text-emerald' : 'text-sm text-panic'}>
              {decision.allowed ? 'ALLOW' : 'DENY'} · {decision.matchedRule}
            </p>
            <p className="text-sm text-slate-300">{decision.reason}</p>
            <ol className="space-y-1">
              {decision.steps.map((step) => (
                <li key={step.name} className="flex items-center justify-between gap-3 rounded-lg border border-line px-3 py-2 text-sm">
                  <span>{step.name}</span>
                  <span className="font-mono text-xs">{step.status}</span>
                </li>
              ))}
            </ol>
          </>
        ) : (
          <p className="text-sm text-slate-400">Run a dry-run. A missing orchestrator stays DENY and never shows a fake ALLOW.</p>
        )}
      </div>
    </form>
  );
}

type LedgerReport = {
  status?: string;
  storage?: string;
  lastBlock?: number;
  matchedCount?: number;
  backfilledCount?: number;
  driftCount?: number;
  error?: string;
};

export function LedgerIntegrity() {
  const [report, setReport] = useState<LedgerReport | null>(null);
  const [storage, setStorage] = useState('Unavailable');
  const [notice, setNotice] = useState('');
  const [token, setToken] = useState('');
  const [pending, setPending] = useState(false);
  const [snapshot, setSnapshot] = useState('Last encrypted snapshot unavailable');

  useEffect(() => {
    let stop = false;
    async function load() {
      try {
        const [ledger, telemetry, fleet] = await Promise.all([
          fetch(`${API_URL}/api/reconcile/report`),
          fetch(`${API_URL}/api/telemetry`),
          fetch(`${API_URL}/api/fleet`),
        ]);
        if (!ledger.ok) throw new Error(`HTTP ${ledger.status}`);
        const body = (await ledger.json()) as LedgerReport;
        const stats = telemetry.ok ? ((await telemetry.json()) as { storage?: string }) : {};
        if (stop) return;
        setReport(body);
        setStorage(stats.storage || body.storage || 'In-Memory');
        if (fleet.ok) {
          const fleetBody = (await fleet.json()) as { lastSnapshot?: string };
          if (fleetBody.lastSnapshot) setSnapshot(`Last encrypted snapshot ${fleetBody.lastSnapshot}`);
        }
      } catch {
        if (!stop) {
          setReport(null);
          setStorage('Unavailable');
        }
      }
    }
    void load();
    return () => {
      stop = true;
    };
  }, []);

  async function run() {
    setPending(true);
    setNotice('');
    try {
      const headers: Record<string, string> = {};
      if (token.trim()) headers.Authorization = `Bearer ${token.trim()}`;
      const response = await fetch(`${API_URL}/api/reconcile/run`, { method: 'POST', headers });
      const body = (await response.json().catch(() => ({}))) as LedgerReport;
      if (!response.ok) {
        setNotice(body.error || 'Reconciliation did not run.');
        return;
      }
      setReport(body);
      setStorage(body.storage || storage);
      setNotice(`Matched ${body.matchedCount ?? 0}. Backfilled ${body.backfilledCount ?? 0}.`);
    } catch {
      setNotice('Orchestrator unavailable. No chain comparison was invented.');
    } finally {
      setPending(false);
    }
  }

  const balanced = report?.status === 'BALANCED' && (report.driftCount ?? 0) === 0;
  const drifted = report?.status === 'DRIFT_DETECTED';
  const label = report
    ? drifted
      ? `DRIFT DETECTED (${report.driftCount ?? 0})`
      : balanced
        ? '100% BALANCED (0 DRIFT)'
        : report.status || 'Not reconciled'
    : 'Ledger unavailable';

  return (
    <section className="panel rounded-2xl p-5" aria-label="Ledger Integrity">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <p className="text-xs uppercase tracking-[0.16em] text-slate-500">Ledger Integrity</p>
          <h2 className="text-lg font-medium">Persistence</h2>
        </div>
        <p className="rounded-full border border-line px-3 py-1 font-mono text-xs">{storage}</p>
      </div>
      <p className={drifted ? 'mt-3 text-sm text-panic' : 'mt-3 text-sm text-emerald'}>{label}</p>
      <p className="mt-1 text-xs text-slate-400">Last reconciled block {report?.lastBlock ?? '—'}</p>
      <p className="mt-1 font-mono text-xs text-slate-400">{snapshot}</p>
      <label className="mt-3 block text-sm">
        Admin token
        <input value={token} onChange={(event) => setToken(event.target.value)} type="password" autoComplete="off" className="mt-1 w-full rounded-lg border border-line bg-black/30 px-3 py-2 text-sm" />
      </label>
      <button type="button" onClick={() => void run()} disabled={pending} className="mt-3 rounded-lg border border-line px-3 py-2 text-sm">
        {pending ? 'Reconciling' : 'Reconcile Against Aevum Chain'}
      </button>
      {notice ? <p className="mt-2 text-sm text-slate-300">{notice}</p> : null}
    </section>
  );
}
