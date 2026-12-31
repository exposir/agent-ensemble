// [INPUT]: 依赖 internal/store、internal/daemon、embed 静态资源包、同包安全中间件与标准库 net/http、compress/gzip、os、path/filepath、strconv、sync/atomic
// [OUTPUT]: 导出 Server、NewServer、NewServerWithUIDir、ResolveUIDir、ListenAndServe，以及回环安全中间件、磁盘优先热覆盖+内嵌兜底 SPA 托管、带 X-Ensemble-Boot-ID 与 X-Ensemble-UI-Version 的 Slim+Gzip /api/overview、/api/projects、/api/runs 与带 Last-Event-ID 续传的 /api/events SSE 流
// [POS]: internal/web 的 HTTP 控制平面核心服务器，与 handlers_actions.go 共同承载桌面端及浏览器的 API 边界
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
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
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/exposir/agent-ensemble/internal/daemon"
	"github.com/exposir/agent-ensemble/internal/store"
)

//go:embed all:static/dist
var staticFS embed.FS

var serverBootSeq atomic.Uint64

type Server struct {
	store      *store.Store
	daemon     *daemon.Daemon
	bootID     string
	uiDir      string
	mux        *http.ServeMux
	staticRoot fs.FS
	fileServer http.Handler
}

// ResolveUIDir selects the preferred on-disk static UI override directory for hot reloads
// without rebuilding or restarting the Go daemon. Priority: explicit flag -> ENSEMBLE_UI_DIR
// -> <homeDir>/ui/dist (when present) -> sibling repo internal/web/static/dist (dev binary)
// -> <homeDir>/ui/dist (lazy watch target; falls back to embedded assets when absent).
func ResolveUIDir(homeDir, explicitDir string) string {
	if d := strings.TrimSpace(explicitDir); d != "" {
		return filepath.Clean(d)
	}
	if d := strings.TrimSpace(os.Getenv("ENSEMBLE_UI_DIR")); d != "" {
		return filepath.Clean(d)
	}
	homeUI := ""
	if strings.TrimSpace(homeDir) != "" {
		homeUI = filepath.Join(homeDir, "ui", "dist")
		if hasIndexHTML(homeUI) {
			return homeUI
		}
	}
	if exe, err := os.Executable(); err == nil && exe != "" {
		if realExe, rerr := filepath.EvalSymlinks(exe); rerr == nil && realExe != "" {
			exe = realExe
		}
		repoDist := filepath.Clean(filepath.Join(filepath.Dir(exe), "..", "internal", "web", "static", "dist"))
		if hasIndexHTML(repoDist) {
			return repoDist
		}
	}
	return homeUI
}

func hasIndexHTML(dir string) bool {
	if dir == "" {
		return false
	}
	info, err := os.Stat(filepath.Join(dir, "index.html"))
	return err == nil && !info.IsDir()
}

func NewServer(st *store.Store, d *daemon.Daemon) *Server {
	return NewServerWithUIDir(st, d, "")
}

func NewServerWithUIDir(st *store.Store, d *daemon.Daemon, uiDir string) *Server {
	sub, err := fs.Sub(staticFS, "static/dist")
	if err != nil {
		sub = staticFS
	}
	s := &Server{
		store:      st,
		daemon:     d,
		bootID:     fmt.Sprintf("%d-%d-%d", os.Getpid(), time.Now().UnixNano(), serverBootSeq.Add(1)),
		uiDir:      strings.TrimSpace(uiDir),
		mux:        http.NewServeMux(),
		staticRoot: sub,
		fileServer: http.FileServer(http.FS(sub)),
	}
	s.routes()
	return s
}

func (s *Server) activeStaticSource() (fs.FS, http.Handler, string) {
	if s.uiDir != "" {
		if info, err := os.Stat(filepath.Join(s.uiDir, "index.html")); err == nil && !info.IsDir() {
			diskFS := os.DirFS(s.uiDir)
			ver := fmt.Sprintf("disk-%d-%d", info.ModTime().UnixNano(), info.Size())
			return diskFS, http.FileServer(http.FS(diskFS)), ver
		}
	}
	return s.staticRoot, s.fileServer, "embedded"
}

func (s *Server) uiVersion() string {
	_, _, ver := s.activeStaticSource()
	return ver
}

func (s *Server) Handler() http.Handler { return s.securityMiddleware(s.mux) }

func (s *Server) ListenAndServe(ctx context.Context, addr string) error {
	srv := &http.Server{
		Addr:              addr,
		Handler:           s.Handler(),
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
	s.mux.HandleFunc("/api/health", s.handleHealth)
	s.mux.HandleFunc("/api/overview", s.handleOverview)
	s.mux.HandleFunc("/api/projects", s.handleProjects)
	s.mux.HandleFunc("/api/projects/", s.handleProjectAction)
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
	s.mux.HandleFunc("/api/attachments", s.handleAttachments)
	s.mux.HandleFunc("/api/attachments/", s.handleAttachmentFile)
	s.mux.HandleFunc("/api/events", s.handleSSE)
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	rootFS, fileSrv, uiVer := s.activeStaticSource()
	w.Header().Set("X-Ensemble-UI-Version", uiVer)
	p := strings.TrimPrefix(r.URL.Path, "/")
	if p != "" {
		if info, err := fs.Stat(rootFS, p); err == nil && !info.IsDir() {
			if strings.HasPrefix(p, "assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			}
			fileSrv.ServeHTTP(w, r)
			return
		}
		http.NotFound(w, r)
		return
	}
	b, err := fs.ReadFile(rootFS, "index.html")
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

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("X-Ensemble-Boot-ID", s.bootID)
	w.Header().Set("X-Ensemble-UI-Version", s.uiVersion())
	w.Header().Set("Cache-Control", "no-store")
	stats, err := s.store.Stats(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"stats": stats,
	})
}

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Ensemble-Boot-ID", s.bootID)
	w.Header().Set("X-Ensemble-UI-Version", s.uiVersion())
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
		for i := range runs {
			if focusID != "" && runs[i].ID == focusID {
				continue
			}
			runs[i] = store.CompactRunForOverview(runs[i])
		}
	} else {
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
	} else if slimMode {
		for i := range approvals {
			if approvals[i].Status == store.ApprovalPending {
				if len(approvals[i].ExecOutput) > 1200 {
					approvals[i].ExecOutput = truncateUTF8Bytes(approvals[i].ExecOutput, 1200) + "..."
				}
				continue
			}
			if len(approvals[i].ExecOutput) > 480 {
				approvals[i].ExecOutput = truncateUTF8Bytes(approvals[i].ExecOutput, 480) + "..."
			}
			if len(approvals[i].ExecCmd) > 360 {
				approvals[i].ExecCmd = truncateUTF8Bytes(approvals[i].ExecCmd, 360) + "..."
			}
			if len(approvals[i].Context) > 480 {
				approvals[i].Context = truncateUTF8Bytes(approvals[i].Context, 480) + "..."
			}
			if len(approvals[i].DecisionNote) > 360 {
				approvals[i].DecisionNote = truncateUTF8Bytes(approvals[i].DecisionNote, 360) + "..."
			}
		}
	}
	archivedRuns, _ := s.store.ListArchivedRuns(ctx, "", 60)
	if archivedRuns == nil {
		archivedRuns = []store.Run{}
	} else {
		for i := range archivedRuns {
			archivedRuns[i] = store.CompactRunForOverview(archivedRuns[i])
		}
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
		"archived_runs":  archivedRuns,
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
		if list == nil {
			list = []store.Project{}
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
		if list == nil {
			list = []store.Run{}
		}
		writeJSON(w, http.StatusOK, list)
	case http.MethodPost:
		var req struct {
			store.Run
			Workers int      `json:"workers"`
			Tasks   []string `json:"tasks"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		run := req.Run
		if p, err := s.store.GetProject(ctx, run.ProjectID); err == nil {
			run.ProjectID = p.ID
		}
		if run.Mode == store.RunModeSwarm {
			root, workers, seededTasks, err := s.store.CreateSwarm(ctx, store.SwarmRequest{
				ProjectID:   run.ProjectID,
				Label:       run.Label,
				Goal:        run.Goal,
				Workers:     req.Workers,
				Tasks:       req.Tasks,
				SandboxMode: run.SandboxMode,
				AgentCLI:    run.AgentCLI,
				Model:       run.Model,
				VerifyCmd:   run.VerifyCmd,
				CreatedBy:   run.CreatedBy,
			})
			if err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			slimRoot := store.CompactRunForOverview(root)
			startMsg := fmt.Sprintf("Started leaderless swarm %s (%d peers)", root.ID, len(workers))
			if len(workers) == 0 {
				startMsg = fmt.Sprintf("Started Swarm Gateway %s (auto mode: evaluating mission)", root.ID)
			}
			s.publishEvent(daemon.Event{
				Type:      "run.created",
				ProjectID: root.ProjectID,
				RefID:     root.ID,
				Message:   startMsg,
				Run:       &slimRoot,
			})
			for i := range workers {
				slimW := store.CompactRunForOverview(workers[i])
				s.publishEvent(daemon.Event{
					Type:      "run.created",
					ProjectID: workers[i].ProjectID,
					RefID:     workers[i].ID,
					Message:   "Queued swarm peer " + workers[i].Label,
					Run:       &slimW,
				})
			}
			for i := range seededTasks {
				tCopy := seededTasks[i]
				s.publishEvent(daemon.Event{
					Type:      "task.updated",
					ProjectID: root.ProjectID,
					RefID:     tCopy.ID,
					Message:   "Seeded swarm task " + tCopy.Title,
					Task:      &tCopy,
				})
			}
			s.notifyDaemon()
			writeJSON(w, http.StatusCreated, root)
			return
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

	broker := s.daemon.Broker()
	var (
		ch       chan daemon.Event
		replay   []daemon.Event
		replayOK = true
	)
	if raw := strings.TrimSpace(r.Header.Get("Last-Event-ID")); raw != "" {
		if n, err := strconv.ParseUint(raw, 10, 64); err == nil {
			ch, replay, replayOK = broker.SubscribeFrom(n)
		} else {
			ch = broker.Subscribe()
			replayOK = false
		}
	} else {
		ch = broker.Subscribe()
	}
	defer broker.Unsubscribe(ch)

	_, _ = w.Write([]byte("event: connected\ndata: {\"status\":\"ok\"}\n\n"))
	if !replayOK {
		resyncEv := daemon.Event{
			ID:        broker.CurrentID(),
			Type:      "resync",
			Timestamp: time.Now().UTC(),
			Message:   "event stream gap; resync overview required",
		}
		_, _ = w.Write([]byte(daemon.MarshalEventSSE(resyncEv)))
	} else {
		for _, ev := range replay {
			_, _ = w.Write([]byte(daemon.MarshalEventSSE(ev)))
		}
	}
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
