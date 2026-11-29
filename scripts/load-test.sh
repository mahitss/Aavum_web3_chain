#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
go run ./scripts/load-test.go --mode=voucher-burst --concurrency=10 --requests=50
go run ./scripts/load-test.go --mode=escrow-parallel --concurrency=5
