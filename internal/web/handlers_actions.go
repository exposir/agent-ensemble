// [INPUT]: 依赖同包 Server、internal/store、internal/daemon、internal/runner、internal/sandbox 与标准库 net/http
// [OUTPUT]: 提供工作区常驻总管派发（POST /api/projects/{id}/chief）、会话动作（详情、live、diff、priority、archive、close、retry-failed、steer、cancel、land、clean）及任务池、黑板、审批、STATE.md、定时调度路由
// [POS]: internal/web 的实体操作与变更路由层，写操作完成后推送结构化 SSE 增量帧并唤醒守护进程
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/exposir/agent-ensemble/internal/daemon"
	"github.com/exposir/agent-ensemble/internal/runner"
	"github.com/exposir/agent-ensemble/internal/sandbox"
	"github.com/exposir/agent-ensemble/internal/store"
)

func (s *Server) handleProjectAction(w http.ResponseWriter, r *http.Request) {
	trimmed := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/projects/"), "/")
	parts := strings.Split(trimmed, "/")
	if len(parts) != 2 || parts[1] != "chief" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	projRef := parts[0]
	var req struct {
		Message     string            `json:"message"`
		AgentCLI    string            `json:"agent_cli"`
		Model       string            `json:"model"`
		SandboxMode store.SandboxMode `json:"sandbox_mode"`
		VerifyCmd   string            `json:"verify_cmd"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	run, created, queued, err := s.store.DispatchToProjectChief(
		r.Context(), projRef, req.Message, req.AgentCLI, req.Model, req.SandboxMode, req.VerifyCmd,
	)
	if err != nil {
		code := http.StatusBadRequest
		if err == store.ErrNotFound {
			code = http.StatusNotFound
		}
		writeJSON(w, code, map[string]string{"error": err.Error()})
		return
	}
	slim := store.CompactRunForOverview(run)
	evType := "run.updated"
	evMsg := "Dispatched message to Chief " + run.ID
	if created {
		evType = "run.created"
		evMsg = "Created standing Chief " + run.ID
	} else if queued {
		evMsg = "Queued message to busy Chief mailbox " + run.ID
	}
	s.publishEvent(daemon.Event{
		Type:      evType,
		ProjectID: run.ProjectID,
		RefID:     run.ID,
		Message:   evMsg,
		Run:       &slim,
	})
	s.notifyDaemon()
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, map[string]any{
		"run":               run,
		"created":           created,
		"queued_to_mailbox": queued,
	})
}

func (s *Server) handleRunAction(w http.ResponseWriter, r *http.Request) {
	trimmed := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/runs/"), "/")
	if trimmed == "" {
		http.NotFound(w, r)
		return
	}
	parts := strings.Split(trimmed, "/")
	if len(parts) == 1 && r.Method == http.MethodGet {
		run, err := s.store.GetRun(r.Context(), parts[0])
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		writeJSONCompressed(w, r, http.StatusOK, run)
		return
	}
	if len(parts) != 2 {
		http.NotFound(w, r)
		return
	}
	id, action := parts[0], parts[1]
	ctx := r.Context()

	if r.Method == http.MethodGet {
		switch action {
		case "live":
			run, err := s.store.GetRun(ctx, id)
			if err != nil {
				writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
				return
			}
			logText := runner.ReadLiveLog(s.store.HomeDir(), "", run.ID, !run.Status.IsTerminal(), 32*1024)
			writeJSON(w, http.StatusOK, map[string]any{
				"id":         run.ID,
				"status":     run.Status,
				"log":        logText,
				"updated_at": run.UpdatedAt,
			})
			return
		case "diff":
			run, err := s.store.GetRun(ctx, id)
			if err != nil {
				writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
				return
			}
			var repoRoot string
			if proj, err := s.store.GetProject(ctx, run.ProjectID); err == nil {
				repoRoot = proj.Path
			}
			statOnly := r.URL.Query().Get("stat") == "1"
			rep, err := sandbox.InspectDiff(ctx, repoRoot, run.WorktreePath, run.BranchName, statOnly)
			if err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			writeJSON(w, http.StatusOK, rep)
			return
		default:
			http.NotFound(w, r)
			return
		}
	}

	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	switch action {
	case "archive":
		var req struct {
			Archived *bool `json:"archived"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		archived := true
		if req.Archived != nil {
			archived = *req.Archived
		}
		affected, err := s.store.ArchiveRunFamily(ctx, id, archived)
		if err != nil {
			code := http.StatusBadRequest
			switch {
			case errors.Is(err, store.ErrNotFound):
				code = http.StatusNotFound
			case errors.Is(err, store.ErrRunFamilyActive):
				code = http.StatusConflict
			}
			writeJSON(w, code, map[string]string{"error": err.Error()})
			return
		}
		family, _ := s.store.ListTeamPeers(ctx, id)
		if len(family) == 0 {
			if root, rerr := s.store.GetRun(ctx, id); rerr == nil {
				family = []store.Run{root}
			}
		}
		verb := "Archived"
		if !archived {
			verb = "Restored"
		}
		for i := range family {
			slim := store.CompactRunForOverview(family[i])
			s.publishEvent(daemon.Event{
				Type:      "run.updated",
				ProjectID: family[i].ProjectID,
				RefID:     family[i].ID,
				Message:   fmt.Sprintf("%s session %s (%d runs)", verb, id, affected),
				Run:       &slim,
			})
		}
		s.notifyDaemon()
		writeJSON(w, http.StatusOK, map[string]any{
			"id":       id,
			"archived": archived,
			"affected": affected,
		})
	case "priority":
		var req struct {
			Priority int `json:"priority"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		out, err := s.store.SetRunPriority(ctx, id, req.Priority)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		slim := store.CompactRunForOverview(out)
		s.publishEvent(daemon.Event{
			Type:      "run.updated",
			ProjectID: out.ProjectID,
			RefID:     out.ID,
			Message:   fmt.Sprintf("Priority %s -> %d", out.ID, out.Priority),
			Run:       &slim,
		})
		s.notifyDaemon()
		writeJSON(w, http.StatusOK, out)
	case "close":
		var (
			n   int
			err error
		)
		rootID := s.store.ResolveRootRunID(ctx, id)
		if s.daemon != nil {
			n, err = s.daemon.CloseTeam(ctx, rootID)
		} else {
			n, err = s.store.CloseTeam(ctx, rootID, true)
			if err == nil {
				s.publish("run.done", "", rootID, fmt.Sprintf("Closed team %s (%d peers)", rootID, n))
			}
		}
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"status": "done", "closed": n})
	case "retry-failed":
		var req struct {
			Message string `json:"message"`
		}
		if r.ContentLength != 0 {
			_ = json.NewDecoder(r.Body).Decode(&req)
		}
		rootID := s.store.ResolveRootRunID(ctx, id)
		woken, err := s.store.RetryFailedTeamRuns(ctx, id, "human", req.Message)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		for i := range woken {
			slim := store.CompactRunForOverview(woken[i])
			s.publishEvent(daemon.Event{
				Type:      "run.updated",
				ProjectID: woken[i].ProjectID,
				RefID:     woken[i].ID,
				Message:   "Retried failed shard " + woken[i].ID,
				Run:       &slim,
			})
		}
		if rootRun, rerr := s.store.GetRun(ctx, rootID); rerr == nil {
			slimRoot := store.CompactRunForOverview(rootRun)
			s.publishEvent(daemon.Event{
				Type:      "run.updated",
				ProjectID: rootRun.ProjectID,
				RefID:     rootRun.ID,
				Message:   fmt.Sprintf("Retrying %d failed run(s) in %s", len(woken), rootRun.ID),
				Run:       &slimRoot,
			})
		}
		s.notifyDaemon()
		writeJSON(w, http.StatusOK, map[string]any{"retried": len(woken), "runs": woken})
	case "steer":
		var req struct {
			Message string `json:"message"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		out, queued, err := s.store.SteerOrQueueRun(ctx, id, "human", req.Message)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		slim := store.CompactRunForOverview(out)
		evMsg := "Steered " + out.ID
		if queued {
			evMsg = "Queued follow-up to active Lead mailbox " + out.ID
			w.Header().Set("X-Ensemble-Queued", "1")
		}
		s.publishEvent(daemon.Event{
			Type:      "run.created",
			ProjectID: out.ProjectID,
			RefID:     out.ID,
			Message:   evMsg,
			Run:       &slim,
		})
		s.notifyDaemon()
		writeJSON(w, http.StatusOK, out)
	case "cancel":
		if s.daemon != nil {
			if err := s.daemon.CancelRun(ctx, id); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
		} else {
			if err := s.store.UpdateRunStatus(ctx, id, store.RunCancelled, "", "", "", "cancelled by human", 0, 0); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			s.publish("run.cancelled", "", id, "Cancelled "+id)
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "cancelled"})
	case "land":
		var req struct {
			Message string `json:"message"`
			Cleanup *bool  `json:"cleanup"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		cleanup := true
		if req.Cleanup != nil {
			cleanup = *req.Cleanup
		}
		run, err := s.store.GetRun(ctx, id)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		if !run.Status.IsTerminal() {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "wait for run to finish before landing worktree"})
			return
		}
		proj, err := s.store.GetProject(ctx, run.ProjectID)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		msg := strings.TrimSpace(req.Message)
		if msg == "" {
			title := run.Label
			if title == "" && len(run.Turns) > 0 {
				title = run.Turns[0].Prompt
			}
			if idx := strings.IndexByte(title, '\n'); idx >= 0 {
				title = title[:idx]
			}
			if len(title) > 64 {
				title = truncateUTF8Bytes(title, 64)
			}
			msg = fmt.Sprintf("feat(%s): %s (%s)", proj.Name, strings.TrimSpace(title), run.ID)
		}
		res, err := sandbox.LandWorktree(ctx, s.store.HomeDir(), proj.Path, run.WorktreePath, run.BranchName, msg, cleanup)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if res.Cleaned {
			_ = s.store.ClearWorktreeByPath(ctx, run.WorktreePath)
			_ = s.store.ClearRunWorktree(ctx, run.ID)
		}
		shortSHA := res.CommitSHA
		if len(shortSHA) > 8 {
			shortSHA = shortSHA[:8]
		}
		_, _ = s.store.PostMessage(ctx, store.Post{
			ProjectID: proj.ID,
			Channel:   proj.Name,
			FromRun:   "human",
			Tag:       "landed",
			Ref:       shortSHA,
			Body:      fmt.Sprintf("Landed %s into %s (%s)", run.ID, proj.Name, shortSHA),
		})
		s.publish("run.updated", proj.ID, run.ID, "Landed "+run.ID)
		writeJSON(w, http.StatusOK, res)
	case "clean":
		var req struct {
			Force bool `json:"force"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		run, err := s.store.GetRun(ctx, id)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		if !run.Status.IsTerminal() {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "cancel or wait for run before cleaning worktree"})
			return
		}
		var repoRoot string
		if proj, err := s.store.GetProject(ctx, run.ProjectID); err == nil {
			repoRoot = proj.Path
		}
		if err := sandbox.CleanWorktree(ctx, s.store.HomeDir(), repoRoot, run.WorktreePath, run.BranchName, req.Force); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		_ = s.store.ClearWorktreeByPath(ctx, run.WorktreePath)
		_ = s.store.ClearRunWorktree(ctx, run.ID)
		s.publish("run.updated", run.ProjectID, run.ID, "Cleaned worktree for "+run.ID)
		writeJSON(w, http.StatusOK, map[string]string{"status": "cleaned"})
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) handleTasks(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	switch r.Method {
	case http.MethodGet:
		rootID := r.URL.Query().Get("root")
		list, err := s.store.ListTeamTasks(ctx, rootID)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		if list == nil {
			list = []store.TeamTask{}
		}
		writeJSON(w, http.StatusOK, list)
	case http.MethodPost:
		var t store.TeamTask
		if err := json.NewDecoder(r.Body).Decode(&t); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if t.ProjectID == "" && t.RootRunID != "" {
			if rr, err := s.store.GetRun(ctx, t.RootRunID); err == nil {
				t.ProjectID = rr.ProjectID
			}
		}
		out, err := s.store.CreateTeamTask(ctx, t)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		s.publishEvent(daemon.Event{
			Type:      "task.updated",
			ProjectID: out.ProjectID,
			RefID:     out.ID,
			Message:   "Added task " + out.ID,
			Task:      &out,
		})
		s.notifyDaemon()
		writeJSON(w, http.StatusCreated, out)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleBoard(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	switch r.Method {
	case http.MethodGet:
		proj := r.URL.Query().Get("project")
		ch := r.URL.Query().Get("channel")
		tag := r.URL.Query().Get("tag")
		grep := r.URL.Query().Get("grep")
		list, err := s.store.ListPosts(ctx, proj, ch, tag, grep, 0, 80)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, list)
	case http.MethodPost:
		var p store.Post
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if p.ProjectID != "" {
			if proj, err := s.store.GetProject(ctx, p.ProjectID); err == nil {
				p.ProjectID = proj.ID
			}
		}
		out, err := s.store.PostMessage(ctx, p)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		s.publishEvent(daemon.Event{
			Type:      "post.created",
			ProjectID: out.ProjectID,
			RefID:     fmt.Sprintf("#%d", out.Seq),
			Message:   out.Body,
			Post:      &out,
		})
		if !out.NoWake {
			s.notifyDaemon()
		}
		writeJSON(w, http.StatusCreated, out)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleApprovals(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	st := store.ApprovalStatus(r.URL.Query().Get("status"))
	list, err := s.store.ListApprovals(r.Context(), st, 80)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleApprovalDecide(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/api/approvals/")
	id = strings.TrimSuffix(id, "/decide")
	var req struct {
		Status   store.ApprovalStatus `json:"status"`
		Decision string               `json:"decision"`
		Note     string               `json:"note"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	apr, err := s.store.GetApproval(r.Context(), id)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}

	var execOut string
	if req.Status == store.ApprovalApproved && apr.ExecCmd != "" {
		out, execErr := sandbox.ExecuteApprovedOnHost(r.Context(), apr.ExecDir, apr.ExecCmd)
		execOut = out
		if execErr != nil {
			execOut = strings.TrimSpace(out + "\n(host exec error: " + execErr.Error() + ")")
		}
	}

	out, err := s.store.DecideApproval(r.Context(), id, req.Status, req.Decision, req.Note, execOut)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	s.publishEvent(daemon.Event{
		Type:      "approval.decided",
		ProjectID: out.ProjectID,
		RefID:     out.ID,
		Message:   fmt.Sprintf("Approval %s -> %s", out.ID, out.Status),
		Approval:  &out,
	})
	s.notifyDaemon()
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleApprovalMode(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]string{"mode": string(s.store.GetApprovalMode(ctx))})
	case http.MethodPost, http.MethodPut:
		var req struct {
			Mode store.ApprovalMode `json:"mode"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if err := s.store.SetApprovalMode(ctx, req.Mode); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if req.Mode == store.ApprovalModeAuto && s.daemon != nil {
			s.daemon.ProcessAutoApprovals(ctx)
		}
		s.publish("approval.decided", "", "approval_mode", "Approval mode -> "+string(req.Mode))
		writeJSON(w, http.StatusOK, map[string]string{"mode": string(req.Mode)})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleStateFile(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		projParam := r.URL.Query().Get("project")
		if projParam == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "project query parameter required"})
			return
		}
		proj, err := s.store.GetProject(r.Context(), projParam)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		path, err := s.store.EnsureStateFile(proj)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		b, _ := os.ReadFile(path)
		writeJSON(w, http.StatusOK, map[string]string{
			"project": proj.Name,
			"path":    path,
			"content": string(b),
		})
	case http.MethodPut:
		var req struct {
			Project string `json:"project"`
			Content string `json:"content"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		proj, err := s.store.GetProject(r.Context(), req.Project)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		path, err := s.store.EnsureStateFile(proj)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		if err := os.WriteFile(path, []byte(req.Content), 0o644); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"path": path, "status": "saved"})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleSchedules(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	switch r.Method {
	case http.MethodGet:
		list, err := s.store.ListSchedules(ctx)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, list)
	case http.MethodPost:
		var sc store.Schedule
		if err := json.NewDecoder(r.Body).Decode(&sc); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if p, err := s.store.GetProject(ctx, sc.ProjectID); err == nil {
			sc.ProjectID = p.ID
			if sc.TriggerMode == store.TriggerGitChange && sc.LastSeenSHA == "" {
				sc.LastSeenSHA = sandbox.ReadRepoHeadSHA(p.Path)
			}
		}
		out, err := s.store.CreateSchedule(ctx, sc)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusCreated, out)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleScheduleAction(w http.ResponseWriter, r *http.Request) {
	trimmed := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/schedules/"), "/")
	parts := strings.Split(trimmed, "/")
	if len(parts) == 1 && r.Method == http.MethodDelete {
		if err := s.store.DeleteSchedule(r.Context(), parts[0]); err != nil {
			code := http.StatusInternalServerError
			if err == store.ErrNotFound {
				code = http.StatusNotFound
			}
			writeJSON(w, code, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if len(parts) != 2 {
		http.NotFound(w, r)
		return
	}
	id, action := parts[0], parts[1]
	sc, err := s.store.GetSchedule(r.Context(), id)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	switch action {
	case "run":
		var (
			out  store.Run
			rerr error
		)
		switch sc.TargetMode {
		case store.RunModeChief:
			out, _, _, rerr = s.store.DispatchToProjectChief(r.Context(), sc.ProjectID, sc.Goal, "", "", sc.SandboxMode, sc.VerifyCmd)
		case store.RunModeSwarm:
			out, _, _, rerr = s.store.CreateSwarm(r.Context(), store.SwarmRequest{
				ProjectID:   sc.ProjectID,
				Label:       "巡航蜂群 · " + sc.Name,
				Goal:        sc.Goal,
				Workers:     3,
				SandboxMode: sc.SandboxMode,
				VerifyCmd:   sc.VerifyCmd,
				CreatedBy:   "schedule:" + sc.ID,
			})
		case store.RunModeTeam, "":
			out, _, _, rerr = s.store.DispatchToScheduleLead(r.Context(), sc, sc.Goal)
		default:
			out, rerr = s.store.CreateRun(r.Context(), store.Run{
				ProjectID:   sc.ProjectID,
				Mode:        sc.TargetMode,
				Label:       "巡航 · " + sc.Name,
				Goal:        sc.Goal,
				SandboxMode: sc.SandboxMode,
				VerifyCmd:   sc.VerifyCmd,
				Priority:    60,
				CreatedBy:   "schedule:" + sc.ID,
			})
		}
		if rerr != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": rerr.Error()})
			return
		}
		slim := store.CompactRunForOverview(out)
		s.publishEvent(daemon.Event{
			Type:      "run.created",
			ProjectID: out.ProjectID,
			RefID:     out.ID,
			Message:   "Triggered autopilot " + sc.Name,
			Run:       &slim,
		})
		s.notifyDaemon()
		writeJSON(w, http.StatusCreated, out)
	case "toggle":
		if err := s.store.SetScheduleEnabled(r.Context(), id, !sc.Enabled); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"enabled": !sc.Enabled})
	default:
		http.NotFound(w, r)
	}
}
