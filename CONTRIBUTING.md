# Contributing

## One-command local swarm

From the repository root:

```bash
docker compose -f docker-compose.swarm.yml up --build
```

That starts a private Anvil node with chain id 44005, two Rust workers, the orchestrator, the facilitator, and the frontend.

| Service | Host port | Role |
| --- | --- | --- |
| anvil-aevum | 8545 | Local chain. Set `ANVIL_FORK_URL` to also pass `--fork-url`. |
| agent-worker-alpha | 8080 | `WORKER_PRICE_BPS=10000`. Can subcontract to beta. |
| agent-worker-beta | 8083 | `WORKER_PRICE_BPS=8800`. |
| agent-orchestrator | 8081 | `WORKER_URLS` points at alpha and beta. |
| agent-facilitator | 8082 | Discovery and verify/settle. |
| frontend | 3000 | Browser calls `http://localhost:8081` and `http://127.0.0.1:8545`. |

`scripts/devnet-bootstrap.sh` runs once Anvil is healthy. When the canonical tUSD8 address has no code, it etches `MockERC20` there so the frozen worker asset address still resolves. It then deploys `NexusEscrow` and `NexusIdentityRegistry` from the Anvil deployer, mints balances, approves the escrow, registers a 30-day session, and mints ERC-8004 passports for alpha and beta.

The accounts are Foundry Anvil's published development accounts. They only fund this local chain.

Optional fork of the public QDay Aevum Testnet RPC:

```bash
ANVIL_FORK_URL=https://rpc-test.qday.info docker compose -f docker-compose.swarm.yml up --build
```

Fork mode does not etch over tUSD8 when that address already has code. A token without `mint` will not be funded by the bootstrap.

After the facilitator is healthy:

```bash
curl -fsS http://127.0.0.1:8082/facilitator/discovery/resources
curl -fsS -X POST http://127.0.0.1:8081/api/rfq/route -H "content-type: application/json" -d "{\"service\":\"ai_synthesis\",\"prompt\":\"local swarm quote\",\"strategy\":\"lowest_price\"}"
```

The escrow address baked into the frontend is the CREATE address of Anvil account 0 at nonce 0 (`0x5FbDB2315678afecb367f032d93F642f64180aa3`). The identity registry is nonce 1.

## Receipt replay

`POST /api/replay/verify` accepts an exported receipt bundle. Add `?onchain=1` to compare `lockTx`, `settleTx`, and `refundTx` with `AEVUM_RPC_URL`.

```bash
go run ./cmd/nexus-replay path/to/receipt.json
```

Run that from `agent-orchestrator/`. The command uses `AEVUM_RPC_URL` when it is set. A digest or parent-link failure exits 1. No Aevum transaction is broadcast.

## Observability

`ops/observability/prometheus.yml` scrapes orchestrator and worker `/metrics` every 15 seconds and loads `alerts.yml`. Import `grafana-dashboard.json` into Grafana and select a Prometheus datasource. The latency panel is the latest-sample gauge from `/metrics`.
