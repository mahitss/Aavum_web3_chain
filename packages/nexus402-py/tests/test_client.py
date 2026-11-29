import asyncio
import base64
import json

import httpx
from eth_account import Account

from nexus402 import NexusClient
from nexus402.client import AsyncNexusClient
from nexus402.protocol import decode_header
from nexus402.tools import create_callable_tools

TUSD8 = "0x456569838f1d43009A91ebA4263147Afd7233483"
TASK = "0x" + "ab" * 32
LOCK = "0x" + "11" * 32
CLAIM = "0x" + "22" * 32


def challenge() -> str:
    body = {
        "x402Version": 2,
        "accepts": [
            {
                "scheme": "nexus-escrow-v1",
                "network": "eip155:44005",
                "asset": TUSD8,
                "amount": "250000",
                "payTo": "0x1111111111111111111111111111111111111111",
                "taskHash": "0x" + "cd" * 32,
                "timeoutBlocks": 50,
            }
        ],
        "extensions": {"nexus402-escrow": {"network": "eip155:44005", "asset": TUSD8}, "marker": "keep"},
    }
    return base64.b64encode(json.dumps(body).encode()).decode()


def payment() -> str:
    body = {"claimTxHash": CLAIM, "explorerUrl": f"https://explorer-test.qday.info/tx/{CLAIM}", "success": True}
    return base64.b64encode(json.dumps(body).encode()).decode()


def handler(request: httpx.Request) -> httpx.Response:
    assert request.headers["traceparent"].count("-") == 3
    if request.headers.get("payment-signature"):
        signed = decode_header(request.headers["payment-signature"])
        assert signed["extensions"]["marker"] == "keep"
        assert signed["extensions"]["idempotencyKey"] == request.headers["idempotency-key"]
        assert signed["extensions"]["nexus402-escrow"]["asset"].lower() == TUSD8.lower()
        return httpx.Response(200, json={"result": "ok"}, headers={"PAYMENT-RESPONSE": payment()})
    return httpx.Response(402, headers={"PAYMENT-REQUIRED": challenge()})


def client() -> tuple[NexusClient, list[int]]:
    calls: list[int] = []

    def lock(_challenge: dict) -> dict[str, str]:
        calls.append(_challenge["amount"])
        return {"task_id": TASK, "lock_tx_hash": LOCK}

    http = httpx.Client(transport=httpx.MockTransport(handler))
    nexus = NexusClient(
        rpc_url="https://rpc-test.qday.info",
        escrow_address="0x2222222222222222222222222222222222222222",
        principal_address="0x3333333333333333333333333333333333333333",
        agent_private_key=Account.create().key.hex(),
        max_per_task_amount=1_000_000,
        lock_escrow=lock,
        http_client=http,
    )
    return nexus, calls


def test_fetch402_locks_once_and_echoes_extensions() -> None:
    nexus, calls = client()
    first = nexus.fetch402("http://worker.test/api/v1/compute", json={"prompt": "hello", "service": "ai_synthesis"})
    second = nexus.fetch402("http://worker.test/api/v1/compute", json={"prompt": "hello", "service": "ai_synthesis"})
    assert first.data == {"result": "ok"}
    assert first.payment is not None
    assert first.payment.task_id == TASK
    assert first.payment.amount_tusd8 == "250000"
    assert calls == [250000, 250000]
    seen: list[str] = []

    def capture(request: httpx.Request) -> httpx.Response:
        seen.append(request.headers["idempotency-key"])
        return handler(request)

    nexus._http.close()
    nexus._http = httpx.Client(transport=httpx.MockTransport(capture))
    nexus.fetch402("http://worker.test/api/v1/compute", json={"prompt": "hello", "service": "ai_synthesis"})
    nexus.fetch402("http://worker.test/api/v1/compute", json={"prompt": "hello", "service": "ai_synthesis"})
    assert seen[0] == seen[1]
    assert second.payment is not None
    nexus._http.close()


def test_spend_cap_rejects_before_lock() -> None:
    nexus, calls = client()
    nexus.max_per_task_amount = 1
    try:
        nexus.fetch402("http://worker.test/api/v1/compute", json={"prompt": "hello"})
    except RuntimeError as error:
        assert "max_per_task_amount" in str(error)
    else:
        raise AssertionError("spend cap was not enforced")
    assert calls == []
    nexus._http.close()


def test_async_fetch402_and_tools() -> None:
    calls: list[int] = []

    def lock(_challenge: dict) -> dict[str, str]:
        calls.append(1)
        return {"task_id": TASK, "lock_tx_hash": LOCK}

    http = httpx.AsyncClient(transport=httpx.MockTransport(handler))
    nexus = AsyncNexusClient(
        rpc_url="https://rpc-test.qday.info",
        escrow_address="0x2222222222222222222222222222222222222222",
        principal_address="0x3333333333333333333333333333333333333333",
        agent_private_key=Account.create().key.hex(),
        max_per_task_amount=1_000_000,
        lock_escrow=lock,
        http_client=http,
    )
    paid = asyncio.run(fetch_and_close(nexus, http))
    assert paid.payment is not None and paid.payment.lock_tx_hash == LOCK
    assert calls == [1]

    def catalog(request: httpx.Request) -> httpx.Response:
        if request.url.path.endswith("nexus402.json"):
            return httpx.Response(200, json={"services": [{"name": "web_brief", "input": "public https URL"}]})
        return handler(request)

    sync, _ = client()
    sync._http.close()
    sync._http = httpx.Client(transport=httpx.MockTransport(catalog))
    tools = create_callable_tools(sync, "http://worker.test")
    assert tools[0].__name__ == "web_brief"
    assert "URL" in (tools[0].__doc__ or "")
    sync._http.close()


async def fetch_and_close(nexus: AsyncNexusClient, http: httpx.AsyncClient):
    try:
        return await nexus.fetch402("http://worker.test/api/v1/compute", json={"prompt": "hello"})
    finally:
        await http.aclose()
