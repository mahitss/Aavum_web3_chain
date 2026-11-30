#!/usr/bin/env bash
# Encrypt and check Nexus402 SQLite snapshots. This does not broadcast a transaction.
set -eu
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT/agent-orchestrator"
exec go run ./cmd/nexus-backup "$@"
