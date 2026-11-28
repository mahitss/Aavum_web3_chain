import json
import os
import sys
import time
import calendar
import urllib.error
import urllib.request


def fetch(url: str):
    request = urllib.request.Request(url)
    try:
        with urllib.request.urlopen(request, timeout=15) as response:
            return response.status, response.read()
    except urllib.error.HTTPError as exc:
        return exc.code, exc.read()


def metric(text: str, name: str, status=None) -> str:
    for line in text.splitlines():
        if line.startswith("#") or not line.startswith(name):
            continue
        if status and f'status="{status}"' not in line:
            continue
        return line.rsplit(" ", 1)[-1]
    return "0"


def percentile(values: list[float], rank: float) -> str:
    if not values:
        return "not enough samples"
    ordered = sorted(values)
    index = min(len(ordered) - 1, max(0, round((len(ordered) - 1) * rank)))
    return str(int(ordered[index]))


def main() -> None:
    orchestrator = os.environ.get("LIVE_ORCHESTRATOR_URL", "").strip().rstrip("/")
    worker = os.environ.get("LIVE_WORKER_URL", "").strip().rstrip("/")
    lines = ["# Nexus402 judging digest", ""]
    if not orchestrator or not worker:
        lines.append("LIVE_ORCHESTRATOR_URL or LIVE_WORKER_URL is unset. No live counters were read.")
        write("\n".join(lines) + "\n")
        sys.exit(1)

    status, raw = fetch(f"{orchestrator}/metrics")
    if status != 200:
        lines.append(f"Orchestrator /metrics returned HTTP {status}.")
        write("\n".join(lines) + "\n")
        sys.exit(1)
    metrics = raw.decode()
    worker_status, worker_raw = fetch(f"{worker}/metrics")
    worker_metrics = worker_raw.decode() if worker_status == 200 else ""

    now = int(time.time())
    day = now - 24 * 3600
    ledger_status, ledger_raw = fetch(f"{orchestrator}/api/ledger/onchain")
    events = []
    if ledger_status == 200:
        body = json.loads(ledger_raw.decode() or "{}")
        events = body.get("events") or []
    recent = [event for event in events if int(event.get("timestamp") or 0) >= day]
    settled = sum(1 for event in recent if event.get("event") == "TaskCompleted")
    refunded = sum(1 for event in recent if event.get("event") == "TaskRefunded")
    slashed = sum(1 for event in recent if event.get("event") in {"TaskRejected", "EVALUATOR_REJECTED"})

    jobs_status, jobs_raw = fetch(f"{orchestrator}/api/jobs?limit=500")
    latencies: list[float] = []
    failed_jobs = 0
    if jobs_status == 200:
        jobs = json.loads(jobs_raw.decode() or "[]")
        if isinstance(jobs, list):
            for job in jobs:
                created = parse_time(job.get("created_at"))
                settled_at = parse_time(job.get("settled_at"))
                if created and created >= day and job.get("event") == "EVALUATOR_REJECTED":
                    slashed += 1
                if job.get("status") == "FAILED" and created and created >= day:
                    failed_jobs += 1
                if created and settled_at and settled_at >= created and created >= day:
                    latencies.append((settled_at - created) * 1000)

    sandbox_status, sandbox_raw = fetch(f"{orchestrator}/api/sandbox/status")
    sandbox = json.loads(sandbox_raw.decode() or "{}") if sandbox_status == 200 else {}

    lines.extend(
        [
            f"Window: last 24 hours ending {time.strftime('%Y-%m-%dT%H:%M:%SZ', time.gmtime(now))}",
            "",
            "| Counter | Value |",
            "|---|---|",
            f"| Settled tasks | {settled} |",
            f"| Refunded tasks | {refunded} |",
            f"| Evaluator-slashed tasks | {slashed} |",
            f"| In-memory failed jobs | {failed_jobs} |",
            f"| tUSD8 volume base units | {metric(metrics, 'nexus402_tusd8_volume_units')} |",
            f"| Orchestrator tQDAY | {metric(metrics, 'nexus402_wallet_gas_balance_tqday')} |",
            f"| Worker tQDAY | {metric(worker_metrics, 'nexus402_wallet_gas_balance_tqday') if worker_metrics else 'worker /metrics unavailable'} |",
            f"| Sandbox principal tUSD8 base units | {sandbox.get('principalTusd8Balance', 'unread')} |",
            f"| Sandbox agent gas wei | {sandbox.get('agentGasBalance', 'unread')} |",
            "| Session expiry days | not exposed by /api/sandbox/status |",
            f"| p50 settlement latency ms | {percentile(latencies, 0.50)} |",
            f"| p95 settlement latency ms | {percentile(latencies, 0.95)} |",
            "| 5xx responses | not exported by /metrics |",
            "",
            "The chain indexer currently records SessionAuthorized, SessionRevoked, TaskEscrowLocked, TaskCompleted, and TaskRefunded. Evaluator slashes are counted from in-memory jobs when that event is still in the 500-job ring.",
        ]
    )
    write("\n".join(lines) + "\n")


def parse_time(value: object):
    if not isinstance(value, str) or not value:
        return None
    stamp = value.replace("Z", "")
    if "." in stamp:
        stamp = stamp.split(".", 1)[0]
    try:
        parsed = time.strptime(stamp, "%Y-%m-%dT%H:%M:%S")
    except ValueError:
        return None
    return float(calendar.timegm(parsed))


def write(text: str) -> None:
    path = os.environ.get("GITHUB_STEP_SUMMARY")
    if path:
        with open(path, "a", encoding="utf-8") as handle:
            handle.write(text)
    sys.stdout.write(text)


if __name__ == "__main__":
    main()
