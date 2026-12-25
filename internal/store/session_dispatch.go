// [INPUT]: 依赖同包 Store（db/rdb 双池）、runs.go 的 insertRunExec/steerRunTx/scanRun 与 types.go
// [OUTPUT]: 导出单事务原子派发方法（GetProjectChief、DispatchToProjectChief、SteerOrQueueRun、DispatchToScheduleLead）
// [POS]: internal/store 的会话组长与巡航规则单事务原子路由层，消除查-建竞态与忙时入箱 TOCTOU
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// GetProjectChief returns the workspace's standing Chief Coordinator run (depth=0, mode='chief').
func (s *Store) GetProjectChief(ctx context.Context, projectID string) (Run, error) {
	row := s.rdb.QueryRowContext(ctx, `
		SELECT `+runSelectCols+` FROM runs
		WHERE project_id=? AND depth=0 AND mode='chief'
		ORDER BY created_at ASC LIMIT 1`, projectID)
	return scanRun(row)
}

func queueUrgentLeadMailTx(ctx context.Context, tx *sql.Tx, r Run, actor, message string) error {
	now := time.Now().UTC()
	_, err := tx.ExecContext(ctx, `
		INSERT INTO posts(project_id, root_run_id, channel, from_run, to_run, kind, tag, ref, body, no_wake, delivered_to_json, created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		r.ProjectID, r.ID, "team:"+r.ID, actor, r.ID, "message", "human", "", message, 0, marshalJSON([]string{actor}), formatTime(now),
	)
	return err
}

func steerOrQueueTx(ctx context.Context, tx *sql.Tx, r Run, actor, message string) (Run, bool, error) {
	if r.Status == RunIdle || r.Status.IsTerminal() {
		out, err := steerRunTx(ctx, tx, r, actor, message)
		return out, false, err
	}
	if r.Depth == 0 && (r.Mode == RunModeTeam || r.Mode == RunModeChief) {
		if err := queueUrgentLeadMailTx(ctx, tx, r, actor, message); err != nil {
			return Run{}, false, err
		}
		return r, true, nil
	}
	return Run{}, false, fmt.Errorf("cannot steer run %s while status is %s (wait or cancel first)", r.ID, r.Status)
}

// DispatchToProjectChief atomically creates, warm-steers, or queues into a workspace Chief Coordinator.
func (s *Store) DispatchToProjectChief(
	ctx context.Context,
	projectIDOrName, message, agentCLI, model string,
	sandboxMode SandboxMode,
	verifyCmd string,
) (run Run, created bool, queuedToMailbox bool, err error) {
	message = strings.TrimSpace(message)
	if message == "" {
		return Run{}, false, false, errors.New("message is required")
	}
	proj, err := s.GetProject(ctx, projectIDOrName)
	if err != nil {
		return Run{}, false, false, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Run{}, false, false, err
	}
	defer func() { _ = tx.Rollback() }()

	chief, err := scanRun(tx.QueryRowContext(ctx, `
		SELECT `+runSelectCols+` FROM runs
		WHERE project_id=? AND depth=0 AND mode='chief'
		ORDER BY created_at ASC LIMIT 1`, proj.ID))
	if errors.Is(err, ErrNotFound) {
		r, cerr := insertRunExec(ctx, tx, Run{
			ProjectID:   proj.ID,
			Depth:       0,
			Mode:        RunModeChief,
			Label:       "常驻组长 · " + proj.Name,
			Goal:        message,
			SandboxMode: sandboxMode,
			AgentCLI:    strings.TrimSpace(agentCLI),
			Model:       strings.TrimSpace(model),
			VerifyCmd:   strings.TrimSpace(verifyCmd),
			Priority:    90,
			CreatedBy:   "human",
		})
		if cerr != nil {
			return Run{}, false, false, cerr
		}
		if err := tx.Commit(); err != nil {
			return Run{}, false, false, err
		}
		return r, true, false, nil
	}
	if err != nil {
		return Run{}, false, false, err
	}

	out, queued, serr := steerOrQueueTx(ctx, tx, chief, "human", message)
	if serr != nil {
		return Run{}, false, false, serr
	}
	if !queued && (strings.TrimSpace(agentCLI) != "" || strings.TrimSpace(model) != "" || sandboxMode != "" || strings.TrimSpace(verifyCmd) != "") {
		if v := strings.TrimSpace(agentCLI); v != "" {
			out.AgentCLI = v
		}
		if v := strings.TrimSpace(model); v != "" {
			out.Model = v
		}
		if sandboxMode != "" {
			out.SandboxMode = sandboxMode
		}
		if v := strings.TrimSpace(verifyCmd); v != "" {
			out.VerifyCmd = v
		}
		_, _ = tx.ExecContext(ctx, `
			UPDATE runs SET agent_cli=?, model=?, sandbox_mode=?, verify_cmd=?, updated_at=? WHERE id=?`,
			out.AgentCLI, out.Model, string(out.SandboxMode), out.VerifyCmd, formatTime(time.Now().UTC()), out.ID)
	}
	if err := tx.Commit(); err != nil {
		return Run{}, false, false, err
	}
	return out, false, queued, nil
}

// SteerOrQueueRun atomically warm-steers an idle/terminal session or queues an urgent mailbox
// message onto an active Session Lead inside a single SQLite write transaction (zero TOCTOU).
func (s *Store) SteerOrQueueRun(ctx context.Context, id, actor, message string) (Run, bool, error) {
	message = strings.TrimSpace(message)
	if message == "" {
		return Run{}, false, errors.New("steer message is required")
	}
	if strings.TrimSpace(actor) == "" {
		actor = "human"
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Run{}, false, err
	}
	defer func() { _ = tx.Rollback() }()

	r, err := scanRun(tx.QueryRowContext(ctx, `SELECT `+runSelectCols+` FROM runs WHERE id=?`, id))
	if err != nil {
		return Run{}, false, err
	}
	out, queued, serr := steerOrQueueTx(ctx, tx, r, actor, message)
	if serr != nil {
		return Run{}, false, serr
	}
	if err := tx.Commit(); err != nil {
		return Run{}, false, err
	}
	return out, queued, nil
}

// DispatchToScheduleLead atomically creates, warm-steers, or queues onto a per-schedule dedicated
// Session Lead (`巡航 · <name>`) inside one serialized write transaction (zero duplicate roots).
func (s *Store) DispatchToScheduleLead(ctx context.Context, sc Schedule, prompt string) (run Run, created bool, queuedToMailbox bool, err error) {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		prompt = strings.TrimSpace(sc.Goal)
	}
	ownerKey := "schedule:" + sc.ID
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Run{}, false, false, err
	}
	defer func() { _ = tx.Rollback() }()

	existing, err := scanRun(tx.QueryRowContext(ctx, `
		SELECT `+runSelectCols+` FROM runs
		WHERE project_id=? AND depth=0 AND created_by=?
		ORDER BY created_at ASC LIMIT 1`, sc.ProjectID, ownerKey))
	if errors.Is(err, ErrNotFound) {
		r, cerr := insertRunExec(ctx, tx, Run{
			ProjectID:   sc.ProjectID,
			Depth:       0,
			Mode:        RunModeTeam,
			Label:       "巡航 · " + sc.Name,
			Goal:        prompt,
			SandboxMode: sc.SandboxMode,
			VerifyCmd:   sc.VerifyCmd,
			Priority:    50,
			CreatedBy:   ownerKey,
		})
		if cerr != nil {
			return Run{}, false, false, cerr
		}
		if err := tx.Commit(); err != nil {
			return Run{}, false, false, err
		}
		return r, true, false, nil
	}
	if err != nil {
		return Run{}, false, false, err
	}
	out, queued, serr := steerOrQueueTx(ctx, tx, existing, ownerKey, prompt)
	if serr != nil {
		return Run{}, false, false, serr
	}
	if err := tx.Commit(); err != nil {
		return Run{}, false, false, err
	}
	return out, false, queued, nil
}
