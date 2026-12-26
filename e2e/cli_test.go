package e2e

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/klauspost/compress/zstd"
)

// binaryPath is the binary under test. The mise test task builds it through
// the build task and passes its path in ESHEEP_E2E_BINARY, so the suite never
// builds for itself.
var (
	binaryPath string
	workDir    string
)

func TestMain(m *testing.M) {
	os.Exit(runTests(m))
}

func runTests(m *testing.M) int {
	binaryPath = os.Getenv("ESHEEP_E2E_BINARY")
	if binaryPath == "" {
		fmt.Fprintln(os.Stderr, "ESHEEP_E2E_BINARY is not set; run the suite with 'mise run test'")
		return 1
	}
	if _, err := os.Stat(binaryPath); err != nil {
		fmt.Fprintf(os.Stderr, "stat e2e binary %q: %v\n", binaryPath, err)
		return 1
	}
	repositoryRoot, err := filepath.Abs("..")
	if err != nil {
		fmt.Fprintf(os.Stderr, "resolve repository root: %v\n", err)
		return 1
	}
	sandbox := filepath.Join(repositoryRoot, ".sandbox")
	if err := os.MkdirAll(sandbox, 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "create sandbox: %v\n", err)
		return 1
	}
	workDir, err = os.MkdirTemp(sandbox, "e2e-")
	if err != nil {
		fmt.Fprintf(os.Stderr, "create e2e directory: %v\n", err)
		return 1
	}
	defer func() { _ = os.RemoveAll(workDir) }()

	return m.Run()
}

func TestFoundationConfigurationWorkflow(t *testing.T) {
	root := filepath.Join(workDir, "foundation")
	home := filepath.Join(root, "home")
	configHome := filepath.Join(root, "config")
	for _, directory := range []string{home, configHome} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	environment := map[string]string{
		"HOME":                    home,
		"XDG_CONFIG_HOME":         configHome,
		"ESHEEP_PI_SESSIONS_PATH": "~/pi-sessions",
	}
	settingsPath := filepath.Join(configHome, "esheep", "config.toml")

	configuration := runEsheep(t, environment, "--claude-sessions-path=~/claude-flag", "config", "--provenance")
	assertSuccess(t, configuration)
	if !strings.Contains(configuration.stdout, "[sessions.claude]\npath = \"~/claude-flag\"\n") ||
		!strings.Contains(configuration.stdout, `# sessions.claude.path = "~/claude-flag" (source: <pflag>)`) ||
		!strings.Contains(configuration.stdout, `# sessions.pi.path = "~/pi-sessions" (source: <env>)`) ||
		!strings.Contains(configuration.stdout, "# Resolved paths") ||
		!strings.Contains(configuration.stdout, filepath.Join(home, "claude-flag")) ||
		!strings.Contains(configuration.stdout, "# Provenance") {
		t.Fatalf("config output = %s", configuration.stdout)
	}
	missingConfig := runEsheep(t, environment, "--config", filepath.Join(root, "missing.toml"), "config")
	if missingConfig.exitCode != 1 || missingConfig.stdout != "" || missingConfig.stderr == "" {
		t.Fatalf("missing explicit config result = %#v", missingConfig)
	}
	if _, err := os.Stat(settingsPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("absent settings file was created: %v", err)
	}

	settings := []byte(`[sessions.claude]
path = "~/claude-sessions"
`)
	if err := os.MkdirAll(filepath.Dir(settingsPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settingsPath, settings, 0o640); err != nil {
		t.Fatal(err)
	}
	fixedTime := time.Unix(1_700_000_000, 0)
	if err := os.Chtimes(settingsPath, fixedTime, fixedTime); err != nil {
		t.Fatal(err)
	}
	settingsBefore, err := os.Stat(settingsPath)
	if err != nil {
		t.Fatal(err)
	}

	discovered := runEsheep(t, environment, "config", "--provenance")
	assertSuccess(t, discovered)
	var decoded struct {
		Sessions struct {
			Claude struct {
				Path string `toml:"path"`
			} `toml:"claude"`
			Pi struct {
				Path string `toml:"path"`
			} `toml:"pi"`
		} `toml:"sessions"`
	}
	if _, err := toml.Decode(discovered.stdout, &decoded); err != nil {
		t.Fatalf("config output is not TOML: %v\n%s", err, discovered.stdout)
	}
	if decoded.Sessions.Claude.Path != "~/claude-sessions" || decoded.Sessions.Pi.Path != "~/pi-sessions" {
		t.Fatalf("sessions = %#v", decoded.Sessions)
	}
	if !strings.Contains(discovered.stdout, filepath.Join(home, "claude-sessions")) {
		t.Fatalf("config output missing resolved Claude path:\n%s", discovered.stdout)
	}

	settingsAfter, err := os.Stat(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	settingsContents, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(settingsContents, settings) || settingsAfter.Mode() != settingsBefore.Mode() || !settingsAfter.ModTime().Equal(settingsBefore.ModTime()) {
		t.Fatalf("human-owned settings changed: before=%#v after=%#v contents=%q", settingsBefore, settingsAfter, settingsContents)
	}

	withoutHome := map[string]string{"XDG_CONFIG_HOME": configHome}
	noHome := runEsheep(t, withoutHome, "config")
	if noHome.exitCode != 1 || noHome.stdout != "" || noHome.stderr == "" {
		t.Fatalf("missing HOME result = %#v", noHome)
	}
	relativeXDG := runEsheep(t, map[string]string{"HOME": home, "XDG_CONFIG_HOME": "relative"}, "config")
	assertSuccess(t, relativeXDG)
	fallbackLine := fmt.Sprintf("# config_file = %q", filepath.Join(home, ".config", "esheep", "config.toml"))
	if !strings.Contains(relativeXDG.stdout, fallbackLine) {
		t.Fatalf("relative XDG config stdout = %s, want %s", relativeXDG.stdout, fallbackLine)
	}
}

func TestConfigurationEnvironmentPrecedenceAndProvenance(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	configHome := filepath.Join(root, "config")
	settingsPath := filepath.Join(configHome, "esheep", "config.toml")
	if err := os.MkdirAll(filepath.Dir(settingsPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settingsPath, []byte("[sessions.codex]\nhome = '~/file-codex'\n[sessions.pi]\npath = '~/file-pi'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name        string
		env         map[string]string
		flags       []string
		wantCodex   string
		wantPi      string
		codexSource string
		piSource    string
	}{
		{name: "TOML", wantCodex: "~/file-codex", wantPi: "~/file-pi", codexSource: settingsPath, piSource: settingsPath},
		{name: "standard environment", env: map[string]string{"CODEX_HOME": "~/env-codex"}, wantCodex: "~/env-codex", wantPi: "~/file-pi", codexSource: "CODEX_HOME", piSource: settingsPath},
		{name: "Esheep environment overrides invalid standard environment", env: map[string]string{"CODEX_HOME": "relative", "ESHEEP_CODEX_HOME": "~/esheep-codex", "ESHEEP_PI_SESSIONS_PATH": "~/esheep-pi"}, wantCodex: "~/esheep-codex", wantPi: "~/esheep-pi", codexSource: "<env>", piSource: "<env>"},
		{name: "flags override invalid environments", env: map[string]string{"CODEX_HOME": "relative", "ESHEEP_CODEX_HOME": "relative", "ESHEEP_PI_SESSIONS_PATH": "relative"}, flags: []string{"--codex-home=~/flag-codex", "--pi-sessions-path=~/flag-pi"}, wantCodex: "~/flag-codex", wantPi: "~/flag-pi", codexSource: "<pflag>", piSource: "<pflag>"},
	} {
		t.Run(test.name, func(t *testing.T) {
			env := map[string]string{"HOME": home, "XDG_CONFIG_HOME": configHome}
			for key, value := range test.env {
				env[key] = value
			}
			args := append([]string{"config", "--provenance"}, test.flags...)
			result := runEsheep(t, env, args...)
			assertSuccess(t, result)
			for _, line := range []string{
				fmt.Sprintf("# sessions.codex.home = %q (source: %s)", test.wantCodex, test.codexSource),
				fmt.Sprintf("# sessions.pi.path = %q (source: %s)", test.wantPi, test.piSource),
			} {
				if !strings.Contains(result.stdout, line) {
					t.Fatalf("config report missing %q:\n%s", line, result.stdout)
				}
			}
			var decoded struct {
				Sessions struct {
					Codex struct {
						Home string `toml:"home"`
					} `toml:"codex"`
					Pi struct {
						Path string `toml:"path"`
					} `toml:"pi"`
				} `toml:"sessions"`
			}
			if _, err := toml.Decode(result.stdout, &decoded); err != nil {
				t.Fatal(err)
			}
			if decoded.Sessions.Pi.Path != test.wantPi || decoded.Sessions.Codex.Home != test.wantCodex {
				t.Fatalf("config = %#v, want Pi path %q and Codex home %q", decoded, test.wantPi, test.wantCodex)
			}
			redirected := filepath.Join(t.TempDir(), "config.toml")
			if err := os.WriteFile(redirected, []byte(result.stdout), 0o600); err != nil {
				t.Fatal(err)
			}
			reloaded := runEsheep(t, map[string]string{"HOME": home, "XDG_CONFIG_HOME": configHome}, "--config", redirected, "config")
			assertSuccess(t, reloaded)
			if _, err := toml.Decode(reloaded.stdout, &decoded); err != nil {
				t.Fatal(err)
			}
			if decoded.Sessions.Pi.Path != test.wantPi || decoded.Sessions.Codex.Home != test.wantCodex {
				t.Fatalf("reloaded config = %#v, want Pi path %q and Codex home %q", decoded, test.wantPi, test.wantCodex)
			}
		})
	}
	invalid := runEsheep(t, map[string]string{"HOME": home, "XDG_CONFIG_HOME": configHome, "ESHEEP_PI_SESSIONS_PATH": "relative"}, "config")
	if invalid.exitCode != 1 || invalid.stdout != "" || !strings.Contains(invalid.stderr, "sessions.pi.path must be absolute") {
		t.Fatalf("invalid winning session path result = %#v", invalid)
	}
}

func snapshotTree(t *testing.T, root string) string {
	t.Helper()
	var snapshot strings.Builder
	err := filepath.WalkDir(root, func(path string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(&snapshot, "%s %s", filepath.ToSlash(relative), info.Mode())
		switch {
		case info.Mode().IsRegular():
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			_, _ = fmt.Fprintf(&snapshot, " %q", data)
		case info.Mode()&os.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			_, _ = fmt.Fprintf(&snapshot, " -> %q", target)
		}
		_ = snapshot.WriteByte('\n')
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return snapshot.String()
}

type processResult struct {
	stdout   string
	stderr   string
	exitCode int
}

func runEsheep(t *testing.T, environment map[string]string, args ...string) processResult {
	t.Helper()
	t.Logf("esheep %q", args)
	command := exec.Command(binaryPath, args...)
	command.Env = processEnvironment(environment)
	return runProcess(t, command)
}

func runProcess(t *testing.T, command *exec.Cmd) processResult {
	t.Helper()
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	exitCode := 0
	if err := command.Run(); err != nil {
		var exitError *exec.ExitError
		if !errors.As(err, &exitError) {
			t.Fatalf("run esheep: %v", err)
		}
		exitCode = exitError.ExitCode()
	}
	return processResult{stdout: stdout.String(), stderr: stderr.String(), exitCode: exitCode}
}

func assertSuccess(t *testing.T, result processResult) {
	t.Helper()
	if result.exitCode != 0 || result.stderr != "" {
		t.Fatalf("process result = %#v", result)
	}
}

// assertSuccessWithDiagnostics fails unless result exited 0 and stderr holds
// at least one line, each a diagnostic carrying one of codes.
func assertSuccessWithDiagnostics(t *testing.T, result processResult, codes ...string) {
	t.Helper()
	if result.exitCode != 0 || result.stderr == "" {
		t.Fatalf("process result = %#v, want exit 0 and diagnostics on stderr", result)
	}
	for _, line := range strings.Split(strings.TrimSuffix(result.stderr, "\n"), "\n") {
		if !slices.ContainsFunc(codes, func(code string) bool { return strings.Contains(line, ": "+code+": ") }) {
			t.Fatalf("stderr line %q carries none of the codes %q", line, codes)
		}
	}
}

func processEnvironment(overrides map[string]string) []string {
	blocked := map[string]struct{}{"CODEX_HOME": {}, "HOME": {}, "XDG_CONFIG_HOME": {}}
	var environment []string
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if _, found := blocked[key]; found || strings.HasPrefix(key, "ESHEEP_") {
			continue
		}
		if _, found := overrides[key]; !found {
			environment = append(environment, entry)
		}
	}
	for key, value := range overrides {
		environment = append(environment, key+"="+value)
	}
	return environment
}

func TestSessionsWorkflow(t *testing.T) {
	root := filepath.Join(workDir, "sessions")
	home := filepath.Join(root, "home")
	configHome := filepath.Join(root, "config")
	claudeProject := filepath.Join(home, ".claude", "projects", "-Users-u-proj")
	codexDay := filepath.Join(home, ".codex", "sessions", "2026", "08", "25")
	piProject := filepath.Join(home, ".pi", "agent", "sessions", "--Users-u-piproj--")
	if err := os.MkdirAll(configHome, 0o755); err != nil {
		t.Fatal(err)
	}

	writeSessionTranscript(t, filepath.Join(claudeProject, "11111111-aaaa-bbbb-cccc-222222222222.jsonl"),
		`{"type":"user","timestamp":"2026-08-20T10:00:00Z","cwd":"/Users/u/proj","message":{"role":"user","content":"find the GOMODCACHE bug"}}`,
		`{"type":"assistant","timestamp":"2026-08-20T10:00:05Z","cwd":"/Users/u/proj","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"Bash","input":{"command":"go env GOMODCACHE"}}]}}`,
		`{"type":"user","timestamp":"2026-08-20T10:00:09Z","cwd":"/Users/u/proj","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"permission denied","is_error":true}]}}`,
	)
	writeSessionTranscript(t, filepath.Join(claudeProject, "11111111-aaaa-bbbb-cccc-222222222222", "subagents", "agent-abc.jsonl"),
		`{"type":"user","timestamp":"2026-08-20T12:01:00Z","cwd":"/Users/u/proj","isSidechain":true,"message":{"role":"user","content":"subagent prompt"}}`,
	)
	writeSessionTranscript(t, filepath.Join(codexDay, "rollout-2026-08-25T09-00-00-33333333-dddd-eeee-ffff-444444444444.jsonl"),
		`{"timestamp":"2026-08-25T09:00:00Z","type":"session_meta","payload":{"id":"33333333-dddd-eeee-ffff-444444444444","timestamp":"2026-08-25T09:00:00Z","cwd":"/Users/u/codexproj","cli_version":"0.151.0"}}`,
		`{"timestamp":"2026-08-25T09:00:02Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"fix the flaky test"}]}}`,
	)
	writeCompressedSessionTranscript(t, filepath.Join(home, ".codex", "sessions", "2026", "10", "03", "rollout-2026-10-03T12-00-00-11111111-1111-4111-8111-111111111111.jsonl.zst"),
		`{"timestamp":"2026-10-03T12:00:00Z","type":"session_meta","payload":{"id":"11111111-1111-4111-8111-111111111111","timestamp":"2026-10-03T12:00:00Z","cwd":"/Users/u/codexproj"}}`,
		`{"timestamp":"2026-10-03T12:00:02Z","type":"event_msg","payload":{"type":"user_message","message":"compressed-session-probe"}}`,
	)
	writeSessionTranscript(t, filepath.Join(piProject, "2026-08-10T08-00-00-000Z_55555555-aaaa-bbbb-cccc-666666666666.jsonl"),
		`{"type":"session","version":3,"id":"55555555-aaaa-bbbb-cccc-666666666666","timestamp":"2026-08-10T08:00:00Z","cwd":"/Users/u/piproj"}`,
		`{"type":"message","id":"ad","parentId":null,"timestamp":"2026-08-10T08:00:08Z","message":{"role":"toolResult","toolName":"bash","isError":true,"content":[{"type":"text","text":"make: *** [test] Error 1"}]}}`,
	)
	subagent := filepath.Join(piProject, "2026-08-10T09-00-00-000Z_77777777-aaaa-bbbb-cccc-888888888888.jsonl")
	writeSessionTranscript(t, subagent,
		`{"type":"session","version":3,"id":"77777777-aaaa-bbbb-cccc-888888888888","timestamp":"2026-08-10T09:00:00Z","cwd":"/Users/u/piproj"}`,
	)
	if err := os.WriteFile(subagent+".meta", []byte(`{"agent":"scout"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	environment := map[string]string{"HOME": home, "XDG_CONFIG_HOME": configHome}
	storesBefore := snapshotTree(t, home)

	listed := runEsheep(t, environment, "sessions", "list", "--json")
	assertSuccessWithDiagnostics(t, listed, "root-missing")
	var inventory struct {
		Complete bool `json:"complete"`
		Sessions []struct {
			Harness string `json:"harness"`
			ID      string `json:"id"`
			Path    string `json:"path"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal([]byte(listed.stdout), &inventory); err != nil {
		t.Fatalf("decode inventory: %v\n%s", err, listed.stdout)
	}
	if !inventory.Complete || len(inventory.Sessions) != 4 {
		t.Fatalf("inventory = %#v", inventory)
	}
	compressedListed := false
	for _, entry := range inventory.Sessions {
		if _, err := os.Stat(entry.Path); err != nil {
			t.Fatalf("session %q path does not resolve: %v", entry.ID, err)
		}
		if entry.ID == "11111111-1111-4111-8111-111111111111" && strings.HasSuffix(entry.Path, ".jsonl.zst") {
			compressedListed = true
		}
	}
	if !compressedListed {
		t.Fatalf("inventory lacks the compressed rollout under its .jsonl.zst path: %#v", inventory)
	}

	withSubagents := runEsheep(t, environment, "sessions", "list", "--json", "--subagents")
	assertSuccessWithDiagnostics(t, withSubagents, "root-missing")
	if err := json.Unmarshal([]byte(withSubagents.stdout), &inventory); err != nil {
		t.Fatalf("decode subagent inventory: %v\n%s", err, withSubagents.stdout)
	}
	if got := len(inventory.Sessions); got != 6 {
		t.Fatalf("subagent inventory sessions = %d, want 6\n%s", got, withSubagents.stdout)
	}

	searched := runEsheep(t, environment, "sessions", "search", "--json", "GOMODCACHE")
	assertSuccessWithDiagnostics(t, searched, "root-missing")
	var matches struct {
		Sessions []struct {
			Harness string `json:"harness"`
			Path    string `json:"path"`
			Hits    []struct {
				Line int    `json:"line"`
				Role string `json:"role"`
			} `json:"hits"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal([]byte(searched.stdout), &matches); err != nil {
		t.Fatalf("decode search: %v\n%s", err, searched.stdout)
	}
	if len(matches.Sessions) != 1 || matches.Sessions[0].Harness != "claude" || len(matches.Sessions[0].Hits) != 2 {
		t.Fatalf("search = %#v", matches)
	}
	if matches.Sessions[0].Hits[0].Line != 1 || matches.Sessions[0].Hits[0].Role != "user" {
		t.Fatalf("first hit = %#v", matches.Sessions[0].Hits[0])
	}

	compressedSearch := runEsheep(t, environment, "sessions", "search", "--json", "compressed-session-probe")
	assertSuccessWithDiagnostics(t, compressedSearch, "root-missing")
	if err := json.Unmarshal([]byte(compressedSearch.stdout), &matches); err != nil {
		t.Fatalf("decode compressed search: %v\n%s", err, compressedSearch.stdout)
	}
	if len(matches.Sessions) != 1 || matches.Sessions[0].Harness != "codex" || !strings.HasSuffix(matches.Sessions[0].Path, ".jsonl.zst") {
		t.Fatalf("compressed search = %#v", matches)
	}
	if hits := matches.Sessions[0].Hits; len(hits) != 1 || hits[0].Line != 2 || hits[0].Role != "user" {
		t.Fatalf("compressed hits = %#v, want one user hit on decompressed line 2", hits)
	}

	failures := runEsheep(t, environment, "sessions", "search", "--json", "--errors")
	assertSuccessWithDiagnostics(t, failures, "root-missing")
	if got := strings.Count(failures.stdout, `"error":true`); got != 2 {
		t.Fatalf("error search hits = %d, want 2\n%s", got, failures.stdout)
	}

	var page struct {
		HasMore         bool    `json:"has_more"`
		MatchedSessions int     `json:"matched_sessions"`
		NextCursor      *string `json:"next_cursor"`
		Sessions        []struct {
			Path string `json:"path"`
		} `json:"sessions"`
	}
	var paged []string
	args := []string{"sessions", "search", "--json", "--errors", "--limit", "1"}
	for range 3 {
		result := runEsheep(t, environment, args...)
		assertSuccessWithDiagnostics(t, result, "root-missing")
		if err := json.Unmarshal([]byte(result.stdout), &page); err != nil {
			t.Fatalf("decode page: %v\n%s", err, result.stdout)
		}
		for _, entry := range page.Sessions {
			paged = append(paged, entry.Path)
		}
		if page.NextCursor == nil {
			break
		}
		args = []string{"sessions", "search", "--json", "--errors", "--limit", "1", "--cursor", *page.NextCursor}
	}
	if len(paged) != 2 || paged[0] == paged[1] || page.MatchedSessions != 2 || page.HasMore {
		t.Fatalf("paged error sessions = %v, matched %d, has_more %v; want both sessions once", paged, page.MatchedSessions, page.HasMore)
	}

	const compressedID = "11111111-1111-4111-8111-111111111111"
	read := runEsheep(t, environment, "sessions", "read", "--id", compressedID, "--path", matches.Sessions[0].Path, "--line", "2", "--context", "1", "--json")
	assertSuccessWithDiagnostics(t, read, "root-missing")
	var events struct {
		Events []struct {
			Kind     string `json:"kind"`
			Line     int    `json:"line"`
			Position int    `json:"position"`
			Text     string `json:"text"`
		} `json:"events"`
		OmittedEvents int `json:"omitted_events"`
		Session       struct {
			Path string `json:"path"`
		} `json:"session"`
		TotalEvents int `json:"total_events"`
	}
	if err := json.Unmarshal([]byte(read.stdout), &events); err != nil {
		t.Fatalf("decode read: %v\n%s", err, read.stdout)
	}
	if events.Session.Path != matches.Sessions[0].Path || events.TotalEvents != 1 || events.OmittedEvents != 0 || len(events.Events) != 1 {
		t.Fatalf("read = %#v, want the compressed rollout's one event", events)
	}
	if event := events.Events[0]; event.Line != 2 || event.Position != 1 || event.Kind != "message" || event.Text != "compressed-session-probe" {
		t.Fatalf("read event = %#v", event)
	}

	capped := runEsheep(t, environment, "sessions", "read", "--id", "11111111-aaaa-bbbb-cccc-222222222222", "--line", "1-3", "--max-bytes", "1")
	if capped.exitCode != 0 || !strings.Contains(capped.stdout, "    find the GOMODCACHE bug\n") ||
		!strings.Contains(capped.stdout, "2 selected events left out by the size cap; raise --max-bytes, resume at line 2 (--line 2- reads on to the end), or pass --all.") {
		t.Fatalf("capped read = %#v, want the first line's event and a resume line for the other two", capped)
	}

	unmatched := runEsheep(t, environment, "sessions", "read", "--id", compressedID, "--line", "1")
	if unmatched.exitCode != 1 || unmatched.stdout != "" || !strings.Contains(unmatched.stderr, "esheep: no event to return on line 1 (not a decoded event; 'sessions search <pattern> --raw --subagents --id <id>' matches such lines)\n") {
		t.Fatalf("read of an undecoded line = %#v, want exit 1 without events", unmatched)
	}

	if got := snapshotTree(t, home); got != storesBefore {
		t.Fatal("sessions commands modified a session store")
	}

	writeSessionTranscript(t, filepath.Join(codexDay, "broken.jsonl.zst"), "invalid compression")
	storesBefore = snapshotTree(t, home)
	incomplete := runEsheep(t, environment, "sessions", "search", "GOMODCACHE", "--json")
	var partial struct {
		Complete    *bool
		MatchedHits int `json:"matched_hits"`
		Sessions    []session
	}
	if err := json.Unmarshal([]byte(incomplete.stdout), &partial); err != nil || incomplete.exitCode != 1 ||
		partial.Complete == nil || *partial.Complete || partial.MatchedHits != 2 ||
		!strings.Contains(incomplete.stderr, "transcript-read") || !strings.HasSuffix(incomplete.stderr, "esheep: session search is incomplete\n") {
		t.Fatalf("search with damaged rollout = %#v, want two hits and an incomplete scan", incomplete)
	}
	if len(partial.Sessions) != 1 || partial.Sessions[0].Path != filepath.Join(claudeProject, "11111111-aaaa-bbbb-cccc-222222222222.jsonl") ||
		len(partial.Sessions[0].Hits) != 2 || partial.Sessions[0].Hits[0].Line != 1 || partial.Sessions[0].Hits[1].Line != 2 {
		t.Fatalf("incomplete search lost the Claude hits on lines 1 and 2: %+v", partial.Sessions)
	}
	if got := snapshotTree(t, home); got != storesBefore {
		t.Fatal("incomplete search modified a session store")
	}
}

func writeCompressedSessionTranscript(t *testing.T, path string, lines ...string) {
	t.Helper()
	encoder, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, encoder.EncodeAll([]byte(strings.Join(lines, "\n")+"\n"), nil), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeSessionTranscript(t *testing.T, path string, lines ...string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSearchAllCapsTextPerHit(t *testing.T) {
	home := filepath.Join(workDir, "search-all")
	env := map[string]string{"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, "config")}
	long := `{"type":"user","message":{"role":"user","content":"hé!"}}`
	short := `{"type":"user","message":{"role":"user","content":"a!"}}`
	writeSessionTranscript(t, filepath.Join(home, ".claude", "projects", "project", "sample.jsonl"),
		long, long, long, long, long, short)

	result := runEsheep(t, env, "sessions", "search", "!", "--harness", "claude", "--all", "--full-text", "--max-bytes", "2")
	assertSuccess(t, result)
	if !strings.Contains(result.stdout, "Matched 1 of 1 searched session and 6 hits; showing 1 session and 6 hits.") ||
		strings.Count(result.stdout, "\n    h\n    (text cut: 1 of 4 bytes shown)\n") != 5 ||
		!strings.HasSuffix(result.stdout, "\n    a!\n") {
		t.Fatalf("search = %q, want five hits cut before é and the sixth hit whole", result.stdout)
	}
}

func TestSlashCommandPromptIsTheFirstUserMessage(t *testing.T) {
	home := filepath.Join(workDir, "slash-command")
	env := map[string]string{"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, "config")}
	writeSessionTranscript(t, filepath.Join(home, ".claude", "projects", "project", "sample.jsonl"),
		`{"type":"user","isCompactSummary":true,"message":{"role":"user","content":"demo summary of earlier work"}}`,
		`{"type":"user","isMeta":true,"commandTextBlocks":{"own":1,"all":2},"message":{"role":"user","content":[{"type":"text","text":"tidy the parser /demo-skill"},{"type":"text","text":"demo skill body"}]}}`)

	for _, test := range []struct {
		args []string
		want string
	}{
		{args: []string{"search", ".", "--harness", "claude", "--role", "user", "--full-text"}, want: "Matched 1 of 1 searched session and 1 hit;"},
		{args: []string{"read", "--id", "sample", "--line", "1-2"}, want: "1 event"},
	} {
		result := runEsheep(t, env, append([]string{"sessions"}, test.args...)...)
		if result.exitCode != 0 || !strings.Contains(result.stdout, test.want) || !strings.Contains(result.stdout, "\n    tidy the parser /demo-skill\n") ||
			strings.Contains(result.stdout, "demo skill body") || strings.Contains(result.stdout, "demo summary") {
			t.Errorf("%v: %#v, want only the typed prompt", test.args, result)
		}
	}
	raw := runEsheep(t, env, "sessions", "search", "demo summary|demo skill body", "--harness", "claude", "--raw")
	assertSuccess(t, raw)
	if !strings.Contains(raw.stdout, "Matched 1 of 1 searched session and 2 hits;") {
		t.Errorf("raw search = %q, want the summary line and the skill body line", raw.stdout)
	}
}

func TestReadWholeSessionByRoleWithEventCap(t *testing.T) {
	home := filepath.Join(workDir, "read-whole")
	env := map[string]string{"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, "config")}
	writeSessionTranscript(t, filepath.Join(home, ".claude", "projects", "project", "sample.jsonl"),
		`{"type":"user","message":{"content":"hé`+strings.Repeat("!", 5000)+`"}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"ok"},{"type":"tool_use","name":"Bash","id":"call","input":{"command":"build"}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"call","content":"built"}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"done"}]}}`)
	storeBefore := snapshotTree(t, home)
	type event struct {
		Line      int    `json:"line"`
		Position  int    `json:"position"`
		Text      string `json:"text"`
		TextBytes int    `json:"text_bytes"`
		TextCut   bool   `json:"text_cut"`
	}
	read := func(flags ...string) (events []event, omitted int, nextLine *int) {
		t.Helper()
		result := runEsheep(t, env, append([]string{"sessions", "read", "--id", "sample", "--json"}, flags...)...)
		assertSuccessWithDiagnostics(t, result, "root-missing")
		var report struct {
			Events        []event `json:"events"`
			NextLine      *int    `json:"next_line"`
			OmittedEvents int     `json:"omitted_events"`
			TotalEvents   int     `json:"total_events"`
		}
		if err := json.Unmarshal([]byte(result.stdout), &report); err != nil {
			t.Fatalf("decode read: %v\n%s", err, result.stdout)
		}
		if report.TotalEvents != 5 {
			t.Fatalf("total events = %d, want 5", report.TotalEvents)
		}
		return report.Events, report.OmittedEvents, report.NextLine
	}

	cut := event{Line: 1, Position: 1, Text: "h", TextBytes: 5003, TextCut: true}
	reply := event{Line: 2, Position: 2, Text: "ok"}
	last := event{Line: 4, Position: 5, Text: "do", TextBytes: 4, TextCut: true}
	events, omitted, nextLine := read("--role", "user", "--role", "assistant", "--max-event-bytes", "2", "--max-bytes", "600")
	if !slices.Equal(events, []event{cut, reply, last}) || omitted != 0 || nextLine != nil {
		t.Errorf("read = %+v, omitted %d, next line %v; want every message cut to two bytes under the cap", events, omitted, nextLine)
	}

	events, omitted, nextLine = read("--role", "user,assistant", "--max-bytes", "300")
	if len(events) != 1 || events[0].TextBytes != 5003 || omitted != 2 || nextLine == nil || *nextLine != 2 {
		t.Fatalf("capped read = %+v, omitted %d, next line %v; want the first message cut and line 2 next", events, omitted, nextLine)
	}
	events, omitted, _ = read("--role", "user,assistant", "--line", fmt.Sprintf("%d-", *nextLine))
	if want := []event{reply, {Line: 4, Position: 5, Text: "done"}}; !slices.Equal(events, want) || omitted != 0 {
		t.Errorf("resumed read = %+v, omitted %d; want %+v", events, omitted, want)
	}

	if got := snapshotTree(t, home); got != storeBefore {
		t.Error("read modified the session store")
	}
}

func TestCommandSandboxSearch(t *testing.T) {
	home := filepath.Join(workDir, "command-sandbox")
	env := map[string]string{"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, "config")}
	writeSessionTranscript(t, filepath.Join(home, ".claude", "projects", "project", "sample.jsonl"),
		`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","id":"call","input":{"command":"build","dangerouslyDisableSandbox":true}}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","id":"other","input":{"command":"lint"}}]}}`,
		`{"type":"user","sandboxed":false,"message":{"content":[{"type":"tool_result","tool_use_id":"call","content":"build failed","is_error":true}]}}`,
		`{"type":"user","sandboxed":true,"message":{"content":[{"type":"tool_result","tool_use_id":"other","content":"ok"}]}}`)
	args := []string{"sessions", "search", "--harness", "claude", "--sandbox", "outside", "--escalation-requested"}
	found := runEsheep(t, env, append(args, "--json", "--full-text")...)
	assertSuccess(t, found)
	var report struct {
		Matched  int `json:"matched_hits"`
		Sessions []struct {
			Hits []struct {
				Line    int    `json:"line"`
				Text    string `json:"text"`
				Sandbox struct {
					Execution string `json:"execution"`
					Requested bool   `json:"escalation_requested"`
				} `json:"sandbox"`
			} `json:"hits"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal([]byte(found.stdout), &report); err != nil || report.Matched != 1 || len(report.Sessions) != 1 || len(report.Sessions[0].Hits) != 1 {
		t.Fatalf("sandbox search: %s, %v", found.stdout, err)
	}
	hit := report.Sessions[0].Hits[0]
	if hit.Line != 1 || !strings.Contains(hit.Text, "build") || hit.Sandbox.Execution != "outside" || !hit.Sandbox.Requested {
		t.Fatalf("hit: %+v", hit)
	}
	for _, args := range [][]string{args, {"sessions", "read", "--id", "sample", "--line", "3"}} {
		result := runEsheep(t, env, args...)
		if result.exitCode != 0 || !strings.Contains(result.stdout, "sandbox=outside escalation_requested=true") {
			t.Errorf("%v: %#v", args, result)
		}
	}
	failed := sessionsJSON(t, env, "search", "--harness", "claude", "--errors", "--sandbox", "outside")
	calls := sessionsJSON(t, env, "search", "--harness", "claude", "--arg", "command=build")
	for _, result := range []sessionReport{failed, calls} {
		if len(result.Sessions) != 1 || len(result.Sessions[0].Hits) != 1 {
			t.Fatalf("want one matching event, got %+v", result)
		}
	}
	failure, call := failed.Sessions[0], calls.Sessions[0]
	if failure.Path != call.Path || failure.Hits[0].Line != 3 || !failure.Hits[0].Error || failure.Hits[0].CallID != "call" ||
		call.Hits[0].Line != 1 || call.Hits[0].CallID != failure.Hits[0].CallID {
		t.Fatalf("want failed build paired across interleaved calls, got %+v and %+v", failure, call)
	}
	for _, flags := range [][]string{{"--sandbox", "bad"}, {"--sandbox="}, {"--sandbox", "unknown", "--role", "user"}, {"--raw", ".", "--escalation-requested"}} {
		result := runEsheep(t, env, append([]string{"sessions", "search"}, flags...)...)
		if result.exitCode != 1 || result.stdout != "" || result.stderr == "" {
			t.Errorf("%v: %#v", flags, result)
		}
	}
}

func TestUnknownEscalationIsVisibleInText(t *testing.T) {
	home := filepath.Join(workDir, "unknown-escalation")
	env := map[string]string{"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, "config")}
	writeSessionTranscript(t, filepath.Join(home, ".codex", "sessions", "request.jsonl"),
		`{"type":"session_meta","payload":{"id":"request"}}`,
		`{"type":"turn_context","payload":{"sandbox_policy":{"type":"workspace-write"}}}`,
		`{"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","input":"await tools.exec_command(opts)"}}`)
	for _, args := range [][]string{
		{"sessions", "search", "--harness", "codex", "--sandbox", "unknown"},
		{"sessions", "read", "--id", "request", "--line", "3"},
	} {
		result := runEsheep(t, env, args...)
		if result.exitCode != 0 || !strings.Contains(result.stdout, "sandbox=unknown policy=workspace-write escalation_requested=unknown") {
			t.Errorf("%v: %#v", args, result)
		}
	}
}

func TestSearchSelectsCallsByDecodedArguments(t *testing.T) {
	home := filepath.Join(workDir, "decoded-arguments")
	env := map[string]string{"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, "config")}
	writeSessionTranscript(t, filepath.Join(home, ".claude", "projects", "project", "sample.jsonl"),
		`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Skill","id":"one","input":{"skill":"pr-loop","args":"first, second"}}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Skill","id":"two","input":{"skill":"pr-loop","args":"third"}}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","id":"three","input":{"command":"echo '{\"skill\":\"pr-loop\"}'\ngit status"}}]}}`)
	for _, test := range []struct {
		name string
		args []string
		want []string
	}{
		{name: "argument", args: []string{"--tool", "Skill", "--arg", "skill=pr-loop"}, want: []string{`{"skill":"pr-loop","args":"first, second"}`, `{"skill":"pr-loop","args":"third"}`}},
		{name: "repeated argument with a comma", args: []string{"--arg", "skill=pr-loop", "--arg", "args=first, second"}, want: []string{`{"skill":"pr-loop","args":"first, second"}`}},
		{name: "pattern after a newline", args: []string{`\bgit status`}, want: []string{`{"command":"echo '{\"skill\":\"pr-loop\"}'\ngit status"}`}},
	} {
		for _, page := range []string{"--limit=1", "--all"} {
			t.Run(test.name+page, func(t *testing.T) {
				result := runEsheep(t, env, append([]string{"sessions", "search", "--harness", "claude", "--full-text", "--json", page}, test.args...)...)
				assertSuccess(t, result)
				var report struct {
					Sessions []struct {
						Hits []struct {
							Text string `json:"text"`
						} `json:"hits"`
					} `json:"sessions"`
				}
				if err := json.Unmarshal([]byte(result.stdout), &report); err != nil || len(report.Sessions) != 1 {
					t.Fatalf("search = %s, %v; want one session", result.stdout, err)
				}
				var got []string
				for _, hit := range report.Sessions[0].Hits {
					got = append(got, hit.Text)
				}
				if !slices.Equal(got, test.want) {
					t.Errorf("texts = %q, want %q", got, test.want)
				}
			})
		}
	}
}
