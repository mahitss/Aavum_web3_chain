import type { NexusClient } from '@nexus402/sdk';
import { z } from 'zod';
import { loadCatalog, type CatalogService } from './catalog.js';
import { payForService } from './pay.js';

export type NexusLangChainTool = {
  name: string;
  description: string;
  schema: z.ZodObject<{ prompt: z.ZodString }>;
  func: (input: { prompt: string }) => Promise<string>;
};

export async function createNexusDynamicTools(
  nexusClient: NexusClient,
  workerUrl: string,
  fetchImpl: typeof fetch = fetch,
): Promise<NexusLangChainTool[]> {
  const services = await loadCatalog(workerUrl, fetchImpl);
  return services.map((service) => toolFor(nexusClient, workerUrl, service));
}

function toolFor(client: NexusClient, workerUrl: string, service: CatalogService): NexusLangChainTool {
  return {
    name: service.name,
    description: service.input || `Paid ${service.name} on Nexus402`,
    schema: z.object({ prompt: z.string().min(1) }),
    func: async (input) => JSON.stringify(await payForService(client, workerUrl, service, input.prompt)),
  };
}
