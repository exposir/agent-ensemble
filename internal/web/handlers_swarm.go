// [INPUT]: 依赖同包 Server、internal/store、internal/daemon 与标准库 encoding/json、fmt、net/http、sort、strings
// [OUTPUT]: 提供 handleRunSteer（含蜂群黑板弹性扩缩容唤醒与逐工蜂 SSE 广播）与 handleRunScale（POST /api/runs/{id}/scale 运行中及收口后弹性增减工蜂）
// [POS]: internal/web 的蜂群黑板投递与弹性扩缩容路由模块，承接 handlers_actions.go 分发以控制单文件规模
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/exposir/agent-ensemble/internal/daemon"
	"github.com/exposir/agent-ensemble/internal/store"
)

func (s *Server) handleRunSteer(w http.ResponseWriter, r *http.Request, id string) {
	ctx := r.Context()
	var req struct {
		Message     string   `json:"message"`
		Deliver     string   `json:"deliver"`
		WakeWorkers int      `json:"wake_workers"`
		TargetPeers []string `json:"target_peers"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	deliver := strings.ToLower(strings.TrimSpace(req.Deliver))
	var (
		out          store.Run
		queued       bool
		wokenCount   int
		spawnedCount int
		wokenRuns    []store.Run
	)
	switch deliver {
	case "", "gateway":
		var err error
		out, queued, err = s.store.SteerOrQueueRun(ctx, id, "human", req.Message)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
	case "blackboard":
		var err error
		out, _, wokenRuns, err = s.store.PostSwarmFollowupWaveWithOptions(ctx, id, "human", req.Message, store.SwarmFollowupOptions{
			RequireSettled: false,
			WakeWorkers:    req.WakeWorkers,
			TargetPeers:    req.TargetPeers,
		})
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		for i := range wokenRuns {
			slimW := store.CompactRunForOverview(wokenRuns[i])
			if wokenRuns[i].Status == store.RunPending && len(wokenRuns[i].Turns) <= 1 {
				spawnedCount++
				s.publishEvent(daemon.Event{
					Type:      "run.created",
					ProjectID: wokenRuns[i].ProjectID,
					RefID:     wokenRuns[i].ID,
					Message:   "Scaled up swarm peer " + wokenRuns[i].Label,
					Run:       &slimW,
				})
			} else {
				wokenCount++
				s.publishEvent(daemon.Event{
					Type:      "run.updated",
					ProjectID: wokenRuns[i].ProjectID,
					RefID:     wokenRuns[i].ID,
					Message:   "Reopened warm swarm peer " + wokenRuns[i].Label,
					Run:       &slimW,
				})
			}
		}
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("invalid deliver %q (expected gateway|blackboard)", req.Deliver)})
		return
	}
	slim := store.CompactRunForOverview(out)
	evMsg := "Steered " + out.ID
	switch {
	case deliver == "blackboard":
		switch {
		case wokenCount > 0 && spawnedCount > 0:
			evMsg = fmt.Sprintf("Posted follow-up to swarm blackboard %s (reopened %d warm, spawned %d new worker(s))", out.ID, wokenCount, spawnedCount)
		case spawnedCount > 0:
			evMsg = fmt.Sprintf("Posted follow-up to swarm blackboard %s (spawned %d new worker(s))", out.ID, spawnedCount)
		case wokenCount > 0:
			evMsg = fmt.Sprintf("Posted follow-up to swarm blackboard %s (reopened %d worker(s))", out.ID, wokenCount)
		default:
			evMsg = "Posted follow-up to swarm blackboard " + out.ID
		}
	case queued:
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
}

func (s *Server) handleRunScale(w http.ResponseWriter, r *http.Request, id string) {
	ctx := r.Context()
	var req struct {
		Add    int `json:"add"`
		Target int `json:"target"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if req.Add <= 0 && req.Target <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "add or target must be positive"})
		return
	}
	if s.daemon != nil {
		res, err := s.daemon.ScaleSwarm(ctx, id, req.Add, req.Target)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, res)
		return
	}

	// Daemon-less fallback (e.g. direct Server tests): handle scale-down or store-level scale-up cleanly.
	rootID := s.store.ResolveRootRunID(ctx, id)
	peers, err := s.store.ListTeamPeers(ctx, rootID)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	var allWorkers, activeWorkers []store.Run
	for _, p := range peers {
		if p.Depth == 0 {
			continue
		}
		allWorkers = append(allWorkers, p)
		if !p.Status.IsTerminal() {
			activeWorkers = append(activeWorkers, p)
		}
	}
	if req.Add <= 0 && req.Target > 0 && req.Target < len(activeWorkers) {
		sort.SliceStable(activeWorkers, func(i, j int) bool {
			if activeWorkers[i].Status == store.RunPending && activeWorkers[j].Status != store.RunPending {
				return true
			}
			if activeWorkers[i].Status != store.RunPending && activeWorkers[j].Status == store.RunPending {
				return false
			}
			return activeWorkers[i].CreatedAt.After(activeWorkers[j].CreatedAt)
		})
		drop := len(activeWorkers) - req.Target
		cancelled := make([]store.Run, 0, drop)
		for _, v := range activeWorkers[:drop] {
			_ = s.store.UpdateRunStatus(ctx, v.ID, store.RunCancelled, "", "", "", "scaled down by human", 0, 0)
			_, _ = s.store.ReleaseOwnerTasks(ctx, v.ID)
			if cur, gerr := s.store.GetRun(ctx, v.ID); gerr == nil {
				slimV := store.CompactRunForOverview(cur)
				s.publishEvent(daemon.Event{Type: "run.cancelled", ProjectID: cur.ProjectID, RefID: cur.ID, Message: "Scaled down " + cur.ID, Run: &slimV})
				cancelled = append(cancelled, cur)
			}
		}
		root, _ := s.store.GetRun(ctx, rootID)
		slimRoot := store.CompactRunForOverview(root)
		s.publishEvent(daemon.Event{Type: "run.updated", ProjectID: root.ProjectID, RefID: root.ID, Message: "Scaled down swarm " + root.ID, Run: &slimRoot})
		writeJSON(w, http.StatusOK, store.SwarmScaleResult{
			Root:       root,
			Woken:      []store.Run{},
			Spawned:    []store.Run{},
			Cancelled:  cancelled,
			PoolSize:   len(allWorkers),
			ActiveSize: max(0, len(activeWorkers)-len(cancelled)),
		})
		return
	}

	res, err := s.store.ScaleSwarmWorkers(ctx, rootID, req.Add, req.Target)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	for i := range res.Spawned {
		slimW := store.CompactRunForOverview(res.Spawned[i])
		s.publishEvent(daemon.Event{Type: "run.created", ProjectID: res.Spawned[i].ProjectID, RefID: res.Spawned[i].ID, Message: "Scaled up swarm peer " + res.Spawned[i].Label, Run: &slimW})
	}
	for i := range res.Woken {
		slimW := store.CompactRunForOverview(res.Woken[i])
		s.publishEvent(daemon.Event{Type: "run.updated", ProjectID: res.Woken[i].ProjectID, RefID: res.Woken[i].ID, Message: "Reopened warm swarm peer " + res.Woken[i].Label, Run: &slimW})
	}
	slimRoot := store.CompactRunForOverview(res.Root)
	s.publishEvent(daemon.Event{Type: "run.updated", ProjectID: res.Root.ProjectID, RefID: res.Root.ID, Message: "Scaled swarm " + res.Root.ID, Run: &slimRoot})
	s.notifyDaemon()
	writeJSON(w, http.StatusOK, res)
}
