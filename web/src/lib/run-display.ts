// [INPUT]: 依赖 ../types 的 Run 类型与 ./utils 的 runRootGoal 提取器
// [OUTPUT]: 导出 isGenericSwarmLabel、stripSwarmGoalBoilerplate 与 runDisplayTitle 纯函数
// [POS]: web/src/lib 的会话展示标题清洗模块，消除蜂群占位标签与工蜂任务模板前缀噪声，供侧栏、拓扑卡片、看板与输入栏复用
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import type { Run } from "../types";
import { runRootGoal } from "./utils";

const GENERIC_SWARM_LABEL_RE =
  /^无组长蜂群(?:\s*[（(]\s*(?:网关自动编队|\d+\s*工蜂(?:\s*[·•]\s*自动)?)\s*[)）])?$/;

const SWARM_MISSION_PREFIX_RE =
  /^Leaderless Peer Swarm Mission\s*\([^)]*\)\s*:\s*/i;

const SWARM_TASK_LIST_TAIL_RE =
  /\s*Check\s+`ensemble task list`[\s\S]*$/i;

export function isGenericSwarmLabel(label?: string | null): boolean {
  const trimmed = (label || "").trim();
  if (!trimmed) return false;
  return GENERIC_SWARM_LABEL_RE.test(trimmed);
}

export function stripSwarmGoalBoilerplate(text?: string | null): string {
  if (!text) return "";
  const cleaned = text
    .replace(/\r\n/g, "\n")
    .trim()
    .replace(SWARM_MISSION_PREFIX_RE, "")
    .replace(SWARM_TASK_LIST_TAIL_RE, "");
  const firstLine = cleaned
    .split("\n")
    .map((line) => line.trim())
    .find((line) => line.length > 0);
  return firstLine || "";
}

export function runDisplayTitle(run: Run | null | undefined): string {
  if (!run) return "";
  const rawLabel = (run.label || "").trim();
  const cleanGoal = stripSwarmGoalBoilerplate(runRootGoal(run));
  const isChild = run.depth > 0 || Boolean(run.parent_run_id);

  if (isChild) {
    if (rawLabel && !isGenericSwarmLabel(rawLabel)) {
      if (cleanGoal && cleanGoal !== rawLabel) {
        return `${rawLabel} · ${cleanGoal}`;
      }
      return rawLabel;
    }
    return cleanGoal || rawLabel || run.id;
  }

  if (rawLabel && !isGenericSwarmLabel(rawLabel)) {
    return rawLabel;
  }
  return cleanGoal || rawLabel || run.id;
}
