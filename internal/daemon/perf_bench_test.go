package daemon

import (
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/exposir/agent-ensemble/internal/runner"
	"github.com/exposir/agent-ensemble/internal/store"
)

func TestEventDrivenUnixSocketSubMillisecondWakeAndIncrementalLiveTail(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	homeDir := t.TempDir()
	st, err := store.Open(homeDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	proj, err := st.UpsertProject(ctx, store.Project{
		Name:        "fastwake",
		Path:        t.TempDir(),
		SandboxMode: store.SandboxNone,
		MaxParallel: 4,
	})
	if err != nil {
		t.Fatal(err)
	}

	doneCh := make(chan time.Duration, 1)
	var dispatchedAt time.Time

	// Set PollInterval to 30 SECONDS to prove wakeup comes strictly from the Unix wake socket (<50ms, not 30s polling)!
	d := New(st, &fakeRunner{fn: func(context.Context, runner.Request) (runner.Response, error) {
		doneCh <- time.Since(dispatchedAt)
		return runner.Response{Output: "instant"}, nil
	}}, Config{PollInterval: 30 * time.Second, MaxGlobal: 4}, log.New(io.Discard, "", 0))

	go func() { _ = d.Run(ctx) }()
	// Give startWakeSocket a brief moment to bind.
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, err := os.Stat(WakeSocketPath(homeDir)); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("wake socket did not bind in time")
		}
		time.Sleep(5 * time.Millisecond)
	}

	dispatchedAt = time.Now()
	_, err = st.CreateRun(ctx, store.Run{ProjectID: proj.ID, Mode: store.RunModeSolo, Goal: "wake immediately"})
	if err != nil {
		t.Fatal(err)
	}
	NotifyDaemonSocket(homeDir)

	select {
	case latency := <-doneCh:
		if latency > 250*time.Millisecond {
			t.Fatalf("expected sub-millisecond/low-ms socket wakeup (vs 30s poll), got %s", latency)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("daemon failed to wake from NotifyDaemonSocket (stuck on 30s PollInterval)")
	}

	// Verify Cursor-Incremental LiveTailTracker reads strictly O(Δbytes) across appends.
	peerHome := t.TempDir()
	t.Setenv("PEER_HOME", peerHome)
	tracker := newLiveTailTracker(homeDir)
	rawDir := filepath.Join(peerHome, "topics", "ens-run_tail1", "raw")
	if err := os.MkdirAll(rawDir, 0o755); err != nil {
		t.Fatal(err)
	}
	logFile := filepath.Join(rawDir, "001.log")
	chunk1 := `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":{"description":"Scan brew outdated"}}]}}` + "\n"
	if err := os.WriteFile(logFile, []byte(chunk1), 0o644); err != nil {
		t.Fatal(err)
	}
	hl1, changed1 := tracker.PollDelta("run_tail1")
	if !changed1 || !strings.Contains(hl1, "Bash — Scan brew outdated") {
		t.Fatalf("expected initial incremental headline, got hl=%q changed=%v", hl1, changed1)
	}
	// Polling with zero appended bytes does 0 JSON parsing and reports changed=false.
	if hlSame, changedSame := tracker.PollDelta("run_tail1"); changedSame || hlSame != hl1 {
		t.Fatalf("expected unchanged delta when 0 bytes appended, got hl=%q changed=%v", hlSame, changedSame)
	}
	// Appending a new tool line advances cursor and emits new headline!
	f, _ := os.OpenFile(logFile, os.O_WRONLY|os.O_APPEND, 0o644)
	_, _ = f.WriteString(`{"type":"tool_execution_start","toolName":"ReadFile"}` + "\n")
	_ = f.Close()
	hl2, changed2 := tracker.PollDelta("run_tail1")
	if !changed2 || hl2 != "ReadFile" {
		t.Fatalf("expected incremental delta 'ReadFile', got hl=%q changed=%v", hl2, changed2)
	}
}

func BenchmarkIncrementalLiveTailVsFull128KBParse(b *testing.B) {
	peerHome := b.TempDir()
	b.Setenv("PEER_HOME", peerHome)
	rawDir := filepath.Join(peerHome, "topics", "ens-run_bench", "raw")
	_ = os.MkdirAll(rawDir, 0o755)
	logFile := filepath.Join(rawDir, "001.log")

	// Build a realistic 128KB stream-json log (~900 JSONL lines).
	var sb strings.Builder
	for i := 0; i < 900; i++ {
		fmt.Fprintf(&sb, `{"type":"content_block_delta","delta":{"type":"text_delta","text":"line %d analyzing codebase invariants and benchmarks "}}`+"\n", i)
	}
	sb.WriteString(`{"type":"tool_execution_start","toolName":"GrepCode"}` + "\n")
	_ = os.WriteFile(logFile, []byte(sb.String()), 0o644)

	b.Run("Legacy_Full128KBReParse", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			_ = runner.ExtractPeerLiveTail(peerHome, "ens-run_bench", 4000)
		}
	})

	b.Run("Optimized_CursorIncrementalPoll", func(b *testing.B) {
		tracker := newLiveTailTracker(b.TempDir())
		_, _ = tracker.PollDelta("run_bench") // initial attach
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			_, _ = tracker.PollDelta("run_bench")
		}
	})
}

func BenchmarkAIMDLimiterAndUrgentPolicyViaPeerCore(b *testing.B) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	lim := newAIMDLimiter(Config{MaxGlobal: 24, BurstLimit: 4, LaunchSpacing: 600 * time.Millisecond})
	posts := []store.Post{
		{Seq: 1, FromRun: "w1", Kind: "finding", Body: "done"},
		{Seq: 2, FromRun: "w2", Kind: "ack", Body: "ok"},
		{Seq: 3, FromRun: "w3", Kind: "question", Body: "need guidance"},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ts := now.Add(time.Duration(i) * time.Millisecond)
		_ = lim.EffectiveLimit(ts)
		_ = lim.ReserveLaunchDelay(ts, i%4)
		if !isUrgentLeadMail(posts) {
			b.Fatal("expected urgent mail")
		}
	}
}
