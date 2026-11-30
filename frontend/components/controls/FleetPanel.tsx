'use client';

import { useEffect, useState } from 'react';
import { API_URL } from '@/lib/contracts';

type FleetTenant = {
  tenantId: string;
  name: string;
  hourlySubLimitTusd8: string;
  spentInWindowTusd8: string;
  allowedServices: string[];
  status: string;
};

const sandboxFleet: FleetTenant[] = [
  { tenantId: 'research-agent', name: 'research-agent', hourlySubLimitTusd8: '5.000000', spentInWindowTusd8: '0.000000', allowedServices: ['web_brief', 'ai_synthesis'], status: 'ACTIVE' },
  { tenantId: 'audit-agent', name: 'audit-agent', hourlySubLimitTusd8: '5.000000', spentInWindowTusd8: '0.000000', allowedServices: ['chain_audit'], status: 'ACTIVE' },
  { tenantId: 'due-diligence-agent', name: 'due-diligence-agent', hourlySubLimitTusd8: '5.000000', spentInWindowTusd8: '0.000000', allowedServices: ['deep_due_diligence'], status: 'ACTIVE' },
];

export function FleetPanel() {
  const [tenants, setTenants] = useState<FleetTenant[]>(sandboxFleet);
  const [live, setLive] = useState(false);
  const [token, setToken] = useState('');
  const [notice, setNotice] = useState('Sandbox sample until the orchestrator answers.');
  const [snapshot, setSnapshot] = useState('No encrypted snapshot yet');

  useEffect(() => {
    let stop = false;
    async function load() {
      try {
        const response = await fetch(`${API_URL}/api/fleet`);
        if (!response.ok) throw new Error(`HTTP ${response.status}`);
        const body = (await response.json()) as { tenants?: FleetTenant[]; lastSnapshot?: string };
        if (stop) return;
        if (Array.isArray(body.tenants) && body.tenants.length > 0) {
          setTenants(body.tenants);
          setLive(true);
          setNotice('');
        }
        if (body.lastSnapshot) setSnapshot(body.lastSnapshot);
      } catch {
        if (!stop) {
          setLive(false);
          setTenants(sandboxFleet);
        }
      }
    }
    void load();
    return () => {
      stop = true;
    };
  }, []);

  async function toggle(tenant: FleetTenant) {
    if (!live) {
      setNotice('Orchestrator unavailable. Freeze was not sent.');
      return;
    }
    const action = tenant.status === 'FROZEN' ? 'unfreeze' : 'freeze';
    const response = await fetch(`${API_URL}/api/admin/tenants/${encodeURIComponent(tenant.tenantId)}/${action}`, {
      method: 'POST',
      headers: token.trim() ? { Authorization: `Bearer ${token.trim()}` } : {},
    });
    const body = (await response.json().catch(() => ({}))) as { error?: string; status?: string };
    if (!response.ok) {
      setNotice(body.error || `Freeze failed with HTTP ${response.status}`);
      return;
    }
    setTenants((current) => current.map((item) => (item.tenantId === tenant.tenantId ? { ...item, status: body.status || item.status } : item)));
    setNotice(`${tenant.name} is ${body.status || action}`);
  }

  return (
    <section className="panel rounded-2xl p-5" aria-label="Agent Fleet">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <p className="text-xs uppercase tracking-[0.16em] text-slate-500">Agent Fleet & Sub-Quotas</p>
          <h2 className="text-lg font-medium">Tenants</h2>
        </div>
        <p className="rounded-full border border-line px-3 py-1 font-mono text-xs text-slate-300">{snapshot}</p>
      </div>
      <ul className="mt-3 space-y-3">
        {tenants.map((tenant) => {
          const spent = Number(tenant.spentInWindowTusd8) || 0;
          const limit = Number(tenant.hourlySubLimitTusd8) || 1;
          const width = Math.max(0, Math.min(100, (spent / limit) * 100));
          return (
            <li key={tenant.tenantId} className="rounded-lg border border-line px-3 py-2">
              <div className="flex flex-wrap items-center justify-between gap-2 text-sm">
                <span>{tenant.name}</span>
                <span className="font-mono text-xs">{tenant.spentInWindowTusd8} / {tenant.hourlySubLimitTusd8} tUSD8</span>
              </div>
              <div className="mt-2 h-2 rounded-full bg-black/40">
                <div className="h-2 rounded-full bg-emerald" style={{ width: `${width}%` }} />
              </div>
              <p className="mt-2 text-xs text-slate-400">{tenant.allowedServices.join(', ')} · {tenant.status}</p>
              <button type="button" onClick={() => void toggle(tenant)} className="mt-2 rounded-lg border border-line px-2 py-1 text-xs">
                {tenant.status === 'FROZEN' ? 'Unfreeze' : 'Freeze'}
              </button>
            </li>
          );
        })}
      </ul>
      <label className="mt-3 block text-sm">
        Admin token for freeze
        <input value={token} onChange={(event) => setToken(event.target.value)} type="password" autoComplete="off" className="mt-1 w-full rounded-lg border border-line bg-black/30 px-3 py-2 text-sm" />
      </label>
      {notice ? <p className="mt-2 text-sm text-slate-300">{notice}</p> : null}
    </section>
  );
}
