package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/exposir/agent-ensemble/internal/store"
)

func TestResolveEnsemblePeerHomeIsolationConfigAndLegacyFallback(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("PEER_HOME", "")
	legacy := filepath.Join(fakeHome, ".peer")
	if err := os.MkdirAll(legacy, 0o755); err != nil {
		t.Fatal(err)
	}
	const configBody = "codex_model=group/deepseek1214#max\n"
	legacyConfig := filepath.Join(legacy, "config")
	if err := os.WriteFile(legacyConfig, []byte(configBody), 0o644); err != nil {
		t.Fatal(err)
	}
	legacyTopic := filepath.Join(legacy, "topics", "ens-run_legacy")
	if err := os.MkdirAll(legacyTopic, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacyTopic, "meta"), []byte("agent=claude\nsession=warm-session-1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ensembleHome := t.TempDir()
	isolated := filepath.Join(ensembleHome, "peer")

	if got := ResolveEnsemblePeerHome(ensembleHome, "ens-run_new"); got != isolated {
		t.Fatalf("new topic resolved to %q, want %q", got, isolated)
	}
	cfgRaw, err := os.ReadFile(filepath.Join(isolated, "config"))
	if err != nil {
		t.Fatalf("expected inherited config in isolated peer home: %v", err)
	}
	if string(cfgRaw) != configBody {
		t.Fatalf("inherited config = %q, want %q", cfgRaw, configBody)
	}
	if target, err := os.Readlink(filepath.Join(isolated, "config")); err == nil && target != legacyConfig {
		t.Fatalf("config symlink target = %q, want %q", target, legacyConfig)
	}

	legacyResolved := ResolveEnsemblePeerHome(ensembleHome, "ens-run_legacy")
	if legacyResolved != legacy {
		t.Fatalf("legacy-only topic resolved to %q, want %q", legacyResolved, legacy)
	}
	agent, hasSession := readPeerTopicBinding(legacyResolved, "ens-run_legacy")
	if agent != "claude" || !hasSession {
		t.Fatalf("legacy binding lost: agent=%q hasSession=%v", agent, hasSession)
	}

	// Once the topic exists in the isolated home, that copy wins over legacy.
	if err := os.MkdirAll(filepath.Join(isolated, "topics", "ens-run_legacy"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := ResolveEnsemblePeerHome(ensembleHome, "ens-run_legacy"); got != isolated {
		t.Fatalf("topic present in isolated home resolved to %q, want %q", got, isolated)
	}

	if got := ResolveEnsemblePeerHome("", "ens-run_new"); got != legacy {
		t.Fatalf("empty ensembleHome resolved to %q, want %q", got, legacy)
	}
}

func TestResolveEnsemblePeerHomeExplicitEnvWins(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	legacy := filepath.Join(fakeHome, ".peer")
	if err := os.MkdirAll(filepath.Join(legacy, "topics", "ens-run_legacy"), 0o755); err != nil {
		t.Fatal(err)
	}
	explicit := t.TempDir()
	t.Setenv("PEER_HOME", explicit)

	ensembleHome := t.TempDir()
	for _, topic := range []string{"ens-run_new", "ens-run_legacy"} {
		if got := ResolveEnsemblePeerHome(ensembleHome, topic); got != explicit {
			t.Fatalf("topic %q resolved to %q, want explicit PEER_HOME %q", topic, got, explicit)
		}
	}
	if _, err := os.Stat(filepath.Join(ensembleHome, "peer")); !os.IsNotExist(err) {
		t.Fatalf("explicit PEER_HOME must not create isolated peer dir, stat err=%v", err)
	}
}

func TestWithEnvOverrideReplacesInheritedPeerHome(t *testing.T) {
	env := withEnvOverride([]string{"PATH=/bin", "PEER_HOME=/old/.peer", "FOO=bar"}, "PEER_HOME", "/iso/peer")
	matches := 0
	for _, kv := range env {
		if strings.HasPrefix(kv, "PEER_HOME=") {
			matches++
			if kv != "PEER_HOME=/iso/peer" {
				t.Fatalf("unexpected PEER_HOME entry %q", kv)
			}
		}
	}
	if matches != 1 {
		t.Fatalf("expected exactly one PEER_HOME entry, got %d in %q", matches, env)
	}
}

func writeFakePeerScript(t *testing.T) string {
	t.Helper()
	script := filepath.Join(t.TempDir(), "fake-peer.sh")
	content := `#!/bin/sh
if [ -n "$ENSEMBLE_TEST_STDIN" ]; then
  cat > "$ENSEMBLE_TEST_STDIN"
fi
printf '%s' "$PEER_HOME" > "$ENSEMBLE_TEST_CAPTURE"
printf '%s\n' "$@" > "$ENSEMBLE_TEST_ARGS"
if [ "$ENSEMBLE_TEST_WRITE_STATE" = "1" ]; then
  topic="$2"
  mkdir -p "$PEER_HOME/topics/$topic"
  printf '%s' '{"usage":{"turns":1,"cost_usd":0.25,"input_tokens":100,"output_tokens":50}}' > "$PEER_HOME/topics/$topic/state.json"
fi
echo "peer-run-ok"
`
	if err := os.WriteFile(script, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
	return script
}

func TestPeerRunnerRunIsolatesNewTopicAndInjectsPeerHome(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("PEER_HOME", "")
	legacy := filepath.Join(fakeHome, ".peer")
	if err := os.MkdirAll(legacy, 0o755); err != nil {
		t.Fatal(err)
	}
	const configBody = "codex_model=group/deepseek1214#max\n"
	if err := os.WriteFile(filepath.Join(legacy, "config"), []byte(configBody), 0o644); err != nil {
		t.Fatal(err)
	}

	ensembleHome := t.TempDir()
	capture := filepath.Join(t.TempDir(), "peer_home.txt")
	argsFile := filepath.Join(t.TempDir(), "args.txt")
	stdinFile := filepath.Join(t.TempDir(), "stdin.txt")
	t.Setenv("ENSEMBLE_TEST_CAPTURE", capture)
	t.Setenv("ENSEMBLE_TEST_ARGS", argsFile)
	t.Setenv("ENSEMBLE_TEST_STDIN", stdinFile)
	t.Setenv("ENSEMBLE_TEST_WRITE_STATE", "1")

	resp, err := (&PeerRunner{PeerBin: writeFakePeerScript(t)}).Run(context.Background(), Request{
		HomeDir: ensembleHome,
		Project: store.Project{Name: "demo", Path: t.TempDir()},
		Run:     store.Run{ID: "run_new", Depth: 0, Mode: store.RunModeSolo, Goal: "new isolated topic"},
		WorkDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("PeerRunner.Run failed: %v", err)
	}
	if !strings.Contains(resp.Output, "peer-run-ok") {
		t.Fatalf("unexpected peer output: %q", resp.Output)
	}
	if resp.CostUSD != 0.25 || resp.InputTokens != 100 || resp.OutputTokens != 50 {
		t.Fatalf("unexpected isolated usage stats: cost=%v in=%d out=%d", resp.CostUSD, resp.InputTokens, resp.OutputTokens)
	}
	isolated := filepath.Join(ensembleHome, "peer")
	gotHome, err := os.ReadFile(capture)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotHome) != isolated {
		t.Fatalf("child PEER_HOME = %q, want %q", gotHome, isolated)
	}
	if _, err := os.Stat(filepath.Join(isolated, "topics", "ens-run_new", "state.json")); err != nil {
		t.Fatalf("expected new topic state under isolated peer home: %v", err)
	}
	if _, err := os.Stat(filepath.Join(legacy, "topics", "ens-run_new")); !os.IsNotExist(err) {
		t.Fatalf("new topic leaked into legacy ~/.peer, stat err=%v", err)
	}
	cfgRaw, err := os.ReadFile(filepath.Join(isolated, "config"))
	if err != nil || string(cfgRaw) != configBody {
		t.Fatalf("expected inherited config, got %q err=%v", cfgRaw, err)
	}
	stdinRaw, err := os.ReadFile(stdinFile)
	if err != nil || !strings.Contains(string(stdinRaw), "## Runtime") {
		t.Fatalf("new topic should receive cold runtime card, got err=%v body=%q", err, string(stdinRaw))
	}
}

func TestPeerRunnerRunKeepsLegacyTopicWarmBinding(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("PEER_HOME", "")
	legacy := filepath.Join(fakeHome, ".peer")
	legacyTopic := filepath.Join(legacy, "topics", "ens-run_legacy")
	if err := os.MkdirAll(legacyTopic, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacyTopic, "meta"), []byte("agent=claude\nsession=warm-session-1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	state := `{"agent":"claude","session":"warm-session-1","turns":2,"usage":{"turns":2,"input_tokens":100,"output_tokens":20,"cost_usd":0.5}}`
	if err := os.WriteFile(filepath.Join(legacyTopic, "state.json"), []byte(state), 0o644); err != nil {
		t.Fatal(err)
	}

	ensembleHome := t.TempDir()
	capture := filepath.Join(t.TempDir(), "peer_home.txt")
	argsFile := filepath.Join(t.TempDir(), "args.txt")
	stdinFile := filepath.Join(t.TempDir(), "stdin.txt")
	t.Setenv("ENSEMBLE_TEST_CAPTURE", capture)
	t.Setenv("ENSEMBLE_TEST_ARGS", argsFile)
	t.Setenv("ENSEMBLE_TEST_STDIN", stdinFile)
	t.Setenv("ENSEMBLE_TEST_WRITE_STATE", "")

	resp, err := (&PeerRunner{PeerBin: writeFakePeerScript(t)}).Run(context.Background(), Request{
		HomeDir: ensembleHome,
		Project: store.Project{Name: "demo", Path: t.TempDir()},
		Run:     store.Run{ID: "run_legacy", Depth: 0, Mode: store.RunModeSolo, Goal: "legacy warm topic"},
		WorkDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("PeerRunner.Run legacy failed: %v", err)
	}
	if !strings.Contains(resp.Output, "peer-run-ok") {
		t.Fatalf("unexpected legacy peer output: %q", resp.Output)
	}
	gotHome, err := os.ReadFile(capture)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotHome) != legacy {
		t.Fatalf("child PEER_HOME = %q, want legacy %q", gotHome, legacy)
	}
	argsRaw, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Split(strings.TrimSpace(string(argsRaw)), "\n")
	hasTopic, hasBoundAgent := false, false
	for i, arg := range args {
		if arg == "ens-run_legacy" {
			hasTopic = true
		}
		if arg == "--agent" && i+1 < len(args) && args[i+1] == "claude" {
			hasBoundAgent = true
		}
	}
	if !hasTopic || !hasBoundAgent {
		t.Fatalf("legacy run args lost topic/agent binding: %q", args)
	}
	stdinRaw, err := os.ReadFile(stdinFile)
	if err != nil || !strings.Contains(string(stdinRaw), "## Human Steer") {
		t.Fatalf("legacy warm topic should receive steer prompt, got err=%v body=%q", err, string(stdinRaw))
	}
	if _, err := os.Stat(filepath.Join(ensembleHome, "peer")); !os.IsNotExist(err) {
		t.Fatalf("legacy fallback must not create isolated peer dir, stat err=%v", err)
	}
}

func TestEnsureEnsemblePeerConfigConcurrentNeverTruncatesSource(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("PEER_HOME", "")

	// Mirror the real double-symlink setup: ~/.peer/config -> repo/peer/config.
	realDir := filepath.Join(t.TempDir(), "ai-config", "peer")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	const wantBody = "default_agent=agy\nagy_model=gemini-4-neon-high\ncodex_model=group/deepseek1214#max\n"
	realConfig := filepath.Join(realDir, "config")
	if err := os.WriteFile(realConfig, []byte(wantBody), 0o644); err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(fakeHome, ".peer")
	if err := os.MkdirAll(legacy, 0o755); err != nil {
		t.Fatal(err)
	}
	legacyConfig := filepath.Join(legacy, "config")
	if err := os.Symlink(realConfig, legacyConfig); err != nil {
		t.Fatal(err)
	}

	// Hammer EnsureEnsemblePeerConfig concurrently across multiple fresh isolated homes.
	for round := 0; round < 20; round++ {
		isolated := filepath.Join(t.TempDir(), "peer")
		const workers = 16
		start := make(chan struct{})
		var wg sync.WaitGroup
		errs := make(chan error, workers)
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				if err := EnsureEnsemblePeerConfig(isolated); err != nil {
					errs <- err
				}
			}()
		}
		close(start)
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatalf("round %d: EnsureEnsemblePeerConfig returned error: %v", round, err)
		}
		gotReal, err := os.ReadFile(realConfig)
		if err != nil {
			t.Fatalf("round %d: read realConfig: %v", round, err)
		}
		if string(gotReal) != wantBody {
			t.Fatalf("round %d: realConfig corrupted/truncated: got %q, want %q", round, string(gotReal), wantBody)
		}
		gotIso, err := os.ReadFile(filepath.Join(isolated, "config"))
		if err != nil || string(gotIso) != wantBody {
			t.Fatalf("round %d: isolated config = %q (err=%v), want %q", round, string(gotIso), err, wantBody)
		}
	}

	// Direct guard: copyPeerConfigPath must never truncate src when dst is already a symlink to src.
	dstDir := t.TempDir()
	dstLink := filepath.Join(dstDir, "config")
	if err := os.Symlink(legacyConfig, dstLink); err != nil {
		t.Fatal(err)
	}
	if err := copyPeerConfigPath(legacyConfig, dstLink); err != nil {
		t.Fatalf("copyPeerConfigPath over existing symlink failed: %v", err)
	}
	gotReal, err := os.ReadFile(realConfig)
	if err != nil || string(gotReal) != wantBody {
		t.Fatalf("copyPeerConfigPath truncated source via symlink: got %q (err=%v)", string(gotReal), err)
	}
}
