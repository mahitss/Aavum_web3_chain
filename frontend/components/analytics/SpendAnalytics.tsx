'use client';

import { useEffect, useState } from 'react';
import { API_URL } from '@/lib/contracts';
import { tusd } from '@/lib/format';

const SERVICES = ['web_brief', 'ai_synthesis', 'chain_audit', 'deep_due_diligence'] as const;

type Job = {
  status?: string;
  service?: string;
  task_type?: string;
  scheme?: string;
  amount?: string | number;
  actual_amount?: string;
  refunded_change?: string;
  voucher_calls?: number;
  event?: string;
  created_at?: string;
  settled_at?: string;
};

type GuardStats = {
  blockedLoops?: number;
  blockedPriceSpikes?: number;
  estimatedGasSavedTqday?: string;
};

type LedgerEvent = {
  event?: string;
  timestamp?: number;
  amount?: string;
};

export function SpendAnalytics() {
  const [jobs, setJobs] = useState<Job[]>([]);
  const [events, setEvents] = useState<LedgerEvent[]>([]);
  const [guard, setGuard] = useState<GuardStats>({});
  const [offline, setOffline] = useState(false);

  useEffect(() => {
    let cancelled = false;
    async function load() {
      try {
        const [jobResponse, ledgerResponse, guardResponse] = await Promise.all([
          fetch(`${API_URL}/api/jobs?limit=500`),
          fetch(`${API_URL}/api/ledger/onchain`),
          fetch(`${API_URL}/api/guardrails/stats`),
        ]);
        if (cancelled) return;
        if (!jobResponse.ok || !ledgerResponse.ok || !guardResponse.ok) {
          setOffline(true);
          return;
        }
        const jobBody = (await jobResponse.json()) as Job[];
        const ledgerBody = (await ledgerResponse.json()) as { events?: LedgerEvent[] };
        const guardBody = (await guardResponse.json()) as GuardStats;
        setJobs(Array.isArray(jobBody) ? jobBody : []);
        setEvents(ledgerBody.events ?? []);
        setGuard(guardBody);
        setOffline(false);
      } catch {
        if (!cancelled) setOffline(true);
      }
    }
    void load();
    return () => {
      cancelled = true;
    };
  }, []);

  const settled = jobs.filter((job) => job.status === 'SETTLED');
  const byService = Object.fromEntries(SERVICES.map((name) => [name, 0n])) as Record<(typeof SERVICES)[number], bigint>;
  for (const job of settled) {
    const name = (job.service || job.task_type || '') as (typeof SERVICES)[number];
    if (name in byService) byService[name] += units(job.actual_amount || job.amount);
  }
  const refunded = jobs.reduce((sum, job) => sum + units(job.refunded_change), 0n);
  const voucherCalls = jobs.reduce((sum, job) => sum + (job.voucher_calls || 0), 0);
  const voucherTxs = jobs.filter((job) => (job.voucher_calls || 0) > 0 || job.event === 'VOUCHER_BATCH_SETTLED').length;
  const samples = settled
    .map((job) => durationMs(job.created_at, job.settled_at))
    .filter((value): value is number => value !== null)
    .sort((left, right) => left - right);
  const blocked = (guard.blockedLoops || 0) + (guard.blockedPriceSpikes || 0);
  const ledgerSettled = events.filter((event) => event.event === 'TaskCompleted' || event.event === 'TaskCompletedMetered').length;

  return (
    <section className="panel space-y-3 rounded-2xl p-5" aria-label="Spend and Efficiency Analytics">
      <div>
        <p className="text-xs uppercase tracking-[0.16em] text-slate-500">Spend & Efficiency Analytics</p>
        <h2 className="text-lg font-medium">Unit economics</h2>
      </div>
      {offline ? <p className="text-sm text-slate-400">Orchestrator offline. Figures stay at zero until the ledger answers.</p> : null}
      <div>
        <h3 className="text-sm font-medium">Spend by Service</h3>
        <ul className="mt-2 space-y-1 text-sm">
          {SERVICES.map((name) => (
            <li key={name} className="flex justify-between gap-3">
              <span>{name}</span>
              <span className="font-mono">{tusd(byService[name])} tUSD8</span>
            </li>
          ))}
        </ul>
        <p className="mt-2 text-xs text-slate-500">Indexed settlements on the ledger: {ledgerSettled}</p>
      </div>
      <div className="space-y-1 text-sm">
        <h3 className="font-medium">Scheme Efficiency Summary</h3>
        <p>upto unused change refunded {tusd(refunded)} tUSD8</p>
        <p>batch-settlement compressed {voucherCalls} off-chain vouchers into {voucherTxs} on-chain transactions</p>
        <p>pre-flight anomalies blocked {blocked}{guard.estimatedGasSavedTqday ? ` · about ${guard.estimatedGasSavedTqday} tQDAY gas not spent` : ''}</p>
      </div>
      <div className="text-sm">
        <h3 className="font-medium">Latency Percentiles</h3>
        {samples.length ? (
          <p>p50 {percentile(samples, 0.5)} ms · p95 {percentile(samples, 0.95)} ms</p>
        ) : (
          <p className="text-slate-400">not enough samples</p>
        )}
      </div>
    </section>
  );
}

function units(value: string | number | undefined) {
  if (value === undefined || value === '') return 0n;
  try {
    return BigInt(value);
  } catch {
    return 0n;
  }
}

function durationMs(start?: string, end?: string) {
  if (!start || !end) return null;
  const left = Date.parse(start);
  const right = Date.parse(end);
  if (Number.isNaN(left) || Number.isNaN(right) || right < left) return null;
  return right - left;
}

function percentile(sorted: number[], ratio: number) {
  const index = Math.min(sorted.length - 1, Math.max(0, Math.ceil(sorted.length * ratio) - 1));
  return Math.round(sorted[index] ?? 0);
}
