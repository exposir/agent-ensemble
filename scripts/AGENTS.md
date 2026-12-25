module: scripts/
level: L2
parent: ../AGENTS.md
members:
  build.sh: 按需触发前端打包并编译输出内嵌静态资源的 bin/ensemble 单一二进制
  gate.sh: 全仓单一硬门禁入口（串联 go vet、平静镣铐与 GEB 同构校验、Go 竞态回归、TypeScript 与 Vitest）
protocol: 变更时更新此头部，然后检查 AGENTS.md
