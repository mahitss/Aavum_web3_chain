import type { NexusClient } from '@nexus402/sdk';
import { z } from 'zod';
import { loadCatalog, type CatalogService } from './catalog.js';
import { payForService, type NexusToolResult } from './pay.js';

export type NexusAiTool = {
  description: string;
  parameters: z.ZodObject<{ prompt: z.ZodString }>;
  execute: (input: { prompt: string }) => Promise<NexusToolResult>;
};

export async function createNexusTools(
  nexusClient: NexusClient,
  workerUrl: string,
  fetchImpl: typeof fetch = fetch,
): Promise<Record<string, NexusAiTool>> {
  const services = await loadCatalog(workerUrl, fetchImpl);
  return Object.fromEntries(services.map((service) => [service.name, toolFor(nexusClient, workerUrl, service)]));
}

function toolFor(client: NexusClient, workerUrl: string, service: CatalogService): NexusAiTool {
  return {
    description: service.input || `Paid ${service.name} on Nexus402`,
    parameters: z.object({ prompt: z.string().min(1) }),
    execute: (input) => payForService(client, workerUrl, service, input.prompt),
  };
}
