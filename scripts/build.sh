#!/usr/bin/env bash
# [INPUT]: 依赖 Go 工具链、Node/npm（当 internal/web/static/dist 缺失时自动触发前端构建）与全仓 Go 源码
# [OUTPUT]: 编译输出单文件可执行程序 bin/ensemble（内嵌 Nova 前端静态产物）
# [POS]: scripts/ 的核心二进制编译入口，由 Makefile 的 build/install/app 目标统一调用
# [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
OUT="${1:-$ROOT/bin/ensemble}"
mkdir -p "$(dirname "$OUT")"
TMP_BIN="${OUT}.tmp.$$"
trap 'rm -f "$TMP_BIN"' EXIT

(cd "$ROOT" && go build -ldflags="-s -w" -o "$TMP_BIN" ./cmd/ensemble)
chmod +x "$TMP_BIN"

if [[ "$(uname -s)" == "Darwin" ]]; then
  xattr -c "$TMP_BIN" 2>/dev/null || true
  SIGN_ID="${ENSEMBLE_SIGN_ID:-}"
  if [[ -z "$SIGN_ID" ]]; then
    SIGN_ID="$(security find-identity -v -p codesigning 2>/dev/null \
      | awk -F'"' '/"(Developer ID Application|Apple Development):/{print $2; exit}')"
  fi
  if [[ -n "$SIGN_ID" && "$SIGN_ID" != "-" ]]; then
    codesign --force --identifier "io.github.exposir.agent-ensemble" --sign "$SIGN_ID" "$TMP_BIN" 2>/dev/null \
      || codesign --force --identifier "io.github.exposir.agent-ensemble" --sign - "$TMP_BIN" 2>/dev/null || true
  else
    codesign --force --identifier "io.github.exposir.agent-ensemble" --sign - "$TMP_BIN" 2>/dev/null || true
  fi
fi

rm -f "$OUT"
mv -f "$TMP_BIN" "$OUT"
echo "Built: $OUT ($(ls -lh "$OUT" | awk '{print $5}'))"
