import "@testing-library/jest-dom/vitest";
import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import {
  MAX_SCROLL_MEMORY,
  getWorkspaceScrollMemory,
  resetWorkspaceScrollMemory,
  useWorkspaceScroll,
} from "./useWorkspaceScroll";

interface HarnessProps {
  runId: string | undefined;
  isLiveOrPending: boolean;
  isMultiTurn: boolean;
  hydrated: boolean;
  contentDeps?: readonly unknown[];
  scrollHeight: number;
  clientHeight?: number;
  latestTurnOffsetTop?: number;
  onScrollToSpy?: (opts: ScrollToOptions) => void;
}

function defineScrollGeometry(
  el: HTMLElement,
  scrollHeight: number,
  clientHeight: number,
  onScrollToSpy?: (opts: ScrollToOptions) => void,
) {
  Object.defineProperty(el, "scrollHeight", {
    value: scrollHeight,
    configurable: true,
  });
  Object.defineProperty(el, "clientHeight", {
    value: clientHeight,
    configurable: true,
  });
  if (onScrollToSpy) {
    el.scrollTo = onScrollToSpy as unknown as typeof el.scrollTo;
  }
}

function ScrollHarness({
  runId,
  isLiveOrPending,
  isMultiTurn,
  hydrated,
  contentDeps = [],
  scrollHeight,
  clientHeight = 500,
  latestTurnOffsetTop = 1200,
  onScrollToSpy,
}: HarnessProps) {
  const {
    scrollRef,
    contentRef,
    latestTurnRef,
    showJumpBottom,
    handleScroll,
    scrollToBottom,
    onMessageSent,
  } = useWorkspaceScroll({
    runId,
    isLiveOrPending,
    isMultiTurn,
    hydrated,
    contentDeps,
  });

  return (
    <div>
      <div
        data-testid="scroller"
        tabIndex={0}
        ref={(el) => {
          scrollRef.current = el;
          if (el) {
            defineScrollGeometry(el, scrollHeight, clientHeight, onScrollToSpy);
          }
        }}
        onScroll={handleScroll}
      >
        <div
          data-testid="content"
          ref={(el) => {
            contentRef.current = el;
          }}
        >
          <div
            data-testid="latest-turn"
            ref={(el) => {
              latestTurnRef.current = el;
              if (el) {
                Object.defineProperty(el, "offsetTop", {
                  value: latestTurnOffsetTop,
                  configurable: true,
                });
              }
            }}
          />
        </div>
      </div>
      <button
        type="button"
        data-testid="send-btn"
        onClick={onMessageSent}
      >
        send
      </button>
      <button
        type="button"
        data-testid="jump-btn"
        data-visible={showJumpBottom ? "true" : "false"}
        onClick={scrollToBottom}
      >
        jump
      </button>
    </div>
  );
}

let resizeCallbacks: ResizeObserverCallback[] = [];

class MockResizeObserver {
  cb: ResizeObserverCallback;
  constructor(cb: ResizeObserverCallback) {
    this.cb = cb;
    resizeCallbacks.push(cb);
  }
  observe() {}
  unobserve() {}
  disconnect() {
    resizeCallbacks = resizeCallbacks.filter((item) => item !== this.cb);
  }
}

function triggerContentResize() {
  for (const cb of [...resizeCallbacks]) {
    cb([], {} as ResizeObserver);
  }
}

describe("useWorkspaceScroll", () => {
  beforeEach(() => {
    resetWorkspaceScrollMemory();
    resizeCallbacks = [];
    vi.stubGlobal("ResizeObserver", MockResizeObserver);
  });

  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  it("forces bottom stickiness on message send even when reading upper page, and follows ResizeObserver growth", () => {
    const { rerender } = render(
      <ScrollHarness
        runId="run_done_1"
        isLiveOrPending={false}
        isMultiTurn={false}
        hydrated={true}
        scrollHeight={2400}
      />,
    );

    const scroller = screen.getByTestId("scroller");
    // Single-turn completed run starts at top (0)
    expect(scroller.scrollTop).toBe(0);
    expect(screen.getByTestId("jump-btn")).toHaveAttribute(
      "data-visible",
      "true",
    );

    // User reads mid-page at 300px, then sends a follow-up message
    scroller.scrollTop = 300;
    fireEvent.scroll(scroller);
    expect(screen.getByTestId("jump-btn")).toHaveAttribute(
      "data-visible",
      "true",
    );

    fireEvent.click(screen.getByTestId("send-btn"));
    expect(scroller.scrollTop).toBe(2400);
    expect(screen.getByTestId("jump-btn")).toHaveAttribute(
      "data-visible",
      "false",
    );

    // Subsequent async live log / turn expansion grows scrollHeight -> stays pinned to bottom
    defineScrollGeometry(scroller, 3600, 500);
    act(() => {
      triggerContentResize();
    });
    expect(scroller.scrollTop).toBe(3600);

    // Also follows contentDeps update (new turn + status running)
    rerender(
      <ScrollHarness
        runId="run_done_1"
        isLiveOrPending={true}
        isMultiTurn={true}
        hydrated={true}
        contentDeps={[2, 1, 1, "running", 120]}
        scrollHeight={4400}
      />,
    );
    expect(scroller.scrollTop).toBe(4400);
  });

  it("immediately yields scroll control when user wheels up so growth never fights the user", () => {
    render(
      <ScrollHarness
        runId="run_live_1"
        isLiveOrPending={true}
        isMultiTurn={false}
        hydrated={true}
        scrollHeight={2000}
      />,
    );

    const scroller = screen.getByTestId("scroller");
    expect(scroller.scrollTop).toBe(2000);

    // User wheels up and scrolls to 900px
    fireEvent.wheel(scroller, { deltaY: -120 });
    scroller.scrollTop = 900;
    fireEvent.scroll(scroller);
    expect(screen.getByTestId("jump-btn")).toHaveAttribute(
      "data-visible",
      "true",
    );

    // Content keeps streaming & growing -> must NOT yank scrollTop back to bottom
    defineScrollGeometry(scroller, 3200, 500);
    act(() => {
      triggerContentResize();
    });
    expect(scroller.scrollTop).toBe(900);
  });

  it("anchors live runs to bottom, single-turn completed runs to top, and multi-turn completed runs to latest turn top across slim-to-full hydration", () => {
    // 1. Live run -> bottom
    const { rerender } = render(
      <ScrollHarness
        runId="run_active"
        isLiveOrPending={true}
        isMultiTurn={true}
        hydrated={true}
        scrollHeight={2800}
      />,
    );
    const scroller = screen.getByTestId("scroller");
    expect(scroller.scrollTop).toBe(2800);

    // 2. Single-turn completed run -> top (0)
    rerender(
      <ScrollHarness
        runId="run_single_done"
        isLiveOrPending={false}
        isMultiTurn={false}
        hydrated={true}
        scrollHeight={4000}
      />,
    );
    expect(scroller.scrollTop).toBe(0);

    // 3. Multi-turn completed run: slim frame first (offsetTop=600), then hydrated full frame (offsetTop=2100)
    rerender(
      <ScrollHarness
        runId="run_multi_done"
        isLiveOrPending={false}
        isMultiTurn={true}
        hydrated={false}
        scrollHeight={1200}
        latestTurnOffsetTop={600}
      />,
    );
    expect(scroller.scrollTop).toBe(584); // 600 - 16

    // Full run arrives asynchronously and pushes latest turn down to 2100 -> re-anchors cleanly
    rerender(
      <ScrollHarness
        runId="run_multi_done"
        isLiveOrPending={false}
        isMultiTurn={true}
        hydrated={true}
        contentDeps={[3, 0, 0, "done", 3500]}
        scrollHeight={4800}
        latestTurnOffsetTop={2100}
      />,
    );
    expect(scroller.scrollTop).toBe(2084); // 2100 - 16
  });

  it("restores saved reading position across run switches (including slim-to-full expansion) and evicts FIFO beyond 64 entries", () => {
    const { rerender } = render(
      <ScrollHarness
        runId="run_a"
        isLiveOrPending={false}
        isMultiTurn={false}
        hydrated={true}
        scrollHeight={4000}
      />,
    );
    const scroller = screen.getByTestId("scroller");

    // Read halfway through run_a at 1650px
    scroller.scrollTop = 1650;
    fireEvent.scroll(scroller);
    expect(getWorkspaceScrollMemory("run_a")).toEqual({
      top: 1650,
      atBottom: false,
    });

    // Switch to run_b (active -> sticks to bottom)
    rerender(
      <ScrollHarness
        runId="run_b"
        isLiveOrPending={true}
        isMultiTurn={false}
        hydrated={true}
        scrollHeight={1800}
      />,
    );
    expect(scroller.scrollTop).toBe(1800);
    expect(getWorkspaceScrollMemory("run_b")?.atBottom).toBe(true);

    // Switch back to run_a while still slim (scrollHeight=900 < 1650), then hydrate to 4000px
    rerender(
      <ScrollHarness
        runId="run_a"
        isLiveOrPending={false}
        isMultiTurn={false}
        hydrated={false}
        scrollHeight={900}
      />,
    );
    // Clamped during slim frame, without overwriting remembered target 1650
    expect(scroller.scrollTop).toBe(400);
    expect(getWorkspaceScrollMemory("run_a")?.top).toBe(1650);

    // Once full run expands height, ResizeObserver / hydrated restores exact 1650px
    rerender(
      <ScrollHarness
        runId="run_a"
        isLiveOrPending={false}
        isMultiTurn={false}
        hydrated={true}
        scrollHeight={4000}
      />,
    );
    expect(scroller.scrollTop).toBe(1650);

    // FIFO eviction beyond MAX_SCROLL_MEMORY (64)
    for (let i = 0; i < MAX_SCROLL_MEMORY + 5; i++) {
      rerender(
        <ScrollHarness
          runId={`run_fifo_${i}`}
          isLiveOrPending={false}
          isMultiTurn={false}
          hydrated={true}
          scrollHeight={1000}
        />,
      );
    }
    expect(getWorkspaceScrollMemory("run_a")).toBeUndefined();
    expect(getWorkspaceScrollMemory("run_fifo_0")).toBeUndefined();
    expect(
      getWorkspaceScrollMemory(`run_fifo_${MAX_SCROLL_MEMORY + 4}`),
    ).toBeDefined();
  });

  it("prevents jump-to-bottom flicker mid smooth-scroll until reaching bottom or interrupted by user", () => {
    const scrollToSpy = vi.fn();
    render(
      <ScrollHarness
        runId="run_long"
        isLiveOrPending={false}
        isMultiTurn={false}
        hydrated={true}
        scrollHeight={10000}
        onScrollToSpy={scrollToSpy}
      />,
    );

    const scroller = screen.getByTestId("scroller");
    expect(screen.getByTestId("jump-btn")).toHaveAttribute(
      "data-visible",
      "true",
    );

    // Click jump-to-bottom -> smooth scroll starts and hides button immediately
    fireEvent.click(screen.getByTestId("jump-btn"));
    expect(scrollToSpy).toHaveBeenCalledWith({
      top: 10000,
      behavior: "smooth",
    });
    expect(screen.getByTestId("jump-btn")).toHaveAttribute(
      "data-visible",
      "false",
    );

    // Mid-flight scroll events far from bottom must NOT flash the button back
    scroller.scrollTop = 3000;
    fireEvent.scroll(scroller);
    expect(screen.getByTestId("jump-btn")).toHaveAttribute(
      "data-visible",
      "false",
    );

    scroller.scrollTop = 7000;
    fireEvent.scroll(scroller);
    expect(screen.getByTestId("jump-btn")).toHaveAttribute(
      "data-visible",
      "false",
    );

    // Arriving near bottom (< 48px) settles cleanly into stickBottom
    scroller.scrollTop = 9480; // dist = 10000 - 9480 - 500 = 20 < 48
    fireEvent.scroll(scroller);
    expect(screen.getByTestId("jump-btn")).toHaveAttribute(
      "data-visible",
      "false",
    );

    // If user subsequently presses ArrowUp and scrolls away, button reappears normally
    fireEvent.keyDown(scroller, { key: "ArrowUp" });
    scroller.scrollTop = 5000;
    fireEvent.scroll(scroller);
    expect(screen.getByTestId("jump-btn")).toHaveAttribute(
      "data-visible",
      "true",
    );
  });
});
