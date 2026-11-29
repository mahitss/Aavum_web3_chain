export type CatalogService = {
  name: string;
  price?: string;
  priceUnits?: string;
  input?: string;
};

export type WorkerCatalog = {
  services?: CatalogService[];
};

export async function loadCatalog(workerUrl: string, fetchImpl: typeof fetch = fetch): Promise<CatalogService[]> {
  const response = await fetchImpl(`${workerUrl.replace(/\/$/, '')}/.well-known/nexus402.json`);
  if (!response.ok) throw new Error(`worker catalog returned ${response.status}`);
  const body = (await response.json()) as WorkerCatalog;
  return (body.services ?? []).filter((service) => service.name);
}

export function idempotencyKey() {
  return crypto.randomUUID();
}
