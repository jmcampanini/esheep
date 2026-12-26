package e2e

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var firstCollectionGoal = regexp.MustCompile(`(?m)^gc 1 @.* (\d+ MB) goal`)

func TestGOGCOverridesDefaultCollectionTarget(t *testing.T) {
	home := t.TempDir()
	writeSessionTranscript(t, filepath.Join(home, ".claude", "projects", "project", "large.jsonl"),
		`{"type":"user","timestamp":"2026-01-02T03:04:05Z","message":{"content":"`+strings.Repeat("x", 32<<20)+`"}}`,
	)
	for _, test := range []struct {
		name     string
		gogc     string
		wantGoal string
	}{
		{name: "default", wantGoal: "16 MB"},
		{name: "percentage", gogc: "100", wantGoal: "4 MB"},
		{name: "off", gogc: "off"},
	} {
		t.Run(test.name, func(t *testing.T) {
			environment := map[string]string{"HOME": home, "GODEBUG": "gctrace=1", "GOGC": test.gogc, "GOMEMLIMIT": "off"}

			result := runEsheep(t, environment, "sessions", "search", "absent", "--raw")

			if result.exitCode != 0 {
				t.Fatalf("process result = %#v", result)
			}
			goal := ""
			if match := firstCollectionGoal.FindStringSubmatch(result.stderr); match != nil {
				goal = match[1]
			}
			if goal != test.wantGoal {
				t.Errorf("first collection goal = %q, want %q; stderr:\n%s", goal, test.wantGoal, result.stderr)
			}
		})
	}
}
