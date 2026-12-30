package web_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/exposir/agent-ensemble/internal/store"
	"github.com/exposir/agent-ensemble/internal/web"
)

func TestUIStaticHotReloadOverrideAndEmbeddedFallback(t *testing.T) {
	home := t.TempDir()
	st, err := store.Open(home)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	uiDir := filepath.Join(home, "ui", "dist")
	srv := web.NewServerWithUIDir(st, nil, uiDir)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Before disk UI exists: falls back cleanly to embedded assets with X-Ensemble-UI-Version=embedded.
	resp, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	body1, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for embedded index, got %d", resp.StatusCode)
	}
	if got := resp.Header.Get("X-Ensemble-UI-Version"); got != "embedded" {
		t.Fatalf("expected embedded UI version, got %q", got)
	}
	if len(body1) == 0 {
		t.Fatalf("expected non-empty embedded index.html")
	}

	ov1, err := http.Get(ts.URL + "/api/overview?slim=1")
	if err != nil {
		t.Fatalf("GET /api/overview: %v", err)
	}
	ov1.Body.Close()
	if got := ov1.Header.Get("X-Ensemble-UI-Version"); got != "embedded" {
		t.Fatalf("expected overview UI version embedded, got %q", got)
	}

	// 2. Drop a new UI build on disk WITHOUT restarting the HTTP server.
	if err := os.MkdirAll(filepath.Join(uiDir, "assets"), 0o755); err != nil {
		t.Fatalf("mkdir uiDir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(uiDir, "index.html"), []byte("<!doctype html><html><body>HOT_UI_V1</body></html>"), 0o644); err != nil {
		t.Fatalf("write index v1: %v", err)
	}
	if err := os.WriteFile(filepath.Join(uiDir, "assets", "app.css"), []byte("body{color:blue}"), 0o644); err != nil {
		t.Fatalf("write asset: %v", err)
	}

	resp2, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatalf("GET / after disk drop: %v", err)
	}
	body2, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if !strings.Contains(string(body2), "HOT_UI_V1") {
		t.Fatalf("expected disk override HTML, got: %s", string(body2))
	}
	ver1 := resp2.Header.Get("X-Ensemble-UI-Version")
	if !strings.HasPrefix(ver1, "disk-") {
		t.Fatalf("expected disk-* UI version header, got %q", ver1)
	}

	cssResp, err := http.Get(ts.URL + "/assets/app.css")
	if err != nil {
		t.Fatalf("GET /assets/app.css: %v", err)
	}
	cssBody, _ := io.ReadAll(cssResp.Body)
	cssResp.Body.Close()
	if !strings.Contains(string(cssBody), "color:blue") {
		t.Fatalf("expected disk CSS asset, got %q", string(cssBody))
	}
	if !strings.Contains(cssResp.Header.Get("Cache-Control"), "immutable") {
		t.Fatalf("expected immutable cache-control on hashed assets, got %q", cssResp.Header.Get("Cache-Control"))
	}

	// 3. Rebuild index.html on disk -> overview header X-Ensemble-UI-Version changes immediately (no server restart).
	time.Sleep(15 * time.Millisecond)
	if err := os.WriteFile(filepath.Join(uiDir, "index.html"), []byte("<!doctype html><html><body>HOT_UI_V2_UPDATED</body></html>"), 0o644); err != nil {
		t.Fatalf("write index v2: %v", err)
	}
	ov2, err := http.Get(ts.URL + "/api/overview?slim=1")
	if err != nil {
		t.Fatalf("GET /api/overview v2: %v", err)
	}
	ov2.Body.Close()
	ver2 := ov2.Header.Get("X-Ensemble-UI-Version")
	if ver2 == ver1 || !strings.HasPrefix(ver2, "disk-") {
		t.Fatalf("expected X-Ensemble-UI-Version to bump on disk update: v1=%q v2=%q", ver1, ver2)
	}
}

func TestResolveUIDirPriority(t *testing.T) {
	home := t.TempDir()
	custom := filepath.Join(t.TempDir(), "custom-ui")

	t.Setenv("ENSEMBLE_UI_DIR", custom)
	if got := web.ResolveUIDir(home, "/explicit/ui"); got != "/explicit/ui" {
		t.Fatalf("explicit flag must win, got %q", got)
	}
	if got := web.ResolveUIDir(home, ""); got != custom {
		t.Fatalf("ENSEMBLE_UI_DIR must win when explicit empty, got %q", got)
	}

	t.Setenv("ENSEMBLE_UI_DIR", "")
	homeUI := filepath.Join(home, "ui", "dist")
	if err := os.MkdirAll(homeUI, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(homeUI, "index.html"), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := web.ResolveUIDir(home, ""); got != homeUI {
		t.Fatalf("expected <home>/ui/dist when present, got %q", got)
	}
}
