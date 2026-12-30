// [INPUT]: 依赖 internal/store 的 Run、RunTurn、TeamTask、Post、Approval 模型与标准库 fmt、slices、strings、time
// [OUTPUT]: 导出 deriveTurnOrchestrationSummary、formatTurnOrchestrationLine、turnOrchestrationSummary 与 turnOrchestrationPeer
// [POS]: cmd/ensemble 的确定性轮次编排事实推导器，按时间窗口归因工蜂/队友参与、DAG 依赖、交叉质询与宿主执行，供 ensemble show 纯文本输出
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package main

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/exposir/agent-ensemble/internal/store"
)

const (
	turnWindowSlack      = 2 * time.Second
	maxRenderedPeerNames = 6
)

type turnOrchestrationPeer struct {
	ID    string
	Label string
}

type turnOrchestrationSummary struct {
	Headline      string
	Badge         string
	WorkerCount   int
	TotalWorkers  int
	HostExecCount int
	TaskCount     int
	DAGEdges      int
	CritiqueCount int
	Peers         []turnOrchestrationPeer
	Relation      string
}

type timeWindow struct {
	start time.Time
	end   time.Time
}

func (w timeWindow) contains(t time.Time) bool {
	if t.IsZero() {
		return false
	}
	if !w.start.IsZero() && t.Before(w.start) {
		return false
	}
	if !w.end.IsZero() && t.After(w.end) {
		return false
	}
	return true
}

func peerDisplayLabel(r store.Run) string {
	if lbl := strings.TrimSpace(r.Label); lbl != "" {
		return lbl
	}
	return r.ID
}

func resolveTurnIndex(run store.Run, turn store.RunTurn, turnIdx int) int {
	if turnIdx >= 0 && turnIdx < len(run.Turns) {
		return turnIdx
	}
	for i := range run.Turns {
		if run.Turns[i].Seq == turn.Seq && turn.Seq > 0 {
			return i
		}
	}
	return -1
}

func turnEndTime(run store.Run, turn store.RunTurn, turnStart time.Time) (time.Time, bool) {
	if turn.FinishedAt != nil && !turn.FinishedAt.IsZero() {
		end := *turn.FinishedAt
		if !turnStart.IsZero() && end.Before(turnStart) {
			end = turnStart
		}
		return end, true
	}
	return time.Time{}, false
}

func buildTurnWindow(run store.Run, turn store.RunTurn, idx int) (timeWindow, time.Time) {
	turnStart := turn.CreatedAt
	if turnStart.IsZero() {
		turnStart = run.CreatedAt
	}

	var prevEnd time.Time
	if idx > 0 && idx <= len(run.Turns) {
		prev := run.Turns[idx-1]
		if prev.FinishedAt != nil && !prev.FinishedAt.IsZero() {
			prevEnd = *prev.FinishedAt
		}
	}

	var nextStart time.Time
	if idx >= 0 && idx+1 < len(run.Turns) && !run.Turns[idx+1].CreatedAt.IsZero() {
		nextStart = run.Turns[idx+1].CreatedAt
	}

	var wStart time.Time
	if !turnStart.IsZero() {
		wStart = turnStart.Add(-turnWindowSlack)
		if !prevEnd.IsZero() && !prevEnd.After(turnStart) && wStart.Before(prevEnd) {
			wStart = prevEnd
		}
	}

	var wEnd time.Time
	if fin, ok := turnEndTime(run, turn, turnStart); ok {
		wEnd = fin.Add(turnWindowSlack)
		if !nextStart.IsZero() && !nextStart.Before(fin) && wEnd.After(nextStart) {
			wEnd = nextStart.Add(-time.Nanosecond)
		}
	} else if !nextStart.IsZero() {
		wEnd = nextStart.Add(-time.Nanosecond)
	}

	return timeWindow{start: wStart, end: wEnd}, nextStart
}

func buildQuiescedWindow(run store.Run, turn store.RunTurn, idx int) timeWindow {
	turnStart := turn.CreatedAt
	if turnStart.IsZero() {
		turnStart = run.CreatedAt
	}

	var wStart time.Time
	if idx > 0 && idx <= len(run.Turns) {
		prevNonQuiescedIdx := -1
		for i := idx - 1; i >= 0; i-- {
			if run.Turns[i].CreatedBy != "team-quiesced" {
				prevNonQuiescedIdx = i
				break
			}
		}
		if prevNonQuiescedIdx >= 0 && !run.Turns[prevNonQuiescedIdx].CreatedAt.IsZero() {
			anchor := run.Turns[prevNonQuiescedIdx].CreatedAt
			wStart = anchor.Add(-turnWindowSlack)
			if prevNonQuiescedIdx > 0 {
				earlier := run.Turns[prevNonQuiescedIdx-1]
				earlierBoundary := earlier.CreatedAt
				if earlier.FinishedAt != nil && !earlier.FinishedAt.IsZero() {
					earlierBoundary = *earlier.FinishedAt
				}
				if !earlierBoundary.IsZero() && !earlierBoundary.After(anchor) && wStart.Before(earlierBoundary) {
					wStart = anchor
				}
			}
		}
	}

	var wEnd time.Time
	if fin, ok := turnEndTime(run, turn, turnStart); ok {
		wEnd = fin.Add(turnWindowSlack)
	} else if !turnStart.IsZero() {
		wEnd = turnStart.Add(turnWindowSlack)
	}
	if idx >= 0 && idx+1 < len(run.Turns) && !run.Turns[idx+1].CreatedAt.IsZero() {
		nextStart := run.Turns[idx+1].CreatedAt
		if wEnd.IsZero() || wEnd.After(nextStart) {
			wEnd = nextStart.Add(-time.Nanosecond)
		}
	}
	return timeWindow{start: wStart, end: wEnd}
}

func collectChildRuns(run store.Run, peers []store.Run) ([]store.Run, store.RunMode) {
	seen := make(map[string]bool, len(peers))
	children := make([]store.Run, 0, len(peers))
	rootMode := run.Mode
	for _, p := range peers {
		if p.Depth == 0 && p.Mode != "" {
			rootMode = p.Mode
		}
		if p.ID == "" || p.ID == run.ID || p.Depth <= 0 || seen[p.ID] {
			continue
		}
		seen[p.ID] = true
		children = append(children, p)
	}
	return children, rootMode
}

func countWindowHostExecs(runID string, approvals []store.Approval, win timeWindow) int {
	n := 0
	for _, a := range approvals {
		if a.RunID != runID || strings.TrimSpace(a.ExecCmd) == "" {
			continue
		}
		if a.Status == store.ApprovalRejected {
			continue
		}
		if win.contains(a.CreatedAt) {
			n++
		}
	}
	return n
}

func countWindowTasksAndDAG(tasks []store.TeamTask, win timeWindow) (int, int) {
	taskCount := 0
	dagEdges := 0
	for _, t := range tasks {
		if !win.contains(t.CreatedAt) && !win.contains(t.UpdatedAt) {
			continue
		}
		taskCount++
		for _, dep := range t.BlockedBy {
			if strings.TrimSpace(dep) != "" {
				dagEdges++
			}
		}
	}
	return taskCount, dagEdges
}

func countWindowCritiques(posts []store.Post, win timeWindow) int {
	n := 0
	for _, p := range posts {
		if !win.contains(p.CreatedAt) {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(p.Kind)) {
		case "critique", "rebuttal":
			n++
		}
	}
	return n
}

func childParticipatedInWindow(child store.Run, win timeWindow) bool {
	if win.contains(child.CreatedAt) {
		return true
	}
	if len(child.Turns) > 0 {
		for _, ct := range child.Turns {
			if win.contains(ct.CreatedAt) {
				return true
			}
			if ct.FinishedAt != nil && win.contains(*ct.FinishedAt) {
				return true
			}
		}
		return false
	}
	if win.contains(child.UpdatedAt) {
		return true
	}
	if child.FinishedAt != nil && win.contains(*child.FinishedAt) {
		return true
	}
	return false
}

func isWakeupTurnActor(actor string) bool {
	switch strings.TrimSpace(actor) {
	case "followup-wave", "task-board", "mailbox":
		return true
	default:
		return false
	}
}

func childWokenInWindow(child store.Run, turnWin, followupWin timeWindow, followupPosts []store.Post) bool {
	for _, ct := range child.Turns {
		if isWakeupTurnActor(ct.CreatedBy) && turnWin.contains(ct.CreatedAt) {
			return true
		}
		if len(followupPosts) > 0 && ct.CreatedBy == "followup-wave" && followupWin.contains(ct.CreatedAt) {
			return true
		}
	}
	if len(followupPosts) > 0 && len(child.Turns) == 0 {
		for _, fp := range followupPosts {
			if slices.Contains(fp.DeliveredTo, child.ID) {
				continue
			}
			if followupWin.contains(child.UpdatedAt) && !child.UpdatedAt.Before(fp.CreatedAt) {
				return true
			}
		}
	}
	return false
}

func toOrchestrationPeers(runs []store.Run) []turnOrchestrationPeer {
	if len(runs) == 0 {
		return nil
	}
	out := make([]turnOrchestrationPeer, 0, len(runs))
	for _, r := range runs {
		out = append(out, turnOrchestrationPeer{
			ID:    r.ID,
			Label: peerDisplayLabel(r),
		})
	}
	return out
}

func appendRelationExtras(base string, dagEdges, critiqueCount int, includeCritique bool) string {
	var b strings.Builder
	b.WriteString(base)
	if dagEdges > 0 {
		fmt.Fprintf(&b, " · 含 %d 条 DAG 依赖", dagEdges)
	}
	if includeCritique && critiqueCount > 0 {
		fmt.Fprintf(&b, " · %d 次交叉质询", critiqueCount)
	}
	return b.String()
}

func deriveChildSummary(run store.Run, peers []store.Run, tasks []store.TeamTask) turnOrchestrationSummary {
	siblings, rootMode := collectChildRuns(run, peers)
	isSwarm := run.Mode == store.RunModeSwarm || rootMode == store.RunModeSwarm
	label := peerDisplayLabel(run)

	ownedTasks := 0
	for _, t := range tasks {
		if t.OwnerRunID == run.ID {
			ownedTasks++
		}
	}

	if isSwarm {
		relation := fmt.Sprintf("与 %d 名同伴共享黑板 · 认领 %d 任务", len(siblings), ownedTasks)
		return turnOrchestrationSummary{
			Headline:     fmt.Sprintf("平级工蜂 · %s（%s）", label, relation),
			Badge:        "平级工蜂",
			WorkerCount:  1,
			TotalWorkers: len(siblings) + 1,
			TaskCount:    ownedTasks,
			Relation:     relation,
		}
	}

	relation := fmt.Sprintf("直属组长 · 同队 %d 名同伴 · 认领 %d 任务", len(siblings), ownedTasks)
	return turnOrchestrationSummary{
		Headline:     fmt.Sprintf("团队成员 · %s（%s）", label, relation),
		Badge:        "团队成员",
		WorkerCount:  1,
		TotalWorkers: len(siblings) + 1,
		TaskCount:    ownedTasks,
		Relation:     relation,
	}
}

func deriveTurnOrchestrationSummary(
	run store.Run,
	turn store.RunTurn,
	turnIdx int,
	peers []store.Run,
	tasks []store.TeamTask,
	posts []store.Post,
	approvals []store.Approval,
) turnOrchestrationSummary {
	if run.Depth > 0 {
		return deriveChildSummary(run, peers, tasks)
	}

	idx := resolveTurnIndex(run, turn, turnIdx)
	children, _ := collectChildRuns(run, peers)
	totalWorkers := len(children)
	isSwarm := run.Mode == store.RunModeSwarm
	isSolo := run.Mode == store.RunModeSolo

	turnWin, nextStart := buildTurnWindow(run, turn, idx)
	hostExecCount := countWindowHostExecs(run.ID, approvals, turnWin)

	if turn.CreatedBy == "team-quiesced" {
		waveWin := buildQuiescedWindow(run, turn, idx)
		active := make([]store.Run, 0, len(children))
		for _, child := range children {
			if childParticipatedInWindow(child, waveWin) {
				active = append(active, child)
			}
		}
		taskCount, dagEdges := countWindowTasksAndDAG(tasks, waveWin)
		critiqueCount := countWindowCritiques(posts, waveWin)
		if isSwarm {
			rel := appendRelationExtras("平级并行", dagEdges, critiqueCount, true)
			return turnOrchestrationSummary{
				Headline:      fmt.Sprintf("无组长蜂群 · %d/%d 工蜂参与（%s）→ Gateway 静默收口", len(active), totalWorkers, rel),
				Badge:         "无组长蜂群",
				WorkerCount:   len(active),
				TotalWorkers:  totalWorkers,
				HostExecCount: hostExecCount,
				TaskCount:     taskCount,
				DAGEdges:      dagEdges,
				CritiqueCount: critiqueCount,
				Peers:         toOrchestrationPeers(active),
				Relation:      rel + " → Gateway 静默收口",
			}
		}
		rel := appendRelationExtras("Lead → 队友", dagEdges, 0, false)
		return turnOrchestrationSummary{
			Headline:      fmt.Sprintf("组长编排 · %d/%d 队友参与（%s → Lead 收口）", len(active), totalWorkers, rel),
			Badge:         "组长编排",
			WorkerCount:   len(active),
			TotalWorkers:  totalWorkers,
			HostExecCount: hostExecCount,
			TaskCount:     taskCount,
			DAGEdges:      dagEdges,
			CritiqueCount: critiqueCount,
			Peers:         toOrchestrationPeers(active),
			Relation:      rel + " → Lead 收口",
		}
	}

	var followupPosts []store.Post
	for _, p := range posts {
		if strings.EqualFold(strings.TrimSpace(p.Tag), "followup") && turnWin.contains(p.CreatedAt) {
			followupPosts = append(followupPosts, p)
		}
	}
	followupWin := turnWin
	if len(followupPosts) > 0 {
		followupWin = timeWindow{start: turnWin.start}
		if !nextStart.IsZero() {
			followupWin.end = nextStart.Add(-time.Nanosecond)
		}
	}

	spawned := make([]store.Run, 0, len(children))
	woken := make([]store.Run, 0, len(children))
	for _, child := range children {
		if turnWin.contains(child.CreatedAt) {
			spawned = append(spawned, child)
		} else if childWokenInWindow(child, turnWin, followupWin, followupPosts) {
			woken = append(woken, child)
		}
	}

	active := make([]store.Run, 0, len(spawned)+len(woken))
	active = append(active, spawned...)
	active = append(active, woken...)

	metricWin := turnWin
	if len(followupPosts) > 0 {
		metricWin = followupWin
	}
	taskCount, dagEdges := countWindowTasksAndDAG(tasks, metricWin)
	critiqueCount := countWindowCritiques(posts, metricWin)

	if len(active) > 0 {
		if isSwarm {
			if len(spawned) > 0 {
				rel := appendRelationExtras("平级并行", dagEdges, critiqueCount, true)
				return turnOrchestrationSummary{
					Headline:      fmt.Sprintf("无组长蜂群 · 本轮派发 %d 工蜂（%s）", len(active), rel),
					Badge:         "无组长蜂群",
					WorkerCount:   len(active),
					TotalWorkers:  totalWorkers,
					HostExecCount: hostExecCount,
					TaskCount:     taskCount,
					DAGEdges:      dagEdges,
					CritiqueCount: critiqueCount,
					Peers:         toOrchestrationPeers(active),
					Relation:      rel,
				}
			}
			rel := appendRelationExtras("共享黑板续波", dagEdges, critiqueCount, true)
			return turnOrchestrationSummary{
				Headline:      fmt.Sprintf("无组长蜂群 · 定向唤醒 %d/%d 热工蜂（%s）", len(active), totalWorkers, rel),
				Badge:         "无组长蜂群",
				WorkerCount:   len(active),
				TotalWorkers:  totalWorkers,
				HostExecCount: hostExecCount,
				TaskCount:     taskCount,
				DAGEdges:      dagEdges,
				CritiqueCount: critiqueCount,
				Peers:         toOrchestrationPeers(active),
				Relation:      rel,
			}
		}

		rel := appendRelationExtras("Lead → 队友", dagEdges, 0, false)
		headline := fmt.Sprintf("组长编排 · 本轮派发 %d 队友（%s）", len(active), rel)
		if len(spawned) == 0 {
			headline = fmt.Sprintf("组长编排 · 定向唤醒 %d/%d 队友（%s）", len(active), totalWorkers, rel)
		}
		return turnOrchestrationSummary{
			Headline:      headline,
			Badge:         "组长编排",
			WorkerCount:   len(active),
			TotalWorkers:  totalWorkers,
			HostExecCount: hostExecCount,
			TaskCount:     taskCount,
			DAGEdges:      dagEdges,
			CritiqueCount: critiqueCount,
			Peers:         toOrchestrationPeers(active),
			Relation:      rel,
		}
	}

	if hostExecCount > 0 {
		if isSwarm {
			return turnOrchestrationSummary{
				Headline:      fmt.Sprintf("入口直办 · 0 工蜂 · 宿主执行 %d 次（Gateway → Host Exec）", hostExecCount),
				Badge:         "入口直办",
				TotalWorkers:  totalWorkers,
				HostExecCount: hostExecCount,
				Relation:      "Gateway → Host Exec",
			}
		}
		if isSolo {
			return turnOrchestrationSummary{
				Headline:      fmt.Sprintf("单兵直办 · 0 队友 · 宿主执行 %d 次（Host Exec）", hostExecCount),
				Badge:         "单兵直办",
				TotalWorkers:  totalWorkers,
				HostExecCount: hostExecCount,
				Relation:      "Host Exec",
			}
		}
		return turnOrchestrationSummary{
			Headline:      fmt.Sprintf("组长直办 · 0 队友 · 宿主执行 %d 次（Lead → Host Exec）", hostExecCount),
			Badge:         "组长直办",
			TotalWorkers:  totalWorkers,
			HostExecCount: hostExecCount,
			Relation:      "Lead → Host Exec",
		}
	}

	if isSwarm {
		return turnOrchestrationSummary{
			Headline:     "入口直答 · 0 工蜂",
			Badge:        "入口直答",
			TotalWorkers: totalWorkers,
			Relation:     "Gateway 直答",
		}
	}
	if isSolo {
		return turnOrchestrationSummary{
			Headline:     "单兵直办 · 0 队友",
			Badge:        "单兵直办",
			TotalWorkers: totalWorkers,
			Relation:     "单兵直办",
		}
	}
	return turnOrchestrationSummary{
		Headline:     "组长直答 · 0 队友",
		Badge:        "组长直答",
		TotalWorkers: totalWorkers,
		Relation:     "Lead 直答",
	}
}

func joinPeerLabels(peers []turnOrchestrationPeer, limit int) string {
	if len(peers) == 0 {
		return ""
	}
	shown := peers
	extra := 0
	if limit > 0 && len(peers) > limit {
		shown = peers[:limit]
		extra = len(peers) - limit
	}
	names := make([]string, 0, len(shown))
	for _, p := range shown {
		names = append(names, p.Label)
	}
	if extra > 0 {
		return fmt.Sprintf("%s +%d", strings.Join(names, ", "), extra)
	}
	return strings.Join(names, ", ")
}

func formatTurnOrchestrationLine(
	run store.Run,
	turn store.RunTurn,
	turnIdx int,
	peers []store.Run,
	tasks []store.TeamTask,
	posts []store.Post,
	approvals []store.Approval,
) string {
	summary := deriveTurnOrchestrationSummary(run, turn, turnIdx, peers, tasks, posts, approvals)
	if len(summary.Peers) == 0 {
		return summary.Headline
	}
	return fmt.Sprintf("%s [%s]", summary.Headline, joinPeerLabels(summary.Peers, maxRenderedPeerNames))
}
