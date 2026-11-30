'use client';

import { useState } from 'react';
import { explorerTx } from '@/config/chains';
import { API_URL } from '@/lib/contracts';

type DagNode = {
  id: string;
  service: string;
  scheme: string;
  promptTemplate: string;
  dependsOn: string[];
};

type DagSpec = {
  maxTotalBudgetTusd8: string;
  strategy: 'lowest_price' | 'highest_sla' | 'balanced';
  nodes: DagNode[];
};

type NodeState = {
  id: string;
  status: string;
  spendTusd8?: string;
  error?: string;
  lockTx?: string;
};

type WorkflowRun = {
  workflowId?: string;
  status?: string;
  spentTusd8?: string;
  remainingTusd8?: string;
  budgetTusd8?: string;
  receipt?: string;
  nodes?: NodeState[];
  error?: string;
};

const RESEARCH_AUDIT: DagSpec = {
  maxTotalBudgetTusd8: '0.85',
  strategy: 'balanced',
  nodes: [
    { id: 'research', service: 'web_brief', scheme: 'exact', promptTemplate: 'Research the claim and list the sources.', dependsOn: [] },
    { id: 'audit', service: 'chain_audit', scheme: 'exact', promptTemplate: 'Audit the same claim against Aevum receipts.', dependsOn: [] },
    {
      id: 'synthesis',
      service: 'ai_synthesis',
      scheme: 'exact',
      promptTemplate: 'Write the executive brief from {{nodes.research.output}} and {{nodes.audit.output}}.',
      dependsOn: ['research', 'audit'],
    },
  ],
};

const DILIGENCE: DagSpec = {
  maxTotalBudgetTusd8: '1.00',
  strategy: 'highest_sla',
  nodes: [
    { id: 'diligence', service: 'deep_due_diligence', scheme: 'exact', promptTemplate: 'Review the counterparty.', dependsOn: [] },
    { id: 'brief', service: 'web_brief', scheme: 'exact', promptTemplate: 'Summarize {{nodes.diligence.output}} for the operator.', dependsOn: ['diligence'] },
  ],
};

export function WorkflowRunner() {
  const [spec, setSpec] = useState<DagSpec>(RESEARCH_AUDIT);
  const [run, setRun] = useState<WorkflowRun | null>(null);
  const [notice, setNotice] = useState('Choose a template. Nothing is locked until the orchestrator accepts the budget.');

  async function start() {
    setNotice('Checking the budget and worker quotes...');
    setRun(null);
    try {
      const response = await fetch(`${API_URL}/api/workflows/run`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(spec),
      });
      const body = (await response.json()) as WorkflowRun;
      if (!response.ok) {
        setNotice(body.error || 'Workflow was not accepted');
        return;
      }
      setRun(body);
      setNotice(body.status === 'SETTLED' ? 'Pipeline settled under the ceiling.' : `Pipeline ${body.status || 'finished'}. Unstarted downstream nodes stay cancelled.`);
    } catch {
      setNotice('Orchestrator unavailable. No escrow was locked.');
    }
  }

  const nodes: NodeState[] = run?.nodes?.length
    ? run.nodes
    : spec.nodes.map((node) => ({ id: node.id, status: 'PENDING', spendTusd8: '0.000000' }));

  return (
    <div className="space-y-3" aria-label="Multi-Agent DAG">
      <div className="flex flex-wrap gap-2">
        <button type="button" onClick={() => { setSpec(RESEARCH_AUDIT); setRun(null); }} className="rounded-lg border border-line px-3 py-2 text-left text-sm">
          Parallel Research + Chain Audit → Executive Synthesis · 0.85 tUSD8
        </button>
        <button type="button" onClick={() => { setSpec(DILIGENCE); setRun(null); }} className="rounded-lg border border-line px-3 py-2 text-left text-sm">
          Due diligence → Brief · 1.00 tUSD8
        </button>
      </div>
      <label className="block text-sm">
        Pipeline ceiling tUSD8
        <input value={spec.maxTotalBudgetTusd8} onChange={(event) => setSpec({ ...spec, maxTotalBudgetTusd8: event.target.value })} className="mt-1 w-full rounded-lg border border-line bg-black/30 px-3 py-2 text-sm" />
      </label>
      <label className="block text-sm">
        Strategy
        <select value={spec.strategy} onChange={(event) => setSpec({ ...spec, strategy: event.target.value as DagSpec['strategy'] })} className="mt-1 w-full rounded-lg border border-line bg-black/30 px-3 py-2 text-sm">
          <option value="lowest_price">lowest_price</option>
          <option value="highest_sla">highest_sla</option>
          <option value="balanced">balanced</option>
        </select>
      </label>
      {spec.nodes.map((node, index) => (
        <label key={node.id} className="block text-sm">
          {node.id} prompt
          <textarea
            rows={2}
            value={node.promptTemplate}
            onChange={(event) => {
              const nodes = spec.nodes.slice();
              nodes[index] = { ...node, promptTemplate: event.target.value };
              setSpec({ ...spec, nodes });
            }}
            className="mt-1 w-full rounded-lg border border-line bg-black/30 px-3 py-2 text-sm"
          />
        </label>
      ))}
      <button type="button" onClick={start} className="rounded-lg bg-emerald px-3 py-2 text-sm font-medium text-canvas">
        Run DAG under ceiling
      </button>
      <p className="text-sm text-slate-300">{notice}</p>
      <p className="text-xs text-slate-400">
        Spent {run?.spentTusd8 || '0.000000'} / {run?.budgetTusd8 || spec.maxTotalBudgetTusd8} tUSD8
        {run?.remainingTusd8 ? ` · remaining ${run.remainingTusd8}` : ''}
      </p>
      <ol className="grid gap-2 md:grid-cols-3">
        {nodes.map((node) => (
          <li key={node.id} className="rounded-lg border border-line px-3 py-2">
            <div className="flex items-center justify-between gap-2">
              <span className="font-medium">{node.id}</span>
              <span className="font-mono text-xs text-cyan">{node.status}</span>
            </div>
            <p className="mt-1 text-xs text-slate-400">{node.spendTusd8 || '0.000000'} tUSD8</p>
            {node.error ? <p className="mt-1 text-xs text-panic">{node.error}</p> : null}
            {node.lockTx && node.lockTx.length === 66 ? (
              <a className="mt-1 block text-xs text-cyan underline-offset-2 hover:underline" href={explorerTx(node.lockTx)} target="_blank" rel="noreferrer">
                Lock {node.lockTx.slice(0, 10)}
              </a>
            ) : null}
          </li>
        ))}
      </ol>
    </div>
  );
}
