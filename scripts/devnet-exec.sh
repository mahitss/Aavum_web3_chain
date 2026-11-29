#!/bin/sh
# Wait for the bootstrap env file, then exec the service binary.
set -eu

ENV_FILE="${DEVNET_ENV:-/devnet/addresses.env}"
i=0
while [ ! -s "${ENV_FILE}" ]; do
  i=$((i + 1))
  if [ "${i}" -gt 180 ]; then
    echo "devnet env was not written: ${ENV_FILE}" >&2
    exit 1
  fi
  sleep 1
done

set -a
# shellcheck disable=SC1090
. "${ENV_FILE}"
set +a

case "${NEXUS_DEVNET_ROLE:-}" in
  alpha)
    export WORKER_PRIVATE_KEY="${WORKER_ALPHA_PRIVATE_KEY}"
    export SUB_WORKER_URL="${SUB_WORKER_URL:-http://agent-worker-beta:8080}"
    export SUB_PRINCIPAL_ADDRESS="${SUB_PRINCIPAL_ADDRESS:-${PRINCIPAL_ADDRESS}}"
    ;;
  beta)
    export WORKER_PRIVATE_KEY="${WORKER_BETA_PRIVATE_KEY}"
    ;;
esac

exec "$@"
