// [INPUT]: 依赖 vitest、./api 的 api 单例与 ApiError 错误类型
// [OUTPUT]: 验证全部写请求附加 X-Ensemble-CSRF、Slim 概览头、归档家族接口契约、steerRun 按需 deliver 载荷与审批 409 清晰错误
// [POS]: web/src/lib 的统一 HTTP 通信出口契约回归单测，锁定跨端 CSRF 与冲突处理边界
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import { afterEach, describe, expect, it, vi } from "vitest";

import { api, ApiError } from "./api";

function installFetchMock() {
  const calls: Array<{ url: string; init?: RequestInit }> = [];
  const fn = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    calls.push({ url: String(input), init });
    return {
      ok: true,
      status: 200,
      text: async () => "",
      json: async () => ({}),
    } as unknown as Response;
  });
  vi.stubGlobal("fetch", fn);
  return { fn, calls };
}

function plainHeaders(init?: RequestInit): Record<string, string> {
  return (init?.headers || {}) as Record<string, string>;
}

describe("web api gateway contract", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("attaches X-Ensemble-CSRF: 1 to every write method including multipart uploads", async () => {
    const { calls } = installFetchMock();

    await api.archiveRun("run/1", true);
    await api.uploadAttachment(
      new File(["hello"], "note.txt", { type: "text/plain" }),
    );
    await api.createProject({ name: "proj", path: "/tmp/proj" });
    await api.createRun({ project_id: "p1", mode: "team", goal: "ship" });
    await api.dispatchToChief("p1", { message: "go" });
    await api.steerRun("r1", "redirect");
    await api.cancelRun("r1");
    await api.closeTeam("r1");
    await api.retryFailedTeam("r1");
    await api.createTask({ root_run_id: "r1", title: "task" });
    await api.setRunPriority("r1", 3);
    await api.landWorktree("r1", true);
    await api.cleanWorktree("r1", false);
    await api.decideApproval("a1", {
      status: "approved",
      decision: "ok",
      note: "looks good",
    });
    await api.setApprovalMode("manual");
    await api.postBoard({ body: "finding" });
    await api.saveStateFile("proj", "# state");
    await api.createSchedule({
      project_id: "p1",
      name: "nightly",
      interval_sec: 300,
      goal: "audit",
    });
    await api.deleteSchedule("sc1");
    await api.triggerSchedule("sc1", "toggle");

    expect(calls).toHaveLength(20);
    for (const call of calls) {
      const headers = plainHeaders(call.init);
      expect(headers["X-Ensemble-CSRF"]).toBe("1");
    }
    const upload = calls[1];
    expect(upload.url).toBe("/api/attachments");
    expect(upload.init?.method).toBe("POST");
    expect(upload.init?.body).toBeInstanceOf(FormData);
    expect(plainHeaders(upload.init)["Content-Type"]).toBeUndefined();
  });

  it("includes steer deliver target only when explicitly requested", async () => {
    const { calls } = installFetchMock();

    await api.steerRun("run/1", "status?");
    await api.steerRun("run/1", "status?", "gateway");
    await api.steerRun("run/1", "new task", "blackboard");

    expect(calls).toHaveLength(3);
    expect(calls.map((c) => JSON.parse(String(c.init?.body)))).toEqual([
      { message: "status?" },
      { message: "status?", deliver: "gateway" },
      { message: "new task", deliver: "blackboard" },
    ]);
    for (const call of calls) {
      expect(call.url).toBe("/api/runs/run%2F1/steer");
      expect(call.init?.method).toBe("POST");
      expect(plainHeaders(call.init)["Content-Type"]).toBe("application/json");
    }
  });

  it("keeps read requests CSRF-free and requests slim overview", async () => {
    const { calls } = installFetchMock();

    await api.getOverview();
    await api.getRun("r1");
    await api.fetchRunFamily("run/1");

    expect(calls.map((c) => c.url)).toEqual([
      "/api/overview",
      "/api/runs/r1",
      "/api/runs/run%2F1?family=1",
    ]);
    expect(plainHeaders(calls[0].init)["X-Ensemble-Slim"]).toBe("1");
    for (const call of calls) {
      expect(plainHeaders(call.init)["X-Ensemble-CSRF"]).toBeUndefined();
    }
  });

  it("surfaces a clear 409 conflict error when an approval was already decided", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => ({
        ok: false,
        status: 409,
        text: async () => JSON.stringify({ error: "approval already decided" }),
      })),
    );

    await expect(
      api.decideApproval("apr_1", {
        status: "approved",
        decision: "ok",
        note: "",
      }),
    ).rejects.toMatchObject({
      name: "ApiError",
      status: 409,
      message: "该审批已处理，可能已由他人或自动模式判定",
    });

    await expect(
      api.decideApproval("apr_1", {
        status: "approved",
        decision: "ok",
        note: "",
      }),
    ).rejects.toBeInstanceOf(ApiError);
  });

  it("preserves server error messages and status for non-conflict failures", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => ({
        ok: false,
        status: 400,
        text: async () => JSON.stringify({ error: "invalid run" }),
      })),
    );

    await expect(api.steerRun("bad", "x")).rejects.toMatchObject({
      name: "ApiError",
      status: 400,
      message: "invalid run",
    });
  });
});
