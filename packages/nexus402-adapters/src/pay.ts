import type { NexusClient } from '@nexus402/sdk';
import type { CatalogService } from './catalog.js';
import { idempotencyKey } from './catalog.js';

export type NexusPayment = {
  taskId: string;
  amountTusd8: string;
  explorerUrl: string;
};

export type NexusToolResult = {
  data: unknown;
  payment: NexusPayment;
};

export async function payForService(
  client: NexusClient,
  workerUrl: string,
  service: CatalogService,
  prompt: string,
): Promise<NexusToolResult> {
  const key = idempotencyKey();
  try {
    const paid = await client.fetch402(`${workerUrl.replace(/\/$/, '')}/api/v1/compute`, {
      method: 'POST',
      headers: {
        'content-type': 'application/json',
        'Idempotency-Key': key,
      },
      body: JSON.stringify({ prompt, service: service.name }),
    });
    if (!paid.response.ok) {
      throw new Error(await paid.response.text());
    }
    const data = await paid.response.json();
    return {
      data,
      payment: {
        taskId: paid.payment?.taskId ?? '',
        amountTusd8: service.price || service.priceUnits || '',
        explorerUrl: paid.payment?.explorerUrl ?? '',
      },
    };
  } catch (error) {
    const message = error instanceof Error ? error.message : String(error);
    if (/maxPerTaskAmount|spend cap/i.test(message)) {
      throw new Error(`spend cap exceeded: ${message}`);
    }
    throw error instanceof Error ? error : new Error(message);
  }
}
