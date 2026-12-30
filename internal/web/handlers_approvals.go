// [INPUT]: 依赖同包 Server、internal/store、internal/daemon、internal/sandbox 与标准库 encoding/json、net/http、strings
// [OUTPUT]: 提供审批列表（GET /api/approvals）、CAS 幂等裁决（POST /api/approvals/{id}/decide，宿主代执行并回写团队黑板留痕）与审批模式切换路由
// [POS]: internal/web 的审批网关路由层，以单次宿主命令执行与 409 冲突响应阻断重复裁决
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/exposir/agent-ensemble/internal/daemon"
	"github.com/exposir/agent-ensemble/internal/sandbox"
	"github.com/exposir/agent-ensemble/internal/store"
)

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
	if list == nil {
		list = []store.Approval{}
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
	if strings.TrimSpace(id) == "" {
		http.NotFound(w, r)
		return
	}
	var req struct {
		Status   store.ApprovalStatus `json:"status"`
		Decision string               `json:"decision"`
		Note     string               `json:"note"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if req.Status != store.ApprovalApproved && req.Status != store.ApprovalRejected {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "status must be approved or rejected"})
		return
	}
	apr, err := s.store.GetApproval(r.Context(), id)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	claimed, err := s.store.ClaimApproval(r.Context(), id, req.Status, req.Decision, req.Note)
	if err != nil {
		code := http.StatusInternalServerError
		switch {
		case errors.Is(err, store.ErrNotFound):
			code = http.StatusNotFound
		case errors.Is(err, store.ErrApprovalAlreadyDecided):
			code = http.StatusConflict
		case errors.Is(err, store.ErrInvalidApprovalStatus):
			code = http.StatusBadRequest
		}
		writeJSON(w, code, map[string]string{"error": err.Error()})
		return
	}
	var execOut string
	if claimed.Status == store.ApprovalApproved && apr.ExecCmd != "" {
		if claimed.RunID != "" {
			if curRun, rerr := s.store.GetRun(r.Context(), claimed.RunID); rerr == nil {
				runCopy := curRun
				s.publishEvent(daemon.Event{
					Type:      "run.updated",
					ProjectID: curRun.ProjectID,
					RefID:     curRun.ID,
					Message:   fmt.Sprintf("Host exec started for %s", claimed.ID),
					Run:       &runCopy,
				})
			}
		}
		out, execErr := sandbox.ExecuteApprovedOnHost(r.Context(), apr.ExecDir, apr.ExecCmd)
		execOut = out
		if execErr != nil {
			execOut = strings.TrimSpace(out + "\n(host exec error: " + execErr.Error() + ")")
		}
	}
	out, err := s.store.FinalizeApproval(r.Context(), id, execOut)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	_, _ = s.store.PostApprovalBoardTrace(r.Context(), out)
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
