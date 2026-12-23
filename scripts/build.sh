#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
OUT="${1:-$ROOT/bin/ensemble}"
mkdir -p "$(dirname "$OUT")"
TMP_BIN="${OUT}.tmp.$$"
trap 'rm -f "$TMP_BIN"' EXIT

(cd "$ROOT" && go build -o "$TMP_BIN" ./cmd/ensemble)
chmod +x "$TMP_BIN"

if [[ "$(uname -s)" == "Darwin" ]]; then
  xattr -c "$TMP_BIN" 2>/dev/null || true
  if [[ -n "${ENSEMBLE_SIGN_ID:-}" ]]; then
    codesign --force --identifier "io.github.exposir.agent-ensemble" --sign "$ENSEMBLE_SIGN_ID" "$TMP_BIN"
  fi
fi

rm -f "$OUT"
mv -f "$TMP_BIN" "$OUT"
echo "Built: $OUT ($(ls -lh "$OUT" | awk '{print $5}'))"
