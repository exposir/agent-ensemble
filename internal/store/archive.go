// [INPUT]: 依赖同包 Store（db/rdb 双池）、runs.go 的 runSelectCols/scanRun 与 types.go 的 Run/RunStatus/TeamTask/Post
// [OUTPUT]: 导出 ArchiveRunFamily、ListArchivedRuns、GetRunFamilyDetail、RunFamilyDetail、归档校验哨兵与 steer 同事务整族解档辅助器
// [POS]: internal/store 的对话无损软归档与家族详情存储层，以 runs.archived_at 隐藏或恢复整族根会话并保持 worktree/计费/时间戳原样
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

var (
	ErrRunNotRoot      = errors.New("only root sessions (depth=0) can be archived")
	ErrRunFamilyActive = errors.New("cannot archive a session family with active members")
)

const archivedFamilyCTE = `WITH RECURSIVE family(id) AS (
	SELECT ?
	UNION ALL
	SELECT r.id FROM runs r JOIN family f ON r.parent_run_id = f.id
)`

// ArchiveRunFamily atomically archives or restores a root session and all descendants.
// Only terminal families may be archived; worktrees, branches, tasks and spend remain untouched.
func (s *Store) ArchiveRunFamily(ctx context.Context, runID string, archived bool) (int, error) {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return 0, ErrNotFound
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	var depth int
	var status string
	err = tx.QueryRowContext(ctx, `SELECT depth, status FROM runs WHERE id=?`, runID).Scan(&depth, &status)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, err
	}
	if depth != 0 {
		return 0, fmt.Errorf("%w: run %s has depth %d", ErrRunNotRoot, runID, depth)
	}

	if archived {
		var active int
		if err := tx.QueryRowContext(ctx, archivedFamilyCTE+`
			SELECT COUNT(*) FROM runs
			WHERE id IN (SELECT id FROM family)
			  AND status NOT IN ('done','failed','cancelled')`, runID).Scan(&active); err != nil {
			return 0, err
		}
		if active > 0 {
			return 0, fmt.Errorf("%w: %d member(s) are not terminal", ErrRunFamilyActive, active)
		}
	}

	now := formatTime(time.Now().UTC())
	archivedAt := ""
	if archived {
		archivedAt = now
	}
	res, err := tx.ExecContext(ctx, archivedFamilyCTE+`
		UPDATE runs SET archived_at=?
		WHERE id IN (SELECT id FROM family)`, runID, archivedAt)
	if err != nil {
		return 0, err
	}
	affected, _ := res.RowsAffected()
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return int(affected), nil
}

// ListArchivedRuns returns archived root sessions ordered by most recently archived.
func (s *Store) ListArchivedRuns(ctx context.Context, projectID string, limit int) ([]Run, error) {
	if limit <= 0 {
		limit = 50
	}
	clauses := []string{"depth=0", "(archived_at IS NOT NULL AND archived_at <> '')"}
	var args []any
	if projectID != "" {
		clauses = append(clauses, "project_id=?")
		args = append(args, projectID)
	}
	q := `SELECT ` + runSelectCols + ` FROM runs WHERE ` + strings.Join(clauses, " AND ") +
		` ORDER BY archived_at DESC, updated_at DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.rdb.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Run
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func resolveRootRunIDTx(ctx context.Context, tx *sql.Tx, runID string) (string, error) {
	var rootID string
	err := tx.QueryRowContext(ctx, `
		WITH RECURSIVE ancestors(id, parent_run_id) AS (
			SELECT id, parent_run_id FROM runs WHERE id=?
			UNION ALL
			SELECT r.id, r.parent_run_id FROM runs r JOIN ancestors a ON r.id = a.parent_run_id
		)
		SELECT id FROM ancestors WHERE parent_run_id='' LIMIT 1`, runID).Scan(&rootID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	return rootID, nil
}

func unarchiveFamilyTx(ctx context.Context, tx *sql.Tx, runID string) error {
	rootID, err := resolveRootRunIDTx(ctx, tx, runID)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, archivedFamilyCTE+`
		UPDATE runs SET archived_at=''
		WHERE id IN (SELECT id FROM family) AND archived_at IS NOT NULL AND archived_at <> ''`,
		rootID)
	return err
}

// RunFamilyDetail is the aggregate view backing GET /api/runs/{id}?family=1.
type RunFamilyDetail struct {
	Run        Run        `json:"run"`
	FamilyRuns []Run      `json:"family_runs"`
	Tasks      []TeamTask `json:"tasks"`
	Posts      []Post     `json:"posts"`
}

// GetRunFamilyDetail returns the requested run plus its full root-centric family tree, shared tasks and posts.
func (s *Store) GetRunFamilyDetail(ctx context.Context, runID string) (RunFamilyDetail, error) {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return RunFamilyDetail{}, ErrNotFound
	}
	r, err := s.GetRun(ctx, runID)
	if err != nil {
		return RunFamilyDetail{}, err
	}
	rootID := s.ResolveRootRunID(ctx, r.ID)
	family, err := s.ListTeamPeers(ctx, rootID)
	if err != nil {
		return RunFamilyDetail{}, err
	}
	if len(family) == 0 {
		family = []Run{r}
	}
	tasks, err := s.ListTeamTasks(ctx, rootID)
	if err != nil {
		return RunFamilyDetail{}, err
	}
	if tasks == nil {
		tasks = []TeamTask{}
	}
	posts, err := s.ListTeamPosts(ctx, rootID)
	if err != nil {
		return RunFamilyDetail{}, err
	}
	if posts == nil {
		posts = []Post{}
	}
	return RunFamilyDetail{Run: r, FamilyRuns: family, Tasks: tasks, Posts: posts}, nil
}
