// [INPUT]: 依赖 react、../lib/utils、../types 与 ./ui/primitives
// [OUTPUT]: 导出 ActiveWaveSection 蜂群/团队黑板追投指令与本波次实时进展区块组件
// [POS]: web/src/components 的波次实时状态展示单元，挂载在 CenterWorkspace 主时间线末尾，解决入口 idle + 工蜂 running 时主视图看似无反应的盲区
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import { isActivelyRunningStatus, relTime, statusLabel, statusTone } from "../lib/utils";
import type { Post, Run, RunTurn, TeamTask } from "../types";
import { Badge } from "./ui/primitives";

export interface ActiveWaveData {
  activeChildRuns: Run[];
  followupsBeforeTurn: Map<number, Post[]>;
  followupBoardPosts: Post[];
  activeWaveTasks: TeamTask[];
  latestWavePosts: Post[];
  show: boolean;
}

export function deriveActiveWaveData(
  curRun: Run | null | undefined,
  childRuns: Run[],
  turns: RunTurn[],
  teamPosts: Post[],
  teamTasks: TeamTask[],
): ActiveWaveData {
  const activeChildRuns = childRuns.filter(
    (c) =>
      isActivelyRunningStatus(c.status) ||
      c.status === "pending" ||
      c.status === "waiting_approval",
  );

  // Interleave ALL human #followup blackboard deliveries chronologically with turns
  // so settled waves never lose their triggering #followup prompt from the timeline.
  const followupsBeforeTurn = new Map<number, Post[]>();
  const trailingFollowups: Post[] = [];
  if (curRun && curRun.depth === 0) {
    const allFollowups = teamPosts
      .filter((p) => p.from_run === "human" && p.tag === "followup")
      .slice()
      .sort((a, b) => a.seq - b.seq);
    const turnStarts = turns.map((t) => {
      const ms = t.created_at ? Date.parse(t.created_at) : 0;
      return Number.isFinite(ms) ? ms : 0;
    });
    for (const post of allFollowups) {
      const postMs = post.created_at ? Date.parse(post.created_at) : 0;
      let placed = false;
      if (postMs > 0) {
        for (let i = 0; i < turnStarts.length; i++) {
          if (turnStarts[i] > postMs) {
            const arr = followupsBeforeTurn.get(i) || [];
            arr.push(post);
            followupsBeforeTurn.set(i, arr);
            placed = true;
            break;
          }
        }
      }
      if (!placed) trailingFollowups.push(post);
    }
  }

  const rank = (status: string) =>
    status === "in_progress"
      ? 0
      : status === "open" || status === "pending"
        ? 1
        : status === "failed"
          ? 2
          : 3;
  const activeWaveTasks = teamTasks
    .filter((t) => t.status !== "done")
    .slice()
    .sort((a, b) => {
      const ra = rank(a.status);
      const rb = rank(b.status);
      if (ra !== rb) return ra - rb;
      return (b.priority || 50) - (a.priority || 50);
    });

  const latestWavePosts = teamPosts.slice(-5).reverse();
  const show = Boolean(
    curRun &&
      curRun.depth === 0 &&
      !curRun.archived_at &&
      (trailingFollowups.length > 0 ||
        (curRun.status === "idle" && activeChildRuns.length > 0)),
  );
  return {
    activeChildRuns,
    followupsBeforeTurn,
    followupBoardPosts: trailingFollowups,
    activeWaveTasks,
    latestWavePosts,
    show,
  };
}

export function FollowupTimelineCard({ post }: { post: Post }) {
  return (
    <div
      data-testid={`timeline-followup-${post.seq}`}
      className="rounded-[var(--radius-lg)] border border-[var(--amber-border)] bg-[var(--surface-elevated)] px-4 py-3"
    >
      <div className="mb-1.5 flex flex-wrap items-center gap-2 text-[11px] text-[var(--subtle-foreground)]">
        <Badge tone="amber">投递黑板 · #{post.seq}</Badge>
        <span className="font-mono">human → 全队工蜂</span>
        <span className="ml-auto font-mono tabular">
          {relTime(post.created_at)}
        </span>
      </div>
      <div className="whitespace-pre-wrap break-words text-[13.5px] leading-relaxed text-[var(--foreground)]">
        {post.body}
      </div>
    </div>
  );
}

export function ActiveWaveSection({
  curRun,
  childRuns,
  activeChildRuns,
  followupBoardPosts,
  activeWaveTasks,
  latestWavePosts,
  totalTeamPosts,
  liveHeadlines,
  resolveActor,
  onSelectRun,
  onOpenBoard,
}: {
  curRun: Run;
  childRuns: Run[];
  activeChildRuns: Run[];
  followupBoardPosts: Post[];
  activeWaveTasks: TeamTask[];
  latestWavePosts: Post[];
  totalTeamPosts: number;
  liveHeadlines: Record<string, string>;
  resolveActor: (id?: string) => string;
  onSelectRun: (id: string) => void;
  onOpenBoard: () => void;
}) {
  return (
    <section data-testid="active-wave-section" className="space-y-3">
      {followupBoardPosts.map((fp) => (
        <FollowupTimelineCard key={fp.seq} post={fp} />
      ))}

      {activeChildRuns.length > 0 && curRun.status === "idle" && (
        <div
          data-testid="active-wave-card"
          className="space-y-3 rounded-[var(--radius-lg)] border border-[var(--blue-border)] bg-[var(--surface-elevated)] p-4"
        >
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-2">
              <span className="h-2 w-2 animate-pulse rounded-full bg-[var(--blue)]" />
              <span className="text-[12.5px] font-semibold text-[var(--foreground)]">
                本波次实时进展（{activeChildRuns.length}/{childRuns.length} 名工蜂运行中）
              </span>
            </div>
            <button
              type="button"
              onClick={onOpenBoard}
              className="cursor-pointer text-[11px] font-medium text-[var(--blue)] hover:underline"
            >
              查看黑板 ({totalTeamPosts})
            </button>
          </div>

          <p className="text-[11.5px] text-[var(--subtle-foreground)]">
            入口代理处于静默待命态，等全部工蜂收口后会自动汇总新版终稿；点击任意工蜂直看实时流日志。
          </p>

          <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
            {activeChildRuns.map((peer) => {
              const hl = liveHeadlines[peer.id] || "";
              return (
                <button
                  key={peer.id}
                  type="button"
                  onClick={() => onSelectRun(peer.id)}
                  className="flex min-w-0 cursor-pointer flex-col gap-1 rounded-[var(--radius-md)] border border-[var(--border)] bg-[var(--surface)] px-3 py-2 text-left transition-colors hover:border-[var(--blue-border)]"
                >
                  <div className="flex items-center justify-between gap-2">
                    <span className="min-w-0 truncate text-[12px] font-semibold text-[var(--foreground)]">
                      {peer.label || peer.id}
                    </span>
                    <Badge tone={statusTone(peer.status)}>
                      {statusLabel(peer.status)}
                    </Badge>
                  </div>
                  <span className="line-clamp-1 font-mono text-[11px] text-[var(--blue)]">
                    {hl || "正在执行中，点击查看实时流…"}
                  </span>
                </button>
              );
            })}
          </div>

          {activeWaveTasks.length > 0 && (
            <div className="space-y-1.5">
              <div className="text-[11px] font-semibold text-[var(--muted-foreground)]">
                本波次活跃任务 ({activeWaveTasks.length})
              </div>
              <div className="space-y-1">
                {activeWaveTasks.slice(0, 6).map((t) => {
                  const ownerLabel = t.owner_run_id
                    ? `@${resolveActor(t.owner_run_id)}`
                    : "";
                  return (
                    <div
                      key={t.id}
                      data-testid={`active-wave-task-${t.id}`}
                      className="flex items-center gap-2 rounded-[var(--radius-sm)] border border-[var(--border)] bg-[var(--surface)] px-2.5 py-1.5 text-[11.5px]"
                    >
                      <Badge
                        tone={
                          t.status === "in_progress"
                            ? "blue"
                            : t.status === "failed"
                              ? "red"
                              : "neutral"
                        }
                      >
                        {t.status === "in_progress"
                          ? "进行中"
                          : t.status === "failed"
                            ? "失败"
                            : "待认领"}
                      </Badge>
                      <span
                        title={t.title}
                        className="min-w-0 flex-1 truncate text-[var(--foreground)]"
                      >
                        {t.title}
                      </span>
                      {ownerLabel && (
                        <Badge
                          tone="purple"
                          mono
                          title={ownerLabel}
                          className="max-w-[140px]"
                        >
                          <span className="truncate">{ownerLabel}</span>
                        </Badge>
                      )}
                    </div>
                  );
                })}
              </div>
            </div>
          )}

          {latestWavePosts.length > 0 && (
            <div className="space-y-1.5">
              <div className="text-[11px] font-semibold text-[var(--muted-foreground)]">
                本会话最新黑板动态
              </div>
              <div className="space-y-1.5">
                {latestWavePosts.map((p) => (
                  <div
                    key={p.seq}
                    className="rounded-[var(--radius-sm)] border border-[var(--border)] bg-[var(--surface)] px-2.5 py-2 text-[11.5px]"
                  >
                    <div className="mb-0.5 flex items-center gap-1.5 font-mono text-[10px] text-[var(--subtle-foreground)]">
                      <span>#{p.seq}</span>
                      <span className="truncate font-semibold text-[var(--muted-foreground)]">
                        {resolveActor(p.from_run)}
                      </span>
                      <span className="ml-auto shrink-0 tabular">
                        {relTime(p.created_at)}
                      </span>
                    </div>
                    <div className="line-clamp-2 whitespace-pre-wrap break-words text-[var(--muted-foreground)]">
                      {p.body}
                    </div>
                  </div>
                ))}
              </div>
            </div>
          )}
        </div>
      )}
    </section>
  );
}
