package web

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/exposir/agent-ensemble/internal/daemon"
	"github.com/exposir/agent-ensemble/internal/runner"
	"github.com/exposir/agent-ensemble/internal/store"
)

func TestWebAPIArchiveRunFamilySSEErrorAndRestore(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	d := daemon.New(st, runner.NewShellRunner(), daemon.Config{}, log.New(io.Discard, "", 0))
	srv := NewServer(st, d)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	proj, err := st.UpsertProject(ctx, store.Project{Name: "arch-web", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	root, err := st.CreateRun(ctx, store.Run{
		ProjectID: proj.ID, Depth: 0, Mode: store.RunModeTeam, Goal: "archived root",
		Status: store.RunDone, WorktreePath: "/tmp/wt/arch_web", BranchName: "ensemble/arch_web",
	})
	if err != nil {
		t.Fatal(err)
	}
	child, err := st.CreateRun(ctx, store.Run{
		ProjectID: proj.ID, ParentRunID: root.ID, Depth: 1, Mode: store.RunModeSolo,
		Goal: "archived child", Status: store.RunDone,
	})
	if err != nil {
		t.Fatal(err)
	}

	events := d.Broker().Subscribe()
	defer d.Broker().Unsubscribe(events)
	postArchive := func(id, body string) *http.Response {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/runs/"+id+"/archive", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Ensemble-CSRF", "1")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST archive %s: %v", id, err)
		}
		return resp
	}

	// Default archived=true when field omitted.
	resp := postArchive(root.ID, `{}`)
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		t.Fatalf("archive default status = %d body=%s", resp.StatusCode, string(b))
	}
	var archResp struct {
		ID       string `json:"id"`
		Archived bool   `json:"archived"`
		Affected int    `json:"affected"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&archResp)
	resp.Body.Close()
	if archResp.ID != root.ID || !archResp.Archived || archResp.Affected != 2 {
		t.Fatalf("unexpected archive response: %+v", archResp)
	}

	// SSE run.updated must be published for the archived family.
	seenArchivedEvent := false
	deadline := time.After(2 * time.Second)
	for !seenArchivedEvent {
		select {
		case ev := <-events:
			if ev.Type == "run.updated" && ev.Run != nil && ev.Run.ID == root.ID && ev.Run.ArchivedAt != nil {
				seenArchivedEvent = true
			}
		case <-deadline:
			t.Fatal("expected SSE run.updated event for archived root")
		}
	}

	// Overview hides archived family from runs and exposes compact archived_runs roots.
	ovResp, err := http.Get(ts.URL + "/api/overview")
	if err != nil {
		t.Fatal(err)
	}
	var ov struct {
		Runs         []store.Run         `json:"runs"`
		ArchivedRuns []store.Run         `json:"archived_runs"`
		Stats        store.OverviewStats `json:"stats"`
	}
	if err := json.NewDecoder(ovResp.Body).Decode(&ov); err != nil {
		t.Fatal(err)
	}
	ovResp.Body.Close()
	if len(ov.Runs) != 0 {
		t.Fatalf("overview.runs must hide archived family, got %d", len(ov.Runs))
	}
	if len(ov.ArchivedRuns) != 1 || ov.ArchivedRuns[0].ID != root.ID {
		t.Fatalf("overview.archived_runs must contain only root summary, got %+v", ov.ArchivedRuns)
	}
	if ov.Stats.ArchivedRuns != 1 {
		t.Fatalf("overview stats.archived_runs = %d, want 1", ov.Stats.ArchivedRuns)
	}

	// Direct GET remains available for archived sessions.
	detailResp, err := http.Get(ts.URL + "/api/runs/" + root.ID)
	if err != nil || detailResp.StatusCode != http.StatusOK {
		t.Fatalf("direct archived run GET failed: resp=%v err=%v", detailResp, err)
	}
	var detail store.Run
	_ = json.NewDecoder(detailResp.Body).Decode(&detail)
	detailResp.Body.Close()
	if detail.ID != root.ID || detail.ArchivedAt == nil {
		t.Fatalf("direct archived detail mismatch: %+v", detail)
	}

	// Non-root child and active family are rejected with 400/409.
	childResp := postArchive(child.ID, `{"archived":true}`)
	childResp.Body.Close()
	if childResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("archiving child status = %d, want 400", childResp.StatusCode)
	}
	activeRoot, _ := st.CreateRun(ctx, store.Run{
		ProjectID: proj.ID, Depth: 0, Mode: store.RunModeTeam, Goal: "still running", Status: store.RunRunning,
	})
	activeResp := postArchive(activeRoot.ID, `{"archived":true}`)
	activeBody, _ := io.ReadAll(activeResp.Body)
	activeResp.Body.Close()
	if activeResp.StatusCode != http.StatusConflict || !strings.Contains(string(activeBody), "active") {
		t.Fatalf("active archive status = %d body=%s, want 409", activeResp.StatusCode, string(activeBody))
	}
	activeGot, _ := st.GetRun(ctx, activeRoot.ID)
	if activeGot.ArchivedAt != nil {
		t.Fatal("active run must stay unarchived after 409")
	}
	badResp := postArchive(root.ID, `{bad-json`)
	badResp.Body.Close()
	if badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("malformed JSON status = %d, want 400", badResp.StatusCode)
	}
	missingResp := postArchive("run_missing", `{}`)
	missingResp.Body.Close()
	if missingResp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing run status = %d, want 404", missingResp.StatusCode)
	}

	// Restore puts family back in active overview and removes archived summary.
	restoreResp := postArchive(root.ID, `{"archived":false}`)
	if restoreResp.StatusCode != http.StatusOK {
		t.Fatalf("restore status = %d", restoreResp.StatusCode)
	}
	var restoreBody struct {
		ID       string `json:"id"`
		Archived bool   `json:"archived"`
		Affected int    `json:"affected"`
	}
	_ = json.NewDecoder(restoreResp.Body).Decode(&restoreBody)
	restoreResp.Body.Close()
	if restoreBody.ID != root.ID || restoreBody.Archived || restoreBody.Affected != 2 {
		t.Fatalf("unexpected restore response: %+v", restoreBody)
	}
	ovResp2, _ := http.Get(ts.URL + "/api/overview")
	var ov2 struct {
		Runs         []store.Run         `json:"runs"`
		ArchivedRuns []store.Run         `json:"archived_runs"`
		Stats        store.OverviewStats `json:"stats"`
	}
	_ = json.NewDecoder(ovResp2.Body).Decode(&ov2)
	ovResp2.Body.Close()
	if len(ov2.ArchivedRuns) != 0 || ov2.Stats.ArchivedRuns != 0 {
		t.Fatalf("restore must clear archived list: %+v stats=%+v", ov2.ArchivedRuns, ov2.Stats)
	}
	foundRoot, foundChild := false, false
	for _, r := range ov2.Runs {
		if r.ID == root.ID {
			foundRoot = true
		}
		if r.ID == child.ID {
			foundChild = true
		}
	}
	if !foundRoot || !foundChild {
		t.Fatalf("restored family missing from overview.runs, got %d runs", len(ov2.Runs))
	}
}
