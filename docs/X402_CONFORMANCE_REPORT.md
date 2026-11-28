# x402 V2 conformance report

Run: 2026-11-28T19:13:30Z

Worker: unset
Facilitator: unset

| Check | Result | At | Detail |
|---|---|---|---|
| HTTP 402 | FAIL | 2026-11-28T19:13:30Z | LIVE_WORKER_URL and RENDER_WORKER_URL are unset |
| PAYMENT-REQUIRED | FAIL | 2026-11-28T19:13:30Z | worker URL is unset |
| facilitator supported | FAIL | 2026-11-28T19:13:30Z | LIVE_FACILITATOR_URL, RENDER_FACILITATOR_URL, and FACILITATOR_URL are unset |
| facilitator verify | FAIL | 2026-11-28T19:13:30Z | facilitator URL is unset |
| settlement receipt | FAIL | 2026-11-28T19:13:30Z | live paid call needs the worker URL, NEXUS_ESCROW_ADDRESS, PRINCIPAL_ADDRESS, and ORCHESTRATOR_AGENT_PRIVATE_KEY |

5 check(s) failed. No settlement hash is recorded unless the settlement row passed.
