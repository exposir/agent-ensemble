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

	"github.com/exposir/agent-ensemble/internal/daemon"
	"github.com/exposir/agent-ensemble/internal/runner"
	"github.com/exposir/agent-ensemble/internal/store"
)

func TestWebAPIAndEmbeddedUI(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	d := daemon.New(st, runner.NewShellRunner(), daemon.Config{}, log.New(io.Discard, "", 0))
	srv := NewServer(st, d)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Embedded UI loads cleanly.
	resp, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || !strings.Contains(string(body), "AGENT ENSEMBLE") {
		t.Fatalf("unexpected index response: code=%d", resp.StatusCode)
	}

	// 2. Register project via API.
	pBody := `{"name":"webdemo","path":"` + t.TempDir() + `","sandbox_mode":"readonly"}`
	resp2, err := http.Post(ts.URL+"/api/projects", "application/json", bytes.NewBufferString(pBody))
	if err != nil || resp2.StatusCode != http.StatusCreated {
		t.Fatalf("create project failed: status=%v err=%v", resp2, err)
	}
	var proj store.Project
	_ = json.NewDecoder(resp2.Body).Decode(&proj)
	resp2.Body.Close()

	// 3. Create escalation and decide via API.
	esc, err := st.CreateEscalation(context.Background(), store.Escalation{
		ProjectID:   proj.ID,
		Category:    "arch_choice",
		Title:       "Choose DB",
		Context:     "SQLite vs Postgres",
		Recommended: "A",
	})
	if err != nil {
		t.Fatal(err)
	}
	resp3, err := http.Post(ts.URL+"/api/escalations/"+esc.ID+"/decide", "application/json",
		bytes.NewBufferString(`{"status":"approved","decision":"A","note":"SQLite wins"}`))
	if err != nil || resp3.StatusCode != http.StatusOK {
		t.Fatalf("decide escalation failed: resp=%v err=%v", resp3, err)
	}
	resp3.Body.Close()

	// 4. Overview returns consistent stats.
	resp4, err := http.Get(ts.URL + "/api/overview")
	if err != nil || resp4.StatusCode != http.StatusOK {
		t.Fatalf("overview failed: %v", err)
	}
	defer resp4.Body.Close()
	var ov map[string]any
	if err := json.NewDecoder(resp4.Body).Decode(&ov); err != nil {
		t.Fatal(err)
	}
	stats := ov["stats"].(map[string]any)
	if int(stats["projects"].(float64)) != 1 || int(stats["pending_escalations"].(float64)) != 0 {
		t.Fatalf("unexpected overview stats: %+v", stats)
	}
}
