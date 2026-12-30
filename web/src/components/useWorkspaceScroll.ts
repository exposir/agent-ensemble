// [INPUT]: 依赖 react（useCallback、useEffect、useLayoutEffect、useRef、useState）与浏览器 ResizeObserver / DOM 滚动事件
// [OUTPUT]: 导出 useWorkspaceScroll 状态机 Hook、ScrollMemoryEntry、MAX_SCROLL_MEMORY、getWorkspaceScrollMemory 与 resetWorkspaceScrollMemory
// [POS]: web/src/components 的工作台滚动状态机模块，统一协调会话切换记忆、活跃粘底、发信追底、历史终稿锚定与用户中断护栏
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from "react";

export interface ScrollMemoryEntry {
  top: number;
  atBottom: boolean;
}

export const MAX_SCROLL_MEMORY = 64;

const STICK_BOTTOM_THRESHOLD = 96;
const JUMP_BUTTON_THRESHOLD = 220;
const PROGRAMMATIC_ARRIVED_THRESHOLD = 48;
const LATEST_TURN_OFFSET_PX = 16;

type PendingAnchor =
  | { runId: string; kind: "bottom" }
  | { runId: string; kind: "top" }
  | { runId: string; kind: "restore"; targetTop: number }
  | { runId: string; kind: "latest-turn" };

const scrollMemory = new Map<string, ScrollMemoryEntry>();

export function resetWorkspaceScrollMemory(): void {
  scrollMemory.clear();
}

export function getWorkspaceScrollMemory(
  runId: string,
): ScrollMemoryEntry | undefined {
  return scrollMemory.get(runId);
}

function saveScrollMemory(runId: string, entry: ScrollMemoryEntry): void {
  if (!runId) return;
  if (scrollMemory.has(runId)) {
    scrollMemory.delete(runId);
  }
  scrollMemory.set(runId, entry);
  while (scrollMemory.size > MAX_SCROLL_MEMORY) {
    const oldest = scrollMemory.keys().next().value;
    if (oldest !== undefined) {
      scrollMemory.delete(oldest);
    } else {
      break;
    }
  }
}

function computeDistanceFromBottom(el: HTMLElement): number {
  return Math.max(0, el.scrollHeight - el.scrollTop - el.clientHeight);
}

function computeLatestTurnTop(
  scroller: HTMLElement,
  latestEl: HTMLElement,
): number {
  const scrollerRect = scroller.getBoundingClientRect();
  const latestRect = latestEl.getBoundingClientRect();
  const useOffsetFallback =
    latestRect.top === 0 &&
    scrollerRect.top === 0 &&
    latestEl.offsetTop > 0;
  const rawTop = useOffsetFallback
    ? latestEl.offsetTop
    : latestRect.top - scrollerRect.top + scroller.scrollTop;
  return Math.max(0, Math.round(rawTop - LATEST_TURN_OFFSET_PX));
}

export interface UseWorkspaceScrollOptions {
  runId: string | undefined;
  isLiveOrPending: boolean;
  isMultiTurn: boolean;
  hydrated: boolean;
  contentDeps: readonly unknown[];
}

export function useWorkspaceScroll({
  runId,
  isLiveOrPending,
  isMultiTurn,
  hydrated,
  contentDeps,
}: UseWorkspaceScrollOptions) {
  const scrollRef = useRef<HTMLDivElement | null>(null);
  const contentRef = useRef<HTMLDivElement | null>(null);
  const latestTurnRef = useRef<HTMLDivElement | null>(null);

  const [showJumpBottom, setShowJumpBottom] = useState(false);

  const stickBottomRef = useRef(true);
  const pendingAnchorRef = useRef<PendingAnchor | null>(null);
  const programmaticBottomRef = useRef(false);
  const userInteractedRef = useRef(false);

  const runIdRef = useRef<string | undefined>(runId);
  const hydratedRef = useRef(hydrated);
  const isLiveOrPendingRef = useRef(isLiveOrPending);
  const isMultiTurnRef = useRef(isMultiTurn);
  runIdRef.current = runId;
  hydratedRef.current = hydrated;
  isLiveOrPendingRef.current = isLiveOrPending;
  isMultiTurnRef.current = isMultiTurn;

  const applyAnchor = useCallback((anchor: PendingAnchor) => {
    const scroller = scrollRef.current;
    if (!scroller) return;

    if (anchor.kind === "bottom") {
      scroller.scrollTop = scroller.scrollHeight;
      stickBottomRef.current = true;
      setShowJumpBottom(false);
      saveScrollMemory(anchor.runId, {
        top: scroller.scrollTop,
        atBottom: true,
      });
      return;
    }

    if (anchor.kind === "top") {
      scroller.scrollTop = 0;
      const dist = computeDistanceFromBottom(scroller);
      const atBottom = dist < STICK_BOTTOM_THRESHOLD;
      stickBottomRef.current = atBottom;
      setShowJumpBottom(dist > JUMP_BUTTON_THRESHOLD);
      saveScrollMemory(anchor.runId, { top: 0, atBottom });
      pendingAnchorRef.current = null;
      return;
    }

    if (anchor.kind === "restore") {
      const maxScroll = Math.max(
        0,
        scroller.scrollHeight - scroller.clientHeight,
      );
      const clamped = Math.min(anchor.targetTop, maxScroll);
      scroller.scrollTop = clamped;
      const dist = computeDistanceFromBottom(scroller);
      const atBottom = dist < STICK_BOTTOM_THRESHOLD;
      stickBottomRef.current = atBottom;
      setShowJumpBottom(dist > JUMP_BUTTON_THRESHOLD);
      if (maxScroll >= anchor.targetTop) {
        saveScrollMemory(anchor.runId, { top: clamped, atBottom });
        pendingAnchorRef.current = null;
      }
      return;
    }

    // kind === "latest-turn"
    const latestEl = latestTurnRef.current;
    if (!latestEl) return;
    const targetTop = computeLatestTurnTop(scroller, latestEl);
    scroller.scrollTop = targetTop;
    const dist = computeDistanceFromBottom(scroller);
    const atBottom = dist < STICK_BOTTOM_THRESHOLD;
    stickBottomRef.current = atBottom;
    setShowJumpBottom(dist > JUMP_BUTTON_THRESHOLD);
    saveScrollMemory(anchor.runId, { top: scroller.scrollTop, atBottom });
    if (hydratedRef.current) {
      pendingAnchorRef.current = null;
    }
  }, []);

  const syncScrollOnGrowth = useCallback(() => {
    const scroller = scrollRef.current;
    const activeRunId = runIdRef.current;
    if (!scroller || !activeRunId) return;

    const anchor = pendingAnchorRef.current;
    if (anchor && anchor.runId === activeRunId) {
      if (userInteractedRef.current && anchor.kind !== "bottom") {
        pendingAnchorRef.current = null;
        return;
      }
      if (userInteractedRef.current && !stickBottomRef.current) {
        pendingAnchorRef.current = null;
        return;
      }
      applyAnchor(anchor);
      return;
    }

    if (stickBottomRef.current && !programmaticBottomRef.current) {
      scroller.scrollTop = scroller.scrollHeight;
      setShowJumpBottom(false);
      saveScrollMemory(activeRunId, {
        top: scroller.scrollTop,
        atBottom: true,
      });
    }
  }, [applyAnchor]);

  // Decide initial scroll anchor when switching runs.
  useLayoutEffect(() => {
    programmaticBottomRef.current = false;
    userInteractedRef.current = false;

    if (!runId) {
      pendingAnchorRef.current = null;
      stickBottomRef.current = true;
      setShowJumpBottom(false);
      return;
    }

    const remembered = scrollMemory.get(runId);
    let nextAnchor: PendingAnchor;
    if (remembered) {
      if (remembered.atBottom) {
        stickBottomRef.current = true;
        nextAnchor = { runId, kind: "bottom" };
      } else {
        stickBottomRef.current = false;
        nextAnchor = {
          runId,
          kind: "restore",
          targetTop: remembered.top,
        };
      }
    } else if (isLiveOrPendingRef.current) {
      stickBottomRef.current = true;
      nextAnchor = { runId, kind: "bottom" };
    } else if (isMultiTurnRef.current) {
      stickBottomRef.current = false;
      nextAnchor = { runId, kind: "latest-turn" };
    } else {
      stickBottomRef.current = false;
      nextAnchor = { runId, kind: "top" };
    }

    pendingAnchorRef.current = nextAnchor;
    applyAnchor(nextAnchor);
  }, [runId, applyAnchor]);

  const contentSignature = contentDeps
    .map((dep) => (dep === undefined || dep === null ? "" : String(dep)))
    .join("|");

  // Re-apply pending anchor or maintain bottom stickiness when hydration or content deps change.
  useEffect(() => {
    syncScrollOnGrowth();
  }, [runId, hydrated, contentSignature, syncScrollOnGrowth]);

  // Observe content height growth (live logs, streaming markdown, diff cards, follow-up waves).
  useEffect(() => {
    const contentEl = contentRef.current;
    if (!contentEl || typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(() => {
      syncScrollOnGrowth();
    });
    ro.observe(contentEl);
    return () => ro.disconnect();
  }, [runId, syncScrollOnGrowth]);

  // User interaction guard: immediately yield control when user scrolls or navigates up.
  useEffect(() => {
    const scroller = scrollRef.current;
    if (!scroller) return;

    const interrupt = (releaseStick: boolean) => {
      userInteractedRef.current = true;
      pendingAnchorRef.current = null;
      programmaticBottomRef.current = false;
      if (releaseStick) {
        stickBottomRef.current = false;
      } else if (computeDistanceFromBottom(scroller) >= STICK_BOTTOM_THRESHOLD) {
        stickBottomRef.current = false;
      }
    };

    const onWheel = (e: WheelEvent) => {
      interrupt(e.deltaY < 0);
    };
    const onTouchStart = () => {
      interrupt(false);
    };
    const onPointerDown = () => {
      interrupt(false);
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (
        e.key === "ArrowUp" ||
        e.key === "PageUp" ||
        e.key === "Home"
      ) {
        interrupt(true);
      } else if (e.key === " ") {
        interrupt(false);
      }
    };

    scroller.addEventListener("wheel", onWheel, { passive: true });
    scroller.addEventListener("touchstart", onTouchStart, { passive: true });
    scroller.addEventListener("pointerdown", onPointerDown, { passive: true });
    scroller.addEventListener("keydown", onKeyDown);
    return () => {
      scroller.removeEventListener("wheel", onWheel);
      scroller.removeEventListener("touchstart", onTouchStart);
      scroller.removeEventListener("pointerdown", onPointerDown);
      scroller.removeEventListener("keydown", onKeyDown);
    };
  }, [runId]);

  const handleScroll = useCallback(() => {
    const scroller = scrollRef.current;
    if (!scroller) return;
    const dist = computeDistanceFromBottom(scroller);

    if (programmaticBottomRef.current) {
      if (dist < PROGRAMMATIC_ARRIVED_THRESHOLD) {
        programmaticBottomRef.current = false;
        stickBottomRef.current = true;
        setShowJumpBottom(false);
        if (runIdRef.current) {
          saveScrollMemory(runIdRef.current, {
            top: scroller.scrollTop,
            atBottom: true,
          });
        }
      }
      return;
    }

    const activeAnchor = pendingAnchorRef.current;
    if (
      activeAnchor &&
      activeAnchor.kind === "restore" &&
      activeAnchor.runId === runIdRef.current
    ) {
      const maxScroll = Math.max(
        0,
        scroller.scrollHeight - scroller.clientHeight,
      );
      if (maxScroll < activeAnchor.targetTop) {
        setShowJumpBottom(dist > JUMP_BUTTON_THRESHOLD);
        return;
      }
    }

    const atBottom = dist < STICK_BOTTOM_THRESHOLD;
    stickBottomRef.current = atBottom;
    setShowJumpBottom(dist > JUMP_BUTTON_THRESHOLD);
    if (runIdRef.current) {
      saveScrollMemory(runIdRef.current, {
        top: scroller.scrollTop,
        atBottom,
      });
    }
  }, []);

  const scrollToBottom = useCallback(() => {
    const scroller = scrollRef.current;
    if (!scroller) return;
    userInteractedRef.current = false;
    pendingAnchorRef.current = null;
    stickBottomRef.current = true;
    setShowJumpBottom(false);

    const dist = computeDistanceFromBottom(scroller);
    programmaticBottomRef.current = dist >= PROGRAMMATIC_ARRIVED_THRESHOLD;
    if (typeof scroller.scrollTo === "function") {
      scroller.scrollTo({ top: scroller.scrollHeight, behavior: "smooth" });
    } else {
      scroller.scrollTop = scroller.scrollHeight;
      programmaticBottomRef.current = false;
    }
    if (runIdRef.current) {
      saveScrollMemory(runIdRef.current, {
        top: scroller.scrollHeight,
        atBottom: true,
      });
    }
  }, []);

  const onMessageSent = useCallback(() => {
    userInteractedRef.current = false;
    programmaticBottomRef.current = false;
    stickBottomRef.current = true;
    setShowJumpBottom(false);

    const activeRunId = runIdRef.current;
    if (activeRunId) {
      const anchor: PendingAnchor = { runId: activeRunId, kind: "bottom" };
      pendingAnchorRef.current = anchor;
      applyAnchor(anchor);
      return;
    }
    const scroller = scrollRef.current;
    if (scroller) {
      scroller.scrollTop = scroller.scrollHeight;
    }
  }, [applyAnchor]);

  return {
    scrollRef,
    contentRef,
    latestTurnRef,
    showJumpBottom,
    handleScroll,
    scrollToBottom,
    onMessageSent,
  };
}
