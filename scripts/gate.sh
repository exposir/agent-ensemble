#!/usr/bin/env bash
# [INPUT]: 依赖 Go 工具链（go vet / go test -race，含 internal/shackles 架构与 GEB 门禁）及 web/ 下 npm typecheck 与 vitest
# [OUTPUT]: 顺序执行静态检查、平静镣铐与 GEB 三层同构校验、Go 全包竞态回归、前端类型检查与 Vitest 全量单测，任一失败返回非零退出码
# [POS]: scripts/ 的全仓单一硬门禁入口，由 Makefile `make gate` 与 .githooks/pre-commit 统一调用
# [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

echo "==> [1/4] Go static vet..."
go vet ./...

echo "==> [2/4] Shackles constitution & GEB L1/L2/L3 isomorphism gate..."
go test -count=1 ./internal/shackles

echo "==> [3/4] Go full 10-package race regression..."
go test -race -p 4 -count=1 ./...

echo "==> [4/4] Frontend TypeScript & Vitest suite..."
(cd web && npm run typecheck && npm test)

echo "✓ gate: all shackles, GEB isomorphism, Go -race, TypeScript, and Vitest checks passed."
