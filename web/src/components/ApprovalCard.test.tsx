import "@testing-library/jest-dom/vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import type { Approval } from "../types";
import { ApprovalAuditList, ApprovalCard } from "./ApprovalCard";

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

function makeApproval(overrides: Partial<Approval> & { id: string }): Approval {
  const now = "2026-12-30T06:00:00.000Z";
  return {
    project_id: "proj_1",
    run_id: "run_root1",
    category: "host_exec",
    title: `Approval ${overrides.id}`,
    context: "Auto host exec context",
    exec_cmd: "echo ok",
    status: "approved",
    decision: "auto-approved",
    decision_note: "auto allowed",
    created_at: now,
    decided_at: now,
    ...overrides,
  };
}

describe("ApprovalCard & ApprovalAuditList", () => {
  it("summary mode expands pending cards, collapses 22 settled records into one summary bar, and lazily expands row details and output", () => {
    const longCmd = `python3 -c "${"x".repeat(160)}"`;
    const multiLineOutput = '{"ok":true}\nline 2\nline 3\n';

    const pendingApr = makeApproval({
      id: "apr_pending_1",
      status: "pending",
      decision: undefined,
      decision_note: undefined,
      decided_at: undefined,
      title: "Need human confirmation for external deploy",
      exec_cmd: longCmd,
    });

    const settledApprovals: Approval[] = [
      ...Array.from({ length: 20 }, (_, idx) =>
        makeApproval({
          id: `apr_ok_${idx + 1}`,
          title: `Host check #${idx + 1}`,
          status: "approved",
          decision: "auto-approved",
          exec_cmd: idx === 0 ? longCmd : `echo step-${idx + 1}`,
          exec_output: idx === 0 ? multiLineOutput : `out-${idx + 1}`,
        }),
      ),
      ...Array.from({ length: 2 }, (_, idx) =>
        makeApproval({
          id: `apr_deny_${idx + 1}`,
          title: `Blocked command #${idx + 1}`,
          status: "rejected",
          decision: "auto-denied",
          decision_note: "matched redline rule",
          exec_cmd: "rm -rf /",
        }),
      ),
    ];

    render(
      <ApprovalAuditList
        approvals={[...settledApprovals, pendingApr]}
        onDecided={vi.fn()}
        mode="summary"
      />,
    );

    // Pending approval is immediately expanded with full command (no line-clamp)
    expect(
      screen.getByText("Need human confirmation for external deploy"),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "批准并在宿主执行" }),
    ).toBeInTheDocument();
    const pendingExecNodes = screen.getAllByTestId("approval-exec-cmd");
    expect(pendingExecNodes).toHaveLength(1);
    expect(pendingExecNodes[0]).not.toHaveClass("line-clamp-2");

    // 22 settled approvals collapse into a single summary bar
    const summaryBtn = screen.getByTestId("settled-approvals-summary");
    expect(summaryBtn).toHaveTextContent("Auto 审计");
    expect(summaryBtn).toHaveTextContent("20 放行");
    expect(summaryBtn).toHaveTextContent("2 拦截");
    expect(screen.queryAllByTestId("settled-approval-row")).toHaveLength(0);

    // Clicking summary bar reveals first 8 compact rows + expand-all button
    fireEvent.click(summaryBtn);
    expect(screen.getAllByTestId("settled-approval-row")).toHaveLength(8);
    expect(screen.getAllByTestId("approval-exec-cmd")).toHaveLength(1);

    const expandAllBtn = screen.getByTestId("settled-approvals-expand-all");
    expect(expandAllBtn).toHaveTextContent("展开全部 22 条");
    fireEvent.click(expandAllBtn);
    expect(screen.getAllByTestId("settled-approval-row")).toHaveLength(22);

    // Clicking a single compact row expands its full ApprovalCard with clamped long cmd & collapsed output
    fireEvent.click(screen.getByRole("button", { name: /Host check #1\b/ }));
    expect(screen.getAllByTestId("approval-exec-cmd")).toHaveLength(2);
    const settledCmdNode = screen.getAllByTestId("approval-exec-cmd")[1];
    expect(settledCmdNode).toHaveClass("line-clamp-2");

    const cmdToggle = screen.getByTestId("approval-cmd-toggle");
    expect(cmdToggle).toHaveTextContent("展开命令");
    fireEvent.click(cmdToggle);
    expect(settledCmdNode).not.toHaveClass("line-clamp-2");
    expect(cmdToggle).toHaveTextContent("收起");

    // exec_output stays collapsed until toggled
    expect(screen.queryByTestId("approval-exec-output")).not.toBeInTheDocument();
    const outToggle = screen.getByTestId("approval-output-toggle");
    expect(outToggle).toHaveTextContent("查看输出 (3 行)");
    fireEvent.click(outToggle);
    expect(screen.getByTestId("approval-exec-output")).toHaveTextContent(
      '{"ok":true}',
    );
    expect(outToggle).toHaveTextContent("收起输出 (3 行)");
  });

  it("compact mode pins pending cards at top and limits settled rows to maxInitial with expand-all toggle", () => {
    const settled = Array.from({ length: 8 }, (_, idx) =>
      makeApproval({
        id: `apr_c_${idx + 1}`,
        title: `Compact item #${idx + 1}`,
        exec_cmd: `echo compact-${idx + 1}`,
      }),
    );
    const pending = makeApproval({
      id: "apr_c_pending",
      status: "pending",
      decision: undefined,
      title: "Pending pinned item",
      exec_cmd: "git push origin main",
    });

    const { container } = render(
      <ApprovalAuditList
        approvals={[...settled, pending]}
        onDecided={vi.fn()}
        mode="compact"
        maxInitial={5}
        compactCard
      />,
    );

    // Pending card renders before settled compact container
    const compactContainer = screen.getByTestId("settled-approvals-compact");
    const pendingTitle = screen.getByText("Pending pinned item");
    expect(
      Boolean(
        pendingTitle.compareDocumentPosition(compactContainer) &
          Node.DOCUMENT_POSITION_FOLLOWING,
      ),
    ).toBe(true);
    expect(container.querySelectorAll('[data-testid="approval-exec-cmd"]')).toHaveLength(1);

    // Only first 5 settled rows render initially
    expect(screen.getAllByTestId("settled-approval-row")).toHaveLength(5);
    const expandBtn = screen.getByTestId("settled-approvals-expand-all");
    expect(expandBtn).toHaveTextContent("展开全部 8 条");

    fireEvent.click(expandBtn);
    expect(screen.getAllByTestId("settled-approval-row")).toHaveLength(8);
    expect(expandBtn).toHaveTextContent("收起至前 5 条");

    fireEvent.click(expandBtn);
    expect(screen.getAllByTestId("settled-approval-row")).toHaveLength(5);
  });

  it("clamps multiline settled commands (>2 lines) while keeping manual history label distinct", () => {
    const manualApproved = makeApproval({
      id: "apr_m_1",
      title: "Manual multiline command",
      decision: "approved",
      exec_cmd: "line1\nline2\nline3",
    });

    render(
      <ApprovalAuditList
        approvals={[manualApproved]}
        onDecided={vi.fn()}
        mode="summary"
      />,
    );

    const summaryBtn = screen.getByTestId("settled-approvals-summary");
    expect(summaryBtn).toHaveTextContent("历史审批：1 放行");

    cleanup();

    render(
      <ApprovalCard approval={manualApproved} onDecided={vi.fn()} />,
    );
    expect(screen.getByTestId("approval-exec-cmd")).toHaveClass("line-clamp-2");
    expect(screen.getByTestId("approval-cmd-toggle")).toHaveTextContent("展开命令");
  });
});
