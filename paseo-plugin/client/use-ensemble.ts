import { useRpc, useSubscription, type PluginSubscriptionState } from "@getpaseo/plugin/client";
import { useToast } from "@getpaseo/plugin/client/ui";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { AppState } from "react-native";
import {
  DEFAULT_ENSEMBLE_URL,
  createRunRpc,
  decideApprovalRpc,
  getDiffRpc,
  getLiveLogRpc,
  getOverviewRpc,
  getRunFamilyRpc,
  renameRunRpc,
  runActionRpc,
  scaleSwarmRpc,
  setApprovalModeRpc,
  startDaemonRpc,
  steerRunRpc,
  watchEventsSub,
  type DiffReport,
  type LiveLogResponse,
  type OverviewData,
  type Post,
  type Run,
  type SwarmScaleResult,
  type TeamTask,
} from "../shared/contracts";
import { formatRunDisplayTitle, isActiveStatus } from "../shared/helpers";

export const ENSEMBLE_OVERVIEW_KEY = ["ensemble", "overview"] as const;
export const ENSEMBLE_RUN_PREFIX = ["ensemble", "run"] as const;

export function ensembleRunKey(runId: string) {
  return ["ensemble", "run", runId] as const;
}

export function ensembleRunLiveKey(runId: string) {
  return ["ensemble", "run", runId, "live"] as const;
}

export function ensembleRunDiffKey(runId: string) {
  return ["ensemble", "run", runId, "diff"] as const;
}

const OVERVIEW_REFRESH_MS = 15_000;
const INVALIDATE_THROTTLE_MS = 800;
const ACTIVE_DETAIL_REFRESH_MS = 4_000;
const LIVE_LOG_REFRESH_MS = 2_000;
const EMPTY_SUBSCRIPTION_INPUT = {};
const EMPTY_HEADLINES: Record<string, string> = {};

export interface EnsembleOverviewPayload {
  online: boolean;
  baseUrl: string;
  error?: string;
  data?: OverviewData;
}

export interface EnsembleRunFamilyPayload {
  run: Run;
  family_runs: Run[];
  tasks: TeamTask[];
  posts: Post[];
}

export function errorText(error: unknown): string {
  if (error instanceof Error) return error.message;
  if (typeof error === "string") return error;
  return String(error);
}

function useAppActive(): boolean {
  const [active, setActive] = useState(() => AppState?.currentState !== "background");
  useEffect(() => {
    if (!AppState || typeof AppState.addEventListener !== "function") return;
    const subscription = AppState.addEventListener("change", (next) => {
      setActive(next === "active");
    });
    return () => {
      if (subscription && typeof subscription.remove === "function") {
        subscription.remove();
      }
    };
  }, []);
  return active;
}

interface OverviewCore {
  overview: OverviewData | null;
  online: boolean;
  baseUrl: string;
  error: string | null;
  isLoading: boolean;
  isFetching: boolean;
  refreshedAt: number;
  refresh: () => Promise<void>;
}

function useOverviewCore(): OverviewCore {
  const fetchOverview = useRpc(getOverviewRpc);
  const appActive = useAppActive();
  const query = useQuery({
    queryKey: ENSEMBLE_OVERVIEW_KEY,
    queryFn: () => fetchOverview({}),
    refetchInterval: appActive ? OVERVIEW_REFRESH_MS : false,
    refetchIntervalInBackground: false,
    retry: 1,
    staleTime: 2_000,
  });
  const data = query.data;
  const online = data?.online === true;
  const error = query.error
    ? errorText(query.error)
    : data && !data.online
      ? data.error ?? "本机守护进程未连接"
      : null;
  const refetch = query.refetch;
  const refresh = useCallback(async () => {
    await refetch();
  }, [refetch]);
  return {
    overview: data?.data ?? null,
    online,
    baseUrl: data?.baseUrl ?? DEFAULT_ENSEMBLE_URL,
    error,
    isLoading: query.isPending,
    isFetching: query.isFetching,
    refreshedAt: query.dataUpdatedAt,
    refresh,
  };
}

export interface EnsembleOverviewResult extends OverviewCore {
  liveHeadlines: Record<string, string>;
  subscription: PluginSubscriptionState | null;
}

/**
 * Overview snapshot without its own SSE subscription, for high-frequency surfaces such as
 * per-workspace row badges. Shares the react-query cache with the subscribing sidebar/console.
 */
export function useEnsembleOverviewSnapshot(): EnsembleOverviewResult {
  const core = useOverviewCore();
  const liveHeadlines = core.overview?.live_headlines ?? EMPTY_HEADLINES;
  return { ...core, liveHeadlines, subscription: null };
}

/**
 * Overview + live SSE subscription. Incoming delta/status events update in-memory headlines
 * immediately and throttle-invalidate the overview and the currently selected run detail.
 */
export function useEnsembleOverview(selectedRunId?: string | null): EnsembleOverviewResult {
  const core = useOverviewCore();
  const queryClient = useQueryClient();
  const [headlinesState, setHeadlinesState] = useState<Record<string, string>>({});
  const selectedRunRef = useRef<string | null>(selectedRunId ?? null);
  selectedRunRef.current = selectedRunId ?? null;

  const pendingInvalidateRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const lastInvalidateAtRef = useRef(0);

  const invalidateNow = useCallback(() => {
    pendingInvalidateRef.current = null;
    lastInvalidateAtRef.current = Date.now();
    void queryClient.invalidateQueries({ queryKey: ENSEMBLE_OVERVIEW_KEY });
    const runId = selectedRunRef.current;
    if (runId) {
      void queryClient.invalidateQueries({ queryKey: ensembleRunKey(runId) });
    }
  }, [queryClient]);

  const scheduleInvalidate = useCallback(() => {
    if (pendingInvalidateRef.current) return;
    const wait = Math.max(0, INVALIDATE_THROTTLE_MS - (Date.now() - lastInvalidateAtRef.current));
    pendingInvalidateRef.current = setTimeout(invalidateNow, wait);
  }, [invalidateNow]);

  useEffect(() => {
    return () => {
      if (pendingInvalidateRef.current) {
        clearTimeout(pendingInvalidateRef.current);
        pendingInvalidateRef.current = null;
      }
    };
  }, []);

  const subscription = useSubscription(watchEventsSub, EMPTY_SUBSCRIPTION_INPUT, (event) => {
    if (event.kind !== "delta" && event.kind !== "status") return;
    const refId = event.refId;
    const isRunEvent = Boolean(event.eventType && event.eventType.startsWith("run."));
    const clearsHeadline =
      event.eventType === "run.done" ||
      event.eventType === "run.failed" ||
      event.eventType === "run.cancelled" ||
      event.runStatus === "idle" ||
      event.runStatus === "done" ||
      event.runStatus === "failed" ||
      event.runStatus === "cancelled";
    if (refId && isRunEvent && clearsHeadline) {
      setHeadlinesState((prev) => {
        if (!(refId in prev)) return prev;
        const next = { ...prev };
        delete next[refId];
        return next;
      });
    } else if (refId && (event.headline || event.eventType === "run.live")) {
      const headline = event.headline;
      if (headline) {
        setHeadlinesState((prev) => {
          if (prev[refId] === headline) return prev;
          const next = { ...prev, [refId]: headline };
          const keys = Object.keys(next);
          if (keys.length > 100) {
            for (const oldKey of keys.slice(0, keys.length - 100)) {
              delete next[oldKey];
            }
          }
          return next;
        });
      }
    }
    scheduleInvalidate();
  });

  const serverHeadlines = core.overview?.live_headlines;
  const liveHeadlines = useMemo(
    () => ({ ...(serverHeadlines ?? EMPTY_HEADLINES), ...headlinesState }),
    [serverHeadlines, headlinesState],
  );

  return { ...core, liveHeadlines, subscription };
}

export interface EnsembleRunDetailResult {
  detail: EnsembleRunFamilyPayload | null;
  isLoading: boolean;
  isFetching: boolean;
  error: string | null;
  refresh: () => Promise<void>;
}

export function useEnsembleRunDetail(runId: string | null | undefined): EnsembleRunDetailResult {
  const fetchFamily = useRpc(getRunFamilyRpc);
  const active = Boolean(runId);
  const query = useQuery({
    queryKey: ensembleRunKey(runId ?? ""),
    enabled: active,
    queryFn: () => {
      if (!runId) throw new Error("缺少会话 ID");
      return fetchFamily({ id: runId });
    },
    refetchInterval: (q) => {
      const data = q.state.data;
      if (!data) return ACTIVE_DETAIL_REFRESH_MS;
      const family = [data.run, ...data.family_runs];
      if (family.some((r) => isActiveStatus(r.status))) return ACTIVE_DETAIL_REFRESH_MS;
      // Keep polling during swarm idle handoff windows so blackboard wave wakeups are never missed
      if (data.run.mode === "swarm" && data.run.status === "idle") return ACTIVE_DETAIL_REFRESH_MS;
      return false;
    },
    retry: 1,
  });
  const refetch = query.refetch;
  const refresh = useCallback(async () => {
    if (!active) return;
    await refetch();
  }, [active, refetch]);
  return {
    detail: active ? query.data ?? null : null,
    isLoading: active && query.isPending,
    isFetching: active && query.isFetching,
    error: active && query.error ? errorText(query.error) : null,
    refresh,
  };
}

export interface EnsembleLiveLogResult {
  live: LiveLogResponse | null;
  log: string;
  status: string;
  updatedAt: string;
  isFetching: boolean;
  error: string | null;
}

export function useEnsembleLiveLog(runId: string | null | undefined, enabled: boolean): EnsembleLiveLogResult {
  const fetchLive = useRpc(getLiveLogRpc);
  const active = Boolean(runId) && enabled;
  const query = useQuery({
    queryKey: ensembleRunLiveKey(runId ?? ""),
    enabled: active,
    queryFn: () => {
      if (!runId) throw new Error("缺少会话 ID");
      return fetchLive({ id: runId });
    },
    refetchInterval: active ? LIVE_LOG_REFRESH_MS : false,
    refetchIntervalInBackground: false,
    retry: 0,
  });
  const live = active ? query.data ?? null : null;
  return {
    live,
    log: live?.log ?? "",
    status: live?.status ?? "",
    updatedAt: live?.updated_at ?? "",
    isFetching: active && query.isFetching,
    error: active && query.error ? errorText(query.error) : null,
  };
}

export interface EnsembleDiffResult {
  diff: DiffReport | null;
  isLoading: boolean;
  isFetching: boolean;
  error: string | null;
  refresh: () => Promise<void>;
}

export function useEnsembleDiff(runId: string | null | undefined, enabled: boolean): EnsembleDiffResult {
  const fetchDiff = useRpc(getDiffRpc);
  const active = Boolean(runId) && enabled;
  const query = useQuery({
    queryKey: ensembleRunDiffKey(runId ?? ""),
    enabled: active,
    queryFn: () => {
      if (!runId) throw new Error("缺少会话 ID");
      return fetchDiff({ id: runId });
    },
    staleTime: 3_000,
    retry: 0,
  });
  const refetch = query.refetch;
  const refresh = useCallback(async () => {
    if (!active) return;
    await refetch();
  }, [active, refetch]);
  return {
    diff: active ? query.data ?? null : null,
    isLoading: active && query.isPending,
    isFetching: active && query.isFetching,
    error: active && query.error ? errorText(query.error) : null,
    refresh,
  };
}

export interface CreateRunInput {
  projectId: string;
  mode: "team" | "swarm" | "chief" | "solo";
  goal: string;
  workers?: number;
  agentCli?: string;
  model?: string;
  sandboxMode?: string;
  verifyCmd?: string;
}

export interface CreateRunOutput {
  run: Run;
}

export interface SteerRunInput {
  id: string;
  message: string;
  deliver?: "gateway" | "blackboard";
  wakeWorkers?: number;
}

export interface SteerRunOutput {
  ok: boolean;
  queued?: boolean;
  run?: Run;
}

export type RunActionKind = "cancel" | "close" | "retry-failed" | "archive" | "unarchive";

export interface RunActionInput {
  id: string;
  action: RunActionKind;
  message?: string;
}

export interface RunActionOutput {
  ok: boolean;
  summary: string;
}

export interface RenameRunInput {
  id: string;
  label: string;
}

export interface RenameRunOutput {
  run: Run;
}

export interface ScaleSwarmInput {
  id: string;
  add?: number;
  target?: number;
}

export type ScaleSwarmOutput = SwarmScaleResult;

export interface DecideApprovalInput {
  id: string;
  decision: "approved" | "rejected";
  note?: string;
}

export interface DecideApprovalOutput {
  ok: boolean;
  status: string;
}

export interface SetApprovalModeInput {
  mode: "auto" | "manual";
}

export interface SetApprovalModeOutput {
  mode: "auto" | "manual";
}

export interface StartDaemonOutput {
  ok: boolean;
  online: boolean;
  message: string;
}

export function useEnsembleActions() {
  const queryClient = useQueryClient();
  const toast = useToast();

  const fetchCreateRun = useRpc(createRunRpc);
  const fetchSteerRun = useRpc(steerRunRpc);
  const fetchRunAction = useRpc(runActionRpc);
  const fetchRenameRun = useRpc(renameRunRpc);
  const fetchScaleSwarm = useRpc(scaleSwarmRpc);
  const fetchDecideApproval = useRpc(decideApprovalRpc);
  const fetchSetApprovalMode = useRpc(setApprovalModeRpc);
  const fetchStartDaemon = useRpc(startDaemonRpc);

  const invalidateOverview = useCallback(() => {
    void queryClient.invalidateQueries({ queryKey: ENSEMBLE_OVERVIEW_KEY });
  }, [queryClient]);

  const invalidateAllRuns = useCallback(() => {
    void queryClient.invalidateQueries({ queryKey: ENSEMBLE_RUN_PREFIX });
  }, [queryClient]);

  const createRun = useMutation<CreateRunOutput, Error, CreateRunInput>({
    mutationFn: (input) => fetchCreateRun(input),
    onSuccess: (result) => {
      toast.show(`已创建会话 ${formatRunDisplayTitle(result.run)}`, { variant: "success" });
      invalidateOverview();
      void queryClient.invalidateQueries({ queryKey: ensembleRunKey(result.run.id) });
    },
    onError: (error) => {
      toast.error(`创建会话失败：${errorText(error)}`);
    },
  });

  const steerRun = useMutation<SteerRunOutput, Error, SteerRunInput>({
    mutationFn: (input) => fetchSteerRun(input),
    onSuccess: (result, variables) => {
      const message =
        variables.deliver === "blackboard"
          ? "已投递到共享黑板并唤醒工蜂"
          : result.queued
            ? "指令已排队等待入口代理处理"
            : "已发送指令";
      toast.show(message, { variant: "success" });
      invalidateOverview();
      invalidateAllRuns();
    },
    onError: (error) => {
      toast.error(`发送指令失败：${errorText(error)}`);
    },
  });

  const runAction = useMutation<RunActionOutput, Error, RunActionInput>({
    mutationFn: (input) => fetchRunAction(input),
    onSuccess: (result) => {
      toast.show(result.summary || "操作已完成", { variant: "success" });
      invalidateOverview();
      invalidateAllRuns();
    },
    onError: (error) => {
      toast.error(`操作失败：${errorText(error)}`);
    },
  });

  const renameRun = useMutation<RenameRunOutput, Error, RenameRunInput>({
    mutationFn: (input) => fetchRenameRun(input),
    onSuccess: () => {
      toast.show("已重命名会话", { variant: "success" });
      invalidateOverview();
      invalidateAllRuns();
    },
    onError: (error) => {
      toast.error(`重命名失败：${errorText(error)}`);
    },
  });

  const scaleSwarm = useMutation<ScaleSwarmOutput, Error, ScaleSwarmInput>({
    mutationFn: (input) => fetchScaleSwarm(input),
    onSuccess: (res) => {
      const msg =
        res.cancelled.length > 0
          ? `已缩减 ${res.cancelled.length} 名工蜂（当前活跃 ${res.active_size} 人）`
          : res.spawned.length > 0
            ? `已扩容 ${res.spawned.length} 名新工蜂（池内共 ${res.pool_size} 人）`
            : `当前活跃工蜂 ${res.active_size} 人`;
      toast.show(msg, { variant: "success" });
      invalidateOverview();
      invalidateAllRuns();
    },
    onError: (error) => {
      toast.error(`蜂群扩缩容失败：${errorText(error)}`);
    },
  });

  const decideApproval = useMutation<DecideApprovalOutput, Error, DecideApprovalInput>({
    mutationFn: (input) => fetchDecideApproval(input),
    onSuccess: (_result, variables) => {
      toast.show(variables.decision === "approved" ? "已批准该操作" : "已拒绝该操作", {
        variant: variables.decision === "approved" ? "success" : "warning",
      });
      invalidateOverview();
      invalidateAllRuns();
    },
    onError: (error) => {
      toast.error(`审批提交失败：${errorText(error)}`);
    },
  });

  const setApprovalMode = useMutation<SetApprovalModeOutput, Error, SetApprovalModeInput>({
    mutationFn: (input) => fetchSetApprovalMode(input),
    onSuccess: (result) => {
      toast.show(result.mode === "auto" ? "已切换为 Auto 审批模式" : "已切换为人工审批模式", {
        variant: "success",
      });
      invalidateOverview();
    },
    onError: (error) => {
      toast.error(`切换审批模式失败：${errorText(error)}`);
    },
  });

  const startDaemon = useMutation<StartDaemonOutput, Error, void>({
    mutationFn: () => fetchStartDaemon({}),
    onSuccess: (result) => {
      if (result.online) {
        toast.show(result.message || "本机守护进程已启动", { variant: "success" });
      } else {
        toast.error(result.message || "本机守护进程仍未上线");
      }
      invalidateOverview();
    },
    onError: (error) => {
      toast.error(`拉起守护进程失败：${errorText(error)}`);
    },
  });

  return { createRun, steerRun, runAction, renameRun, scaleSwarm, decideApproval, setApprovalMode, startDaemon };
}
