package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLiveTailTrackerPrefersIsolatedPeerHomeAndFallsBackToLegacy(t *testing.T) {
	homeDir := t.TempDir()
	fakeUser := t.TempDir()
	t.Setenv("HOME", fakeUser)
	t.Setenv("PEER_HOME", "")

	isolatedRaw := filepath.Join(homeDir, "peer", "topics", "ens-run_iso", "raw")
	legacyHome := filepath.Join(fakeUser, ".peer")
	legacyShadowRaw := filepath.Join(legacyHome, "topics", "ens-run_iso", "raw")
	legacyOnlyRaw := filepath.Join(legacyHome, "topics", "ens-run_legacy", "raw")
	for _, dir := range []string{isolatedRaw, legacyShadowRaw, legacyOnlyRaw} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	isolatedLog := filepath.Join(isolatedRaw, "001.log")
	legacyShadowLog := filepath.Join(legacyShadowRaw, "001.log")
	legacyOnlyLog := filepath.Join(legacyOnlyRaw, "001.log")
	if err := os.WriteFile(isolatedLog, []byte(`{"type":"tool_execution_start","toolName":"IsolatedTool"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacyShadowLog, []byte(`{"type":"tool_execution_start","toolName":"LegacyShadowTool"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacyOnlyLog, []byte(`{"type":"tool_execution_start","toolName":"LegacyOnlyTool"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	tracker := newLiveTailTracker(homeDir)
	if got := tracker.resolveActiveLogFile("run_iso"); got != isolatedLog {
		t.Fatalf("resolveActiveLogFile(run_iso) = %q, want isolated %q", got, isolatedLog)
	}
	if hl, changed := tracker.PollDelta("run_iso"); !changed || hl != "IsolatedTool" {
		t.Fatalf("isolated poll delta = (%q, %v), want (IsolatedTool, true)", hl, changed)
	}

	if got := tracker.resolveActiveLogFile("run_legacy"); got != legacyOnlyLog {
		t.Fatalf("resolveActiveLogFile(run_legacy) = %q, want legacy %q", got, legacyOnlyLog)
	}
	if hl, changed := tracker.PollDelta("run_legacy"); !changed || hl != "LegacyOnlyTool" {
		t.Fatalf("legacy fallback poll delta = (%q, %v), want (LegacyOnlyTool, true)", hl, changed)
	}
}

func TestLiveTailTrackerFallsBackToExplicitPeerHome(t *testing.T) {
	homeDir := t.TempDir()
	explicit := t.TempDir()
	t.Setenv("PEER_HOME", explicit)
	rawDir := filepath.Join(explicit, "topics", "ens-run_env", "raw")
	if err := os.MkdirAll(rawDir, 0o755); err != nil {
		t.Fatal(err)
	}
	logFile := filepath.Join(rawDir, "001.log")
	if err := os.WriteFile(logFile, []byte(`{"type":"tool_execution_start","toolName":"ExplicitHomeTool"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	tracker := newLiveTailTracker(homeDir)
	if got := tracker.resolveActiveLogFile("run_env"); got != logFile {
		t.Fatalf("resolveActiveLogFile(run_env) = %q, want explicit %q", got, logFile)
	}
	if hl, changed := tracker.PollDelta("run_env"); !changed || hl != "ExplicitHomeTool" {
		t.Fatalf("explicit peer home poll delta = (%q, %v), want (ExplicitHomeTool, true)", hl, changed)
	}
}
