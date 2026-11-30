'use client';

import { FormEvent, useEffect, useState } from 'react';
import { API_URL } from '@/lib/contracts';

type Schedule = {
  scheduleId: string;
  name: string;
  cronExpr: string;
  targetType: string;
  status: string;
  nextRunAt?: string;
  spentPeriodTusd8?: string;
  maxPeriodBudgetTusd8?: string;
  costCenter?: string;
};

const SAMPLE: Schedule[] = [
  {
    scheduleId: 'sched_hourly_audit',
    name: 'Hourly chain audit',
    cronExpr: '0 * * * *',
    targetType: 'job',
    status: 'ACTIVE',
    spentPeriodTusd8: '0.000000',
    maxPeriodBudgetTusd8: '2.000000',
    costCenter: 'security',
  },
];

const PRESETS = [
  { label: 'Every 15m', cron: '*/15 * * * *' },
  { label: 'Hourly', cron: '0 * * * *' },
  { label: 'Daily', cron: '0 0 * * *' },
];

export function SchedulesPanel() {
  const [rows, setRows] = useState<Schedule[]>(SAMPLE);
  const [notice, setNotice] = useState('Sandbox sample until the orchestrator answers.');
  const [token, setToken] = useState('');
  const [name, setName] = useState('Hourly chain audit');
  const [cron, setCron] = useState('0 * * * *');
  const [target, setTarget] = useState<'job' | 'workflow_dag'>('job');
  const [budget, setBudget] = useState('2.00');
  const [center, setCenter] = useState('security');

  async function load() {
    try {
      const response = await fetch(`${API_URL}/api/schedules`, { headers: auth(token) });
      if (!response.ok) throw new Error('unavailable');
      const body = (await response.json()) as { schedules?: Schedule[] };
      setRows(Array.isArray(body.schedules) ? body.schedules : []);
      setNotice('');
    } catch {
      setRows(SAMPLE);
      setNotice('Sandbox sample until the orchestrator answers.');
    }
  }

  useEffect(() => {
    void load();
  }, []);

  async function act(id: string, action: 'pause' | 'resume' | 'trigger') {
    try {
      const response = await fetch(`${API_URL}/api/schedules/${id}/${action}`, { method: 'POST', headers: auth(token) });
      const body = (await response.json()) as { error?: string; schedules?: Schedule[] };
      if (!response.ok) {
        setNotice(body.error || 'Schedule action was not sent.');
        return;
      }
      setRows(body.schedules || []);
      setNotice('');
    } catch {
      setNotice('Orchestrator unavailable. The schedule was not changed.');
    }
  }

  async function create(event: FormEvent) {
    event.preventDefault();
    try {
      const response = await fetch(`${API_URL}/api/schedules`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', ...auth(token) },
        body: JSON.stringify({
          name,
          cronExpr: cron,
          targetType: target,
          payloadJson: target === 'job' ? '{"service":"chain_audit","scheme":"exact","prompt":"Scheduled audit"}' : '{"nodes":[]}',
          maxRunBudgetTusd8: '0.50',
          maxPeriodBudgetTusd8: budget,
          costCenter: center,
        }),
      });
      const body = (await response.json()) as { error?: string };
      if (!response.ok) {
        setNotice(body.error || 'Schedule was not created.');
        return;
      }
      setNotice('');
      await load();
    } catch {
      setNotice('Orchestrator unavailable. No schedule was created.');
    }
  }

  return (
    <section className="panel rounded-2xl p-5" aria-label="Autonomous Schedules">
      <p className="text-xs uppercase tracking-[0.16em] text-slate-500">Autonomous Schedules</p>
      <h2 className="text-lg font-medium">Recurring jobs</h2>
      <ul className="mt-3 space-y-2 text-sm">
        {rows.map((row) => {
          const spent = Number(row.spentPeriodTusd8 || 0);
          const cap = Number(row.maxPeriodBudgetTusd8 || 1);
          const width = Math.min(100, Math.max(0, (spent / cap) * 100));
          return (
            <li key={row.scheduleId} className="rounded-lg border border-line px-3 py-2">
              <div className="flex items-center justify-between gap-3">
                <span>{row.name}</span>
                <span className="font-mono text-xs text-cyan">{row.status}</span>
              </div>
              <p className="mt-1 text-xs text-slate-400">{row.cronExpr} · {row.targetType} · {row.costCenter} · next {row.nextRunAt || '—'}</p>
              <p className="text-xs text-slate-400">{row.spentPeriodTusd8 || '0.000000'} / {row.maxPeriodBudgetTusd8} tUSD8</p>
              <div className="mt-2 h-1.5 overflow-hidden rounded-full bg-black/40">
                <div className="h-full bg-emerald" style={{ width: `${width}%` }} />
              </div>
              <div className="mt-2 flex gap-2">
                <button type="button" onClick={() => act(row.scheduleId, row.status === 'PAUSED' ? 'resume' : 'pause')} className="rounded-lg border border-line px-2 py-1 text-xs">{row.status === 'PAUSED' ? 'Resume' : 'Pause'}</button>
                <button type="button" onClick={() => act(row.scheduleId, 'trigger')} className="rounded-lg border border-line px-2 py-1 text-xs">Run Now</button>
              </div>
            </li>
          );
        })}
      </ul>
      <form onSubmit={create} className="mt-4 space-y-2">
        <p className="text-sm font-medium">New Recurring Schedule</p>
        <div className="flex flex-wrap gap-2">
          {PRESETS.map((preset) => (
            <button key={preset.cron} type="button" onClick={() => setCron(preset.cron)} className="rounded-full border border-line px-2 py-1 text-xs">{preset.label}</button>
          ))}
        </div>
        <input value={name} onChange={(event) => setName(event.target.value)} className="w-full rounded-lg border border-line bg-black/30 px-3 py-2 text-sm" aria-label="Schedule name" />
        <select value={target} onChange={(event) => setTarget(event.target.value as 'job' | 'workflow_dag')} className="w-full rounded-lg border border-line bg-black/30 px-3 py-2 text-sm" aria-label="Target">
          <option value="job">job</option>
          <option value="workflow_dag">workflow_dag</option>
        </select>
        <input value={budget} onChange={(event) => setBudget(event.target.value)} className="w-full rounded-lg border border-line bg-black/30 px-3 py-2 text-sm" aria-label="maxPeriodBudgetTusd8" />
        <input value={center} onChange={(event) => setCenter(event.target.value)} className="w-full rounded-lg border border-line bg-black/30 px-3 py-2 text-sm" aria-label="costCenter" />
        <input value={token} onChange={(event) => setToken(event.target.value)} placeholder="Admin token or leave blank" className="w-full rounded-lg border border-line bg-black/30 px-3 py-2 text-sm" aria-label="Admin token for schedules" />
        <button className="rounded-lg bg-emerald px-3 py-2 text-sm font-medium text-canvas">Create schedule</button>
      </form>
      {notice ? <p className="mt-2 text-xs text-slate-400">{notice}</p> : null}
    </section>
  );
}

function auth(token: string): Record<string, string> {
  return token ? { Authorization: `Bearer ${token}` } : {};
}
