package e2e

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var collectionGoal = regexp.MustCompile(`\d+ MB goal`)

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
		{name: "default", wantGoal: "16 MB goal"},
		{name: "percentage", gogc: "100", wantGoal: "4 MB goal"},
		{name: "off", gogc: "off"},
	} {
		t.Run(test.name, func(t *testing.T) {
			environment := map[string]string{"HOME": home, "GODEBUG": "gctrace=1", "GOGC": test.gogc, "GOMEMLIMIT": "off"}

			result := runEsheep(t, environment, "sessions", "search", "absent", "--raw")

			if result.exitCode != 0 {
				t.Fatalf("process result = %#v", result)
			}
			firstGoal := collectionGoal.FindString(result.stderr)
			if firstGoal != test.wantGoal {
				t.Errorf("first collection goal = %q, want %q; stderr:\n%s", firstGoal, test.wantGoal, result.stderr)
			}
		})
	}
}
