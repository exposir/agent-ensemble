// [INPUT]: 依赖 react、lucide-react、../lib/api、../store/use-toast-store、../types 与 ./ui/primitives
// [OUTPUT]: 导出 AutopilotPanel 工作区零 Token 信号巡航与定时使命配置面板组件
// [POS]: web/src/components 的右侧检查器「巡航」页签主体，提供一键预设巡航模板、自定义新建、日预算熔断与启停删操作
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import React, { useState } from "react";
import {
  Clock,
  Crown,
  GitCommitHorizontal,
  Pause,
  Play,
  Plus,
  Radar,
  ShieldAlert,
  Sparkles,
  Trash2,
} from "lucide-react";

import { api } from "../lib/api";
import { useToastStore } from "../store/use-toast-store";
import type { Project, RunMode, SandboxMode, Schedule } from "../types";
import {
  Badge,
  Button,
  Input,
  MicroLabel,
  StatusDot,
  Textarea,
} from "./ui/primitives";

interface AutopilotPreset {
  id: string;
  title: string;
  subtitle: string;
  name: string;
  triggerMode: "git_change" | "timer";
  intervalSec: number;
  dailyBudgetUSD: number;
  sandboxMode: SandboxMode;
  targetMode: RunMode;
  goal: string;
}

const AUTOPILOT_PRESETS: AutopilotPreset[] = [
  {
    id: "git",
    title: "新提交自动审查与补测",
    subtitle: "Git 变更传感 · 0 Token 休眠 · 专属巡航组长 · $15/天",
    name: "git-commit-audit",
    triggerMode: "git_change",
    intervalSec: 900,
    dailyBudgetUSD: 15,
    sandboxMode: "worktree",
    targetMode: "team",
    goal: "检查本次最新 Git 提交改动：由独立核验员排查并发竞态、回归风险与测试盲区，必要时在隔离分支补齐边界单测并跑通门禁，切勿 push 主分支。",
  },
  {
    id: "debt",
    title: "架构债与测试盲区日巡",
    subtitle: "每 24 小时 · 只读巡检 · 专属巡航组长 · $10/天",
    name: "daily-arch-sweep",
    triggerMode: "timer",
    intervalSec: 86400,
    dailyBudgetUSD: 10,
    sandboxMode: "readonly",
    targetMode: "team",
    goal: "每日扫描当前仓库近期活跃模块，交叉核验高风险代码坏味道、未覆盖边界单测与 STATE.md 未闭环问题，输出精简高优先级改进清单。",
  },
  {
    id: "news",
    title: "每日情报交叉核验简报",
    subtitle: "每 12 小时 · 只读采编 · 专属巡航组长 · $10/天",
    name: "daily-intel-brief",
    triggerMode: "timer",
    intervalSec: 43200,
    dailyBudgetUSD: 10,
    sandboxMode: "readonly",
    targetMode: "team",
    goal: "多路并行采集过去 12 小时全球 AI/科技/工程关键动态，由独立核验员核对一手出处与时间戳并剔除旧闻与误报，汇总结构化简报。",
  },
];

function fmtInterval(sec: number): string {
  if (sec % 86400 === 0) return `每 ${sec / 86400} 天`;
  if (sec % 3600 === 0) return `每 ${sec / 3600} 小时`;
  if (sec % 60 === 0) return `每 ${sec / 60} 分钟`;
  return `每 ${sec} 秒`;
}

export function AutopilotPanel({
  project,
  schedules,
  onRefresh,
}: {
  project: Project | null;
  schedules: Schedule[];
  onRefresh: () => void;
}) {
  const pushToast = useToastStore((s) => s.pushToast);
  const [creating, setCreating] = useState(false);
  const [showCustom, setShowCustom] = useState(false);

  const [name, setName] = useState("");
  const [triggerMode, setTriggerMode] = useState<"git_change" | "timer">(
    "git_change",
  );
  const [intervalMin, setIntervalMin] = useState("15");
  const [dailyBudget, setDailyBudget] = useState("15");
  const [sandboxMode, setSandboxMode] = useState<SandboxMode>("worktree");
  const [targetMode, setTargetMode] = useState<RunMode>("team");
  const [goal, setGoal] = useState("");

  const handleApplyPreset = async (preset: AutopilotPreset) => {
    if (!project || creating) return;
    setCreating(true);
    try {
      await api.createSchedule({
        project_id: project.id,
        name: preset.name,
        interval_sec: preset.intervalSec,
        trigger_mode: preset.triggerMode,
        target_mode: preset.targetMode,
        daily_budget_usd: preset.dailyBudgetUSD,
        sandbox_mode: preset.sandboxMode,
        goal: preset.goal,
      });
      pushToast(`已为 ${project.name} 开启巡航「${preset.title}」`, "green");
      onRefresh();
    } catch (err) {
      pushToast(`开启巡航失败: ${(err as Error).message}`, "red");
    } finally {
      setCreating(false);
    }
  };

  const handleCreateCustom = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!project || creating || !name.trim() || !goal.trim()) return;
    const mins = Math.max(1, Number(intervalMin) || 15);
    const budget = Math.max(0, Number(dailyBudget) || 0);
    setCreating(true);
    try {
      await api.createSchedule({
        project_id: project.id,
        name: name.trim(),
        interval_sec: Math.round(mins * 60),
        trigger_mode: triggerMode,
        target_mode: targetMode,
        daily_budget_usd: budget,
        sandbox_mode: sandboxMode,
        goal: goal.trim(),
      });
      setName("");
      setGoal("");
      setShowCustom(false);
      pushToast(`已创建巡航任务 ${name.trim()}`, "green");
      onRefresh();
    } catch (err) {
      pushToast(`创建失败: ${(err as Error).message}`, "red");
    } finally {
      setCreating(false);
    }
  };

  const handleAction = async (id: string, action: "run" | "toggle") => {
    try {
      await api.triggerSchedule(id, action);
      pushToast(
        action === "run" ? "已触发巡航任务执行" : "已切换巡航开关",
        "green",
      );
      onRefresh();
    } catch (err) {
      pushToast(`操作失败: ${(err as Error).message}`, "red");
    }
  };

  const handleDelete = async (sc: Schedule) => {
    try {
      await api.deleteSchedule(sc.id);
      pushToast(`已删除巡航任务 ${sc.name}`, "amber");
      onRefresh();
    } catch (err) {
      pushToast(`删除失败: ${(err as Error).message}`, "red");
    }
  };

  return (
    <div className="space-y-4">
      <section className="rounded-[var(--radius-lg)] border border-[var(--border)] bg-[var(--surface-elevated)] p-3">
        <div className="mb-1.5 flex items-center justify-between gap-2">
          <div className="flex items-center gap-1.5">
            <Radar className="h-3.5 w-3.5 text-[var(--green)]" />
            <MicroLabel>一键开启常驻巡航</MicroLabel>
          </div>
          <Button
            variant="ghost"
            size="xs"
            data-testid="autopilot-custom-toggle"
            onClick={() => setShowCustom((v) => !v)}
          >
            <Plus className="h-3 w-3" />
            自定义
          </Button>
        </div>
        <p className="mb-2.5 text-[11px] leading-relaxed text-[var(--subtle-foreground)]">
          为 <strong className="text-[var(--foreground)]">{project?.name || "当前工作区"}</strong>{" "}
          挂载零 Token 传感器或定时心跳；Git 传感无新提交时 0 消耗休眠，超日预算自动熔断。
        </p>

        <div className="space-y-1.5">
          {AUTOPILOT_PRESETS.map((p) => (
            <button
              key={p.id}
              type="button"
              disabled={!project || creating}
              data-testid={`autopilot-preset-${p.id}`}
              onClick={() => void handleApplyPreset(p)}
              className="flex w-full cursor-pointer items-start justify-between gap-2 rounded-[var(--radius-md)] border border-[var(--border)] bg-[var(--surface)] px-2.5 py-2 text-left transition-colors hover:border-[var(--border-strong)] hover:bg-[var(--surface-hover)] disabled:opacity-50"
            >
              <div className="min-w-0 flex-1">
                <div className="flex items-center gap-1.5 text-[12px] font-medium text-[var(--foreground)]">
                  <Sparkles className="h-3 w-3 shrink-0 text-[var(--amber)]" />
                  <span className="truncate">{p.title}</span>
                </div>
                <div className="mt-0.5 text-[10.5px] text-[var(--subtle-foreground)]">
                  {p.subtitle}
                </div>
              </div>
              <Plus className="mt-0.5 h-3.5 w-3.5 shrink-0 text-[var(--muted-foreground)]" />
            </button>
          ))}
        </div>

        {showCustom && (
          <form
            onSubmit={handleCreateCustom}
            className="mt-3 space-y-2 border-t border-[var(--border)] pt-3"
          >
            <Input
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder="巡航名称，如 nightly-test-audit"
              className="w-full text-[12px]"
            />
            <div className="grid grid-cols-2 gap-1.5">
              <select
                value={triggerMode}
                onChange={(e) =>
                  setTriggerMode(e.target.value as "git_change" | "timer")
                }
                className="h-7 rounded-[var(--radius-md)] border border-[var(--border)] bg-[var(--background)] px-2 text-[11px] text-[var(--foreground)]"
              >
                <option value="git_change">Git 新提交传感 (0 Token)</option>
                <option value="timer">固定定时心跳</option>
              </select>
              <select
                value={targetMode === "swarm" ? "swarm" : "team"}
                onChange={(e) => setTargetMode(e.target.value as RunMode)}
                className="h-7 rounded-[var(--radius-md)] border border-[var(--border)] bg-[var(--background)] px-2 text-[11px] text-[var(--foreground)]"
              >
                <option value="team">组长协作（专属巡航组长）</option>
                <option value="swarm">无组长蜂群（入口代理自动评估人数）</option>
              </select>
              <Input
                type="number"
                min={1}
                value={intervalMin}
                onChange={(e) => setIntervalMin(e.target.value)}
                placeholder="间隔(分钟)"
                title="检查或触发间隔（分钟）"
                className="font-mono text-[11px]"
              />
              <Input
                type="number"
                min={0}
                step="1"
                value={dailyBudget}
                onChange={(e) => setDailyBudget(e.target.value)}
                placeholder="日预算($)"
                title="每日巡航预算上限（USD，0=不限）"
                className="font-mono text-[11px]"
              />
            </div>
            <select
              value={sandboxMode}
              onChange={(e) => setSandboxMode(e.target.value as SandboxMode)}
              className="h-7 w-full rounded-[var(--radius-md)] border border-[var(--border)] bg-[var(--background)] px-2 text-[11px] text-[var(--foreground)]"
            >
              <option value="worktree">隔离分支（可改代码补测，零污染主干）</option>
              <option value="readonly">只读巡检（仅审查与报告）</option>
            </select>
            <Textarea
              rows={2}
              value={goal}
              onChange={(e) => setGoal(e.target.value)}
              placeholder="描述触发后要执行的长期巡航目标..."
              className="w-full resize-none text-[11.5px]"
            />
            <Button
              type="submit"
              variant="primary"
              size="sm"
              disabled={creating || !name.trim() || !goal.trim()}
              className="w-full justify-center"
            >
              创建并启用巡航
            </Button>
          </form>
        )}
      </section>

      <section className="space-y-2">
        <div className="flex items-center justify-between px-0.5">
          <MicroLabel>已配置的巡航任务</MicroLabel>
          <Badge tone="neutral" mono>
            {schedules.filter((s) => s.enabled).length}/{schedules.length}
          </Badge>
        </div>

        {schedules.length === 0 ? (
          <div className="rounded-[var(--radius-lg)] border border-dashed border-[var(--border)] p-4 text-center text-[11.5px] text-[var(--subtle-foreground)]">
            当前无巡航任务；点击上方预设即可一键开启 24/7 自动值守。
          </div>
        ) : (
          schedules.map((sc) => (
            <div
              key={sc.id}
              data-testid={`autopilot-card-${sc.id}`}
              className="rounded-[var(--radius-lg)] border border-[var(--border)] bg-[var(--surface-elevated)] p-3"
            >
              <div className="mb-1.5 flex items-center justify-between gap-2">
                <div className="flex min-w-0 items-center gap-1.5">
                  <StatusDot status={sc.enabled ? "done" : "cancelled"} />
                  <span className="truncate text-[12px] font-semibold text-[var(--foreground)]">
                    {sc.name}
                  </span>
                </div>
                <span className="inline-flex shrink-0 items-center gap-1 font-mono text-[10.5px] text-[var(--subtle-foreground)] tabular">
                  <Clock className="h-3 w-3" />
                  {fmtInterval(sc.interval_sec)}
                </span>
              </div>

              <div className="mb-2 flex flex-wrap items-center gap-1">
                {sc.trigger_mode === "git_change" ? (
                  <Badge tone="green">
                    <GitCommitHorizontal className="mr-0.5 inline h-2.5 w-2.5" />
                    Git 传感
                    {sc.last_seen_sha ? ` · ${sc.last_seen_sha.slice(0, 7)}` : ""}
                  </Badge>
                ) : (
                  <Badge tone="blue">定时心跳</Badge>
                )}
                {sc.target_mode === "swarm" ? (
                  <Badge tone="green">无组长蜂群</Badge>
                ) : (
                  <Badge tone="amber">
                    <Crown className="mr-0.5 inline h-2.5 w-2.5" />
                    专属巡航组长
                  </Badge>
                )}
                {sc.daily_budget_usd && sc.daily_budget_usd > 0 ? (
                  <Badge tone="neutral" mono>
                    <ShieldAlert className="mr-0.5 inline h-2.5 w-2.5" />
                    ≤${sc.daily_budget_usd}/天
                  </Badge>
                ) : null}
              </div>

              <p className="mb-2.5 line-clamp-2 text-[11.5px] text-[var(--muted-foreground)]">
                {sc.goal}
              </p>

              <div className="flex items-center gap-1.5">
                <Button
                  variant="secondary"
                  size="xs"
                  onClick={() => void handleAction(sc.id, "run")}
                >
                  <Play className="h-3 w-3" />
                  立即试跑
                </Button>
                <Button
                  variant="ghost"
                  size="xs"
                  onClick={() => void handleAction(sc.id, "toggle")}
                >
                  <Pause className="h-3 w-3" />
                  {sc.enabled ? "暂停" : "启用"}
                </Button>
                <Button
                  variant="ghost"
                  size="xs"
                  title="删除此巡航规则"
                  data-testid={`autopilot-delete-${sc.id}`}
                  onClick={() => void handleDelete(sc)}
                  className="ml-auto text-[var(--subtle-foreground)] hover:text-[var(--red)]"
                >
                  <Trash2 className="h-3 w-3" />
                </Button>
              </div>
            </div>
          ))
        )}
      </section>
    </div>
  );
}
