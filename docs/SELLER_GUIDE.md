# Seller guide

A buyer already has `@nexus402/sdk`. A seller does not need the Rust worker or a gas wallet. `@nexus402/middleware` puts a tUSD8 paywall on an existing HTTP route and asks the x402 facilitator to verify the lock and submit settlement.

The settlement asset is tUSD8 `0x456569838f1d43009A91ebA4263147Afd7233483` on QDay Aevum Testnet, chain ID `44005`. The wire headers stay `PAYMENT-REQUIRED`, `PAYMENT-SIGNATURE`, and `PAYMENT-RESPONSE`.

## 1. Wrap the route

Install the package and pass the facilitator URL, the address that should receive tUSD8, and the price in 6-decimal base units (`250000` is 0.25 tUSD8).

```ts
import { withNexusPaywall } from '@nexus402/middleware';
const pay = { facilitatorUrl, payTo, amountTusd8: '250000', scheme: 'exact' as const, serviceName: 'web_brief' };
export const POST = withNexusPaywall(async () => Response.json({ result: 'paid brief' }), pay);
```

Express uses the same config with `nexusPaywall(pay)` in front of the existing handler. Hono uses `nexusHonoPaywall(pay)`. An unpaid request gets HTTP 402. A paid request is checked with `POST /facilitator/verify`, the handler runs, and `POST /facilitator/settle` attaches `PAYMENT-RESPONSE`. The same `Idempotency-Key` replays that response and does not settle again.

## 2. Register the endpoint

Point the facilitator at the origin that serves `/.well-known/nexus402.json`:

```http
POST /facilitator/discovery/register
Content-Type: application/json

{"baseUrl":"http://127.0.0.1:8080"}
```

The catalog keeps the resource only when the seller wallet is already an ERC-8004 agent. An unregistered passport is rejected with HTTP 403. Mint that passport on the identity registry before registering. The seller still does not sign or broadcast the settlement.

## 3. Receive tUSD8

`payTo` is the address credited when the facilitator settles. The facilitator gas wallet pays the Aevum transaction, so the API process does not hold an RPC URL or a private key. Serve the route. Buyers who already use `fetch402` will lock tUSD8, retry with `PAYMENT-SIGNATURE`, and read the settled response.
