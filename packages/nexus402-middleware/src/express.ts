import { beginPaywall, createCache, finishPaywall, type PaywallConfig } from './core.js';

export type ExpressRequest = {
  method: string;
  path: string;
  header(name: string): string | undefined;
};

export type ExpressResponse = {
  status(code: number): ExpressResponse;
  set(name: string, value: string): ExpressResponse;
  json(body: unknown): unknown;
  send(body: unknown): unknown;
  end(body?: unknown): unknown;
};

export function nexusPaywall(config: PaywallConfig) {
  const cache = createCache();
  return async function paywall(req: ExpressRequest, res: ExpressResponse, next: () => Promise<void> | void) {
    const headers = new Headers();
    for (const name of ['idempotency-key', 'payment-signature', 'content-type']) {
      const value = req.header(name);
      if (value) headers.set(name, value);
    }
    const decision = await beginPaywall(req.method, req.path, headers, config, cache);
    if (decision.kind === 'response') {
      res.status(decision.status);
      for (const [name, value] of Object.entries(decision.headers)) res.set(name, value);
      res.send(decision.body);
      return;
    }
    let pending: Promise<void> = Promise.resolve();
    const send = res.send.bind(res);
    const write = (payload: unknown) => {
      pending = (async () => {
        const body = typeof payload === 'string' ? payload : JSON.stringify(payload ?? null);
        const settled = await finishPaywall(req.path, body, 'application/json', decision, config, cache);
        res.status(settled.status);
        for (const [name, value] of Object.entries(settled.headers)) res.set(name, value);
        send(settled.status === 200 ? payload : settled.body);
      })();
      return pending;
    };
    res.json = (payload: unknown) => write(payload);
    res.send = (payload: unknown) => write(payload);
    res.end = (payload?: unknown) => write(payload ?? '');
    await next();
    await pending;
  };
}
