// [INPUT]: 依赖 internal/store 的信箱与任务板查询，以及标准库 context、fmt、io、os、strings
// [OUTPUT]: 提供轮内未读信箱随路提示 notifyUnreadPeerMail* 与共享任务板去重提示 notifyExistingBoardTasks*
// [POS]: cmd/ensemble 的协作杠杆轻量旁路提示器，在不消费未读态与不改写 stdout 的前提下提示 live agent
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/exposir/agent-ensemble/internal/store"
)

// notifyUnreadPeerMailTo surfaces unread peer mailbox messages onto w (typically stderr)
// when a live worker calls coordination levers mid-turn, without mutating stdout or popping
// unread state (so Pass 1 idle hot-wake still fires if the worker exits without reading).
func notifyUnreadPeerMailTo(ctx context.Context, st *store.Store, rootID string, w io.Writer) {
	runID := strings.TrimSpace(os.Getenv("ENSEMBLE_RUN_ID"))
	if runID == "" || rootID == "" || w == nil {
		return
	}
	msgs, err := st.PeekUndeliveredMail(ctx, rootID, runID)
	if err != nil || len(msgs) == 0 {
		return
	}
	fmt.Fprintf(w, "[ensemble mailbox] %d unread peer message(s) — run `ensemble msg inbox` to acknowledge:\n", len(msgs))
	limit := len(msgs)
	if limit > 5 {
		limit = 5
	}
	for _, m := range msgs[:limit] {
		scope := "direct"
		if m.ToRun == "*" {
			scope = "broadcast"
		}
		fmt.Fprintf(w, "  #%d [%s %s] from=%s: %s\n", m.Seq, m.Kind, scope, m.FromRun, trimLine(m.Body, 140))
	}
	if len(msgs) > limit {
		fmt.Fprintf(w, "  ... (+%d more)\n", len(msgs)-limit)
	}
}

func notifyUnreadPeerMail(ctx context.Context, st *store.Store, rootID string) {
	notifyUnreadPeerMailTo(ctx, st, rootID, os.Stderr)
}

// notifyExistingBoardTasksTo alerts a live worker adding a new task when peers already
// hold active open/in_progress tasks on the shared board, reducing cold-start duplicate overlap.
func notifyExistingBoardTasksTo(ctx context.Context, st *store.Store, rootID, excludeTaskID string, w io.Writer) {
	runID := strings.TrimSpace(os.Getenv("ENSEMBLE_RUN_ID"))
	if runID == "" || rootID == "" || w == nil {
		return
	}
	tasks, err := st.ListTeamTasks(ctx, rootID)
	if err != nil || len(tasks) == 0 {
		return
	}
	var active []store.TeamTask
	for _, t := range tasks {
		if t.ID == excludeTaskID || (t.Status != store.TaskOpen && t.Status != store.TaskInProgress) {
			continue
		}
		active = append(active, t)
	}
	if len(active) == 0 {
		return
	}
	fmt.Fprintf(w, "[ensemble board] %d other active task(s) already on board:\n", len(active))
	limit := len(active)
	if limit > 5 {
		limit = 5
	}
	for _, t := range active[:limit] {
		owner := t.OwnerRunID
		if owner == "" {
			owner = "-"
		}
		fmt.Fprintf(w, "  %s [%s] owner=%s: %s\n", t.ID, t.Status, owner, trimLine(t.Title, 96))
	}
	if len(active) > limit {
		fmt.Fprintf(w, "  ... (+%d more)\n", len(active)-limit)
	}
}

func notifyExistingBoardTasks(ctx context.Context, st *store.Store, rootID, excludeTaskID string) {
	notifyExistingBoardTasksTo(ctx, st, rootID, excludeTaskID, os.Stderr)
}
