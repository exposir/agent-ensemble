// [INPUT]: 依赖同包 Store 写连接、runs.go 的 scanRun/runSelectCols/insertRunExec、archive.go 的 resolveRootRunIDTx、session_dispatch.go 的 swarmWorkerGoal 与同包 swarm_gateway.go 的 workerInheritedAgentModel
// [OUTPUT]: 导出 MaxSwarmWorkers、SwarmScaleResult 与 ScaleSwarmWorkers，并提供热池查询、工蜂编号递增、默认标签同步与旧广播防误醒屏蔽辅助函数
// [POS]: internal/store 的蜂群热池弹性扩缩容存储层，与 swarm_gateway.go 协作完成黑板续波自动扩编与运行中按需扩容
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// MaxSwarmWorkers is the hard upper bound on equal depth-1 peers in a single swarm.
const MaxSwarmWorkers = 16

// SwarmScaleResult summarizes a swarm elastic scale-up or scale-down operation.
type SwarmScaleResult struct {
	Root       Run   `json:"root"`
	Woken      []Run `json:"woken"`
	Spawned    []Run `json:"spawned"`
	Cancelled  []Run `json:"cancelled"`
	PoolSize   int   `json:"pool_size"`
	ActiveSize int   `json:"active_size"`
}

func isGenericSwarmRootLabel(label string) bool {
	trimmed := strings.TrimSpace(label)
	if trimmed == "" || trimmed == "无组长蜂群（网关自动编队）" {
		return true
	}
	return strings.HasPrefix(trimmed, "无组长蜂群 (") && strings.HasSuffix(trimmed, ")")
}

func updateGenericSwarmRootLabelTx(ctx context.Context, tx *sql.Tx, root Run, totalPool int, nowStr string) error {
	if !isGenericSwarmRootLabel(root.Label) {
		return nil
	}
	var nextLabel string
	if strings.Contains(root.Label, "自动") || root.Label == "" {
		nextLabel = fmt.Sprintf("无组长蜂群 (%d工蜂 · 自动)", totalPool)
	} else {
		nextLabel = fmt.Sprintf("无组长蜂群 (%d工蜂)", totalPool)
	}
	if nextLabel == root.Label {
		return nil
	}
	_, err := tx.ExecContext(ctx, `UPDATE runs SET label=?, updated_at=? WHERE id=?`, nextLabel, nowStr, root.ID)
	return err
}

func parsePeerNumber(label string) int {
	lower := strings.ToLower(strings.TrimSpace(label))
	if !strings.HasPrefix(lower, "peer-") {
		return 0
	}
	rest := lower[len("peer-"):]
	end := 0
	for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
		end++
	}
	if end == 0 {
		return 0
	}
	n, err := strconv.Atoi(rest[:end])
	if err != nil || n < 0 {
		return 0
	}
	return n
}

func nextSwarmPeerIndex(existing []swarmWorkerCandidate) int {
	maxIdx := len(existing)
	for _, w := range existing {
		if n := parsePeerNumber(w.Label); n > maxIdx {
			maxIdx = n
		}
	}
	return maxIdx + 1
}

func spawnExtraSwarmWorkersTx(ctx context.Context, tx *sql.Tx, root Run, actor string, count, startIdx, totalPoolAfter int, nowStr string) ([]Run, error) {
	if count <= 0 {
		return nil, nil
	}
	workerGoal := swarmWorkerGoal(root.Goal, totalPoolAfter)
	workerAgent, workerModel := workerInheritedAgentModel(root.AgentCLI, root.Model)
	spawned := make([]Run, 0, count)
	for i := 0; i < count; i++ {
		w, err := insertRunExec(ctx, tx, Run{
			ProjectID:   root.ProjectID,
			ParentRunID: root.ID,
			Depth:       1,
			Mode:        RunModeSwarm,
			Label:       fmt.Sprintf("peer-%d", startIdx+i),
			Goal:        workerGoal,
			SandboxMode: root.SandboxMode,
			AgentCLI:    workerAgent,
			Model:       workerModel,
			Status:      RunPending,
			Priority:    70,
			VerifyCmd:   root.VerifyCmd,
			CreatedBy:   actor,
		})
		if err != nil {
			return nil, err
		}
		spawned = append(spawned, w)
	}
	if err := updateGenericSwarmRootLabelTx(ctx, tx, root, totalPoolAfter, nowStr); err != nil {
		return nil, err
	}
	return spawned, nil
}

func suppressExistingFollowupsForNewPeersTx(ctx context.Context, tx *sql.Tx, rootID string, newPeerIDs []string) error {
	if len(newPeerIDs) == 0 {
		return nil
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT seq, delivered_to_json FROM posts
		WHERE root_run_id=? AND to_run='*' AND tag='followup' AND no_wake=0`, rootID)
	if err != nil {
		return err
	}
	type postEntry struct {
		seq       int64
		delivered []string
	}
	var entries []postEntry
	for rows.Next() {
		var seq int64
		var delJSON string
		if err := rows.Scan(&seq, &delJSON); err != nil {
			rows.Close()
			return err
		}
		var delivered []string
		_ = json.Unmarshal([]byte(delJSON), &delivered)
		entries = append(entries, postEntry{seq: seq, delivered: delivered})
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	for _, e := range entries {
		seen := make(map[string]bool, len(e.delivered)+len(newPeerIDs))
		for _, id := range e.delivered {
			seen[id] = true
		}
		changed := false
		for _, pid := range newPeerIDs {
			if !seen[pid] {
				e.delivered = append(e.delivered, pid)
				seen[pid] = true
				changed = true
			}
		}
		if changed {
			if _, err := tx.ExecContext(ctx, `UPDATE posts SET delivered_to_json=? WHERE seq=?`, marshalJSON(e.delivered), e.seq); err != nil {
				return err
			}
		}
	}
	return nil
}

func querySwarmWorkersTx(ctx context.Context, tx *sql.Tx, rootID string) (all, active, terminal []swarmWorkerCandidate, err error) {
	rows, err := tx.QueryContext(ctx, `
		WITH RECURSIVE team_tree(id) AS (
			SELECT ?
			UNION ALL
			SELECT r.id FROM runs r JOIN team_tree t ON r.parent_run_id = t.id
		)
		SELECT id, label, status, updated_at FROM runs
		WHERE id IN (SELECT id FROM team_tree) AND id<>? AND depth>0
		ORDER BY updated_at DESC, id ASC`, rootID, rootID)
	if err != nil {
		return nil, nil, nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var w swarmWorkerCandidate
		var statusStr, updatedStr string
		if err := rows.Scan(&w.ID, &w.Label, &statusStr, &updatedStr); err != nil {
			return nil, nil, nil, err
		}
		w.Status = RunStatus(statusStr)
		w.UpdatedAt = parseTime(updatedStr)
		all = append(all, w)
		if w.Status.IsTerminal() {
			terminal = append(terminal, w)
		} else {
			active = append(active, w)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, nil, err
	}

	// Deterministic priority for warm selection: cleanly completed ("done") before failed/cancelled,
	// then most recently updated (hottest warm context), then ID ascending.
	sort.SliceStable(terminal, func(i, j int) bool {
		di := terminal[i].Status == RunDone
		dj := terminal[j].Status == RunDone
		if di != dj {
			return di
		}
		if !terminal[i].UpdatedAt.Equal(terminal[j].UpdatedAt) {
			return terminal[i].UpdatedAt.After(terminal[j].UpdatedAt)
		}
		return terminal[i].ID < terminal[j].ID
	})
	return all, active, terminal, nil
}

// ScaleSwarmWorkers atomically scales up a swarm worker pool (by explicit addCount or by
// targetTotal active concurrency, capped at MaxSwarmWorkers). Reopens sleeping warm workers
// before spawning new equal depth-1 peers when targeting concurrency, unarchives the family if
// archived, and reopens a terminal root to idle so the quiescence loop converges cleanly.
func (s *Store) ScaleSwarmWorkers(ctx context.Context, rootID string, addCount, targetTotal int) (SwarmScaleResult, error) {
	if addCount <= 0 && targetTotal <= 0 {
		return SwarmScaleResult{}, errors.New("add or target must be positive")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return SwarmScaleResult{}, err
	}
	defer func() { _ = tx.Rollback() }()

	resolvedRootID, err := resolveRootRunIDTx(ctx, tx, rootID)
	if err != nil {
		return SwarmScaleResult{}, err
	}
	root, err := scanRun(tx.QueryRowContext(ctx, `SELECT `+runSelectCols+` FROM runs WHERE id=?`, resolvedRootID))
	if err != nil {
		return SwarmScaleResult{}, err
	}
	if root.Depth != 0 || root.Mode != RunModeSwarm {
		return SwarmScaleResult{}, fmt.Errorf("run %s is not a swarm root", resolvedRootID)
	}

	if _, err := tx.ExecContext(ctx, `
		WITH RECURSIVE family(id) AS (
			SELECT ?
			UNION ALL
			SELECT r.id FROM runs r JOIN family f ON r.parent_run_id = f.id
		)
		UPDATE runs SET archived_at='' WHERE id IN (SELECT id FROM family) AND archived_at <> ''`, root.ID); err != nil {
		return SwarmScaleResult{}, err
	}
	root.ArchivedAt = nil

	all, active, terminal, err := querySwarmWorkersTx(ctx, tx, root.ID)
	if err != nil {
		return SwarmScaleResult{}, err
	}
	room := max(0, MaxSwarmWorkers-len(all))
	nowStr := formatTime(time.Now().UTC())

	var wakeTargets []swarmWorkerCandidate
	spawnNeed := 0
	if addCount > 0 {
		spawnNeed = min(addCount, room)
	} else {
		desired := min(targetTotal, MaxSwarmWorkers)
		if deficit := desired - len(active); deficit > 0 {
			for _, w := range terminal {
				if len(wakeTargets) >= deficit {
					break
				}
				wakeTargets = append(wakeTargets, w)
			}
			if remain := deficit - len(wakeTargets); remain > 0 {
				spawnNeed = min(remain, room)
			}
		}
	}

	var wokenRuns []Run
	for _, target := range wakeTargets {
		res, err := tx.ExecContext(ctx, `
			UPDATE runs SET status='idle', finished_at='', last_error='', claimed_by='', updated_at=?
			WHERE id=? AND status IN ('done','failed','cancelled')`, nowStr, target.ID)
		if err != nil {
			return SwarmScaleResult{}, err
		}
		if aff, _ := res.RowsAffected(); aff > 0 {
			if w, rerr := scanRun(tx.QueryRowContext(ctx, `SELECT `+runSelectCols+` FROM runs WHERE id=?`, target.ID)); rerr == nil {
				wokenRuns = append(wokenRuns, w)
			}
		}
	}

	var spawnedRuns []Run
	if spawnNeed > 0 {
		startIdx := nextSwarmPeerIndex(all)
		spawnedRuns, err = spawnExtraSwarmWorkersTx(ctx, tx, root, "human", spawnNeed, startIdx, len(all)+spawnNeed, nowStr)
		if err != nil {
			return SwarmScaleResult{}, err
		}
		newIDs := make([]string, 0, len(spawnedRuns))
		for _, sw := range spawnedRuns {
			newIDs = append(newIDs, sw.ID)
		}
		if err := suppressExistingFollowupsForNewPeersTx(ctx, tx, root.ID, newIDs); err != nil {
			return SwarmScaleResult{}, err
		}
	}

	if len(wokenRuns) > 0 || len(spawnedRuns) > 0 {
		if _, err := tx.ExecContext(ctx, `
			UPDATE runs SET status='idle', finished_at='', last_error='', claimed_by='', updated_at=?
			WHERE id=? AND status IN ('done','failed','cancelled')`, nowStr, root.ID); err != nil {
			return SwarmScaleResult{}, err
		}
	}

	updatedRoot, err := scanRun(tx.QueryRowContext(ctx, `SELECT `+runSelectCols+` FROM runs WHERE id=?`, root.ID))
	if err != nil {
		return SwarmScaleResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return SwarmScaleResult{}, err
	}
	if wokenRuns == nil {
		wokenRuns = []Run{}
	}
	if spawnedRuns == nil {
		spawnedRuns = []Run{}
	}
	return SwarmScaleResult{
		Root:       updatedRoot,
		Woken:      wokenRuns,
		Spawned:    spawnedRuns,
		Cancelled:  []Run{},
		PoolSize:   len(all) + len(spawnedRuns),
		ActiveSize: len(active) + len(wokenRuns) + len(spawnedRuns),
	}, nil
}
