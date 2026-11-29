import type { NexusClient } from '@nexus402/sdk';
import { loadCatalog, type CatalogService } from './catalog.js';
import { payForService, type NexusToolResult } from './pay.js';

export type OpenAIToolDefinition = {
  type: 'function';
  function: {
    name: string;
    description: string;
    parameters: {
      type: 'object';
      properties: { prompt: { type: 'string'; description: string } };
      required: ['prompt'];
      additionalProperties: false;
    };
  };
};

export type OpenAIToolCall = {
  name: string;
  arguments: string | { prompt?: string };
};

export async function createNexusOpenAITools(
  nexusClient: NexusClient,
  workerUrl: string,
  fetchImpl: typeof fetch = fetch,
): Promise<{ tools: OpenAIToolDefinition[]; handleNexusToolCall: (call: OpenAIToolCall) => Promise<NexusToolResult> }> {
  const services = await loadCatalog(workerUrl, fetchImpl);
  const byName = new Map(services.map((service) => [service.name, service]));
  return {
    tools: services.map(definitionFor),
    handleNexusToolCall: (call) => {
      const service = byName.get(call.name);
      if (!service) throw new Error(`unknown Nexus402 tool ${call.name}`);
      const prompt = readPrompt(call.arguments);
      return payForService(nexusClient, workerUrl, service, prompt);
    },
  };
}

function definitionFor(service: CatalogService): OpenAIToolDefinition {
  return {
    type: 'function',
    function: {
      name: service.name,
      description: service.input || `Paid ${service.name} on Nexus402`,
      parameters: {
        type: 'object',
        properties: { prompt: { type: 'string', description: service.input || 'prompt' } },
        required: ['prompt'],
        additionalProperties: false,
      },
    },
  };
}

function readPrompt(value: OpenAIToolCall['arguments']) {
  const parsed = typeof value === 'string' ? (JSON.parse(value) as { prompt?: string }) : value;
  if (!parsed.prompt) throw new Error('tool call is missing prompt');
  return parsed.prompt;
}
