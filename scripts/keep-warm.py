import json
import os
import sys
import urllib.error
import urllib.request


def need(name: str) -> str:
    value = os.environ.get(name, "").strip().rstrip("/")
    if not value:
        print(f"FAIL {name} repository variable is unset", file=sys.stderr)
        sys.exit(1)
    return value


def request(method: str, url: str, timeout: int = 15) -> tuple[int, bytes]:
    req = urllib.request.Request(url, method=method)
    try:
        with urllib.request.urlopen(req, timeout=timeout) as response:
            return response.status, response.read()
    except urllib.error.HTTPError as exc:
        return exc.code, exc.read()


def expect_ok(name: str, status: int) -> None:
    if status != 200:
        print(f"FAIL {name} returned HTTP {status}", file=sys.stderr)
        sys.exit(1)
    print(f"PASS {name} HTTP 200")


def main() -> None:
    worker = need("LIVE_WORKER_URL")
    orchestrator = need("LIVE_ORCHESTRATOR_URL")
    frontend = need("LIVE_FRONTEND_URL")

    status, _ = request("GET", f"{worker}/health")
    expect_ok("worker /health", status)
    status, _ = request("GET", f"{orchestrator}/health")
    expect_ok("orchestrator /health", status)

    status, raw = request("GET", f"{orchestrator}/api/sandbox/status")
    expect_ok("sandbox status", status)
    body = json.loads(raw.decode() or "{}")
    if body.get("sessionActive") is not True:
        print("FAIL sessionActive is not true", file=sys.stderr)
        sys.exit(1)
    print("PASS sessionActive true")

    tusd = str(body.get("principalTusd8Balance", "0"))
    gas = str(body.get("agentGasBalance", "0"))
    tusd_units = int(round(float(tusd) * 1_000_000)) if "." in tusd else int(tusd)
    gas_wei = int(round(float(gas) * 10**18)) if "." in gas else int(gas)
    if tusd_units < 2_000_000:
        print(f"FAIL principal tUSD8 below 2.00 ({tusd})", file=sys.stderr)
        sys.exit(1)
    print(f"PASS principal tUSD8 runway {tusd}")
    if gas_wei < 5 * 10**16:
        print(f"FAIL agent tQDAY below 0.05 ({gas})", file=sys.stderr)
        sys.exit(1)
    print(f"PASS agent tQDAY runway {gas}")

    status, _ = request("HEAD", frontend)
    expect_ok("frontend", status)


if __name__ == "__main__":
    main()
