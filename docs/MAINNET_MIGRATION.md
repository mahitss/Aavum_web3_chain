# QDay mainnet migration

Nexus402 on Aevum testnet uses chain id `44005`, RPC `https://rpc-test.qday.info`, and tUSD8 `0x456569838f1d43009A91ebA4263147Afd7233483`. This note is the engineering delta for a production QDay mainnet deployment. It does not change the contracts in this repository.

## 1. Key management

Testnet nodes read `PRINCIPAL_PRIVATE_KEY`, `ORCHESTRATOR_AGENT_PRIVATE_KEY`, `WORKER_PRIVATE_KEY`, and `EVALUATOR_PRIVATE_KEY` from the operator environment. Those keys must not be copied into Render, Vercel, or GitHub.

On mainnet, replace each of those EOAs with a remote signer:

| Role | Signs | Mainnet signer |
|---|---|---|
| Orchestrator agent | `lockTaskEscrow`, voucher digests, refunds | AWS KMS, GCP Cloud KMS, or Turnkey |
| Worker | personal-sign completion and evaluation submission | AWS KMS, GCP Cloud KMS, or Turnkey |
| Evaluator | personal-sign `evaluateTask` | AWS KMS, GCP Cloud KMS, or Turnkey |
| Principal | EIP-712 `SessionAuthorization` and `unpauseAllAgents` | a human wallet or a Safe, not a server key |

The Go and Rust clients today call `crypto.HexToECDSA` and Alloy `PrivateKeySigner`. The mainnet change is a signer interface with the same hashes: EIP-712 for sessions and vouchers, `personal_sign` for worker and evaluator proofs. The x402 headers stay the same.

`scripts/sandbox-heal.sh` may use `PRINCIPAL_PRIVATE_KEY` only on the operator machine. A mainnet heal path should ask the Safe or KMS to sign instead of reading a hex key.

## 2. Smart contract security

Current audit scope:

- `contracts/src/NexusEscrow.sol`
- `contracts/src/NexusIdentityRegistry.sol`

There is no `NexusSigLib.sol` in this repository. Session, voucher, worker, and evaluator signatures are checked inside `NexusEscrow.sol` with OpenZeppelin EIP-712 and ECDSA. If that code is later moved into `NexusSigLib.sol`, the new file is part of the same audit.

The contracts are not upgradeable and have no owner. Emergency control is the principal: `emergencyRevokeSession` for one agent and `emergencyPauseAllAgents` for the treasury. Mainnet should keep that principal behind a Safe. Do not add a proxy unless the audit covers the storage layout and the upgrade role is the Safe, not an EOA.

Invariants an audit or a formal pass should keep:

- A session nonce can be used once.
- `spentInWindow` and `globalSpentInWindow` never pass their configured ceilings, and a new hour resets only that window.
- `globalPaused` rejects `lockTaskEscrow`, `lockEvaluatedEscrow`, and `openSessionTab`.
- A task with a non-zero evaluator cannot be completed by the worker's own claim.
- `completeTaskWithProof` and `evaluateTask` recover the expected signer.
- A voucher settles only the unpaid cumulative amount and then closes the tab.

## 3. Persistence and scaling

The orchestrator keeps jobs, receipts, and the webhook list in process memory. The job and receipt caches are capped at 500 entries so a 512 MB Render dyno does not grow without bound. That cap drops older receipts. It is not a durable log.

Mainnet operation should move:

- the job queue to Redis Streams, with acknowledgements, so a restart does not lose a locked task
- receipts, ledger export rows, and webhook subscriptions to PostgreSQL
- the orchestrator and worker off the free Render plan onto an autoscaling container service with a memory limit above the cache, health checks, and more than one RPC

`AEVUM_RPC_FALLBACK_URL` covers a short primary timeout. Mainnet should still list at least two independent RPC providers. One region and one free-tier dyno remain single points of failure.

After those three changes, broadcast fresh mainnet addresses and replace the testnet addresses in `.env`, the README, and `docs/HANDOVER.md` together.
