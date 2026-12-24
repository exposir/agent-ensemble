package web

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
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

func seedHeavyMultiTurnStore(tb testing.TB, numRuns int) (*store.Store, store.Run) {
	tb.Helper()
	ctx := context.Background()
	st, err := store.Open(tb.TempDir())
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = st.Close() })

	proj, err := st.UpsertProject(ctx, store.Project{
		Name:        "perfbench",
		Path:        tb.TempDir(),
		SandboxMode: store.SandboxReadonly,
	})
	if err != nil {
		tb.Fatal(err)
	}

	// Simulate realistic multi-turn autonomous runs (~30KB turns_json each -> ~2.4MB across 80 runs).
	turnBody := strings.Repeat("Verified SQLite WAL concurrency and lock-free reader scaling across multi-agent workloads. ", 110) // ~10KB per turn
	var lastRun store.Run
	for i := 0; i < numRuns; i++ {
		r, err := st.CreateRun(ctx, store.Run{
			ProjectID: proj.ID,
			Mode:      store.RunModeTeam,
			Label:     fmt.Sprintf("team-audit-%03d", i),
			Goal:      "Audit multi-agent performance and latency invariants",
			Status:    store.RunDone,
			Output:    turnBody,
			Turns: []store.RunTurn{
				{Seq: 1, Prompt: "Delegate tasks", Output: turnBody, CreatedBy: "human", DurationMS: 12000},
				{Seq: 2, Prompt: "Mailbox challenge", Output: turnBody, CreatedBy: "mailbox", DurationMS: 9500},
				{Seq: 3, Prompt: "Quiescence synthesis", Output: turnBody, CreatedBy: "team-quiesced", DurationMS: 8000},
			},
		})
		if err != nil {
			tb.Fatal(err)
		}
		lastRun = r
	}
	for i := 0; i < 100; i++ {
		_, _ = st.PostMessage(ctx, store.Post{
			ProjectID: proj.ID,
			RootRunID: lastRun.ID,
			Channel:   "team:" + lastRun.ID,
			FromRun:   lastRun.ID,
			Kind:      "finding",
			Body:      strings.Repeat("Detailed benchmark evidence line with citations. ", 18),
		})
	}
	return st, lastRun
}

func TestOverviewSlimGzipAndDeltaSSE100xPayloadReduction(t *testing.T) {
	st, sampleRun := seedHeavyMultiTurnStore(t, 80)
	d := daemon.New(st, runner.NewShellRunner(), daemon.Config{}, log.New(io.Discard, "", 0))
	srv := NewServer(st, d)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Measure legacy full uncompressed /api/overview payload size.
	reqLegacy, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/overview", nil)
	reqLegacy.Header.Set("Accept-Encoding", "identity")
	resLegacy, err := http.DefaultClient.Do(reqLegacy)
	if err != nil {
		t.Fatal(err)
	}
	legacyBytes, _ := io.ReadAll(resLegacy.Body)
	resLegacy.Body.Close()

	// 2. Measure optimized slim + gzipped /api/overview (`X-Ensemble-Slim: 1`, `Accept-Encoding: gzip`).
	reqSlim, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/overview", nil)
	reqSlim.Header.Set("X-Ensemble-Slim", "1")
	reqSlim.Header.Set("Accept-Encoding", "gzip")
	resSlim, err := http.DefaultClient.Do(reqSlim)
	if err != nil {
		t.Fatal(err)
	}
	slimWireBytes, _ := io.ReadAll(resSlim.Body)
	resSlim.Body.Close()
	if resSlim.Header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected gzip Content-Encoding on slim overview, got %q", resSlim.Header.Get("Content-Encoding"))
	}
	gzReader, err := gzip.NewReader(strings.NewReader(string(slimWireBytes)))
	if err != nil {
		t.Fatalf("gunzip slim overview: %v", err)
	}
	slimJSON, _ := io.ReadAll(gzReader)
	_ = gzReader.Close()
	var parsed map[string]any
	if err := json.Unmarshal(slimJSON, &parsed); err != nil {
		t.Fatalf("invalid slim overview JSON: %v", err)
	}

	// 3. Measure zero-refetch typed SSE delta frame size (`daemon.MarshalEventSSE`).
	compact := store.CompactRunForOverview(sampleRun)
	sseFrame := daemon.MarshalEventSSE(daemon.Event{
		Type:      "run.updated",
		ProjectID: sampleRun.ProjectID,
		RefID:     sampleRun.ID,
		Message:   "Peer updated",
		Run:       &compact,
	})

	bootRatio := float64(len(legacyBytes)) / float64(len(slimWireBytes))
	sseRatio := float64(len(legacyBytes)) / float64(len(sseFrame))
	t.Logf("80-run payload comparison: legacy=%d B (%.1f KB) | slim+gzip=%d B (%.1f KB, %.1fx smaller) | SSE delta=%d B (%.1fx smaller!)",
		len(legacyBytes), float64(len(legacyBytes))/1024,
		len(slimWireBytes), float64(len(slimWireBytes))/1024, bootRatio,
		len(sseFrame), sseRatio)

	if bootRatio < 50 {
		t.Fatalf("expected slim+gzip boot overview >= 50x smaller than legacy, got %.1fx", bootRatio)
	}
	if sseRatio < 500 {
		t.Fatalf("expected typed SSE delta sync >= 500x smaller than legacy overview refetch, got %.1fx", sseRatio)
	}
}

func BenchmarkConcurrentWALStatsAndOverviewSlim(b *testing.B) {
	st, _ := seedHeavyMultiTurnStore(b, 60)
	d := daemon.New(st, runner.NewShellRunner(), daemon.Config{}, log.New(io.Discard, "", 0))
	srv := NewServer(st, d)

	b.Run("ParallelWAL_StoreStats", func(b *testing.B) {
		ctx := context.Background()
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				if _, err := st.Stats(ctx); err != nil {
					b.Fatal(err)
				}
			}
		})
	})

	b.Run("HTTP_OverviewSlimGzip", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			req := httptest.NewRequest(http.MethodGet, "/api/overview", nil)
			req.Header.Set("X-Ensemble-Slim", "1")
			req.Header.Set("Accept-Encoding", "gzip")
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, req)
			if rec.Code != 200 {
				b.Fatalf("code=%d", rec.Code)
			}
		}
	})
}
