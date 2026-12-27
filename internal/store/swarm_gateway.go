// [INPUT]: 依赖同包 Store 写连接、runs.go 的 scanRun/runSelectCols、team_mail.go 的未读查询与唤醒源判定，以及标准库 context、time
// [OUTPUT]: 导出 WakeSwarmGatewayWithHumanMail
// [POS]: internal/store 的 Swarm Gateway 人源邮件专用唤醒器，仅消费 human/schedule 邮件且不触碰工蜂广播
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package store

import (
	"context"
	"time"
)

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
