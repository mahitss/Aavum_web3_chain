# Nexus402 engineering handover

Recorded 2026-11-28. This file describes the workspace as it is. It does not invent a deployment address, a Render URL, or a Vercel URL.

## 1. Deployed contract registry

Neither `NexusEscrow` nor `NexusIdentityRegistry` has been broadcast to QDay Aevum Testnet from this workspace. `contracts/broadcast/` has no Aevum deployment. `.env` has an empty `NEXUS_ESCROW_ADDRESS`, and `NEXUS_IDENTITY_REGISTRY_ADDRESS` / `NEXUS_IDENTITY_ADDRESS` are unset. There is no Blockscout verification URL for either contract.

Compiler settings in `contracts/foundry.toml`: Solidity 0.8.24, Cancun, optimizer on, 200 runs. EIP-170 limits deployed bytecode to 24576 bytes.

Local `forge inspect <name> deployedBytecode` sizes, measured in this workspace on 2026-11-28. These are compiler output, not `extcodesize` on Aevum:

| Contract | Deployed bytecode | Under EIP-170 |
|---|---:|---|
| NexusEscrow | 14397 bytes | yes |
| NexusIdentityRegistry | 5106 bytes | yes |

Settlement token tUSD8: `0x456569838f1d43009A91ebA4263147Afd7233483` on chain id `44005`. Explorer: https://explorer-test.qday.info/address/0x456569838f1d43009A91ebA4263147Afd7233483

## 2. Live service endpoints

No production host is recorded.

| Surface | Status |
|---|---|
| Vercel dashboard | `VERCEL_FRONTEND_URL` is unset |
| Render orchestrator | `RENDER_ORCHESTRATOR_URL` is unset |
| Render worker | `RENDER_WORKER_URL` is unset |
| Worker catalog `/.well-known/nexus402.json` | No live worker URL |
| Orchestrator `/metrics` | No live orchestrator URL |
| RPC | https://rpc-test.qday.info |
| Explorer | https://explorer-test.qday.info |

`.github/workflows/keep-warm.yml` runs `scripts/keep-warm.py`. That script wakes `LIVE_WORKER_URL/health` and `LIVE_ORCHESTRATOR_URL/health`, requires `sessionActive` true, fails when principal tUSD8 is below 2.00 (2000000 base units) or agent tQDAY is below 0.05 (5e16 wei), and sends `HEAD` to `LIVE_FRONTEND_URL`. Those three names are GitHub repository variables. They are not set in this workspace, so a manual `workflow_dispatch` cannot pass until the workflow is on `main` and the variables point at real hosts. A failed run is the operator alert.

## 3. Verification matrix

| Check | When (UTC) | Result |
|---|---|---|
| `scripts/release-gate.sh` | 2026-11-28T10:03:22Z | Not in the repository. Not executed. |
| `scripts/chaos-test.sh` | 2026-11-28T10:03:22Z | Not in the repository. Not executed. |
| `scripts/audit-submission.sh` | 2026-11-28T10:03:22Z | Exit 1. `NEXUS_ESCROW_ADDRESS` and `NEXUS_IDENTITY_REGISTRY_ADDRESS` are unset, so they cannot match the README, `docs/SUBMISSION.md`, `docs/VERIFIED_ONCHAIN_PROOFS.md`, or `/api/telemetry`. Every `https://` URL in the README and submission notes returned HTTP 200. `.env` is not tracked. No placeholder marker or unredacted private key was found in tracked project files. |
| `@nexus402/cli` `npm test` and `npm run build` | 2026-11-28 | Passed. `inspect`, `challenge`, and `verify-receipt` were then run from `dist/index.js` against a local fixture worker, not a Render host. `pay` was not sent to Aevum because the session key and escrow address are unset. |
| `docs/VERIFIED_ONCHAIN_PROOFS.md` | 2026-11-26T17:34:35Z | Every scenario row is `not captured`. The orchestrator at `http://127.0.0.1:8081` did not answer `/health`. |

## 4. Known limitations and mainnet backlog

Testnet constraints that are still true:

- Render free-tier services are not deployed here. When they are, the 15-minute sleep is why `keep-warm.yml` runs every 10 minutes. Free-tier RAM still caps the worker and orchestrator.
- Chain reads use one RPC, `https://rpc-test.qday.info`. There is no second region.
- The worker returns its deterministic brief when `LLM_API_KEY` is unset. That output is marked as a fallback. It is not a model call.
- `nexus402 pay` uses `@nexus402/sdk` `fetch402`. The client selects the `nexus-escrow-v1` accept. It does not settle `upto`, `batch-settlement`, or `auth-capture` by itself.
- Sandbox balances, the org-vault pause, and evaluator slash still need a funded session and a deployed escrow before a judge can see them on Aevum.

Mainnet work, in order:

1. Broadcast and verify `NexusEscrow` and `NexusIdentityRegistry`, then put the same addresses in `.env`, the README, `docs/SUBMISSION.md`, telemetry, and `docs/VERIFIED_ONCHAIN_PROOFS.md`.
2. Fund the principal with tUSD8 and the agent and worker with tQDAY, and keep the session active for the judging window.
3. Point `LIVE_WORKER_URL`, `LIVE_ORCHESTRATOR_URL`, and `LIVE_FRONTEND_URL` at the real hosts so the keep-warm workflow can fail closed on a low balance.
4. Cross-agent liquidity pools, a ZK proof-of-inference check for the evaluator, and settlement in more than one stablecoin.

## CLI

From `packages/nexus402-cli` after `npm install` and `npm run build`:

```
node dist/index.js inspect <worker-url>
node dist/index.js challenge <worker-url> --service web_brief --prompt "hello"
node dist/index.js pay <worker-url> --service web_brief --prompt "hello"
node dist/index.js verify-receipt <receipt.json>
```

`pay` reads `NEXUS_ESCROW_ADDRESS`, `PRINCIPAL_ADDRESS`, and `ORCHESTRATOR_AGENT_PRIVATE_KEY`. `inspect` reads the escrow and identity addresses when they are set and otherwise prints that they are unset. `verify-receipt` recomputes the RFC 8785 digest of the `receipt` object and compares it with `digest` or `receiptDigest`. It asks the Aevum RPC for a transaction receipt only when the file contains a transaction hash.
