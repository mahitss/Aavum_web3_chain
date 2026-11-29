from __future__ import annotations

import base64
import hashlib
import json
import secrets
from typing import Any

from eth_account import Account
from eth_account.messages import encode_defunct
from web3 import Web3

TUSD8 = "0x456569838f1d43009A91ebA4263147Afd7233483"
NETWORK = "eip155:44005"
SERVER_EXTENSIONS = {
    "nexus402-escrow": {"network": NETWORK, "asset": TUSD8},
    "erc8004-passport": {"standard": "ERC-8004"},
    "erc8183-evaluator": {"scheme": "auth-capture"},
}

ESCROW_ABI = [
    {
        "type": "function",
        "name": "lockTaskEscrow",
        "stateMutability": "nonpayable",
        "inputs": [
            {"name": "principal", "type": "address"},
            {"name": "worker", "type": "address"},
            {"name": "amount", "type": "uint256"},
            {"name": "durationBlocks", "type": "uint256"},
            {"name": "taskHash", "type": "bytes32"},
        ],
        "outputs": [{"name": "taskId", "type": "bytes32"}],
    },
    {
        "type": "event",
        "name": "TaskEscrowLocked",
        "inputs": [
            {"name": "taskId", "type": "bytes32", "indexed": True},
            {"name": "principal", "type": "address", "indexed": True},
            {"name": "worker", "type": "address", "indexed": True},
            {"name": "amount", "type": "uint256", "indexed": False},
            {"name": "deadline", "type": "uint256", "indexed": False},
        ],
    },
]


def traceparent() -> str:
    return f"00-{secrets.token_hex(16)}-{secrets.token_hex(8)}-01"


def deterministic_idempotency_key(method: str, url: str, body: bytes) -> str:
    digest = hashlib.sha256(b"nexus402-idempotency:" + method.encode() + b"\n" + url.encode() + b"\n" + body).digest()
    raw = bytearray(digest[:16])
    raw[6] = (raw[6] & 0x0F) | 0x40
    raw[8] = (raw[8] & 0x3F) | 0x80
    text = raw.hex()
    return f"{text[0:8]}-{text[8:12]}-{text[12:16]}-{text[16:20]}-{text[20:32]}"


def encode_header(value: Any) -> str:
    return base64.b64encode(json.dumps(value, separators=(",", ":")).encode()).decode()


def decode_header(value: str) -> Any:
    return json.loads(base64.b64decode(value))


def echo_extensions(advertised: dict[str, Any] | None, idempotency_key: str, task_id: str) -> dict[str, Any]:
    out = dict(advertised or {})
    for key, value in SERVER_EXTENSIONS.items():
        out.setdefault(key, value)
    out.setdefault("idempotencyKey", idempotency_key)
    out.setdefault("delegationDigest", Web3.keccak(text=task_id).hex())
    if advertised:
        out.update(advertised)
    return out


def decode_challenge(header: str | None) -> dict[str, Any]:
    if not header:
        raise RuntimeError("402 response is missing PAYMENT-REQUIRED")
    envelope = decode_header(header)
    accepts = envelope.get("accepts") or []
    accepted = next((item for item in accepts if item.get("scheme") == "nexus-escrow-v1"), None)
    if accepted is None and accepts:
        accepted = accepts[0]
    if not accepted or envelope.get("x402Version") != 2:
        raise RuntimeError("unsupported x402 payment challenge")
    return {
        "scheme": str(accepted.get("scheme") or ""),
        "network": str(accepted.get("network") or ""),
        "asset": str(accepted.get("asset") or ""),
        "amount": int(accepted.get("amount") or 0),
        "pay_to": str(accepted.get("payTo") or ""),
        "task_hash": str(accepted.get("taskHash") or ""),
        "timeout_blocks": int(accepted.get("timeoutBlocks") or 50),
        "extensions": envelope.get("extensions") if isinstance(envelope.get("extensions"), dict) else {},
    }


def assert_challenge(challenge: dict[str, Any], max_per_task_amount: int) -> None:
    if challenge["network"] != NETWORK:
        raise RuntimeError(f"unsupported network {challenge['network']}")
    if challenge["asset"].lower() != TUSD8.lower():
        raise RuntimeError("unsupported settlement asset")
    if challenge["scheme"] != "nexus-escrow-v1":
        raise RuntimeError(f"unsupported scheme {challenge['scheme']}")
    if challenge["amount"] > max_per_task_amount:
        raise RuntimeError(f"amount {challenge['amount']} exceeds max_per_task_amount {max_per_task_amount}")


def entitlement_proof(private_key: str, task_id: str, timestamp: int) -> str:
    account = Account.from_key(private_key)
    signed = Account.sign_message(encode_defunct(text=f"Nexus402 entitlement\n{task_id}\n{timestamp}"), private_key)
    payload = {"wallet": account.address, "timestamp": timestamp, "signature": as_hex(signed.signature)}
    return encode_header(payload)


def as_hex(value: bytes | str) -> str:
    if isinstance(value, str):
        return value if value.startswith("0x") else "0x" + value
    text = value.hex()
    return text if text.startswith("0x") else "0x" + text


def lock_task_escrow(
    rpc_url: str,
    escrow_address: str,
    principal_address: str,
    agent_private_key: str,
    challenge: dict[str, Any],
) -> dict[str, str]:
    w3 = Web3(Web3.HTTPProvider(rpc_url, request_kwargs={"timeout": 60}))
    account = Account.from_key(agent_private_key)
    escrow = Web3.to_checksum_address(escrow_address)
    contract = w3.eth.contract(address=escrow, abi=ESCROW_ABI)
    tx = contract.functions.lockTaskEscrow(
        Web3.to_checksum_address(principal_address),
        Web3.to_checksum_address(challenge["pay_to"]),
        challenge["amount"],
        challenge["timeout_blocks"],
        challenge["task_hash"],
    ).build_transaction(
        {
            "from": account.address,
            "nonce": w3.eth.get_transaction_count(account.address),
            "chainId": 44005,
        }
    )
    signed = account.sign_transaction(tx)
    raw = getattr(signed, "raw_transaction", None)
    if raw is None:
        raw = signed.rawTransaction
    sent = w3.eth.send_raw_transaction(raw)
    receipt = w3.eth.wait_for_transaction_receipt(sent)
    events = contract.events.TaskEscrowLocked()
    for log in receipt["logs"]:
        if str(log["address"]).lower() != escrow.lower():
            continue
        try:
            decoded = events.process_log(log)
        except Exception:
            continue
        task_id = decoded["args"]["taskId"]
        return {"task_id": as_hex(task_id), "lock_tx_hash": as_hex(sent)}
    raise RuntimeError("TaskEscrowLocked was not found in the lock receipt")
