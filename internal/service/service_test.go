package service

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildLaunchdPlistNormalizeAndStatusProbe(t *testing.T) {
	xml := BuildLaunchdPlist(Config{
		BinaryPath: "/Users/test/.local/bin/ensemble",
		HomeDir:    "/Users/test/.ensemble&dev",
		Addr:       "127.0.0.1:7337",
		Runner:     "peer",
	})
	for _, want := range []string{
		"<string>io.github.exposir.agent-ensemble</string>",
		"<string>/Users/test/.local/bin/ensemble</string>",
		"<string>--home</string>",
		"<string>/Users/test/.ensemble&amp;dev</string>",
		"<string>daemon</string>",
		"<string>127.0.0.1:7337</string>",
		"<key>KeepAlive</key>",
		"<key>AbandonProcessGroup</key>",
		"/Users/test/.ensemble&amp;dev/logs/daemon.log",
	} {
		if !strings.Contains(xml, want) {
			t.Fatalf("plist missing %q:\n%s", want, xml)
		}
	}

	norm, err := NormalizeConfig(Config{HomeDir: t.TempDir()})
	if err != nil {
		t.Fatalf("NormalizeConfig failed: %v", err)
	}
	if norm.BinaryPath == "" || norm.Addr != "127.0.0.1:7337" || norm.Runner != "peer" || norm.PlistPath == "" {
		t.Fatalf("unexpected normalized config: %+v", norm)
	}

	// Probe live Status against an httptest server and temporary plist file.
	plistFile := filepath.Join(t.TempDir(), "test.plist")
	if err := os.WriteFile(plistFile, []byte(xml), 0o644); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/overview" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"stats":{}}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer ts.Close()

	addr := strings.TrimPrefix(ts.URL, "http://")
	st := Status(plistFile, addr)
	if !st.PlistInstalled || !st.HTTPReachable || st.Label != ServiceLabel {
		t.Fatalf("expected PlistInstalled=true & HTTPReachable=true, got %+v", st)
	}
}
