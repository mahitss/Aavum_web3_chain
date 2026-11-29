#!/usr/bin/env bash
# Rotate the orchestrator session key. This broadcasts only when the principal key and escrow are set.
set -eu

: "${PRINCIPAL_PRIVATE_KEY:?PRINCIPAL_PRIVATE_KEY is unset}"
: "${NEXUS_ESCROW_ADDRESS:?NEXUS_ESCROW_ADDRESS is unset}"
: "${ADMIN_API_TOKEN:?ADMIN_API_TOKEN is unset}"
: "${ORCHESTRATOR_URL:?ORCHESTRATOR_URL is unset}"
RPC="${AEVUM_RPC_URL:-https://rpc-test.qday.info}"
HOURLY="${HOURLY_LIMIT:-10000000}"
PER_TASK="${PER_TASK_LIMIT:-1000000}"

command -v cast >/dev/null 2>&1 || {
  echo "cast is required to register and revoke the session" >&2
  exit 1
}

NEW_KEY="0x$(openssl rand -hex 32)"
NEW_ADDR="$(cast wallet address --private-key "${NEW_KEY}")"
PRINCIPAL="$(cast wallet address --private-key "${PRINCIPAL_PRIVATE_KEY}")"
OLD_ADDR="$(curl -fsS -H "Authorization: Bearer ${ADMIN_API_TOKEN}" "${ORCHESTRATOR_URL%/}/api/admin/keys" | sed -n 's/.*"active":"\(0x[0-9a-fA-F]*\)".*/\1/p')"
if [ -z "${OLD_ADDR}" ]; then
  echo "orchestrator did not report an active key" >&2
  exit 1
fi

NONCE="$(cast call "${NEXUS_ESCROW_ADDRESS}" "nonces(address)(uint256)" "${PRINCIPAL}" --rpc-url "${RPC}")"
DOMAIN="$(cast call "${NEXUS_ESCROW_ADDRESS}" "domainSeparator()(bytes32)" --rpc-url "${RPC}")"
NOW="$(cast block latest --rpc-url "${RPC}" --field timestamp 2>/dev/null || date +%s)"
EXPIRES="$((NOW + 2592000))"
TYPEHASH="$(cast keccak "SessionAuthorization(address principal,address agentKey,uint256 hourlyLimit,uint256 perTaskLimit,uint256 expiresAt,uint256 nonce)")"
STRUCT="$(cast abi-encode "f(bytes32,address,address,uint256,uint256,uint256,uint256)" "${TYPEHASH}" "${PRINCIPAL}" "${NEW_ADDR}" "${HOURLY}" "${PER_TASK}" "${EXPIRES}" "${NONCE}")"
STRUCT_HASH="$(cast keccak "${STRUCT}")"
DIGEST="$(cast keccak "$(printf '1901' | sed 's/^/0x/')${DOMAIN#0x}${STRUCT_HASH#0x}")"
SIG="$(cast wallet sign --private-key "${PRINCIPAL_PRIVATE_KEY}" --no-hash "${DIGEST}")"
V="$((16#${SIG:128:2}))"
if [ "${V}" -lt 27 ]; then
  V="$((V + 27))"
fi
R="0x${SIG:2:64}"
S="0x${SIG:66:64}"

cast send "${NEXUS_ESCROW_ADDRESS}" \
  "registerSessionWithSig(address,address,uint256,uint256,uint256,uint8,bytes32,bytes32)" \
  "${PRINCIPAL}" "${NEW_ADDR}" "${HOURLY}" "${PER_TASK}" "${EXPIRES}" "${V}" "${R}" "${S}" \
  --private-key "${PRINCIPAL_PRIVATE_KEY}" --rpc-url "${RPC}" >/dev/null

curl -fsS -X POST "${ORCHESTRATOR_URL%/}/api/admin/keys/rotate" \
  -H "Authorization: Bearer ${ADMIN_API_TOKEN}" \
  -H "content-type: application/json" \
  -d "{\"agentKey\":\"${NEW_ADDR}\",\"privateKey\":\"${NEW_KEY}\"}" >/dev/null

i=0
while [ "${i}" -lt 60 ]; do
  PENDING="$(curl -fsS -H "Authorization: Bearer ${ADMIN_API_TOKEN}" "${ORCHESTRATOR_URL%/}/api/admin/keys" | sed -n 's/.*"drainingPending":\([0-9]*\).*/\1/p')"
  if [ "${PENDING}" = "0" ]; then
    break
  fi
  i=$((i + 1))
  sleep 2
done
if [ "${i}" -ge 60 ]; then
  echo "draining key still has pending tasks; old key was not revoked" >&2
  exit 1
fi

cast send "${NEXUS_ESCROW_ADDRESS}" "emergencyRevokeSession(address)" "${OLD_ADDR}" \
  --private-key "${PRINCIPAL_PRIVATE_KEY}" --rpc-url "${RPC}" >/dev/null
echo "rotated ${OLD_ADDR} -> ${NEW_ADDR}"
