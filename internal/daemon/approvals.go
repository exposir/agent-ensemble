// [INPUT]: 依赖同包 Daemon/Broker、internal/store 的 Approval 存储、internal/guard 的 Auto 分级分类器与 internal/sandbox 的宿主代执行，以及标准库 context、fmt、strings
// [OUTPUT]: 提供 ProcessAutoApprovals、executeAutoApprovedHostCmd、notifyApprovalCreated 与待审批去重表清理方法
// [POS]: internal/daemon 的审批流转与特权执行层，在真实宿主机环境为 depth-0 组长/入口执行 Auto 放行的宿主命令并留痕，其余待审卡片去重推送 approval.created SSE
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package daemon

import (
	"context"
	"fmt"
	"strings"

	"github.com/exposir/agent-ensemble/internal/guard"
	"github.com/exposir/agent-ensemble/internal/sandbox"
	"github.com/exposir/agent-ensemble/internal/store"
)

// ProcessAutoApprovals evaluates pending approvals under Auto Mode and emits approval.created
// exactly once for every approval that remains pending for a human (manual mode, --confirm,
// or non-root requests). Verified depth-0 Lead/Swarm Gateway host-exec approvals auto-execute
// out-of-band on the real host inside the daemon (free of worker sandbox guard-bin/hooks) with
// full approval audit & blackboard trace.
func (d *Daemon) ProcessAutoApprovals(ctx context.Context) {
	autoMode := d.store.GetApprovalMode(ctx) == store.ApprovalModeAuto
	pending, err := d.store.ListApprovals(ctx, store.ApprovalPending, 200)
	if err != nil {
		return
	}
	stillPending := make(map[string]bool, len(pending))
	for _, apr := range pending {
		if autoMode {
			isPrivilegedRoot := false
			if rid := strings.TrimSpace(apr.RunID); rid != "" {
				if r, rerr := d.store.GetRun(ctx, rid); rerr == nil && r.Depth == 0 {
					isPrivilegedRoot = true
				}
			}
			dec := guard.EvaluateAutoApprovalWithPrivilege(apr, isPrivilegedRoot)
			if dec.Decision != guard.DecisionRequiresHuman {
				status := store.ApprovalRejected
				if dec.Allow {
					status = store.ApprovalApproved
				}
				if claimed, cerr := d.store.ClaimApproval(ctx, apr.ID, status, dec.Decision, dec.Reason); cerr == nil {
					d.forgetApprovalNotified(claimed.ID)
					if claimed.Status == store.ApprovalApproved && strings.TrimSpace(claimed.ExecCmd) != "" {
						if claimed.RunID != "" {
							d.publishRunEvent(ctx, "run.updated", claimed.ProjectID, claimed.RunID, fmt.Sprintf("Host exec started for %s", claimed.ID))
						}
						go d.executeAutoApprovedHostCmd(ctx, claimed, dec.Reason)
						continue
					}
					if out, derr := d.store.FinalizeApproval(ctx, claimed.ID, ""); derr == nil {
						if strings.TrimSpace(out.ExecCmd) != "" {
							d.store.PostApprovalBoardTrace(ctx, out)
						}
						aprCopy := out
						d.broker.Publish(Event{
							Type:      "approval.decided",
							ProjectID: out.ProjectID,
							RefID:     out.ID,
							Message:   fmt.Sprintf("Auto-mode %s -> %s (%s)", out.ID, out.Status, dec.Reason),
							Approval:  &aprCopy,
						})
						continue
					}
				}
				if cur, gerr := d.store.GetApproval(ctx, apr.ID); gerr != nil || cur.Status != store.ApprovalPending {
					d.forgetApprovalNotified(apr.ID)
					continue
				}
			}
		}
		stillPending[apr.ID] = true
		d.notifyApprovalCreated(apr, apr.Title)
	}
	d.pruneNotifiedApprovals(ctx, stillPending)
}

func (d *Daemon) executeAutoApprovedHostCmd(ctx context.Context, claimed store.Approval, reason string) {
	outStr, execErr := sandbox.ExecuteApprovedOnHost(ctx, claimed.ExecDir, claimed.ExecCmd)
	execOut := outStr
	if execErr != nil {
		execOut = strings.TrimSpace(outStr + "\n(host exec error: " + execErr.Error() + ")")
	}
	out, err := d.store.FinalizeApproval(ctx, claimed.ID, execOut)
	if err != nil {
		return
	}
	d.store.PostApprovalBoardTrace(ctx, out)
	aprCopy := out
	d.broker.Publish(Event{
		Type:      "approval.decided",
		ProjectID: out.ProjectID,
		RefID:     out.ID,
		Message:   fmt.Sprintf("Auto-mode %s -> %s (%s)", out.ID, out.Status, reason),
		Approval:  &aprCopy,
	})
}

func (d *Daemon) markApprovalNotified(id string) bool {
	d.approvalMu.Lock()
	defer d.approvalMu.Unlock()
	if d.notifiedPendingApprovals[id] {
		return false
	}
	d.notifiedPendingApprovals[id] = true
	return true
}

func (d *Daemon) forgetApprovalNotified(id string) {
	d.approvalMu.Lock()
	delete(d.notifiedPendingApprovals, id)
	d.approvalMu.Unlock()
}

// notifyApprovalCreated publishes approval.created for a pending approval exactly once.
func (d *Daemon) notifyApprovalCreated(apr store.Approval, fallbackMessage string) {
	if !d.markApprovalNotified(apr.ID) {
		return
	}
	msg := strings.TrimSpace(apr.Title)
	if msg == "" {
		msg = strings.TrimSpace(fallbackMessage)
	}
	aprCopy := apr
	d.broker.Publish(Event{
		Type:      "approval.created",
		ProjectID: aprCopy.ProjectID,
		RefID:     aprCopy.ID,
		Message:   msg,
		Approval:  &aprCopy,
	})
}

// pruneNotifiedApprovals drops dedup entries for approvals that left the pending state so the
// notification map never grows without bound across long-lived daemon sessions.
func (d *Daemon) pruneNotifiedApprovals(ctx context.Context, pending map[string]bool) {
	d.approvalMu.Lock()
	var stale []string
	for id := range d.notifiedPendingApprovals {
		if !pending[id] {
			stale = append(stale, id)
		}
	}
	d.approvalMu.Unlock()
	for _, id := range stale {
		if apr, err := d.store.GetApproval(ctx, id); err != nil || apr.Status != store.ApprovalPending {
			d.forgetApprovalNotified(id)
		}
	}
}
