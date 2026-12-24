package web

import (
	"compress/gzip"
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/exposir/agent-ensemble/internal/daemon"
	"github.com/exposir/agent-ensemble/internal/runner"
	"github.com/exposir/agent-ensemble/internal/sandbox"
	"github.com/exposir/agent-ensemble/internal/store"
)

//go:embed all:static/dist
var staticFS embed.FS

type Server struct {
	store      *store.Store
	daemon     *daemon.Daemon
	mux        *http.ServeMux
	staticRoot fs.FS
	fileServer http.Handler
}

func NewServer(st *store.Store, d *daemon.Daemon) *Server {
	sub, err := fs.Sub(staticFS, "static/dist")
	if err != nil {
		sub = staticFS
	}
	s := &Server{
		store:      st,
		daemon:     d,
		mux:        http.NewServeMux(),
		staticRoot: sub,
		fileServer: http.FileServer(http.FS(sub)),
	}
	s.routes()
	return s
}

func (s *Server) Handler() http.Handler { return s.mux }

func (s *Server) ListenAndServe(ctx context.Context, addr string) error {
	srv := &http.Server{
		Addr:              addr,
		Handler:           s.mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()
	err := srv.ListenAndServe()
	if err == http.ErrServerClosed {
		return nil
	}
	return err
}

func (s *Server) routes() {
	s.mux.HandleFunc("/", s.handleIndex)
	s.mux.HandleFunc("/api/overview", s.handleOverview)
	s.mux.HandleFunc("/api/projects", s.handleProjects)
	s.mux.HandleFunc("/api/runs", s.handleRuns)
	s.mux.HandleFunc("/api/runs/", s.handleRunAction)
	s.mux.HandleFunc("/api/tasks", s.handleTasks)
	s.mux.HandleFunc("/api/board", s.handleBoard)
	s.mux.HandleFunc("/api/approvals", s.handleApprovals)
	s.mux.HandleFunc("/api/approvals/", s.handleApprovalDecide)
	s.mux.HandleFunc("/api/settings/approval-mode", s.handleApprovalMode)
	s.mux.HandleFunc("/api/state", s.handleStateFile)
	s.mux.HandleFunc("/api/schedules", s.handleSchedules)
	s.mux.HandleFunc("/api/schedules/", s.handleScheduleAction)
	s.mux.HandleFunc("/api/events", s.handleSSE)
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	p := strings.TrimPrefix(r.URL.Path, "/")
	if p != "" {
		if info, err := fs.Stat(s.staticRoot, p); err == nil && !info.IsDir() {
			if strings.HasPrefix(p, "assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			}
			s.fileServer.ServeHTTP(w, r)
			return
		}
		http.NotFound(w, r)
		return
	}
	b, err := fs.ReadFile(s.staticRoot, "index.html")
	if err != nil {
		http.Error(w, "missing ui", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(b)
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONCompressed(w http.ResponseWriter, r *http.Request, code int, v any) {
	raw, err := json.Marshal(v)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if len(raw) >= 2048 && strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Vary", "Accept-Encoding")
		w.WriteHeader(code)
		gz := gzip.NewWriter(w)
		_, _ = gz.Write(raw)
		_ = gz.Close()
		return
	}
	w.WriteHeader(code)
	_, _ = w.Write(append(raw, '\n'))
}

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	slimMode := r.URL.Query().Get("slim") == "1" || r.Header.Get("X-Ensemble-Slim") == "1"
	focusID := strings.TrimSpace(r.URL.Query().Get("focus"))

	stats, err := s.store.Stats(ctx)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	projects, _ := s.store.ListProjects(ctx)
	if projects == nil {
		projects = []store.Project{}
	}
	runs, _ := s.store.ListRuns(ctx, "", "", 120)
	if runs == nil {
		runs = []store.Run{}
	} else if slimMode {
		// Compact all runs to lightweight metadata + card snippets unless caller explicitly requested ?focus=<id>;
		// the active workspace and topology drawer lazily hydrate full unabridged turns via GET /api/runs/<id>.
		for i := range runs {
			if focusID != "" && runs[i].ID == focusID {
				continue
			}
			runs[i] = store.CompactRunForOverview(runs[i])
		}
	} else {
		// Backwards-compatible non-slim overview: bound early historical turn payload size.
		for i := range runs {
			if len(runs[i].Turns) <= 1 {
				continue
			}
			for j := 0; j < len(runs[i].Turns)-1; j++ {
				if len(runs[i].Turns[j].Output) > 12000 {
					runs[i].Turns[j].Output = truncateUTF8Bytes(runs[i].Turns[j].Output, 12000) + "\n\n...(早期轮次长文已在概览折叠)"
				}
				if len(runs[i].Turns[j].Prompt) > 8000 {
					runs[i].Turns[j].Prompt = truncateUTF8Bytes(runs[i].Turns[j].Prompt, 8000) + "\n...(省略)"
				}
			}
		}
	}
	approvals, _ := s.store.ListApprovals(ctx, "", 50)
	if approvals == nil {
		approvals = []store.Approval{}
	}
	posts, _ := s.store.ListPosts(ctx, "", "", "", "", 0, 160)
	if posts == nil {
		posts = []store.Post{}
	} else if slimMode {
		for i := range posts {
			posts[i].DeliveredTo = nil
			maxPostBytes := 640
			if posts[i].Kind == "decision" {
				maxPostBytes = 1200
			}
			if len(posts[i].Body) > maxPostBytes {
				posts[i].Body = truncateUTF8Bytes(posts[i].Body, maxPostBytes) + "..."
			}
		}
	}
	schedules, _ := s.store.ListSchedules(ctx)
	if schedules == nil {
		schedules = []store.Schedule{}
	}
	tasks, _ := s.store.ListTeamTasks(ctx, "")
	if tasks == nil {
		tasks = []store.TeamTask{}
	} else if slimMode {
		for i := range tasks {
			if len(tasks[i].Body) > 240 {
				tasks[i].Body = truncateUTF8Bytes(tasks[i].Body, 240) + "..."
			}
			if len(tasks[i].Result) > 420 {
				tasks[i].Result = truncateUTF8Bytes(tasks[i].Result, 420) + "..."
			}
		}
	}

	var liveHeadlines map[string]string
	if s.daemon != nil {
		liveHeadlines = s.daemon.LiveHeadlinesSnapshot()
	}
	if liveHeadlines == nil {
		liveHeadlines = map[string]string{}
	}

	writeJSONCompressed(w, r, http.StatusOK, map[string]any{
		"approval_mode":  s.store.GetApprovalMode(ctx),
		"stats":          stats,
		"projects":       projects,
		"runs":           runs,
		"approvals":      approvals,
		"posts":          posts,
		"schedules":      schedules,
		"tasks":          tasks,
		"live_headlines": liveHeadlines,
	})
}

func (s *Server) handleProjects(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	switch r.Method {
	case http.MethodGet:
		list, err := s.store.ListProjects(ctx)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, list)
	case http.MethodPost:
		var p store.Project
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		out, err := s.store.UpsertProject(ctx, p)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		s.publishEvent(daemon.Event{
			Type:      "project.upserted",
			ProjectID: out.ID,
			RefID:     out.ID,
			Message:   "Registered project " + out.Name,
			Project:   &out,
		})
		writeJSON(w, http.StatusCreated, out)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleRuns(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	switch r.Method {
	case http.MethodGet:
		proj := r.URL.Query().Get("project")
		st := store.RunStatus(r.URL.Query().Get("status"))
		list, err := s.store.ListRuns(ctx, proj, st, 100)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, list)
	case http.MethodPost:
		var run store.Run
		if err := json.NewDecoder(r.Body).Decode(&run); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if p, err := s.store.GetProject(ctx, run.ProjectID); err == nil {
			run.ProjectID = p.ID
		}
		out, err := s.store.CreateRun(ctx, run)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		slim := store.CompactRunForOverview(out)
		s.publishEvent(daemon.Event{
			Type:      "run.created",
			ProjectID: out.ProjectID,
			RefID:     out.ID,
			Message:   "Queued " + out.ID,
			Run:       &slim,
		})
		s.notifyDaemon()
		writeJSON(w, http.StatusCreated, out)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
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
	case "steer":
		var req struct {
			Message string `json:"message"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		out, err := s.store.SteerRun(ctx, id, req.Message)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		slim := store.CompactRunForOverview(out)
		s.publishEvent(daemon.Event{
			Type:      "run.created",
			ProjectID: out.ProjectID,
			RefID:     out.ID,
			Message:   "Steered " + out.ID,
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
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	trimmed := strings.TrimPrefix(r.URL.Path, "/api/schedules/")
	parts := strings.Split(trimmed, "/")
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
		out, err := s.store.CreateRun(r.Context(), store.Run{
			ProjectID:   sc.ProjectID,
			Label:       "manual:" + sc.Name,
			Goal:        sc.Goal,
			SandboxMode: sc.SandboxMode,
			VerifyCmd:   sc.VerifyCmd,
			Priority:    60,
			CreatedBy:   "schedule:" + sc.ID,
		})
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		slim := store.CompactRunForOverview(out)
		s.publishEvent(daemon.Event{
			Type:      "run.created",
			ProjectID: out.ProjectID,
			RefID:     out.ID,
			Message:   "Triggered schedule " + sc.Name,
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

func (s *Server) handleSSE(w http.ResponseWriter, r *http.Request) {
	if s.daemon == nil {
		http.Error(w, "daemon broker unavailable", http.StatusServiceUnavailable)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	ch := s.daemon.Broker().Subscribe()
	defer s.daemon.Broker().Unsubscribe(ch)

	_, _ = w.Write([]byte("event: connected\ndata: {\"status\":\"ok\"}\n\n"))
	flusher.Flush()

	keepalive := time.NewTicker(20 * time.Second)
	defer keepalive.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-keepalive.C:
			_, _ = w.Write([]byte(": ping\n\n"))
			flusher.Flush()
		case ev := <-ch:
			_, _ = w.Write([]byte(daemon.MarshalEventSSE(ev)))
			flusher.Flush()
		}
	}
}

func (s *Server) notifyDaemon() {
	if s.daemon != nil {
		s.daemon.Notify()
	}
}

func (s *Server) publishEvent(ev daemon.Event) {
	if s.daemon != nil {
		s.daemon.Broker().Publish(ev)
	}
}

func (s *Server) publish(typ, projectID, refID, msg string) {
	s.publishEvent(daemon.Event{
		Type:      typ,
		ProjectID: projectID,
		RefID:     refID,
		Message:   msg,
	})
}
