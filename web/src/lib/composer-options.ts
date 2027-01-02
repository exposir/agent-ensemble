// [INPUT]: 依赖 ./api 的 SteerDeliver 类型
// [OUTPUT]: 导出 SWARM_DELIVER_MODES、buildSwarmWakeOptions、getSwarmDeliverCopy 与协作模式、工蜂数量、Agent 引擎、推理模型、沙盒隔离静态选项常量
// [POS]: web/src/lib 的 ComposerBar 选型与蜂群弹性唤醒/扩容文案真源，隔离固定与动态选项逻辑以控制组件文件行数
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import type { SteerDeliver } from "./api";

export const SWARM_DELIVER_MODES = ["gateway", "blackboard"] as const;

export const MAX_SWARM_WORKERS = 16;

export interface SwarmWakeOption {
  value: string;
  label: string;
  sub: string;
}

/**
 * Builds dynamic blackboard wake/scale options from the current depth-1 worker pool size:
 * auto (scale by tasks), shrink-wake (1/2), full pool (-1), and scale-up tiers up to 16.
 */
export function buildSwarmWakeOptions(
  poolSize: number,
  selectedValue?: number,
): SwarmWakeOption[] {
  const pool = Math.max(0, Math.min(MAX_SWARM_WORKERS, Math.floor(poolSize)));
  const opts: SwarmWakeOption[] = [
    {
      value: "0",
      label: "自动并发",
      sub: "按任务数自动少唤醒或扩容（上限 16）",
    },
  ];
  const seen = new Set<number>([0]);
  const pushOpt = (val: number, label: string, sub: string) => {
    if (seen.has(val)) return;
    seen.add(val);
    opts.push({ value: String(val), label, sub });
  };

  if (pool >= 1) {
    pushOpt(1, "唤醒 1人", "仅唤醒 1 名温热工蜂，其余保持休眠");
  }
  if (pool >= 2) {
    pushOpt(2, "唤醒 2人", "仅唤醒 2 名温热工蜂，其余保持休眠");
  }
  if (pool > 0) {
    pushOpt(-1, `全队 (${pool}人)`, `唤醒当前池内全部 ${pool} 名温热工蜂`);
  }

  const expandCandidates: number[] = [];
  if (pool > 0 && pool + 2 <= MAX_SWARM_WORKERS) {
    expandCandidates.push(pool + 2);
  }
  for (const tier of [4, 6, 8, 12, 16]) {
    if (tier > pool && tier <= MAX_SWARM_WORKERS) {
      expandCandidates.push(tier);
    }
  }
  const uniqueExpand = Array.from(new Set(expandCandidates))
    .sort((a, b) => a - b)
    .slice(0, 4);
  for (const target of uniqueExpand) {
    const added = target - pool;
    pushOpt(
      target,
      `扩至 ${target}人`,
      pool > 0
        ? `唤醒全部 ${pool} 人并扩编 ${added} 名新工蜂`
        : `直接扩编 ${target} 名平级工蜂`,
    );
  }

  // Ensure any valid persisted custom target (1..16) stays selectable cleanly.
  if (
    typeof selectedValue === "number" &&
    selectedValue >= 1 &&
    selectedValue <= MAX_SWARM_WORKERS &&
    !seen.has(selectedValue)
  ) {
    const isExpand = selectedValue > pool;
    pushOpt(
      selectedValue,
      isExpand ? `扩至 ${selectedValue}人` : `唤醒 ${selectedValue}人`,
      isExpand
        ? `唤醒全部 ${pool} 人并扩编 ${selectedValue - pool} 名新工蜂`
        : `仅唤醒 ${selectedValue} 名温热工蜂`,
    );
  }
  return opts;
}

const SWARM_DELIVER_COPY = {
  gateway: {
    label: "只读问入口",
    activeClass: "bg-[var(--green-bg)] text-[var(--green)]",
    hint: "不打断工蜂 · Enter 发送",
    placeholder: "向入口追问…",
    toast: "已向蜂群入口代理发送只读查询（未打断运行中工蜂）",
  },
  blackboard: {
    label: "投递黑板",
    activeClass: "bg-[var(--amber-bg)] text-[var(--amber)]",
    hint: "工蜂自动认领 · 按任务负载弹性增援 · Enter 发送",
    placeholder: "投递新任务到共享黑板…",
    toast: "已投递到蜂群共享黑板",
  },
};

const SWARM_SETTLED_GATEWAY_COPY = {
  label: "问入口/补查",
  activeClass: "bg-[var(--green-bg)] text-[var(--green)]",
  hint: "自动评估直答或按需唤醒 · Enter 发送",
  placeholder: "向入口追问…",
  toast: "已发送给蜂群入口代理（自主评估直答或按需唤醒热工蜂）",
};

const SWARM_SETTLED_BLACKBOARD_COPY = {
  label: "投递黑板",
  activeClass: "bg-[var(--amber-bg)] text-[var(--amber)]",
  hint: "按任务数自动弹性唤醒或扩容 · Enter 发送",
  placeholder: "投递新任务到共享黑板…",
  toast: "已投递到蜂群共享黑板（系统已按任务数自动弹性唤醒/扩编工蜂）",
};

export function getSwarmDeliverCopy(mode: SteerDeliver, isSettled: boolean) {
  if (isSettled) {
    return mode === "gateway" ? SWARM_SETTLED_GATEWAY_COPY : SWARM_SETTLED_BLACKBOARD_COPY;
  }
  return SWARM_DELIVER_COPY[mode];
}

export const COMPOSER_MODE_OPTIONS = [
  { value: "team", label: "组长协作", sub: "Claude Agent Teams · 入口组长纯编排派队、零改码并汇总收口" },
  { value: "swarm", label: "无组长蜂群", sub: "只读入口/收口代理 · 自动定人数、不打断工蜂自治、收官结构化汇总" },
];

export const COMPOSER_WORKER_OPTIONS = [
  { value: "0", label: "自动人数", sub: "入口代理按任务复杂度自动决定工蜂数" },
  { value: "2", label: "2 工蜂", sub: "手动指定 · 0 秒直发 · 轻量双路并行" },
  { value: "3", label: "3 工蜂", sub: "手动指定 · 0 秒直发 · 三路均衡吞吐" },
  { value: "4", label: "4 工蜂", sub: "手动指定 · 0 秒直发 · 四路高并发清队列" },
  { value: "6", label: "6 工蜂", sub: "手动指定 · 0 秒直发 · 大规模批量攻坚" },
];

export const COMPOSER_AGENT_OPTIONS = [
  { value: "", label: "agy (默认)", sub: "主控/入口与全部工蜂统一默认 agy" },
  { value: "agy", label: "agy", sub: "Antigravity CLI · 持久会话" },
  { value: "claude", label: "claude", sub: "Peer 持久会话 · 默认经 magpie" },
  { value: "codex", label: "codex", sub: "Peer 持久会话 · OpenAI Codex" },
  { value: "pi", label: "pi", sub: "Peer 持久会话 · Pi" },
  { value: "opencode", label: "opencode", sub: "Peer 持久会话 · OpenCode" },
  { value: "qoder", label: "qoder", sub: "Peer 持久会话 · Qoder" },
  { value: "dst", label: "dst", sub: "Peer 持久会话 · DeepSeek Harness" },
];

export const COMPOSER_MODEL_OPTIONS = [
  { value: "", label: "Neon High (默认)", sub: "主控/入口与全部工蜂统一默认 Gemini Neon High" },
  { value: "gemini-4-neon-high", label: "Gemini Neon High", sub: "agy · 高阶推理统一默认" },
  { value: "gemini-4-neon-xhigh", label: "Gemini Neon XHigh", sub: "agy · 极限深度推理" },
  { value: "gemini-4-neon-medium", label: "Gemini Neon Medium", sub: "agy · 均衡推理" },
  { value: "group/deepseek1214", label: "DeepSeek 1214", sub: "claude · 高吞吐主力" },
  { value: "claude-sonnet-4-6", label: "Sonnet 4.6", sub: "Claude Sonnet 4.6" },
  { value: "gpt-5.4", label: "GPT-5.4", sub: "OpenAI GPT-5.4" },
];

export const COMPOSER_SANDBOX_OPTIONS = [
  { value: "", label: "隔离分支", sub: "git worktree (零改动自动回收)" },
  { value: "readonly", label: "只读调研", sub: "无写入 · 适合查证与审计" },
  { value: "orbstack", label: "容器沙盒", sub: "OrbStack 无网强隔离" },
];
