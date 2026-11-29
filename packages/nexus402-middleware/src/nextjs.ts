import { beginPaywall, createCache, finishPaywall, type PaywallConfig } from './core.js';

export type RouteHandler = (request: Request) => Promise<Response> | Response;

export function withNexusPaywall(handler: RouteHandler, config: PaywallConfig) {
  const cache = createCache();
  return async function paywalled(request: Request) {
    const url = new URL(request.url);
    const decision = await beginPaywall(request.method, url.pathname, request.headers, config, cache);
    if (decision.kind === 'response') return toResponse(decision.status, decision.headers, decision.body);
    const upstream = await handler(request);
    const body = await upstream.text();
    const settled = await finishPaywall(
      url.pathname,
      body,
      upstream.headers.get('content-type') || 'application/json',
      decision,
      config,
      cache,
    );
    return toResponse(settled.status, settled.headers, settled.body);
  };
}

function toResponse(status: number, headers: Record<string, string>, body: string) {
  return new Response(body, { status, headers });
}
