package service

import (
	"strings"
	"testing"
)

func TestBuildLaunchdPlist(t *testing.T) {
	xml := BuildLaunchdPlist(Config{
		BinaryPath: "/Users/test/.local/bin/ensemble",
		HomeDir:    "/Users/test/.ensemble",
		Addr:       "127.0.0.1:7337",
		Runner:     "peer",
	})
	for _, want := range []string{
		"<string>io.github.exposir.agent-ensemble</string>",
		"<string>/Users/test/.local/bin/ensemble</string>",
		"<string>--home</string>",
		"<string>/Users/test/.ensemble</string>",
		"<string>daemon</string>",
		"<string>127.0.0.1:7337</string>",
		"<key>KeepAlive</key>",
		"/Users/test/.ensemble/logs/daemon.log",
	} {
		if !strings.Contains(xml, want) {
			t.Fatalf("plist missing %q:\n%s", want, xml)
		}
	}
}
