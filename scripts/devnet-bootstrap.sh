#!/bin/sh
# Boot a local Anvil devnet: etch Mock tUSD8 when the canonical address is empty,
# deploy the frozen escrow and identity contracts, and write /devnet/addresses.env.
set -eu

ROOT=$(CDPATH= cd -- "$(dirname "$0")/.." && pwd)
RPC="${RPC_URL:-http://anvil-aevum:8545}"
TUSD8="${TUSD8_ADDRESS:-0x456569838f1d43009A91ebA4263147Afd7233483}"
OUT="${DEVNET_ENV:-/devnet/addresses.env}"
mkdir -p "$(dirname "$OUT")"

# Foundry Anvil's published development accounts (mnemonic "test ... junk").
# Public, local-chain only. Never fund these addresses on a network that has value.
ANVIL_0=ac0974bec39a17e36ba4a6b4d238ff944bacb478cbed5efcae784d7bf4f2ff80
ANVIL_1=59c6995e998f97a5a0044966f0945389dc9e86dae88c7a8412f4603b6b78690d
ANVIL_2=5de4111afa1a4b94908f83103eb1f1706367c2e68ca870fc3fb9a804cdab365a
ANVIL_3=7c852118294e51e653712a81e05800f419141751be58f605c371e15141b007a6
ANVIL_4=47e179ec197488593b187f80a00eb0da91f1b9d0b13f8733639f19c30a34926a
ANVIL_5=8b3a350cf5c34c9194ca85829a2df0ec3153be0318b5e2d3348e872092edffba
ANVIL_6=92db14e403b83dfe3df233f83dfa3a0d7096f21ca9b0d6d6b8d88b2b4ec1564e

export ANVIL_DEPLOYER_KEY="0x${ANVIL_0}"
export ANVIL_PRINCIPAL_KEY="0x${ANVIL_1}"
export ANVIL_WORKER_ALPHA_KEY="0x${ANVIL_2}"
export ANVIL_WORKER_BETA_KEY="0x${ANVIL_3}"
export ANVIL_AGENT_KEY="0x${ANVIL_4}"
export ANVIL_EVALUATOR_KEY="0x${ANVIL_5}"
export TUSD8_ADDRESS="${TUSD8}"

i=0
until cast block-number --rpc-url "${RPC}" >/dev/null 2>&1; do
  i=$((i + 1))
  if [ "${i}" -gt 60 ]; then
    echo "anvil did not answer at ${RPC}" >&2
    exit 1
  fi
  sleep 1
done

cd "${ROOT}/contracts"
SIZE=$(cast codesize "${TUSD8}" --rpc-url "${RPC}")
if [ "${SIZE}" = "0" ]; then
  echo "etching MockERC20 bytecode at ${TUSD8}"
  BYTECODE=$(forge inspect src/mock/MockERC20.sol:MockERC20 deployedBytecode)
  BYTECODE=$(printf '%s' "${BYTECODE}" | tr -d '[:space:]')
  cast rpc anvil_setCode "${TUSD8}" "${BYTECODE}" --rpc-url "${RPC}" >/dev/null
else
  echo "token ${TUSD8} already has ${SIZE} bytes of code; not etching over it"
fi

NOW=$(cast block latest --rpc-url "${RPC}" --field timestamp 2>/dev/null || true)
if [ -z "${NOW}" ]; then
  NOW=$(date +%s)
fi
export SESSION_EXPIRES_AT=$((NOW + 2592000))

forge script script/DevnetBootstrap.s.sol:DevnetBootstrap \
  --rpc-url "${RPC}" \
  --broadcast \
  --private-key "0x${ANVIL_0}" \
  --slow

cat >> "${OUT}" <<EOF
AEVUM_RPC_URL=${RPC}
AEVUM_CHAIN_ID=44005
ORCHESTRATOR_AGENT_PRIVATE_KEY=0x${ANVIL_4}
WORKER_ALPHA_PRIVATE_KEY=0x${ANVIL_2}
WORKER_BETA_PRIVATE_KEY=0x${ANVIL_3}
FACILITATOR_PRIVATE_KEY=0x${ANVIL_6}
EVALUATOR_PRIVATE_KEY=0x${ANVIL_5}
WORKER_URL=http://agent-worker-alpha:8080
WORKER_URLS=http://agent-worker-alpha:8080,http://agent-worker-beta:8080
EOF

echo "wrote ${OUT}"
