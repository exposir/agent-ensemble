package daemon

import (
	"context"
	"io"
	"log"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/exposir/agent-ensemble/internal/runner"
	"github.com/exposir/agent-ensemble/internal/store"
)

func TestBrokerRingReplayOverflowResyncAndSSEFrameIDs(t *testing.T) {
	b := NewBroker()
	for i := 1; i <= 600; i++ {
		b.Publish(Event{Type: "run.updated", Message: "ev"})
	}
	if b.CurrentID() != 600 {
		t.Fatalf("CurrentID = %d, want 600", b.CurrentID())
	}
	chMiss, replayMiss, okMiss := b.SubscribeFrom(50)
	if okMiss || len(replayMiss) != 0 {
		t.Fatalf("lastID=50 should miss ring, ok=%v replay=%d", okMiss, len(replayMiss))
	}
	b.Unsubscribe(chMiss)

	chReplay, replay, ok := b.SubscribeFrom(88)
	if !ok || len(replay) != brokerRingSize {
		t.Fatalf("lastID=88 replay = ok:%v count:%d, want 512", ok, len(replay))
	}
	if replay[0].ID != 89 || replay[len(replay)-1].ID != 600 {
		t.Fatalf("replay range = %d..%d, want 89..600", replay[0].ID, replay[len(replay)-1].ID)
	}
	b.Unsubscribe(chReplay)

	chTail, tail, ok := b.SubscribeFrom(599)
	if !ok || len(tail) != 1 || tail[0].ID != 600 {
		t.Fatalf("lastID=599 tail = ok:%v frames:%+v", ok, tail)
	}
	b.Unsubscribe(chTail)

	chHead, head, ok := b.SubscribeFrom(600)
	if !ok || len(head) != 0 {
		t.Fatalf("lastID=600 should be current, ok=%v len=%d", ok, len(head))
	}
	b.Unsubscribe(chHead)

	chFuture, _, okFuture := b.SubscribeFrom(601)
	if okFuture {
		t.Fatal("future lastID must miss")
	}
	b.Unsubscribe(chFuture)

	frame := MarshalEventSSE(Event{ID: 42, Type: "post.created", Message: "hi"})
	if !strings.Contains(frame, "id: 42\nevent: post.created\ndata: ") {
		t.Fatalf("SSE frame missing id/event/data structure: %q", frame)
	}

	b2 := NewBroker()
	slow := b2.Subscribe()
	defer b2.Unsubscribe(slow)
	for i := 0; i < brokerSubBuffer+44; i++ {
		b2.Publish(Event{Type: "burst"})
	}
	foundResync := false
drain:
	for {
		select {
		case ev := <-slow:
			if ev.Type == "resync" {
				foundResync = true
			}
		default:
			break drain
		}
	}
	if !foundResync {
		t.Fatal("overflowed subscriber must receive resync event")
	}
}

func TestDaemonPersistsClaudeSessionIDFromRunnerResponse(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	proj, err := st.UpsertProject(ctx, store.Project{Name: "sess", Path: t.TempDir(), SandboxMode: store.SandboxNone})
	if err != nil {
		t.Fatal(err)
	}
	d := New(st, &fakeRunner{fn: func(context.Context, runner.Request) (runner.Response, error) {
		return runner.Response{Output: "ok", SessionID: "sess-abc-123"}, nil
	}}, Config{MaxGlobal: 1}, log.New(io.Discard, "", 0))
	run, err := st.CreateRun(ctx, store.Run{ProjectID: proj.ID, Mode: store.RunModeSolo, Goal: "persist session"})
	if err != nil {
		t.Fatal(err)
	}
	d.Tick(ctx)
	d.WaitIdle()
	got, err := st.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ClaudeSessionID != "sess-abc-123" {
		t.Fatalf("ClaudeSessionID = %q, want sess-abc-123", got.ClaudeSessionID)
	}
}

func TestWritePIDFileAtomicAndCleanup(t *testing.T) {
	home := t.TempDir()
	cleanup, err := WritePIDFile(home)
	if err != nil {
		t.Fatal(err)
	}
	path := PIDFilePath(home)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(raw)) != strconv.Itoa(os.Getpid()) {
		t.Fatalf("pid file = %q, want %d", string(raw), os.Getpid())
	}
	cleanup()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("cleanup should remove own pid file, err=%v", err)
	}

	cleanup2, err := WritePIDFile(home)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("999999\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cleanup2()
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("cleanup must preserve pid file owned by another process: %v", err)
	}
}
