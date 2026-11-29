import { beginPaywall, createCache, finishPaywall, type PaywallConfig } from './core.js';

export type HonoContext = {
  req: { raw: Request };
  res?: Response;
};

export function nexusHonoPaywall(config: PaywallConfig) {
  const cache = createCache();
  return async function paywall(context: HonoContext, next: () => Promise<void> | void) {
    const request = context.req.raw;
    const url = new URL(request.url);
    const decision = await beginPaywall(request.method, url.pathname, request.headers, config, cache);
    if (decision.kind === 'response') {
      return new Response(decision.body, { status: decision.status, headers: decision.headers });
    }
    await next();
    const upstream = context.res ?? Response.json({ ok: true });
    const body = await upstream.text();
    const settled = await finishPaywall(
      url.pathname,
      body,
      upstream.headers.get('content-type') || 'application/json',
      decision,
      config,
      cache,
    );
    return new Response(settled.body, { status: settled.status, headers: settled.headers });
  };
}
