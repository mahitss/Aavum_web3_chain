from __future__ import annotations

from typing import Any, Callable

import httpx

from nexus402.client import NexusClient


def create_callable_tools(client: NexusClient, worker_url: str) -> list[Callable[..., Any]]:
    base = worker_url.rstrip("/")
    catalog_url = f"{base}/.well-known/nexus402.json"
    response = client._http.get(catalog_url, timeout=30) if client._http is not None else httpx.get(catalog_url, timeout=30)
    catalog = response.json()
    tools: list[Callable[..., Any]] = []
    for service in catalog.get("services") or []:
        name = str(service.get("name") or "")
        if not name:
            continue
        tools.append(_tool(client, base, name, str(service.get("input") or f"Paid Nexus402 {name}")))
    return tools


def _tool(client: NexusClient, worker_url: str, name: str, description: str) -> Callable[..., Any]:
    def call(prompt: str) -> Any:
        paid = client.fetch402(f"{worker_url}/api/v1/compute", json={"prompt": prompt, "service": name})
        return {"data": paid.data, "payment": None if paid.payment is None else paid.payment.model_dump()}

    call.__name__ = name
    call.__doc__ = description
    return call
