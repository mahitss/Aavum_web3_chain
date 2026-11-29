import { readFileSync } from 'node:fs';
import { pathToFileURL } from 'node:url';
import { Command } from 'commander';
import { createGaslessNexusClient, createNexusClient, DEFAULT_BUNDLER_URL } from '@nexus402/sdk';
import { isAddress, type Hex } from 'viem';
import { escrowAddress, EXPLORER, identityAbi, identityAddress, publicClient, reputationAbi } from './chain.js';
import { canonicalJSON, sha256Hex } from './jcs.js';
import { validatePolicy } from './policy.js';

export const program = new Command();
program.name('nexus402').description('Inspect and pay Nexus402 workers on QDay Aevum Testnet');

program
  .command('inspect')
  .argument('<worker-url>')
  .action(async (workerUrl: string) => {
    const catalog = await getJson(`${trim(workerUrl)}/.well-known/nexus402.json`);
    const worker = typeof catalog.worker === 'string' ? catalog.worker : '';
    const services = Array.isArray(catalog.services) ? catalog.services : [];
    const names = services
      .map((item) => (item && typeof item === 'object' && 'name' in item ? String(item.name) : ''))
      .filter(Boolean)
      .join(', ');
    const lines: Array<[string, string]> = [
      ['worker', worker || 'missing'],
      ['network', String(catalog.network ?? '')],
      ['protocol', String(catalog.protocol ?? '')],
      ['services', names],
    ];
    const escrow = escrowAddress();
    const identity = identityAddress();
    if (!isAddress(worker)) {
      lines.push(['passport', 'worker address is not in the catalog']);
      lines.push(['reliabilityBps', 'worker address is not in the catalog']);
      lines.push(['tasksCompleted', 'worker address is not in the catalog']);
    } else {
      const client = publicClient();
      if (!identity) {
        lines.push(['passport', 'NEXUS_IDENTITY_REGISTRY_ADDRESS is unset']);
      } else {
        const agentId = await client.readContract({ address: identity, abi: identityAbi, functionName: 'agentIdByWallet', args: [worker] });
        lines.push(['passport', agentId === 0n ? 'unregistered' : agentId.toString()]);
      }
      if (!escrow) {
        lines.push(['reliabilityBps', 'NEXUS_ESCROW_ADDRESS is unset']);
        lines.push(['tasksCompleted', 'NEXUS_ESCROW_ADDRESS is unset']);
      } else {
        const reputation = await client.readContract({
          address: escrow,
          abi: reputationAbi,
          functionName: 'getWorkerReputation',
          args: [worker],
        });
        lines.push(['reliabilityBps', reputation[1].toString()]);
        lines.push(['tasksCompleted', reputation[0].tasksCompleted.toString()]);
      }
    }
    printTable(lines);
  });

program
  .command('challenge')
  .argument('<worker-url>')
  .requiredOption('--service <name>')
  .requiredOption('--prompt <text>')
  .action(async (workerUrl: string, options: { service: string; prompt: string }) => {
    const response = await fetch(`${trim(workerUrl)}/api/v1/compute`, {
      method: 'POST',
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify({ prompt: options.prompt, service: options.service }),
    });
    if (response.status !== 402) {
      throw new Error(`expected HTTP 402, received ${response.status}`);
    }
    const header = response.headers.get('PAYMENT-REQUIRED');
    if (!header) throw new Error('402 response is missing PAYMENT-REQUIRED');
    const envelope = JSON.parse(Buffer.from(header, 'base64').toString('utf8')) as {
      x402Version?: number;
      accepts?: Array<Record<string, unknown>>;
    };
    console.log(`x402Version ${envelope.x402Version ?? ''}`);
    for (const accept of envelope.accepts ?? []) {
      printTable([
        ['scheme', String(accept.scheme ?? '')],
        ['network', String(accept.network ?? '')],
        ['asset', String(accept.asset ?? '')],
        ['amount', String(accept.amount ?? '')],
        ['payTo', String(accept.payTo ?? '')],
        ['taskHash', String(accept.taskHash ?? '')],
        ['timeoutBlocks', String(accept.timeoutBlocks ?? '')],
      ]);
      console.log('');
    }
  });

program
  .command('pay')
  .argument('<worker-url>')
  .requiredOption('--service <name>')
  .requiredOption('--prompt <text>')
  .option('--gasless', 'submit the escrow lock as an ERC-4337 EntryPoint v0.7 user operation')
  .action(async (workerUrl: string, options: { service: string; prompt: string; gasless?: boolean }) => {
    const escrow = escrowAddress();
    const principal = process.env.PRINCIPAL_ADDRESS || '';
    const agentKey = process.env.ORCHESTRATOR_AGENT_PRIVATE_KEY || '';
    if (!escrow) throw new Error('NEXUS_ESCROW_ADDRESS is unset');
    if (!isAddress(principal)) throw new Error('PRINCIPAL_ADDRESS is unset');
    if (!/^0x[0-9a-fA-F]{64}$/.test(agentKey)) throw new Error('ORCHESTRATOR_AGENT_PRIVATE_KEY is unset');
    const max = maxPerTask();
    const rpcUrl = process.env.AEVUM_RPC_URL || 'https://rpc-test.qday.info';
    const client = options.gasless
      ? createGaslessNexusClient({
          rpcUrl,
          bundlerUrl: process.env.AEVUM_BUNDLER_URL || DEFAULT_BUNDLER_URL,
          escrowAddress: escrow,
          principalAddress: principal,
          agentPrivateKey: agentKey as Hex,
          maxPerTaskAmount: max,
        })
      : createNexusClient({
          rpcUrl,
          escrowAddress: escrow,
          principalAddress: principal,
          agentPrivateKey: agentKey as Hex,
          maxPerTaskAmount: max,
        });
    const paid = await client.fetch402(`${trim(workerUrl)}/api/v1/compute`, {
      method: 'POST',
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify({ prompt: options.prompt, service: options.service }),
    });
    const text = await paid.response.text();
    console.log(text);
    if (!paid.payment) {
      throw new Error('worker did not require payment');
    }
    console.log(`resultHash ${hashFromBody(text)}`);
    console.log(`lock ${paid.payment.explorerUrl.includes('/tx/') ? paid.payment.explorerUrl : `${EXPLORER}/tx/${paid.payment.lockTxHash}`}`);
    if (paid.payment.claimTxHash) console.log(`claim ${EXPLORER}/tx/${paid.payment.claimTxHash}`);
  });

program
  .command('verify-receipt')
  .argument('<receipt.json>')
  .action(async (path: string) => {
    const document = JSON.parse(readFileSync(path, 'utf8')) as Record<string, unknown>;
    if (!document.receipt || typeof document.receipt !== 'object') {
      throw new Error('receipt JSON is missing the receipt object');
    }
    const canonical = canonicalJSON(document.receipt);
    const digest = sha256Hex(canonical);
    const embedded = firstString(document.receiptDigest, document.digest);
    if (!embedded) throw new Error('receipt JSON is missing receiptDigest');
    if (embedded.toLowerCase() !== digest) {
      throw new Error(`digest mismatch: computed ${digest}, embedded ${embedded}`);
    }
    if (typeof document.canonical === 'string' && document.canonical !== canonical) {
      throw new Error('embedded canonical string does not match the recomputed JCS form');
    }
    console.log(`digest ${digest}`);
    const tx = firstString(document.settleTx, document.refundTx, document.lockTx, nestedTx(document.receipt));
    if (!tx || !/^0x[0-9a-fA-F]{64}$/.test(tx)) {
      console.log('on-chain check skipped: receipt has no transaction hash');
      return;
    }
    const chain = publicClient();
    const mined = await chain.getTransactionReceipt({ hash: tx as Hex });
    console.log(`on-chain status ${mined.status} block ${mined.blockNumber.toString()}`);
    console.log(`${EXPLORER}/tx/${tx}`);
  });

const policyCommand = program.command('policy').description('Check a Nexus402 policy file');
policyCommand
  .command('validate')
  .argument('<path>')
  .action(async (file: string) => {
    const errors = validatePolicy(readFileSync(file, 'utf8'));
    if (errors.length > 0) {
      for (const error of errors) console.error(error);
      throw new Error(errors.join('; '));
    }
    console.log(`policy ok ${file}`);
  });

const entry = process.argv[1];
if (entry && import.meta.url === pathToFileURL(entry).href) {
  program.parseAsync(process.argv).catch((error: unknown) => {
    console.error(error instanceof Error ? error.message : String(error));
    process.exit(1);
  });
}

function trim(url: string) {
  return url.replace(/\/$/, '');
}

async function getJson(url: string): Promise<Record<string, unknown>> {
  const response = await fetch(url);
  if (!response.ok) throw new Error(`${url} returned HTTP ${response.status}`);
  return (await response.json()) as Record<string, unknown>;
}

function printTable(rows: Array<[string, string]>) {
  const width = Math.max(...rows.map(([key]) => key.length));
  for (const [key, value] of rows) console.log(`${key.padEnd(width)}  ${value}`);
}

function maxPerTask() {
  const raw = process.env.MAX_PER_TASK_TUSD8 || '1.00';
  if (raw.includes('.')) {
    const [whole, frac = ''] = raw.split('.');
    return BigInt(`${whole}${frac.padEnd(6, '0').slice(0, 6)}` || '0');
  }
  return BigInt(raw);
}

function hashFromBody(text: string) {
  try {
    const body = JSON.parse(text) as { result_hash?: string; resultHash?: string };
    return body.result_hash || body.resultHash || 'not returned';
  } catch {
    return 'not returned';
  }
}

function firstString(...values: unknown[]) {
  for (const value of values) {
    if (typeof value === 'string' && value.length > 0) return value;
  }
  return '';
}

function nestedTx(receipt: unknown) {
  if (!receipt || typeof receipt !== 'object') return '';
  const body = receipt as {
    settlementReceipt?: { txHash?: string };
    refundClaim?: { txHash?: string };
  };
  return body.settlementReceipt?.txHash || body.refundClaim?.txHash || '';
}
