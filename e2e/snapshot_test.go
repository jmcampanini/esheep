package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func assertSnapshot(t *testing.T, name, home, output string) {
	t.Helper()
	path := filepath.Join("testdata", "snapshots", name+".txt")
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.ReplaceAll(output, home, "$HOME")
	if got != string(want) {
		diff := exec.Command("diff", "-u", path, "-")
		diff.Stdin = strings.NewReader(got)
		delta, err := diff.CombinedOutput()
		t.Errorf("snapshot %s differs (%v)\n%s", name, err, delta)
	}
}

func TestSearchHelpAndResults(t *testing.T) {
	env := history(t)
	help := runEsheep(t, env, "sessions", "search", "--help")
	assertSuccess(t, help)
	assertSnapshot(t, "search-help", env["HOME"], help.stdout)
	search := runEsheep(t, env, "sessions", "search", ".", "--id", "example", "--hit-limit", "2")
	assertSuccess(t, search)
	assertSnapshot(t, "search", env["HOME"], search.stdout)
}

func TestPartialReadOutput(t *testing.T) {
	env := history(t)
	read := runEsheep(t, env, "sessions", "read", "--id", "example", "--line", "2,9")
	if read.exitCode != 1 || read.stderr != "esheep: session read is partial: 1 of 2 --line values selected no event\n" {
		t.Fatalf("want a partial read with one missing line, got %#v", read)
	}
	assertSnapshot(t, "partial-read", env["HOME"], read.stdout)
}
