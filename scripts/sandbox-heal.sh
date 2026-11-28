#!/usr/bin/env bash
# Restore a drained or revoked sandbox session. --dry-run only reads chain state.
set -u

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
if [[ -f "${ROOT}/.env" ]]; then
  set -a
  # shellcheck disable=SC1091
  source "${ROOT}/.env"
  set +a
fi

DRY=0
if [[ "${1:-}" == "--dry-run" ]]; then
  DRY=1
fi

RPC="${AEVUM_RPC_URL:-https://rpc-test.qday.info}"
TUSD8="${TUSD8_ADDRESS:-0x456569838f1d43009A91ebA4263147Afd7233483}"
ESCROW="${NEXUS_ESCROW_ADDRESS:-}"
PRINCIPAL="${PRINCIPAL_ADDRESS:-}"
AGENT="${ORCHESTRATOR_AGENT_ADDRESS:-}"
WORKER="${WORKER_ADDRESS:-}"
EVALUATOR="${EVALUATOR_ADDRESS:-}"
ORCH="${RENDER_ORCHESTRATOR_URL:-${LIVE_ORCHESTRATOR_URL:-${ORCHESTRATOR_URL:-}}}"
ORCH="${ORCH%/}"
MIN_ALLOWANCE=50000000
APPROVE_AMOUNT=100000000
MIN_TUSD8=50000000
MIN_GAS=50000000000000000
HOUR_LIMIT="${HOURLY_LIMIT:-10000000}"
TASK_LIMIT="${PER_TASK_LIMIT:-1000000}"

if command -v cast >/dev/null 2>&1; then
  CAST=(cast)
elif [[ -x "${HOME}/.foundry/bin/cast" ]]; then
  CAST=("${HOME}/.foundry/bin/cast")
elif [[ -x "${USERPROFILE}/.foundry/bin/cast.exe" ]]; then
  CAST=("${USERPROFILE}/.foundry/bin/cast.exe")
else
  CAST=()
fi

chain_id="$(curl -sS -m 15 -H 'content-type: application/json' -d '{"jsonrpc":"2.0","id":1,"method":"eth_chainId","params":[]}' "${RPC}" || true)"
if [[ "${chain_id}" != *'"result":"0xabe5"'* && "${chain_id}" != *'"result":"0xABE5"'* ]]; then
  printf 'FAIL  Aevum RPC did not return chain id 44005 (%s)\n' "${RPC}"
  exit 1
fi
printf '[OK] RPC %s chain id 44005\n' "${RPC}"

flag_amount() {
  local label="$1"
  local value="$2"
  local minimum="$3"
  local unit="$4"
  if [[ -z "${value}" || "${value}" == "unset" ]]; then
    printf '[NOT CONFIGURED] %s\n' "${label}"
    return
  fi
  if node -e "process.exit(BigInt(process.argv[1]) >= BigInt(process.argv[2]) ? 0 : 1)" "${value}" "${minimum}"; then
    printf '[OK] %s %s %s\n' "${label}" "${value}" "${unit}"
  else
    printf '[TOP-UP REQUIRED] %s %s %s\n' "${label}" "${value}" "${unit}"
  fi
}

first_word() { printf '%s\n' "$1" | awk 'NR==1 { print $1 }'; }

balance_of() {
  local who="$1"
  if [[ -z "${who}" || ${#CAST[@]} -eq 0 ]]; then
    printf 'unset'
    return
  fi
  first_word "$("${CAST[@]}" call "${TUSD8}" "balanceOf(address)(uint256)" "${who}" --rpc-url "${RPC}" 2>/dev/null || true)"
}

native_of() {
  local who="$1"
  if [[ -z "${who}" || ${#CAST[@]} -eq 0 ]]; then
    printf 'unset'
    return
  fi
  first_word "$("${CAST[@]}" balance "${who}" --rpc-url "${RPC}" 2>/dev/null || true)"
}

if [[ -z "${AGENT}" && -n "${ORCHESTRATOR_AGENT_PRIVATE_KEY:-}" && ${#CAST[@]} -gt 0 ]]; then
  AGENT="$("${CAST[@]}" wallet address --private-key "${ORCHESTRATOR_AGENT_PRIVATE_KEY}" 2>/dev/null || true)"
fi
if [[ -z "${WORKER}" && -n "${WORKER_PRIVATE_KEY:-}" && ${#CAST[@]} -gt 0 ]]; then
  WORKER="$("${CAST[@]}" wallet address --private-key "${WORKER_PRIVATE_KEY}" 2>/dev/null || true)"
fi
if [[ -z "${EVALUATOR}" && -n "${EVALUATOR_PRIVATE_KEY:-}" && ${#CAST[@]} -gt 0 ]]; then
  EVALUATOR="$("${CAST[@]}" wallet address --private-key "${EVALUATOR_PRIVATE_KEY}" 2>/dev/null || true)"
fi
if [[ -z "${PRINCIPAL}" && -n "${PRINCIPAL_PRIVATE_KEY:-}" && ${#CAST[@]} -gt 0 ]]; then
  PRINCIPAL="$("${CAST[@]}" wallet address --private-key "${PRINCIPAL_PRIVATE_KEY}" 2>/dev/null || true)"
fi

flag_amount "principal tUSD8" "$(balance_of "${PRINCIPAL}")" "${MIN_TUSD8}" "base-units"
flag_amount "orchestrator tQDAY" "$(native_of "${AGENT}")" "${MIN_GAS}" "wei"
flag_amount "worker tQDAY" "$(native_of "${WORKER}")" "${MIN_GAS}" "wei"
flag_amount "evaluator tQDAY" "$(native_of "${EVALUATOR}")" "${MIN_GAS}" "wei"

if [[ -z "${ESCROW}" || -z "${PRINCIPAL}" || -z "${AGENT}" || ${#CAST[@]} -eq 0 ]]; then
  printf '[NOT CONFIGURED] session and allowance need NEXUS_ESCROW_ADDRESS, the principal, the agent, and cast\n'
else
  session="$("${CAST[@]}" call "${ESCROW}" "getSession(address,address)(address,uint256,uint256,uint256,uint256,uint256,bool)" "${PRINCIPAL}" "${AGENT}" --rpc-url "${RPC}" 2>/dev/null || true)"
  expires="$(printf '%s\n' "${session}" | sed -n '4p' | awk '{print $1}')"
  active="$(printf '%s\n' "${session}" | awk 'NF { line=$1 } END { print line }')"
  now="$(date +%s)"
  horizon="$((now + 7 * 24 * 3600))"
  printf 'session active=%s expiresAt=%s\n' "${active:-unread}" "${expires:-unread}"
  vault="$("${CAST[@]}" call "${ESCROW}" "getOrgVault(address)(uint256,uint256,uint256,bool)" "${PRINCIPAL}" --rpc-url "${RPC}" 2>/dev/null || true)"
  paused="$(printf '%s\n' "${vault}" | awk 'NF { line=$1 } END { print line }')"
  printf 'orgVault globalPaused=%s\n' "${paused:-unread}"
  allowance="$(first_word "$("${CAST[@]}" call "${TUSD8}" "allowance(address,address)(uint256)" "${PRINCIPAL}" "${ESCROW}" --rpc-url "${RPC}" 2>/dev/null || true)")"
  flag_amount "tUSD8 allowance" "${allowance:-unset}" "${MIN_ALLOWANCE}" "base-units"
  if [[ "${DRY}" -eq 1 ]]; then
    if [[ "${paused}" == "true" ]]; then
      printf 'dry-run would call unpauseAllAgents() from the principal\n'
    fi
    if [[ "${active}" != "true" || -z "${expires}" ]] || ! node -e "process.exit(BigInt(process.argv[1]) >= BigInt(process.argv[2]) ? 0 : 1)" "${expires:-0}" "${horizon}"; then
      printf 'dry-run would sign a 30-day registerSessionWithSig from the principal\n'
    fi
    if [[ -n "${allowance}" ]] && ! node -e "process.exit(BigInt(process.argv[1]) >= BigInt(process.argv[2]) ? 0 : 1)" "${allowance}" "${MIN_ALLOWANCE}"; then
      printf 'dry-run would approve %s tUSD8 base units\n' "${APPROVE_AMOUNT}"
    fi
  else
    if [[ -z "${PRINCIPAL_PRIVATE_KEY:-}" ]]; then
      printf 'FAIL  PRINCIPAL_PRIVATE_KEY is unset; refusing to send transactions\n'
      exit 1
    fi
    if [[ "${paused}" == "true" ]]; then
      "${CAST[@]}" send "${ESCROW}" "unpauseAllAgents()" --private-key "${PRINCIPAL_PRIVATE_KEY}" --rpc-url "${RPC}"
    fi
    needs_session=0
    if [[ "${active}" != "true" || -z "${expires}" ]] || ! node -e "process.exit(BigInt(process.argv[1]) >= BigInt(process.argv[2]) ? 0 : 1)" "${expires:-0}" "${horizon}"; then
      needs_session=1
    fi
    if [[ "${needs_session}" -eq 1 ]]; then
      nonce="$(first_word "$("${CAST[@]}" call "${ESCROW}" "nonces(address)(uint256)" "${PRINCIPAL}" --rpc-url "${RPC}")")"
      domain="$("${CAST[@]}" call "${ESCROW}" "domainSeparator()(bytes32)" --rpc-url "${RPC}")"
      expires_at="$((now + 30 * 24 * 3600))"
      typehash="$("${CAST[@]}" keccak "SessionAuthorization(address principal,address agentKey,uint256 hourlyLimit,uint256 perTaskLimit,uint256 expiresAt,uint256 nonce)")"
      struct="$("${CAST[@]}" keccak "$("${CAST[@]}" abi-encode "f(bytes32,address,address,uint256,uint256,uint256,uint256)" "${typehash}" "${PRINCIPAL}" "${AGENT}" "${HOUR_LIMIT}" "${TASK_LIMIT}" "${expires_at}" "${nonce}")")"
      digest="$("${CAST[@]}" keccak "$("${CAST[@]}" concat-hex 0x1901 "${domain}" "${struct}")")"
      signature="$("${CAST[@]}" wallet sign --private-key "${PRINCIPAL_PRIVATE_KEY}" --no-hash "${digest}")"
      v="$((16#${signature: -2} + 0))"
      # cast wallet sign returns 65 bytes; v is the last byte. Use cast to split.
      r="0x${signature:2:64}"
      s="0x${signature:66:64}"
      v_hex="${signature:130:2}"
      v="$((16#${v_hex}))"
      "${CAST[@]}" send "${ESCROW}" "registerSessionWithSig(address,address,uint256,uint256,uint256,uint8,bytes32,bytes32)" "${PRINCIPAL}" "${AGENT}" "${HOUR_LIMIT}" "${TASK_LIMIT}" "${expires_at}" "${v}" "${r}" "${s}" --private-key "${PRINCIPAL_PRIVATE_KEY}" --rpc-url "${RPC}"
    fi
    if [[ -n "${allowance}" ]] && ! node -e "process.exit(BigInt(process.argv[1]) >= BigInt(process.argv[2]) ? 0 : 1)" "${allowance}" "${MIN_ALLOWANCE}"; then
      "${CAST[@]}" send "${TUSD8}" "approve(address,uint256)" "${ESCROW}" "${APPROVE_AMOUNT}" --private-key "${PRINCIPAL_PRIVATE_KEY}" --rpc-url "${RPC}"
    fi
  fi
fi

if [[ -z "${ORCH}" ]]; then
  printf '[NOT CONFIGURED] orchestrator URL is unset, so /api/sandbox/status was not called\n'
else
  code="$(curl -sS -m 15 -o "${ROOT}/scripts/.sandbox-status.json" -w '%{http_code}' "${ORCH}/api/sandbox/status" || true)"
  if [[ "${code}" != "200" ]]; then
    printf 'FAIL  sandbox status HTTP %s\n' "${code:-none}"
    exit 1
  fi
  node -e "const fs=require('fs'); const b=JSON.parse(fs.readFileSync(process.argv[1],'utf8')); if(b.sessionActive!==true) process.exit(2); if(!(Number(b.remainingIpQuota)>0)) process.exit(3); console.log('[OK] sandbox status sessionActive=true quota='+b.remainingIpQuota)" "${ROOT}/scripts/.sandbox-status.json"
  rm -f "${ROOT}/scripts/.sandbox-status.json"
fi

if [[ "${DRY}" -eq 1 ]]; then
  printf 'dry-run finished\n'
fi
exit 0
