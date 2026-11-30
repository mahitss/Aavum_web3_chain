'use client';

import { useEffect, useState } from 'react';
import { API_URL } from '@/lib/contracts';
import { tusd } from '@/lib/format';

type Approval = {
  approvalId: string;
  service: string;
  scheme: string;
  quotedMaxTusd8: string;
  workerReliabilityBps: number;
  matchedRule: string;
  status: string;
  expiresAt: string;
};

export function ApprovalInbox() {
  const [rows, setRows] = useState<Approval[] | null>(null);
  const [notice, setNotice] = useState('Held requests stay off-chain until you approve.');
  const [now, setNow] = useState(() => Date.now());

  async function load() {
    try {
      const response = await fetch(`${API_URL}/api/approvals?status=PENDING`);
      if (!response.ok) throw new Error(`HTTP ${response.status}`);
      const body = (await response.json()) as { approvals?: Approval[] };
      setRows(Array.isArray(body.approvals) ? body.approvals : []);
    } catch {
      setRows(null);
    }
  }

  useEffect(() => {
    void load();
    const timer = setInterval(() => setNow(Date.now()), 1000);
    const source = new EventSource(`${API_URL}/api/events`);
    source.onmessage = (message) => {
      try {
        const body = JSON.parse(message.data) as { event?: string };
        if (body.event === 'APPROVAL_REQUIRED' || body.event === 'APPROVAL_GRANTED' || body.event === 'APPROVAL_REJECTED') {
          void load();
        }
      } catch {
        // Ignore heartbeat frames.
      }
    };
    return () => {
      clearInterval(timer);
      source.close();
    };
  }, []);

  async function decide(id: string, action: 'approve' | 'reject') {
    setNotice('');
    try {
      const response = await fetch(`${API_URL}/api/approvals/${encodeURIComponent(id)}/${action}`, {
        method: 'POST',
        headers: { 'content-type': 'application/json' },
        body: action === 'reject' ? JSON.stringify({ reason: 'operator rejected' }) : '{}',
      });
      const body = (await response.json().catch(() => ({}))) as { error?: string; taskId?: string };
      if (!response.ok) {
        setNotice(body.error || `The ${action} was not accepted. No escrow was locked.`);
        return;
      }
      setNotice(action === 'approve' ? `Approved ${id}. Queued job ${body.taskId || ''}. Escrow locks only if that job reaches the worker.` : `Rejected ${id}. No escrow was locked.`);
      await load();
    } catch {
      setNotice('Orchestrator unavailable. No escrow was locked.');
    }
  }

  return (
    <section className="panel rounded-2xl p-5" aria-label="Approval Inbox">
      <p className="text-xs uppercase tracking-[0.16em] text-slate-500">Human in the loop</p>
      <h2 className="text-lg font-medium">Approval inbox</h2>
      <p className="mt-2 text-sm text-slate-400">{notice}</p>
      {rows === null ? <p className="mt-3 text-sm text-slate-400">Approval queue unavailable. Nothing here is approved.</p> : null}
      {rows && rows.length === 0 ? <p className="mt-3 text-sm text-slate-400">No pending approvals.</p> : null}
      <ul className="mt-3 space-y-3">
        {(rows || []).map((row) => {
          const left = Math.max(0, Math.ceil((Date.parse(row.expiresAt) - now) / 1000));
          return (
            <li key={row.approvalId} className="rounded-xl border border-line p-3 text-sm">
              <p className="font-mono text-xs text-slate-400">{row.approvalId}</p>
              <p className="mt-1">{row.service} · {row.scheme} · {tusd(row.quotedMaxTusd8)} tUSD8</p>
              <p className="text-slate-400">Reliability {row.workerReliabilityBps} bps · {row.matchedRule}</p>
              <p className="text-slate-400">Expires in {left}s</p>
              <div className="mt-2 flex gap-2">
                <button type="button" onClick={() => void decide(row.approvalId, 'approve')} className="rounded-lg bg-emerald px-3 py-2 text-sm font-medium text-canvas">Approve &amp; Lock Escrow</button>
                <button type="button" onClick={() => void decide(row.approvalId, 'reject')} className="rounded-lg border border-panic/50 px-3 py-2 text-sm">Reject</button>
              </div>
            </li>
          );
        })}
      </ul>
    </section>
  );
}
