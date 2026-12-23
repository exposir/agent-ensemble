package web

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/exposir/agent-ensemble/internal/daemon"
	"github.com/exposir/agent-ensemble/internal/store"
)

//go:embed static/index.html
var staticFS embed.FS

type Server struct {
	store  *store.Store
	daemon *daemon.Daemon
	mux    *http.ServeMux
}

func NewServer(st *store.Store, d *daemon.Daemon) *Server {
	s := &Server{store: st, daemon: d, mux: http.NewServeMux()}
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
	s.mux.HandleFunc("/api/tasks", s.handleTasks)
	s.mux.HandleFunc("/api/board", s.handleBoard)
	s.mux.HandleFunc("/api/escalations", s.handleEscalations)
	s.mux.HandleFunc("/api/escalations/", s.handleEscalationDecision)
	s.mux.HandleFunc("/api/memories", s.handleMemories)
	s.mux.HandleFunc("/api/schedules", s.handleSchedules)
	s.mux.HandleFunc("/api/events", s.handleSSE)
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	b, err := staticFS.ReadFile("static/index.html")
	if err != nil {
		http.Error(w, "missing ui", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(b)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	stats, err := s.store.Stats(ctx)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	projects, _ := s.store.ListProjects(ctx)
	ensembles, _ := s.store.ListEnsembles(ctx, "", 30)
	tasks, _ := s.store.ListTasks(ctx, "", "", 60)
	escalations, _ := s.store.ListEscalations(ctx, "", 40)
	posts, _ := s.store.ListPosts(ctx, "", "", "", 0, 50)
	schedules, _ := s.store.ListSchedules(ctx)

	writeJSON(w, http.StatusOK, map[string]any{
		"stats":       stats,
		"projects":    projects,
		"ensembles":   ensembles,
		"tasks":       tasks,
		"escalations": escalations,
		"posts":       posts,
		"schedules":   schedules,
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
		s.publish("project.upserted", out.ID, out.ID, "Project registered: "+out.Name)
		writeJSON(w, http.StatusCreated, out)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleTasks(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	switch r.Method {
	case http.MethodGet:
		proj := r.URL.Query().Get("project")
		st := store.TaskStatus(r.URL.Query().Get("status"))
		list, err := s.store.ListTasks(ctx, proj, st, 100)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, list)
	case http.MethodPost:
		var t store.Task
		if err := json.NewDecoder(r.Body).Decode(&t); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if proj, err := s.store.GetProject(ctx, t.ProjectID); err == nil {
			t.ProjectID = proj.ID
		}
		out, err := s.store.CreateTask(ctx, t)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		s.publish("task.created", out.ProjectID, out.ID, "Task queued: "+out.Title)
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
		kind := store.PostKind(r.URL.Query().Get("kind"))
		list, err := s.store.ListPosts(ctx, proj, ch, kind, 0, 80)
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
		s.publish("post.created", out.ProjectID, fmt.Sprintf("#%d", out.Seq), fmt.Sprintf("[%s] %s", out.Kind, out.Body))
		writeJSON(w, http.StatusCreated, out)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleEscalations(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	st := store.EscalationStatus(r.URL.Query().Get("status"))
	list, err := s.store.ListEscalations(r.Context(), st, 80)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleEscalationDecision(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/api/escalations/")
	id = strings.TrimSuffix(id, "/decide")
	var req struct {
		Status   store.EscalationStatus `json:"status"`
		Decision string                 `json:"decision"`
		Note     string                 `json:"note"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	out, err := s.store.DecideEscalation(r.Context(), id, req.Status, req.Decision, req.Note)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	s.publish("escalation.decided", out.ProjectID, out.ID, fmt.Sprintf("Escalation %s -> %s", out.ID, out.Status))
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleMemories(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	switch r.Method {
	case http.MethodGet:
		proj := r.URL.Query().Get("project")
		if proj == "" {
			projects, _ := s.store.ListProjects(ctx)
			var all []store.MemoryItem
			for _, p := range projects {
				items, _ := s.store.ListMemories(ctx, p.ID, true)
				all = append(all, items...)
			}
			writeJSON(w, http.StatusOK, all)
			return
		}
		if p, err := s.store.GetProject(ctx, proj); err == nil {
			proj = p.ID
		}
		items, err := s.store.ListMemories(ctx, proj, true)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, items)
	case http.MethodPost:
		var m store.MemoryItem
		if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if p, err := s.store.GetProject(ctx, m.ProjectID); err == nil {
			m.ProjectID = p.ID
		}
		out, err := s.store.AddMemory(ctx, m)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		s.publish("memory.added", out.ProjectID, out.ID, out.Content)
		writeJSON(w, http.StatusCreated, out)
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

func (s *Server) publish(typ, projectID, refID, msg string) {
	if s.daemon != nil {
		s.daemon.Broker().Publish(daemon.Event{
			Type:      typ,
			ProjectID: projectID,
			RefID:     refID,
			Message:   msg,
		})
	}
}
