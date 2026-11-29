# Nexus402 benchmark

No live Aevum measurement has been captured in this workspace.

The deployer key is unset, so NexusEscrow has not been broadcast and there is no confirmed `SessionAuthorized`, `TaskEscrowLocked`, `TaskCompleted`, `TaskRefunded`, or `SessionRevoked` transaction to link.

| Flow | HTTP 402 latency | Confirmation | Gas | Explorer |
|---|---|---|---|---|
| SessionAuthorized | Not recorded | Not recorded | Not recorded | Not recorded |
| TaskEscrowLocked and TaskCompleted | Not recorded | Not recorded | Not recorded | Not recorded |
| TaskRefunded | Not recorded | Not recorded | Not recorded | Not recorded |
| SessionRevoked | Not recorded | Not recorded | Not recorded | Not recorded |

`scripts/benchmark-report.sh` overwrites this file from a running orchestrator. It leaves these rows unchanged until those responses include real transaction hashes.

## voucher-burst 2026-11-29T09:52:39Z

- Mode: `voucher-burst`
- Requests: 50
- Success rate: 100.00%
- p50: 16.44 ms
- p95: 19.70 ms
- p99: 20.70 ms
- Throughput: 642.37 req/s
- HTTP 5xx: 0
- Nonce collisions: 0
- Batch settle transactions: 1
- Note: In-process session tab. No Aevum transaction was broadcast.

## escrow-parallel 2026-11-29T09:52:42Z

- Mode: `escrow-parallel`
- Requests: 5
- Success rate: 100.00%
- p50: 5.37 ms
- p95: 5.37 ms
- p99: 5.37 ms
- Throughput: 931.58 req/s
- HTTP 5xx: 0
- Nonce collisions: 0
- Batch settle transactions: 0
- Note: In-process nonce mutex around lockTaskEscrow. No Aevum transaction was broadcast.
