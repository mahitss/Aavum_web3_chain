from __future__ import annotations

import asyncio
import time
from typing import Any, Callable

import httpx
from pydantic import BaseModel, ConfigDict

from nexus402.protocol import (
    assert_challenge,
    decode_challenge,
    decode_header,
    deterministic_idempotency_key,
    echo_extensions,
    encode_header,
    entitlement_proof,
    lock_task_escrow,
    traceparent,
)
from eth_account import Account

LockFn = Callable[[dict[str, Any]], dict[str, str]]


class NexusPayment(BaseModel):
    model_config = ConfigDict(populate_by_name=True)
    task_id: str
    amount_tusd8: str
    lock_tx_hash: str
    claim_tx_hash: str | None = None
    explorer_url: str


class NexusResponse(BaseModel):
    data: Any
    payment: NexusPayment | None = None


class NexusClient:
    def __init__(
        self,
        rpc_url: str,
        escrow_address: str,
        principal_address: str,
        agent_private_key: str,
        max_per_task_amount: int,
        lock_escrow: LockFn | None = None,
        http_client: httpx.Client | None = None,
    ) -> None:
        self.rpc_url = rpc_url
        self.escrow_address = escrow_address
        self.principal_address = principal_address
        self.agent_private_key = agent_private_key
        self.max_per_task_amount = max_per_task_amount
        self._lock = lock_escrow
        self._http = http_client

    def fetch402(
        self,
        url: str,
        method: str = "POST",
        json: Any = None,
        idempotency_key: str | None = None,
    ) -> NexusResponse:
        body, headers, key = _request_parts(method, url, json, idempotency_key)
        first = self._send(method, url, headers, body)
        return self._finish(url, method, body, headers, key, first)

    def fetch_entitlement(self, worker_url: str, task_id: str) -> dict[str, Any]:
        proof = entitlement_proof(self.agent_private_key, task_id, int(time.time()))
        response = self._send(
            "GET",
            f"{worker_url.rstrip('/')}/api/v1/entitlements/{task_id}",
            {"X-Nexus402-Auth": proof, "traceparent": traceparent()},
            b"",
        )
        payload = response.json()
        if response.status_code >= 400:
            raise RuntimeError(payload.get("error") if isinstance(payload, dict) else f"entitlement request failed ({response.status_code})")
        return payload

    def _send(self, method: str, url: str, headers: dict[str, str], body: bytes) -> httpx.Response:
        client = self._http or httpx.Client(timeout=90)
        own = self._http is None
        try:
            return client.request(method, url, headers=headers, content=body)
        finally:
            if own:
                client.close()

    def _finish(self, url: str, method: str, body: bytes, headers: dict[str, str], key: str, first: httpx.Response) -> NexusResponse:
        if first.status_code != 402:
            return NexusResponse(data=_payload(first), payment=None)
        challenge = decode_challenge(first.headers.get("PAYMENT-REQUIRED"))
        assert_challenge(challenge, self.max_per_task_amount)
        locked = self._lock_escrow(challenge)
        signature = encode_header(
            {
                "x402Version": 2,
                "taskId": locked["task_id"],
                "lockTxHash": locked["lock_tx_hash"],
                "agentKey": Account.from_key(self.agent_private_key).address,
                "principal": self.principal_address,
                "extensions": echo_extensions(challenge["extensions"], key, locked["task_id"]),
            }
        )
        paid_headers = dict(headers)
        paid_headers["PAYMENT-SIGNATURE"] = signature
        second = self._send(method, url, paid_headers, body)
        payment_header = second.headers.get("PAYMENT-RESPONSE")
        decoded = decode_header(payment_header) if payment_header else {}
        claim = decoded.get("claimTxHash") or decoded.get("transaction")
        explorer = decoded.get("explorerUrl") or f"https://explorer-test.qday.info/tx/{locked['lock_tx_hash']}"
        return NexusResponse(
            data=_payload(second),
            payment=NexusPayment(
                task_id=locked["task_id"],
                amount_tusd8=str(challenge["amount"]),
                lock_tx_hash=locked["lock_tx_hash"],
                claim_tx_hash=claim if isinstance(claim, str) and claim.startswith("0x") else None,
                explorer_url=explorer,
            ),
        )

    def _lock_escrow(self, challenge: dict[str, Any]) -> dict[str, str]:
        if self._lock is not None:
            return self._lock(challenge)
        return lock_task_escrow(self.rpc_url, self.escrow_address, self.principal_address, self.agent_private_key, challenge)


class AsyncNexusClient:
    def __init__(
        self,
        rpc_url: str,
        escrow_address: str,
        principal_address: str,
        agent_private_key: str,
        max_per_task_amount: int,
        lock_escrow: LockFn | None = None,
        http_client: httpx.AsyncClient | None = None,
    ) -> None:
        self._sync = NexusClient(
            rpc_url,
            escrow_address,
            principal_address,
            agent_private_key,
            max_per_task_amount,
            lock_escrow,
        )
        self._http = http_client

    async def fetch402(
        self,
        url: str,
        method: str = "POST",
        json: Any = None,
        idempotency_key: str | None = None,
    ) -> NexusResponse:
        body, headers, key = _request_parts(method, url, json, idempotency_key)
        first = await self._send(method, url, headers, body)
        if first.status_code != 402:
            return NexusResponse(data=_payload(first), payment=None)
        challenge = decode_challenge(first.headers.get("PAYMENT-REQUIRED"))
        assert_challenge(challenge, self._sync.max_per_task_amount)
        locked = await asyncio.to_thread(self._sync._lock_escrow, challenge)
        signature = encode_header(
            {
                "x402Version": 2,
                "taskId": locked["task_id"],
                "lockTxHash": locked["lock_tx_hash"],
                "agentKey": Account.from_key(self._sync.agent_private_key).address,
                "principal": self._sync.principal_address,
                "extensions": echo_extensions(challenge["extensions"], key, locked["task_id"]),
            }
        )
        paid_headers = dict(headers)
        paid_headers["PAYMENT-SIGNATURE"] = signature
        second = await self._send(method, url, paid_headers, body)
        return _paid_response(challenge, locked, second)

    async def fetch_entitlement(self, worker_url: str, task_id: str) -> dict[str, Any]:
        proof = entitlement_proof(self._sync.agent_private_key, task_id, int(time.time()))
        response = await self._send(
            "GET",
            f"{worker_url.rstrip('/')}/api/v1/entitlements/{task_id}",
            {"X-Nexus402-Auth": proof, "traceparent": traceparent()},
            b"",
        )
        payload = response.json()
        if response.status_code >= 400:
            raise RuntimeError(payload.get("error") if isinstance(payload, dict) else f"entitlement request failed ({response.status_code})")
        return payload

    async def _send(self, method: str, url: str, headers: dict[str, str], body: bytes) -> httpx.Response:
        client = self._http or httpx.AsyncClient(timeout=90)
        own = self._http is None
        try:
            return await client.request(method, url, headers=headers, content=body)
        finally:
            if own:
                await client.aclose()


def _paid_response(challenge: dict[str, Any], locked: dict[str, str], second: httpx.Response) -> NexusResponse:
    payment_header = second.headers.get("PAYMENT-RESPONSE")
    decoded = decode_header(payment_header) if payment_header else {}
    claim = decoded.get("claimTxHash") or decoded.get("transaction")
    explorer = decoded.get("explorerUrl") or f"https://explorer-test.qday.info/tx/{locked['lock_tx_hash']}"
    return NexusResponse(
        data=_payload(second),
        payment=NexusPayment(
            task_id=locked["task_id"],
            amount_tusd8=str(challenge["amount"]),
            lock_tx_hash=locked["lock_tx_hash"],
            claim_tx_hash=claim if isinstance(claim, str) and claim.startswith("0x") else None,
            explorer_url=explorer,
        ),
    )


def _request_parts(method: str, url: str, payload: Any, idempotency_key: str | None) -> tuple[bytes, dict[str, str], str]:
    import json

    body = b"" if payload is None else json.dumps(payload, separators=(",", ":")).encode()
    key = idempotency_key or deterministic_idempotency_key(method, url, body)
    headers = {
        "content-type": "application/json",
        "Idempotency-Key": key,
        "traceparent": traceparent(),
    }
    return body, headers, key


def _payload(response: httpx.Response) -> Any:
    if not response.content:
        return None
    content_type = response.headers.get("content-type", "")
    if "json" in content_type or response.content[:1] in (b"{", b"["):
        return response.json()
    return response.text
