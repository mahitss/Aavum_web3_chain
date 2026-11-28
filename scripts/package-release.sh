#!/usr/bin/env bash
# Build dist/nexus402-v1.0.0-evidence.tar.gz from the documents in this repo.
set -eu

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
OUT="${ROOT}/dist/evidence"
ARCHIVE="${ROOT}/dist/nexus402-v1.0.0-evidence.tar.gz"
mkdir -p "${OUT}"
rm -rf "${OUT:?}/"*

copy() {
  local src="$1"
  local name
  name="$(basename "${src}")"
  if [[ ! -f "${src}" ]]; then
    printf 'FAIL  missing %s\n' "${src#"${ROOT}/"}"
    exit 1
  fi
  cp "${src}" "${OUT}/${name}"
}

copy "${ROOT}/docs/HANDOVER.md"
copy "${ROOT}/docs/VERIFIED_ONCHAIN_PROOFS.md"
copy "${ROOT}/docs/X402_CONFORMANCE_REPORT.md"
copy "${ROOT}/docs/BENCHMARK_REPORT.md"
copy "${ROOT}/docs/COMPETITIVE_MATRIX.md"
copy "${ROOT}/docs/SECURITY_AUDIT.md"
copy "${ROOT}/docs/openapi/nexus402.openapi.yaml"
cp "${ROOT}/contracts/.gas-snapshot" "${OUT}/gas-snapshot"

cat > "${OUT}/aevum-settlement-receipt.json" <<'EOF'
{
  "status": "not captured",
  "source": "docs/VERIFIED_ONCHAIN_PROOFS.md",
  "settlementReceipt": null,
  "note": "No Aevum settlement transaction has been recorded. This file is not a JCS receipt and it does not contain a transaction hash."
}
EOF

(
  cd "${OUT}"
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum -- * > SHA256SUMS.txt
    sha256sum -c SHA256SUMS.txt
  else
    shasum -a 256 -- * > SHA256SUMS.txt
    shasum -a 256 -c SHA256SUMS.txt
  fi
)

mkdir -p "${ROOT}/dist"
tar -czf "${ARCHIVE}" -C "${ROOT}/dist" evidence
if command -v sha256sum >/dev/null 2>&1; then
  sha256sum "${ARCHIVE}"
else
  shasum -a 256 "${ARCHIVE}"
fi
printf 'wrote %s\n' "${ARCHIVE}"
