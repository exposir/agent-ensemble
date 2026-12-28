// [INPUT]: 依赖同包 Store 写连接、runs.go 的 scanRun/runSelectCols、team_mail.go 的未读查询与唤醒源判定，以及标准库 context、strings、time
// [OUTPUT]: 导出 WakeSwarmGatewayWithHumanMail 与 workerInheritedAgentModel，并提供蜂群种子任务解析 extractSwarmSeedTasks
// [POS]: internal/store 的 Swarm Gateway 人源邮件唤醒器与异构分层工蜂继承规则，隔离根主控 agy 默认配置与高吞吐工蜂默认配置
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package store

import (
	"context"
	"errors"
	"strings"
	"time"
)

// workerInheritedAgentModel resolves the agent/model a depth>0 worker inherits from its root.
// Root agy (or empty, which defaults to agy) yields empty strings so workers fall back to the
// project/global high-throughput defaults (claude + group/deepseek1214) instead of inheriting agy.
func workerInheritedAgentModel(rootAgent, rootModel string) (string, string) {
	agent := strings.TrimSpace(rootAgent)
	model := strings.TrimSpace(rootModel)
	if agent == "" || strings.EqualFold(agent, DefaultRootAgent) {
		return "", ""
	}
	if strings.HasPrefix(strings.ToLower(model), "gemini-4-neon-") {
		model = ""
	}
	return agent, model
}

func extractSwarmSeedTasks(goal string, explicit []string) []string {
	var out []string
	seen := make(map[string]bool)
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			return
		}
		seen[s] = true
		out = append(out, s)
	}
	for _, t := range explicit {
		add(t)
	}
	if len(out) > 0 {
		return out
	}
	var bullets []string
	for _, raw := range strings.Split(goal, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		trimmed := ""
		switch {
		case strings.HasPrefix(line, "- "):
			trimmed = strings.TrimSpace(line[2:])
		case strings.HasPrefix(line, "* "):
			trimmed = strings.TrimSpace(line[2:])
		case strings.HasPrefix(line, "• "):
			trimmed = strings.TrimSpace(strings.TrimPrefix(line, "• "))
		default:
			// Detect numbered bullets like "1. foo" or "2) bar".
			for i := 0; i < len(line) && i < 3; i++ {
				if line[i] >= '0' && line[i] <= '9' {
					continue
				}
				if i > 0 && (line[i] == '.' || line[i] == ')') && i+1 < len(line) && line[i+1] == ' ' {
					trimmed = strings.TrimSpace(line[i+2:])
				}
				break
			}
		}
		if trimmed != "" {
			bullets = append(bullets, trimmed)
		}
	}
	if len(bullets) >= 2 {
		for _, b := range bullets {
			add(b)
		}
	}
	return out
}

// WakeSwarmGatewayWithHumanMail wakes an idle Swarm Gateway ONLY for human/schedule-origin mail.
// Worker questions/broadcasts never wake the Gateway, and only consumed human mail is marked delivered.
func (s *Store) WakeSwarmGatewayWithHumanMail(
	ctx context.Context,
	rootRunID string,
	maxTurns, priority int,
	buildPrompt func(unread []Post) string,
) (int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	r, err := scanRun(tx.QueryRowContext(ctx, `SELECT `+runSelectCols+` FROM runs WHERE id=?`, rootRunID))
	if err != nil {
		return 0, err
	}
	if r.Depth != 0 || r.Mode != RunModeSwarm || r.Status != RunIdle {
		return 0, nil
	}
	allUnread, err := queryUnreadMailTx(ctx, tx, rootRunID, rootRunID)
	if err != nil {
		return 0, err
	}
	var humanMail []Post
	for _, m := range allUnread {
		if !m.NoWake && isWaveResetActor(m.FromRun) {
			humanMail = append(humanMail, m)
		}
	}
	if len(humanMail) == 0 {
		return 0, nil
	}
	resetActor := waveResetSender(humanMail)
	if maxTurns > 0 && len(r.Turns) >= maxTurns && resetActor == "" {
		return 0, nil
	}
	prompt := buildPrompt(humanMail)
	now := time.Now().UTC()
	r.Turns = append(r.Turns, RunTurn{
		Seq:       len(r.Turns) + 1,
		Prompt:    prompt,
		CreatedBy: resetActor,
		CreatedAt: now,
	})
	if priority <= 0 {
		priority = 95
	}
	res, err := tx.ExecContext(ctx, `
		UPDATE runs SET turns_json=?, status='pending', priority=?, claimed_by='', last_error='', updated_at=?
		WHERE id=? AND status='idle'`,
		marshalJSON(r.Turns), priority, formatTime(now), rootRunID)
	if err != nil {
		return 0, err
	}
	if aff, _ := res.RowsAffected(); aff == 0 {
		return 0, nil
	}
	for i := range humanMail {
		updated := append(append([]string(nil), humanMail[i].DeliveredTo...), rootRunID)
		if _, err := tx.ExecContext(ctx, `UPDATE posts SET delivered_to_json=? WHERE seq=?`, marshalJSON(updated), humanMail[i].Seq); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(humanMail), nil
}

func hasFollowupBroadcast(unread []Post) bool {
	for _, m := range unread {
		if !m.NoWake && m.ToRun == "*" && m.Tag == "followup" {
			return true
		}
	}
	return false
}

// CloseTeamDescendants transitions descendant runs (excluding rootRunID itself) to done,
// allowing a running depth-0 Team Lead that invoked `ensemble team close` mid-turn to finish
// emitting its final synthesis before transitioning to done.
func (s *Store) CloseTeamDescendants(ctx context.Context, rootRunID string, includeRunning bool) (int, error) {
	if rootRunID == "" {
		return 0, errors.New("root_run_id is required")
	}
	now := formatTime(time.Now().UTC())
	statusFilter := `status='idle'`
	if includeRunning {
		statusFilter = `status NOT IN ('done','failed','cancelled')`
	}
	q := `
		WITH RECURSIVE team_tree(id) AS (
			SELECT ?
			UNION ALL
			SELECT r.id FROM runs r JOIN team_tree t ON r.parent_run_id = t.id
		)
		UPDATE runs
		SET status='done', finished_at=CASE WHEN finished_at='' THEN ? ELSE finished_at END, updated_at=?
		WHERE id IN (SELECT id FROM team_tree) AND id<>? AND ` + statusFilter
	res, err := s.db.ExecContext(ctx, q, rootRunID, now, now, rootRunID)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

func effectiveSwarmPeerLimit(p Run, baseMax int) int {
	if baseMax <= 0 {
		return 0
	}
	if p.Depth > 0 && p.Mode == RunModeSwarm {
		for i := len(p.Turns) - 1; i >= 0; i-- {
			if p.Turns[i].CreatedBy == "followup-wave" {
				if prior := i; prior > 0 {
					return prior + baseMax
				}
				break
			}
		}
	}
	return baseMax
}
