package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/mitchell-abbott/maldrek/v3/internal/checks"
	"github.com/mitchell-abbott/maldrek/v3/internal/cli"
	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/doctor"
	"github.com/mitchell-abbott/maldrek/v3/internal/harnesses"
	"github.com/mitchell-abbott/maldrek/v3/internal/hooks"
	"github.com/mitchell-abbott/maldrek/v3/internal/hygiene"
	"github.com/mitchell-abbott/maldrek/v3/internal/installer"
	"github.com/mitchell-abbott/maldrek/v3/internal/sweepreceipt"
	"github.com/mitchell-abbott/maldrek/v3/internal/testutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/version"
)

func TestCLIHelperMain(t *testing.T) {
	t.Parallel()
	if os.Getenv("MALDREK_TEST_CLI_HELPER") != "1" {
		return
	}
	sep := -1
	for i, arg := range os.Args {
		if arg == "--" {
			sep = i
			break
		}
	}
	if sep < 0 {
		os.Exit(2)
	}
	os.Exit(cli.Run(os.Args[sep+1:], os.Stdout, os.Stderr))
}

func runCLI(t *testing.T, app *cli.App, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if app == nil {
		app = cli.NewApp(&stdout, &stderr)
		app.UpdateChecker = func(context.Context, *config.Config, doctor.DoctorOptions) (checks.CheckResult, bool) {
			return checks.CheckResult{}, false
		}
	} else {
		app.Stdout = &stdout
		app.Stderr = &stderr
	}
	code := app.Execute(args)
	return code, stdout.String(), stderr.String()
}

func isolatedCLIEnv(t *testing.T, home string) map[string]string {
	t.Helper()
	xdgCfg := filepath.Join(home, ".config")
	localData := filepath.Join(home, ".local")
	xdgCache := filepath.Join(home, ".cache")
	xdgState := filepath.Join(home, ".local", "state")
	for _, d := range []string{xdgCfg, localData, xdgCache, xdgState} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return map[string]string{
		"HOME":            home,
		"USERPROFILE":     home,
		"XDG_CONFIG_HOME": xdgCfg,
		"APPDATA":         xdgCfg,
		"LOCALAPPDATA":    localData,
		"XDG_CACHE_HOME":  xdgCache,
		"XDG_STATE_HOME":  xdgState,
	}
}

func runCLIWithEnv(t *testing.T, stdin io.Reader, env map[string]string, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	app := cli.NewApp(&stdout, &stderr)
	app.Env = env
	if stdin != nil {
		app.Stdin = stdin
	}
	app.UpdateChecker = func(context.Context, *config.Config, doctor.DoctorOptions) (checks.CheckResult, bool) {
		return checks.CheckResult{}, false
	}
	code := app.Execute(args)
	return code, stdout.String(), stderr.String()
}

func runCLIWithProgramEnv(t *testing.T, argv0 string, env map[string]string, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	app := cli.NewApp(&stdout, &stderr)
	app.Env = env
	code := app.RunWithProgram(argv0, args)
	return code, stdout.String(), stderr.String()
}

func runCLIJSONOK(t *testing.T, label string, args ...string) map[string]any {
	t.Helper()
	code, out, errOut := runCLI(t, nil, args...)
	if code != 0 {
		t.Fatalf("[%s] failed (code=%d): stdout=%s stderr=%s", label, code, out, errOut)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		t.Fatalf("[%s] invalid JSON: %v\n%s", label, err, out)
	}
	if payload["ok"] != true {
		t.Errorf("[%s] ok = %v, want true", label, payload["ok"])
	}
	return payload
}

func TestVersionFlag(t *testing.T) {
	t.Parallel()
	code, out, errOut := runCLI(t, nil, "--version")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, errOut)
	}
	want := "maldrek " + version.Version + "\n"
	if out != want {
		t.Errorf("stdout = %q, want %q", out, want)
	}
}

func TestCompletionSubcommands(t *testing.T) {
	t.Parallel()
	for _, shell := range []string{"bash", "zsh", "fish", "powershell"} {
		shell := shell
		t.Run(shell, func(t *testing.T) {
			t.Parallel()
			code, out, errOut := runCLI(t, nil, "completion", shell)
			if code != 0 {
				t.Fatalf("completion %s failed (code=%d): %s", shell, code, errOut)
			}
			if len(strings.TrimSpace(out)) == 0 {
				t.Errorf("completion %s returned empty script", shell)
			}
		})
	}
}

func TestConfigCommandModesAndHooks(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	globalDir := t.TempDir()
	projectDir := t.TempDir()
	excludedDir := filepath.Join(home, "excluded-area")
	if err := os.MkdirAll(excludedDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Global Mode without user config (JSON & human)
	code, out, errOut := runCLI(t, nil, "config", globalDir, "--home", home, "--json")
	if code != 0 {
		t.Fatalf("global config --json failed: %s %s", out, errOut)
	}
	var gPayload map[string]any
	if err := json.Unmarshal([]byte(out), &gPayload); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out)
	}
	if gPayload["mode"] != "global" {
		t.Errorf("mode = %v, want global", gPayload["mode"])
	}
	if gPayload["user_config"] != nil {
		t.Errorf("user_config = %v, want nil", gPayload["user_config"])
	}

	code, humanOut, errOut := runCLI(t, nil, "config", globalDir, "--home", home)
	if code != 0 {
		t.Fatalf("global config human failed: %s", errOut)
	}
	if !strings.Contains(humanOut, "KEY") || !strings.Contains(humanOut, "mode") || !strings.Contains(humanOut, "global") {
		t.Errorf("unexpected human output:\n%s", humanOut)
	}

	// Create user config with exclude_paths + external state_mode
	code, out, errOut = runCLI(t, nil,
		"user-config", "init",
		"--home", home,
		"--state-mode", "external",
		"--exclude-path", "~/excluded-area",
		"--json",
	)
	if code != 0 {
		t.Fatalf("user-config init failed: %s %s", out, errOut)
	}

	// Global Mode now computes external_state_dir
	code, out, errOut = runCLI(t, nil, "config", globalDir, "--home", home, "--json")
	if code != 0 {
		t.Fatalf("global external config failed: %s %s", out, errOut)
	}
	var extPayload map[string]any
	if err := json.Unmarshal([]byte(out), &extPayload); err != nil {
		t.Fatal(err)
	}
	projObj := extPayload["projectless"].(map[string]any)
	if projObj["external_state_dir"] == nil || projObj["external_state_dir"] == "" {
		t.Errorf("expected non-empty external_state_dir in Global external mode, got %v", projObj["external_state_dir"])
	}

	// Excluded Mode
	code, out, errOut = runCLI(t, nil, "config", excludedDir, "--home", home, "--json")
	if code != 0 {
		t.Fatalf("excluded config failed: %s %s", out, errOut)
	}
	var ePayload map[string]any
	if err := json.Unmarshal([]byte(out), &ePayload); err != nil {
		t.Fatal(err)
	}
	if ePayload["mode"] != "excluded" {
		t.Errorf("mode = %v, want excluded", ePayload["mode"])
	}

	// Project Mode + SyncDriftChecker hook + legacy harnesses warning
	legacyTOML := `
[maldrek]
profile = "strict"
harnesses = ["antigravity", "claude", "codex", "copilot", "junie"]
`
	if err := os.WriteFile(filepath.Join(projectDir, config.ConfigFilename), []byte(legacyTOML), 0o644); err != nil {
		t.Fatal(err)
	}
	app := &cli.App{
		SyncDriftChecker: func(_ string, _ *config.Config) ([]string, []string) {
			return []string{"AGENTS.md"}, []string{"managed instruction file(s) out of sync (AGENTS.md) — run `maldrek sync`"}
		},
	}
	code, out, errOut = runCLI(t, app, "config", projectDir, "--home", home, "--json")
	if code != 0 {
		t.Fatalf("project config failed: %s %s", out, errOut)
	}
	var pPayload map[string]any
	if err := json.Unmarshal([]byte(out), &pPayload); err != nil {
		t.Fatal(err)
	}
	if pPayload["mode"] != "project" {
		t.Errorf("mode = %v, want project", pPayload["mode"])
	}
	drift := pPayload["sync_drift"].([]any)
	if len(drift) != 1 || drift[0] != "AGENTS.md" {
		t.Errorf("sync_drift = %v, want [AGENTS.md]", drift)
	}
	warnings := pPayload["warnings"].([]any)
	if len(warnings) != 2 {
		t.Errorf("expected 2 warnings (sync drift + legacy harnesses backfill), got %v", warnings)
	}

	// Non-existent repo error in JSON and human modes
	missingDir := filepath.Join(home, "does-not-exist")
	code, out, _ = runCLI(t, nil, "config", missingDir, "--home", home, "--json")
	if code != 1 {
		t.Errorf("missing repo JSON exit code = %d, want 1", code)
	}
	var errPayload map[string]any
	if err := json.Unmarshal([]byte(out), &errPayload); err != nil || errPayload["ok"] != false {
		t.Errorf("expected JSON error payload, got %q", out)
	}

	code, _, errOut = runCLI(t, nil, "config", missingDir, "--home", home)
	if code != 1 || !strings.HasPrefix(errOut, "FAIL  config  ") {
		t.Errorf("expected human FAIL line, got code=%d stderr=%q", code, errOut)
	}

	t.Run("hooks_harness_list_table_and_json", func(t *testing.T) {
		t.Parallel()
		c, tableOut, eOut := runCLI(t, nil, "hooks", "harness", "list")
		if c != 0 {
			t.Fatalf("hooks harness list table failed (code=%d): %s %s", c, tableOut, eOut)
		}
		if !strings.Contains(tableOut, "PASS") || !strings.Contains(tableOut, "INFO") {
			t.Errorf("expected PASS and INFO rows in hooks harness list table:\n%s", tableOut)
		}
		for _, id := range harnesses.CanonicalIDs() {
			if !strings.Contains(tableOut, id) {
				t.Errorf("hooks harness list table missing harness %q", id)
			}
		}

		c, jsonOut, eOut := runCLI(t, nil, "hooks", "harness", "list", "--json")
		if c != 0 {
			t.Fatalf("hooks harness list --json failed (code=%d): %s %s", c, jsonOut, eOut)
		}
		var listRes hooks.HarnessHookListResult
		if err := json.Unmarshal([]byte(jsonOut), &listRes); err != nil {
			t.Fatalf("invalid hooks harness list JSON: %v\n%s", err, jsonOut)
		}
		if !listRes.OK || len(listRes.Harnesses) != 17 || listRes.SupportedCount != 15 || listRes.NotApplicableCount != 2 {
			t.Errorf("unexpected hooks harness list summary: ok=%v total=%d supported=%d not_applicable=%d",
				listRes.OK, len(listRes.Harnesses), listRes.SupportedCount, listRes.NotApplicableCount)
		}
	})

	t.Run("hooks_harness_install_check_settings_override", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		customHome := t.TempDir()
		customSettings := filepath.Join(repo, "custom-hooks", "cursor-hooks.json")

		instPayload := runCLIJSONOK(t, "hooks harness install --settings",
			"hooks", "harness", "install",
			"--repo", repo,
			"--home", customHome,
			"--harness", "cursor",
			"--settings", customSettings,
			"--json",
		)
		if instPayload["harness"] != "cursor" {
			t.Errorf("install harness = %v, want cursor", instPayload["harness"])
		}
		if _, err := os.Stat(customSettings); err != nil {
			t.Fatalf("expected custom settings file at %s: %v", customSettings, err)
		}

		chkPayload := runCLIJSONOK(t, "hooks harness check --settings",
			"hooks", "harness", "check",
			"--repo", repo,
			"--home", customHome,
			"--harness", "cursor",
			"--settings", customSettings,
			"--json",
		)
		if chkPayload["harness"] != "cursor" || chkPayload["ok"] != true {
			t.Errorf("check payload = %+v, want harness=cursor ok=true", chkPayload)
		}

		// not_applicable harness fails closed with JSON error envelope.
		c, naOut, _ := runCLI(t, nil,
			"hooks", "harness", "install",
			"--repo", repo,
			"--home", customHome,
			"--harness", "deepseek",
			"--json",
		)
		if c != 1 {
			t.Errorf("not_applicable harness install exit = %d, want 1 (out=%s)", c, naOut)
		}
		var naErr map[string]any
		if err := json.Unmarshal([]byte(naOut), &naErr); err != nil || naErr["ok"] != false {
			t.Errorf("expected ok:false JSON error for deepseek, got %q", naOut)
		}

		// Removed harnesses (roo, gemini) fail closed with actionable error mentioning removal.
		for _, removed := range []string{"roo", "gemini"} {
			rc, rOut, _ := runCLI(t, nil,
				"hooks", "harness", "install",
				"--repo", repo,
				"--home", customHome,
				"--harness", removed,
				"--json",
			)
			if rc != 1 {
				t.Errorf("removed harness %s install exit = %d, want 1 (out=%s)", removed, rc, rOut)
			}
			var rErr map[string]any
			if err := json.Unmarshal([]byte(rOut), &rErr); err != nil || rErr["ok"] != false {
				t.Errorf("expected ok:false JSON error for removed harness %s, got %q", removed, rOut)
			}
			if !strings.Contains(strings.ToLower(rOut), "removed") {
				t.Errorf("expected actionable removed message for %s, got %q", removed, rOut)
			}
		}

		// Legacy windsurf alias resolves cleanly to devin for hooks harness install/check.
		wsRepo := t.TempDir()
		wsInst := runCLIJSONOK(t, "hooks harness install windsurf alias",
			"hooks", "harness", "install",
			"--repo", wsRepo,
			"--home", customHome,
			"--harness", "windsurf",
			"--json",
		)
		if wsInst["harness"] != "devin" {
			t.Errorf("windsurf alias install harness = %v, want devin", wsInst["harness"])
		}
		wsChk := runCLIJSONOK(t, "hooks harness check windsurf alias",
			"hooks", "harness", "check",
			"--repo", wsRepo,
			"--home", customHome,
			"--harness", "windsurf",
			"--json",
		)
		if wsChk["harness"] != "devin" || wsChk["ok"] != true {
			t.Errorf("windsurf alias check = %+v, want harness=devin ok=true", wsChk)
		}

		// TS plugin harnesses (opencode, pi, amp) install and check cleanly.
		for _, pluginHarness := range []string{"opencode", "pi", "amp"} {
			pRepo := t.TempDir()
			pInst := runCLIJSONOK(t, "hooks harness install "+pluginHarness,
				"hooks", "harness", "install",
				"--repo", pRepo,
				"--home", customHome,
				"--harness", pluginHarness,
				"--json",
			)
			if pInst["harness"] != pluginHarness {
				t.Errorf("install %s harness = %v, want %s", pluginHarness, pInst["harness"], pluginHarness)
			}
			pChk := runCLIJSONOK(t, "hooks harness check "+pluginHarness,
				"hooks", "harness", "check",
				"--repo", pRepo,
				"--home", customHome,
				"--harness", pluginHarness,
				"--json",
			)
			if pChk["harness"] != pluginHarness || pChk["ok"] != true {
				t.Errorf("check %s = %+v, want harness=%s ok=true", pluginHarness, pChk, pluginHarness)
			}
		}
	})

	t.Run("hooks_guard_and_compact_reminder_multi_format", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		customHome := t.TempDir()
		if err := os.WriteFile(filepath.Join(repo, config.ConfigFilename), []byte("[maldrek]\nschema_version = 1\nprofile = \"strict\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		guardCases := []struct {
			format    string
			stdinJSON string
			wantCode  int
			wantKey   string
			wantVal   any
		}{
			{
				format:    "cursor",
				stdinJSON: `{"hook_event_name":"beforeShellExecution","command":"git push --force origin main"}`,
				wantCode:  0,
				wantKey:   "permission",
				wantVal:   "deny",
			},
			{
				format:    "devin",
				stdinJSON: `{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"git push --force origin main"}}`,
				wantCode:  2,
				wantKey:   "decision",
				wantVal:   "deny",
			},
			{
				format:    "cline",
				stdinJSON: `{"hookName":"PreToolUse","preToolUse":{"toolName":"execute_command","parameters":{"command":"git push --force origin main"}}}`,
				wantCode:  0,
				wantKey:   "cancel",
				wantVal:   true,
			},
			{
				format:    "copilot",
				stdinJSON: `{"hookEventName":"preToolUse","toolName":"bash","toolArgs":"{\"command\":\"git push --force origin main\"}"}`,
				wantCode:  0,
				wantKey:   "permissionDecision",
				wantVal:   "deny",
			},
			{
				format:    "hermes",
				stdinJSON: `{"event":"pre_tool_call","tool_name":"terminal","args":{"command":"git push --force origin main"}}`,
				wantCode:  2,
				wantKey:   "decision",
				wantVal:   "deny",
			},
		}

		for _, tc := range guardCases {
			gApp := &cli.App{Stdin: strings.NewReader(tc.stdinJSON)}
			c, gOut, gErr := runCLI(t, gApp, "hooks", "guard", repo, "--home", customHome, "--format", tc.format, "--json")
			if c != tc.wantCode {
				t.Errorf("hooks guard --format %s exit = %d, want %d (out=%s err=%s)", tc.format, c, tc.wantCode, gOut, gErr)
				continue
			}
			var decoded map[string]any
			if err := json.Unmarshal([]byte(gOut), &decoded); err != nil {
				t.Errorf("hooks guard --format %s invalid JSON: %v\n%s", tc.format, err, gOut)
				continue
			}
			if decoded[tc.wantKey] != tc.wantVal {
				t.Errorf("hooks guard --format %s [%q] = %#v, want %#v (out=%s)", tc.format, tc.wantKey, decoded[tc.wantKey], tc.wantVal, gOut)
			}
		}

		for _, fmtName := range []string{"devin", "copilot", "cline", "codex", "cursor", "opencode", "pi", "amp"} {
			cApp := &cli.App{Stdin: strings.NewReader(`{}`)}
			c, cOut, cErr := runCLI(t, cApp, "hooks", "compact-reminder", repo, "--home", customHome, "--event", "SessionStart", "--format", fmtName, "--json")
			if c != 0 {
				t.Errorf("hooks compact-reminder --format %s exit = %d (out=%s err=%s)", fmtName, c, cOut, cErr)
				continue
			}
			var decoded map[string]any
			if err := json.Unmarshal([]byte(cOut), &decoded); err != nil {
				t.Errorf("hooks compact-reminder --format %s invalid JSON: %v\n%s", fmtName, err, cOut)
			}
		}
	})

	t.Run("w4c_r1_2_devin_cwd_guard_and_compact", func(t *testing.T) {
		t.Parallel()
		wsTmp := makeTempDirResolved(t)
		wsHome := filepath.Join(wsTmp, "home")
		wsRepo := filepath.Join(wsTmp, "devin-project-repo")
		if err := os.MkdirAll(wsHome, 0o755); err != nil {
			t.Fatal(err)
		}
		writeFixtureFile(t, wsRepo, config.ConfigFilename, `[maldrek]
schema_version = 1
profile = "strict"
orchestration_mode = "single-agent"

[maldrek.bar]
protected_files = ["docs/intent.md", "devin_custom_protected.txt"]
`)
		writeFixtureFile(t, wsRepo, "docs/intent.md", "# Intent\n")
		writeFixtureFile(t, wsRepo, "devin_custom_protected.txt", "locked\n")
		initGitFixture(t, wsRepo, "main")
		runGitFixture(t, wsRepo, "add", "-A")
		runGitFixture(t, wsRepo, "commit", "-m", "initial")
		testutil.SetBranchPureFS(t, wsRepo, "feat/devin-cwd-pin")

		// No --repo or positional repo arg: CLI must resolve wsRepo from Devin cwd.
		for _, targetFile := range []string{"docs/intent.md", "devin_custom_protected.txt"} {
			payloadBytes, err := json.Marshal(map[string]any{
				"hook_event_name": "PreToolUse",
				"cwd":             wsRepo,
				"tool_name":       "Write",
				"tool_input": map[string]any{
					"file_path": targetFile,
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			gApp := &cli.App{Stdin: bytes.NewReader(payloadBytes)}
			c, gOut, gErr := runCLI(t, gApp, "hooks", "guard", "--event", "PreToolUse", "--format", "devin", "--home", wsHome)
			if c != 2 {
				t.Fatalf("devin guard(%s) via cwd exit = %d, want 2 (out=%s err=%s)", targetFile, c, gOut, gErr)
			}
			var decoded map[string]any
			if err := json.Unmarshal([]byte(gOut), &decoded); err != nil {
				t.Fatalf("devin guard(%s) invalid JSON: %v\n%s", targetFile, err, gOut)
			}
			if decoded["decision"] != "deny" {
				t.Errorf("devin guard(%s) decision = %v, want deny (out=%s)", targetFile, decoded["decision"], gOut)
			}
			if !strings.Contains(gOut, targetFile) {
				t.Errorf("devin guard(%s) expected target path in reason, got %s", targetFile, gOut)
			}
		}

		// compact-reminder without --repo must also resolve wsRepo via Devin cwd.
		compactStdin, err := json.Marshal(map[string]any{
			"hook_event_name": "PreCompact",
			"cwd":             wsRepo,
		})
		if err != nil {
			t.Fatal(err)
		}
		cApp := &cli.App{Stdin: bytes.NewReader(compactStdin)}
		c, cOut, cErr := runCLI(t, cApp, "hooks", "compact-reminder", "--event", "PreCompact", "--format", "devin", "--home", wsHome)
		if c != 0 {
			t.Fatalf("devin compact-reminder via cwd exit = %d, want 0 (out=%s err=%s)", c, cOut, cErr)
		}
		var cDecoded map[string]any
		if err := json.Unmarshal([]byte(cOut), &cDecoded); err != nil {
			t.Fatalf("devin compact-reminder invalid JSON: %v\n%s", err, cOut)
		}
		addCtx, _ := cDecoded["additionalContext"].(string)
		if !strings.Contains(addCtx, "feat/devin-cwd-pin") || !strings.Contains(addCtx, "strict") {
			t.Errorf("devin compact-reminder did not resolve project repo via cwd; additionalContext=%q", addCtx)
		}
	})

	t.Run("w4c_r1_3_active_freeze_stop_exit_2_claude", func(t *testing.T) {
		t.Parallel()
		fTmp := makeTempDirResolved(t)
		fHome := filepath.Join(fTmp, "home")
		fRepo := filepath.Join(fTmp, "freeze-stop-repo")
		if err := os.MkdirAll(fHome, 0o755); err != nil {
			t.Fatal(err)
		}
		writeFixtureFile(t, fRepo, config.ConfigFilename, `[maldrek]
schema_version = 1
profile = "strict"
`)
		writeFixtureFile(t, fRepo, "main.go", "package main\n")
		initGitFixture(t, fRepo, "main")
		runGitFixture(t, fRepo, "add", "-A")
		runGitFixture(t, fRepo, "commit", "-m", "initial")
		testutil.SetBranchPureFS(t, fRepo, "feat/freeze-stop-pin")

		if _, err := sweepreceipt.AcquireFreeze(context.Background(), fRepo, sweepreceipt.FreezeOptions{
			HomeDir: fHome,
			Reason:  "frozen review pass in progress",
		}); err != nil {
			t.Fatalf("AcquireFreeze failed: %v", err)
		}

		// Non-JSON & --json modes across claude and codex: exit 2 + decision=continue + active_freeze.
		for _, fmtName := range []string{"claude", "codex"} {
			gApp := &cli.App{Stdin: strings.NewReader(`{"hook_event_name":"Stop"}`)}
			c, gOut, gErr := runCLI(t, gApp, "hooks", "guard", fRepo, "--event", "Stop", "--format", fmtName, "--home", fHome)
			if c != 2 {
				t.Fatalf("%s Stop guard during active freeze exit = %d, want 2 (out=%s err=%s)", fmtName, c, gOut, gErr)
			}
			var decoded map[string]any
			if err := json.Unmarshal([]byte(gOut), &decoded); err != nil {
				t.Fatalf("%s Stop guard invalid JSON: %v\n%s", fmtName, err, gOut)
			}
			if decoded["decision"] != "continue" || decoded["rule"] != "active_freeze" {
				t.Errorf("%s Stop guard payload = %+v, want decision=continue rule=active_freeze", fmtName, decoded)
			}
			if strings.TrimSpace(gErr) == "" || !strings.Contains(gErr, "CONTINUE") || !strings.Contains(gErr, "active_freeze") {
				t.Errorf("%s Stop guard stderr = %q, want non-empty CONTINUE active_freeze line", fmtName, gErr)
			}

			gJSONApp := &cli.App{Stdin: strings.NewReader(`{"hook_event_name":"Stop"}`)}
			c, gJSONOut, gJSONErr := runCLI(t, gJSONApp, "hooks", "guard", fRepo, "--event", "Stop", "--format", fmtName, "--home", fHome, "--json")
			if c != 2 {
				t.Fatalf("%s Stop guard --json exit = %d, want 2 (out=%s err=%s)", fmtName, c, gJSONOut, gJSONErr)
			}
			if strings.TrimSpace(gJSONErr) != "" {
				t.Errorf("%s Stop guard --json expected empty stderr, got %q", fmtName, gJSONErr)
			}
		}
	})

	t.Run("w4c_r1_2_guard_cwd_fallback_without_repo_or_stdin_cwd", func(t *testing.T) {
		t.Parallel()
		cTmp := makeTempDirResolved(t)
		cHome := filepath.Join(cTmp, "home")
		cRepo := filepath.Join(cTmp, "cwd-fallback-repo")
		if err := os.MkdirAll(cHome, 0o755); err != nil {
			t.Fatal(err)
		}
		writeFixtureFile(t, cRepo, config.ConfigFilename, `[maldrek]
schema_version = 1
profile = "strict"

[maldrek.bar]
protected_files = ["docs/intent.md", "cwd_fallback_locked.txt"]
`)
		writeFixtureFile(t, cRepo, "docs/intent.md", "# Intent\n")
		writeFixtureFile(t, cRepo, "cwd_fallback_locked.txt", "locked\n")
		initGitFixture(t, cRepo, "main")
		runGitFixture(t, cRepo, "add", "-A")
		runGitFixture(t, cRepo, "commit", "-m", "initial")
		testutil.SetBranchPureFS(t, cRepo, "feat/cwd-fallback-pin")

		// Reuse the compiled test binary via TestCLIHelperMain so we can execute with
		// cmd.Dir = cRepo without spawning `go build` or mutating the process cwd.
		selfBin, err := os.Executable()
		if err != nil {
			t.Fatalf("os.Executable failed: %v", err)
		}

		runInCwd := func(stdin string, args ...string) (int, string, string) {
			t.Helper()
			runCtx, runCancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer runCancel()
			cmdArgs := append([]string{"-test.run=^TestCLIHelperMain$", "--"}, args...)
			cmd := exec.CommandContext(runCtx, selfBin, cmdArgs...)
			cmd.Dir = cRepo
			env := make([]string, 0, len(os.Environ())+1)
			for _, kv := range os.Environ() {
				if strings.HasPrefix(kv, "MALDREK_ROOT=") {
					continue
				}
				env = append(env, kv)
			}
			cmd.Env = append(env, "MALDREK_TEST_CLI_HELPER=1")
			cmd.Stdin = strings.NewReader(stdin)
			var outBuf, errBuf bytes.Buffer
			cmd.Stdout = &outBuf
			cmd.Stderr = &errBuf
			err := cmd.Run()
			code := 0
			if err != nil {
				var exitErr *exec.ExitError
				if errors.As(err, &exitErr) {
					code = exitErr.ExitCode()
				} else {
					t.Fatalf("exec maldrek %v failed: %v", args, err)
				}
			}
			return code, outBuf.String(), errBuf.String()
		}

		// 1. PreToolUse without --repo and without cwd in stdin must fall back to "." (cRepo) and deny protected files.
		for _, protectedTarget := range []string{"docs/intent.md", "cwd_fallback_locked.txt"} {
			stdinJSON := `{"hook_event_name":"PreToolUse","tool_name":"Write","tool_input":{"file_path":"` + protectedTarget + `"}}`
			code, outStr, errStr := runInCwd(stdinJSON, "hooks", "guard", "--event", "PreToolUse", "--format", "claude", "--home", cHome)
			if code != 2 {
				t.Fatalf("cwd fallback PreToolUse(%s) exit = %d, want 2 (out=%s err=%s)", protectedTarget, code, outStr, errStr)
			}
			var decoded map[string]any
			if err := json.Unmarshal([]byte(outStr), &decoded); err != nil {
				t.Fatalf("cwd fallback PreToolUse(%s) invalid JSON: %v\n%s", protectedTarget, err, outStr)
			}
			if decoded["decision"] != "deny" || decoded["rule"] != "protected_files" {
				t.Errorf("cwd fallback PreToolUse(%s) payload = %+v, want decision=deny rule=protected_files", protectedTarget, decoded)
			}
		}

		// 2. Acquire active freeze, then run Stop without --repo and without cwd in stdin:
		// must fall back to "." (cRepo), detect active_freeze, and exit 2.
		if _, err := sweepreceipt.AcquireFreeze(context.Background(), cRepo, sweepreceipt.FreezeOptions{
			HomeDir: cHome,
			Reason:  "cwd fallback active freeze check",
		}); err != nil {
			t.Fatalf("AcquireFreeze failed: %v", err)
		}

		code, stopOut, stopErr := runInCwd(`{"hook_event_name":"Stop"}`, "hooks", "guard", "--event", "Stop", "--format", "claude", "--home", cHome)
		if code != 2 {
			t.Fatalf("cwd fallback Stop exit = %d, want 2 (out=%s err=%s)", code, stopOut, stopErr)
		}
		var stopDecoded map[string]any
		if err := json.Unmarshal([]byte(stopOut), &stopDecoded); err != nil {
			t.Fatalf("cwd fallback Stop invalid JSON: %v\n%s", err, stopOut)
		}
		if stopDecoded["decision"] != "continue" || stopDecoded["rule"] != "active_freeze" {
			t.Errorf("cwd fallback Stop payload = %+v, want decision=continue rule=active_freeze", stopDecoded)
		}
		if strings.TrimSpace(stopErr) == "" || !strings.HasPrefix(stopErr, "CONTINUE  active_freeze") {
			t.Errorf("cwd fallback Stop stderr = %q, want non-empty CONTINUE active_freeze line", stopErr)
		}
	})

	t.Run("install_global_default_hooks_dry_run_no_hooks_and_skips", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()

		findAction := func(actions []any, harness, action string) (map[string]any, bool) {
			for _, raw := range actions {
				m, ok := raw.(map[string]any)
				if ok && m["harness"] == harness && m["action"] == action {
					return m, true
				}
			}
			return nil, false
		}

		// 1. Default install-global installs user-level hooks for claude, skips copilot (repo-only) and deepseek (not applicable).
		igHome := t.TempDir()
		payload := runCLIJSONOK(t, "install-global default hooks",
			"install-global", "--mode", "copy",
			"--harnesses", "claude,copilot,deepseek",
			"--home", igHome, "--json",
		)
		actions, _ := payload["actions"].([]any)
		if _, ok := findAction(actions, "claude", "hooks:installed"); !ok {
			t.Errorf("expected claude hooks:installed action, got %+v", actions)
		}
		if copAct, ok := findAction(actions, "copilot", "hooks:skip"); !ok || !strings.Contains(copAct["detail"].(string), "repo-level hooks only") {
			t.Errorf("expected copilot hooks:skip (repo-level hooks only), got %+v", copAct)
		}
		if dsAct, ok := findAction(actions, "deepseek", "hooks:skip"); !ok || !strings.Contains(dsAct["detail"].(string), "not applicable") {
			t.Errorf("expected deepseek hooks:skip (not applicable), got %+v", dsAct)
		}
		claudeSettings := filepath.Join(igHome, ".claude", "settings.json")
		if _, err := os.Stat(claudeSettings); err != nil {
			t.Fatalf("expected user-level claude settings at %s: %v", claudeSettings, err)
		}
		chk, err := hooks.CheckHarnessHooks(ctx, "", hooks.HarnessHookOptions{
			Harness:   "claude",
			UserLevel: true,
			HomeDir:   igHome,
			Env:       map[string]string{},
		})
		if err != nil || !chk.OK || chk.Action != hooks.HarnessActionUpToDate {
			t.Errorf("CheckHarnessHooks(claude, user) = %+v (err=%v), want OK=true Action=up_to_date", chk, err)
		}

		// Re-running reports hooks:up_to_date for claude.
		rerun := runCLIJSONOK(t, "install-global default hooks rerun",
			"install-global", "--mode", "copy",
			"--harnesses", "claude,copilot,deepseek",
			"--home", igHome, "--json",
		)
		rerunActions, _ := rerun["actions"].([]any)
		if _, ok := findAction(rerunActions, "claude", "hooks:up_to_date"); !ok {
			t.Errorf("expected claude hooks:up_to_date on rerun, got %+v", rerunActions)
		}

		// 2. --dry-run writes ZERO hook files and reports hooks:install.
		dryHome := t.TempDir()
		dryPayload := runCLIJSONOK(t, "install-global dry-run hooks",
			"install-global", "--mode", "copy",
			"--harnesses", "claude,copilot,deepseek",
			"--home", dryHome, "--dry-run", "--json",
		)
		dryActions, _ := dryPayload["actions"].([]any)
		if _, ok := findAction(dryActions, "claude", "hooks:install"); !ok {
			t.Errorf("expected claude hooks:install in --dry-run, got %+v", dryActions)
		}
		if _, err := os.Stat(filepath.Join(dryHome, ".claude", "settings.json")); !os.IsNotExist(err) {
			t.Errorf("--dry-run must not write ~/.claude/settings.json (err=%v)", err)
		}

		// 3. --no-hooks writes skills only and ZERO hook files.
		noHookHome := t.TempDir()
		noHookPayload := runCLIJSONOK(t, "install-global --no-hooks",
			"install-global", "--mode", "copy",
			"--harnesses", "claude",
			"--home", noHookHome, "--no-hooks", "--json",
		)
		noHookActions, _ := noHookPayload["actions"].([]any)
		for _, raw := range noHookActions {
			if m, ok := raw.(map[string]any); ok {
				if actStr, _ := m["action"].(string); strings.HasPrefix(actStr, "hooks:") {
					t.Errorf("--no-hooks emitted unexpected hook action: %+v", m)
				}
			}
		}
		if _, err := os.Stat(filepath.Join(noHookHome, ".claude", "settings.json")); !os.IsNotExist(err) {
			t.Errorf("--no-hooks must not write ~/.claude/settings.json (err=%v)", err)
		}

		// 4. DH-R1-2: --dry-run fails closed on malformed ~/.claude/settings.json and unmanaged Cline scripts with zero writes.
		badClaudeHome := t.TempDir()
		badClaudeSettings := filepath.Join(badClaudeHome, ".claude", "settings.json")
		if err := os.MkdirAll(filepath.Dir(badClaudeSettings), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(badClaudeSettings, []byte("{broken"), 0o644); err != nil {
			t.Fatal(err)
		}
		code, badClaudeOut, _ := runCLI(t, nil,
			"install-global", "--mode", "copy",
			"--harnesses", "claude",
			"--home", badClaudeHome, "--dry-run", "--json",
		)
		if code != 1 {
			t.Errorf("install-global --dry-run on malformed claude settings exit = %d, want 1 (out=%s)", code, badClaudeOut)
		}
		if got, err := os.ReadFile(badClaudeSettings); err != nil || string(got) != "{broken" {
			t.Errorf("malformed claude settings mutated during --dry-run: got %q (err=%v)", string(got), err)
		}

		badClineHome := t.TempDir()
		badClineScript := filepath.Join(badClineHome, "Documents", "Cline", "Hooks", "PreToolUse")
		if err := os.MkdirAll(filepath.Dir(badClineScript), 0o755); err != nil {
			t.Fatal(err)
		}
		unmanagedBody := "#!/bin/sh\necho unmanaged-cline\n"
		if err := os.WriteFile(badClineScript, []byte(unmanagedBody), 0o755); err != nil {
			t.Fatal(err)
		}
		code, badClineOut, _ := runCLI(t, nil,
			"install-global", "--mode", "copy",
			"--harnesses", "cline",
			"--home", badClineHome, "--dry-run", "--json",
		)
		if code != 1 {
			t.Errorf("install-global --dry-run on unmanaged cline script exit = %d, want 1 (out=%s)", code, badClineOut)
		}
		if got, err := os.ReadFile(badClineScript); err != nil || string(got) != unmanagedBody {
			t.Errorf("unmanaged cline script mutated during --dry-run: got %q (err=%v)", string(got), err)
		}
		if _, err := os.Stat(filepath.Join(badClineHome, "Documents", "Cline", "Hooks", "PostToolUse")); !os.IsNotExist(err) {
			t.Errorf("install-global --dry-run must not write PostToolUse on unmanaged PreToolUse (err=%v)", err)
		}
	})

	t.Run("init_default_hooks_git_harness_custom_hook_dry_run_and_no_hooks", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()

		findHookAction := func(list []any, scope, harness, target, action string) (map[string]any, bool) {
			for _, raw := range list {
				m, ok := raw.(map[string]any)
				if !ok {
					continue
				}
				if scope != "" && m["scope"] != scope {
					continue
				}
				if harness != "" && m["harness"] != harness {
					continue
				}
				if target != "" && m["target"] != target {
					continue
				}
				if action != "" && m["action"] != action {
					continue
				}
				return m, true
			}
			return nil, false
		}

		// 1. Git repo: installs native Git hooks + claude + copilot repo hooks, skips deepseek.
		gitRepo := makeTempDirResolved(t)
		initGitFixture(t, gitRepo, "main")
		payload := runCLIJSONOK(t, "init default hooks git repo",
			"init", gitRepo, "--harnesses", "claude,copilot,deepseek", "--json",
		)
		haList, _ := payload["hook_actions"].([]any)
		if gitAct, ok := findHookAction(haList, "git", "", "git-hooks", "installed"); !ok {
			t.Errorf("expected git-hooks installed action, got %+v", haList)
		} else {
			detail, _ := gitAct["detail"].(string)
			for _, hk := range hooks.ManagedGitHooks {
				if !strings.Contains(detail, hk) {
					t.Errorf("git-hooks installed detail %q missing %q", detail, hk)
				}
			}
		}
		for _, hk := range hooks.ManagedGitHooks {
			if _, err := os.Stat(filepath.Join(gitRepo, ".git", "hooks", hk)); err != nil {
				t.Errorf("expected native git hook %s installed: %v", hk, err)
			}
		}
		checkHome := t.TempDir()
		for _, h := range []string{"claude", "copilot"} {
			if _, ok := findHookAction(haList, "harness", h, "", "installed"); !ok {
				t.Errorf("expected harness %s installed action, got %+v", h, haList)
			}
			chk, err := hooks.CheckHarnessHooks(ctx, gitRepo, hooks.HarnessHookOptions{
				Harness: h,
				HomeDir: checkHome,
				Env:     map[string]string{},
			})
			if err != nil || !chk.OK || chk.Action != hooks.HarnessActionUpToDate {
				t.Errorf("CheckHarnessHooks(%s, repo) = %+v (err=%v), want OK=true Action=up_to_date", h, chk, err)
			}
		}
		if dsAct, ok := findHookAction(haList, "harness", "deepseek", "", "skipped"); !ok || !strings.Contains(dsAct["detail"].(string), "not applicable") {
			t.Errorf("expected deepseek skipped (not applicable), got %+v", dsAct)
		}
		// DH-R1-4: clean init --json always emits non-nil empty warnings array [].
		if cleanWarnings, ok := payload["warnings"].([]any); !ok || len(cleanWarnings) != 0 {
			t.Errorf("clean init --json warnings = %#v, want non-nil empty []", payload["warnings"])
		}

		// 2. Existing custom .git/hooks/pre-commit: preserved verbatim, pre-push + commit-msg installed, exit 0.
		customRepo := makeTempDirResolved(t)
		initGitFixture(t, customRepo, "main")
		customHookPath := filepath.Join(customRepo, ".git", "hooks", "pre-commit")
		customBody := "#!/bin/sh\necho custom-owner-hook\n"
		if err := os.MkdirAll(filepath.Dir(customHookPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(customHookPath, []byte(customBody), 0o755); err != nil {
			t.Fatal(err)
		}
		customPayload := runCLIJSONOK(t, "init preserves custom pre-commit hook",
			"init", customRepo, "--harnesses", "claude", "--json",
		)
		customHA, _ := customPayload["hook_actions"].([]any)
		if _, ok := findHookAction(customHA, "git", "", "pre-commit", "skipped"); !ok {
			t.Errorf("expected pre-commit skipped action, got %+v", customHA)
		}
		// DH-R1-4: custom hook warning must be exposed in init --json warnings.
		if customWarnings, ok := customPayload["warnings"].([]any); !ok || len(customWarnings) == 0 {
			t.Errorf("custom pre-commit init --json warnings = %#v, want non-empty warning list", customPayload["warnings"])
		} else if w0, _ := customWarnings[0].(string); !strings.Contains(w0, "pre-commit") || !strings.Contains(w0, "custom hook exists") {
			t.Errorf("custom pre-commit warning[0] = %q, want pre-commit custom hook exists message", w0)
		}
		if gotBytes, err := os.ReadFile(customHookPath); err != nil || string(gotBytes) != customBody {
			t.Errorf("custom pre-commit hook was modified: got %q (err=%v), want %q", string(gotBytes), err, customBody)
		}
		for _, hk := range []string{"pre-push", "commit-msg"} {
			if _, err := os.Stat(filepath.Join(customRepo, ".git", "hooks", hk)); err != nil {
				t.Errorf("expected %s installed alongside custom pre-commit: %v", hk, err)
			}
		}

		// 3. Non-git dir: skips native Git hooks, still installs .claude/settings.json, exits 0.
		nonGitDir := makeTempDirResolved(t)
		nonGitPayload := runCLIJSONOK(t, "init non-git dir hooks",
			"init", nonGitDir, "--harnesses", "claude", "--json",
		)
		nonGitHA, _ := nonGitPayload["hook_actions"].([]any)
		if ngAct, ok := findHookAction(nonGitHA, "git", "", "git-hooks", "skipped"); !ok || !strings.Contains(ngAct["detail"].(string), "not a git repository") {
			t.Errorf("expected git-hooks skipped (not a git repository), got %+v", ngAct)
		}
		if _, err := os.Stat(filepath.Join(nonGitDir, ".claude", "settings.json")); err != nil {
			t.Errorf("expected .claude/settings.json in non-git dir: %v", err)
		}

		// 4. --dry-run: writes ZERO git hooks and ZERO harness hook files.
		dryRepo := makeTempDirResolved(t)
		initGitFixture(t, dryRepo, "main")
		dryPayload := runCLIJSONOK(t, "init --dry-run hooks",
			"init", dryRepo, "--harnesses", "claude", "--dry-run", "--json",
		)
		dryHA, _ := dryPayload["hook_actions"].([]any)
		if _, ok := findHookAction(dryHA, "git", "", "git-hooks", "install"); !ok {
			t.Errorf("expected git-hooks install preview in --dry-run, got %+v", dryHA)
		}
		if _, ok := findHookAction(dryHA, "harness", "claude", "", "install"); !ok {
			t.Errorf("expected claude harness install preview in --dry-run, got %+v", dryHA)
		}
		for _, hk := range hooks.ManagedGitHooks {
			if _, err := os.Stat(filepath.Join(dryRepo, ".git", "hooks", hk)); !os.IsNotExist(err) {
				t.Errorf("--dry-run must not write git hook %s (err=%v)", hk, err)
			}
		}
		if _, err := os.Stat(filepath.Join(dryRepo, ".claude", "settings.json")); !os.IsNotExist(err) {
			t.Errorf("--dry-run must not write .claude/settings.json (err=%v)", err)
		}

		// 5. --no-hooks: installs ZERO git hooks and ZERO harness hook files.
		noHookRepo := makeTempDirResolved(t)
		initGitFixture(t, noHookRepo, "main")
		noHookPayload := runCLIJSONOK(t, "init --no-hooks",
			"init", noHookRepo, "--harnesses", "claude", "--no-hooks", "--json",
		)
		noHookHA, _ := noHookPayload["hook_actions"].([]any)
		if len(noHookHA) != 0 {
			t.Errorf("--no-hooks expected empty hook_actions, got %+v", noHookHA)
		}
		for _, hk := range hooks.ManagedGitHooks {
			if _, err := os.Stat(filepath.Join(noHookRepo, ".git", "hooks", hk)); !os.IsNotExist(err) {
				t.Errorf("--no-hooks must not write git hook %s (err=%v)", hk, err)
			}
		}
		if _, err := os.Stat(filepath.Join(noHookRepo, ".claude", "settings.json")); !os.IsNotExist(err) {
			t.Errorf("--no-hooks must not write .claude/settings.json (err=%v)", err)
		}

		// 6. --detect --no-hooks fails closed with conflict error.
		code, detOut, _ := runCLI(t, nil, "init", noHookRepo, "--detect", "--no-hooks", "--json")
		if code != 1 || !strings.Contains(detOut, "cannot combine --detect") || !strings.Contains(detOut, "--no-hooks") {
			t.Errorf("init --detect --no-hooks expected exit 1 conflict error, got code=%d out=%q", code, detOut)
		}

		// 7. DH-R1-2: init --dry-run fails closed on malformed .claude/settings.json and unmanaged .clinerules/hooks/PreToolUse.
		badClaudeRepo := makeTempDirResolved(t)
		writeFixtureFile(t, badClaudeRepo, ".claude/settings.json", "{broken")
		code, badClaudeRepoOut, _ := runCLI(t, nil, "init", badClaudeRepo, "--harnesses", "claude", "--dry-run", "--json")
		if code != 1 {
			t.Errorf("init --dry-run on malformed .claude/settings.json exit = %d, want 1 (out=%s)", code, badClaudeRepoOut)
		}
		if got, err := os.ReadFile(filepath.Join(badClaudeRepo, ".claude", "settings.json")); err != nil || string(got) != "{broken" {
			t.Errorf("malformed .claude/settings.json mutated during init --dry-run: got %q (err=%v)", string(got), err)
		}

		badClineRepo := makeTempDirResolved(t)
		unmanagedRepoScript := "#!/bin/sh\necho unmanaged-repo-cline\n"
		writeFixtureFile(t, badClineRepo, ".clinerules/hooks/PreToolUse", unmanagedRepoScript)
		code, badClineRepoOut, _ := runCLI(t, nil, "init", badClineRepo, "--harnesses", "cline", "--dry-run", "--json")
		if code != 1 {
			t.Errorf("init --dry-run on unmanaged .clinerules/hooks/PreToolUse exit = %d, want 1 (out=%s)", code, badClineRepoOut)
		}
		if got, err := os.ReadFile(filepath.Join(badClineRepo, ".clinerules", "hooks", "PreToolUse")); err != nil || string(got) != unmanagedRepoScript {
			t.Errorf("unmanaged .clinerules/hooks/PreToolUse mutated during init --dry-run: got %q (err=%v)", string(got), err)
		}
		if _, err := os.Stat(filepath.Join(badClineRepo, ".clinerules", "hooks", "PostToolUse")); !os.IsNotExist(err) {
			t.Errorf("init --dry-run must not write PostToolUse on unmanaged PreToolUse (err=%v)", err)
		}
	})
}

func TestUserConfigSubcommands(t *testing.T) {
	t.Parallel()
	home := t.TempDir()

	// Missing subcommand fails
	code, _, _ := runCLI(t, nil, "user-config")
	if code == 0 {
		t.Fatal("expected user-config with no subcommand to fail")
	}

	// path (absent)
	code, out, errOut := runCLI(t, nil, "user-config", "path", "--home", home, "--json")
	if code != 0 {
		t.Fatalf("path --json failed: %s %s", out, errOut)
	}
	var pathResp map[string]any
	if err := json.Unmarshal([]byte(out), &pathResp); err != nil {
		t.Fatal(err)
	}
	if pathResp["ok"] != true || pathResp["exists"] != false {
		t.Errorf("unexpected path response: %v", pathResp)
	}

	// show (absent)
	code, out, _ = runCLI(t, nil, "user-config", "show", "--home", home, "--json")
	if code != 0 {
		t.Fatalf("show absent --json failed: %s", out)
	}
	var showAbsent map[string]any
	if err := json.Unmarshal([]byte(out), &showAbsent); err != nil {
		t.Fatal(err)
	}
	if showAbsent["exists"] != false || showAbsent["config"] != nil {
		t.Errorf("unexpected show absent response: %v", showAbsent)
	}

	// init with comma-containing --exclude-path to verify StringArrayVar (never StringSliceVar!)
	commaPath := filepath.Join(home, "dir,with,commas")
	code, out, errOut = runCLI(t, nil,
		"user-config", "init",
		"--home", home,
		"--profile", "strict",
		"--orchestration-mode", "single-agent",
		"--no-require-specialist-skills",
		"--delivery-mode", "direct-merge",
		"--push-policy", "every-commit",
		"--timezone", "UTC",
		"--clock-format", "24h",
		"--min-free-disk-gb", "3.5",
		"--state-mode", "external",
		"--exclude-path", commaPath,
		"--exclude-path", "~/another",
		"--json",
	)
	if code != 0 {
		t.Fatalf("init failed: %s %s", out, errOut)
	}
	var initResp map[string]any
	if err := json.Unmarshal([]byte(out), &initResp); err != nil {
		t.Fatal(err)
	}
	if initResp["ok"] != true || initResp["action"] != "created" {
		t.Errorf("unexpected init response: %v", initResp)
	}

	// Second init without --force fails closed
	code, out, _ = runCLI(t, nil, "user-config", "init", "--home", home, "--json")
	if code != 1 {
		t.Fatalf("expected second init without --force to fail with code 1, got %d (%s)", code, out)
	}

	// Second init with --force succeeds with action=overwritten
	code, out, errOut = runCLI(t, nil,
		"user-config", "init",
		"--home", home,
		"--exclude-path", commaPath,
		"--force",
		"--json",
	)
	if code != 0 {
		t.Fatalf("init --force failed: %s %s", out, errOut)
	}
	if err := json.Unmarshal([]byte(out), &initResp); err != nil {
		t.Fatal(err)
	}
	if initResp["action"] != "overwritten" {
		t.Errorf("action = %v, want overwritten", initResp["action"])
	}

	// show confirms comma-containing path was NOT split on commas!
	code, out, errOut = runCLI(t, nil, "user-config", "show", "--home", home, "--json")
	if code != 0 {
		t.Fatalf("show present failed: %s %s", out, errOut)
	}
	var showResp map[string]any
	if err := json.Unmarshal([]byte(out), &showResp); err != nil {
		t.Fatal(err)
	}
	cfgMap := showResp["config"].(map[string]any)
	projMap := cfgMap["projectless"].(map[string]any)
	excl := projMap["exclude_paths"].([]any)
	if len(excl) != 1 || excl[0] != commaPath {
		t.Errorf("StringArrayVar regression: exclude_paths = %v, want [%q]", excl, commaPath)
	}

	// Conflicting --require-specialist-skills and --no-require-specialist-skills fails
	code, _, _ = runCLI(t, nil,
		"user-config", "init",
		"--home", home,
		"--require-specialist-skills",
		"--no-require-specialist-skills",
		"--force",
		"--json",
	)
	if code != 1 {
		t.Errorf("expected conflict error code 1, got %d", code)
	}

	// Human output smoke checks
	code, pathHuman, _ := runCLI(t, nil, "user-config", "path", "--home", home)
	if code != 0 || !strings.HasSuffix(strings.TrimSpace(pathHuman), "config.toml") {
		t.Errorf("unexpected path human output: code=%d out=%q", code, pathHuman)
	}
	code, showHuman, _ := runCLI(t, nil, "user-config", "show", "--home", home)
	if code != 0 || !strings.Contains(showHuman, "KEY") || !strings.Contains(showHuman, "projectless.exclude_paths") {
		t.Errorf("unexpected show human output: code=%d out=%q", code, showHuman)
	}
}

func TestUserConfigInitRejectsEmptyFlags(t *testing.T) {
	t.Parallel()

	emptyFlags := []string{
		"--profile",
		"--push-policy",
		"--timezone",
		"--clock-format",
		"--state-mode",
	}
	for _, flag := range emptyFlags {
		flag := flag
		t.Run(flag, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()

			code, out, _ := runCLI(t, nil, "user-config", "init", "--home", home, flag, "", "--json")
			if code != 1 {
				t.Fatalf("user-config init %s \"\" --json: exit code = %d, want 1 (out=%q)", flag, code, out)
			}
			var payload map[string]any
			if err := json.Unmarshal([]byte(out), &payload); err != nil || payload["ok"] != false {
				t.Errorf("expected ok=false JSON error for %s \"\", got %q", flag, out)
			}

			code, _, errOut := runCLI(t, nil, "user-config", "init", "--home", home, flag, "")
			if code != 1 || !strings.HasPrefix(errOut, "FAIL  user-config  ") {
				t.Errorf("user-config init %s \"\" human: code=%d stderr=%q", flag, code, errOut)
			}
		})
	}
}

func TestCLITerminalSanitizationAndUTF8TableAlignment(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	home := t.TempDir()

	// Inject ANSI CSI, OSC (BEL-terminated), C1 CSI, CR, bidi override, and multi-byte UTF-8
	// into .maldrek.toml values and an unknown key (emitted as warning under schema_version = 2).
	evilDiskPath := "/tmp/café \x1b[32mgreen\x1b[0m \x1b]52;c;YWJj\x07 \u009b2J\r/\u202ebox"
	evilUnknownKey := "future_\x1b[33mwarn\x1b[0m_\x1b]0;title\x07_\u009bK_\r_\u202ekey"

	tomlEscape := func(s string) string {
		return strings.NewReplacer(
			`\`, `\\`,
			`"`, `\"`,
			"\x1b", `\u001b`,
			"\x07", `\u0007`,
			"\r", `\r`,
		).Replace(s)
	}

	cfgTOML := "[maldrek]\n" +
		"schema_version = 2\n" +
		"\"" + tomlEscape(evilUnknownKey) + "\" = \"ok\"\n\n" +
		"[maldrek.hygiene]\n" +
		"disk_check_path = \"" + tomlEscape(evilDiskPath) + "\"\n"

	if err := os.WriteFile(filepath.Join(repo, config.ConfigFilename), []byte(cfgTOML), 0o644); err != nil {
		t.Fatal(err)
	}

	assertNoTerminalControls := func(t *testing.T, label, s string) {
		t.Helper()
		for _, forbidden := range []string{"\x1b", "\x07", "\u009b", "\r", "\u202e"} {
			if strings.Contains(s, forbidden) {
				t.Errorf("%s leaked forbidden sequence %q in output:\n%q", label, forbidden, s)
			}
		}
	}

	// 1. `config` human output strips all escapes/control/bidi and aligns columns by rune count.
	code, humanOut, errOut := runCLI(t, nil, "config", repo, "--home", home)
	if code != 0 {
		t.Fatalf("config human failed (code=%d): %s", code, errOut)
	}
	assertNoTerminalControls(t, "config human", humanOut)
	if !strings.Contains(humanOut, "café") {
		t.Errorf("expected sanitized UTF-8 value 'café' in human output:\n%s", humanOut)
	}

	// Verify UTF-8 column alignment: every row's SOURCE column must start at the exact same rune index.
	lines := strings.Split(strings.TrimRight(humanOut, "\n"), "\n")
	if len(lines) < 3 {
		t.Fatalf("expected multi-row table, got %q", humanOut)
	}
	headerRunes := []rune(lines[0])
	sourceColRune := -1
	for i := len(headerRunes) - len("SOURCE"); i >= 0; i-- {
		if string(headerRunes[i:i+len("SOURCE")]) == "SOURCE" {
			sourceColRune = i
			break
		}
	}
	if sourceColRune <= 0 {
		t.Fatalf("could not find SOURCE column in header %q", lines[0])
	}
	for _, line := range lines[1:] {
		if utf8.RuneCountInString(line) <= sourceColRune {
			t.Errorf("table row shorter than SOURCE column offset %d: %q", sourceColRune, line)
			continue
		}
		runes := []rune(line)
		if runes[sourceColRune-1] != ' ' || runes[sourceColRune-2] != ' ' || runes[sourceColRune] == ' ' {
			t.Errorf("misaligned SOURCE column at rune %d in row %q", sourceColRune, line)
		}
	}

	// 2. `config --json` preserves raw structured values and warnings verbatim.
	code, jsonOut, errOut := runCLI(t, nil, "config", repo, "--home", home, "--json")
	if code != 0 {
		t.Fatalf("config --json failed (code=%d): %s", code, errOut)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(jsonOut), &payload); err != nil {
		t.Fatalf("invalid config --json output: %v\n%s", err, jsonOut)
	}
	cfgObj := payload["config"].(map[string]any)
	hygObj := cfgObj["hygiene"].(map[string]any)
	if hygObj["disk_check_path"] != evilDiskPath {
		t.Errorf("JSON hygiene.disk_check_path = %q, want raw %q", hygObj["disk_check_path"], evilDiskPath)
	}
	rawWarnings := payload["warnings"].([]any)
	foundRawWarn := false
	for _, w := range rawWarnings {
		if s, ok := w.(string); ok && strings.Contains(s, evilUnknownKey) {
			foundRawWarn = true
		}
	}
	if !foundRawWarn {
		t.Errorf("expected raw unknown-key warning containing %q in JSON warnings: %v", evilUnknownKey, rawWarnings)
	}

	// 3. `user-config path` sanitizes human output (preserving ordinary spaces) while keeping --json raw.
	// NTFS forbids ASCII control chars 0x00-0x1F (\x1b, \x07, \r) in path names, so use
	// C1 CSI + BiDi override on Windows while testing the full escape set on POSIX.
	evilHomeName := "my dir \x1b[31mred\x1b[0m\x1b]52;c;YWJj\x07\u009b2J\r\u202eend"
	wantRawTokens := []string{"\x1b[31m", "\u202e"}
	if runtime.GOOS == "windows" {
		evilHomeName = "my dir \u009b2J\u202eend"
		wantRawTokens = []string{"\u009b2J", "\u202e"}
	}
	evilHome := filepath.Join(t.TempDir(), evilHomeName)
	code, pathHuman, errOut := runCLI(t, nil, "user-config", "path", "--home", evilHome)
	if code != 0 {
		t.Fatalf("user-config path human failed (code=%d): %s", code, errOut)
	}
	assertNoTerminalControls(t, "user-config path human", pathHuman)
	if !strings.Contains(pathHuman, "my dir ") {
		t.Errorf("user-config path human did not preserve ordinary space in path: %q", pathHuman)
	}

	code, pathJSON, errOut := runCLI(t, nil, "user-config", "path", "--home", evilHome, "--json")
	if code != 0 {
		t.Fatalf("user-config path --json failed (code=%d): %s", code, errOut)
	}
	var pathPayload map[string]any
	if err := json.Unmarshal([]byte(pathJSON), &pathPayload); err != nil {
		t.Fatalf("invalid user-config path --json: %v\n%s", err, pathJSON)
	}
	gotRawPath, _ := pathPayload["path"].(string)
	for _, tok := range wantRawTokens {
		if !strings.Contains(gotRawPath, tok) {
			t.Errorf("user-config path --json did not preserve raw token %q in path: %q", tok, gotRawPath)
		}
	}

	// Verify --no-prescreens help lists all 4 pre-screens on check-bar and sweep-prep.
	t.Run("no_prescreens_help_lists_all_four_prescreens", func(t *testing.T) {
		t.Parallel()
		wantHelp := "(secret_scan, python_compat, perf_prescreen, dedup_prescreen)"
		for _, sub := range []string{"check-bar", "sweep-prep"} {
			code, out, errOut := runCLI(t, nil, sub, "--help")
			if code != 0 {
				t.Fatalf("%s --help failed (code=%d): %s", sub, code, errOut)
			}
			if !strings.Contains(out, wantHelp) {
				t.Errorf("%s --help missing %q:\n%s", sub, wantHelp, out)
			}
		}
	})

	// Verify check-bar and check-delivery CLI JSON and table outputs redact secrets embedded in filenames.
	t.Run("secret_filename_cli_redaction", func(t *testing.T) {
		t.Parallel()
		tmp := t.TempDir()
		homeDir := filepath.Join(tmp, "home")
		repoDir := filepath.Join(tmp, "repo")
		if err := os.MkdirAll(homeDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(repoDir, 0o755); err != nil {
			t.Fatal(err)
		}
		initGitFixture(t, repoDir, "main")

		tok := "ghp_" + strings.Repeat("C1iS3cR", 5) + "XYZ9"
		helperSrc := `package calc

func ComputeInvoiceTotal(prices []int, discountPct int, taxRate int) int {
	subtotal := 0
	for _, price := range prices {
		if price > 0 {
			subtotal += price
		}
	}
	if discountPct > 0 && discountPct < 100 {
		subtotal = subtotal - (subtotal*discountPct)/100
	}
	tax := (subtotal * taxRate) / 100
	return subtotal + tax
}
`
		peerFile := filepath.Join(repoDir, "pkg", "peer_"+tok+".go")
		if err := os.MkdirAll(filepath.Dir(peerFile), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(peerFile, []byte(helperSrc), 0o644); err != nil {
			t.Fatal(err)
		}
		runGitFixture(t, repoDir, "add", "-A")
		runGitFixture(t, repoDir, "commit", "-m", "add peer")

		testutil.SetBranchPureFS(t, repoDir, "feat/sec-file")
		addedFile := filepath.Join(repoDir, "pkg", "added_"+tok+".go")
		if err := os.WriteFile(addedFile, []byte(helperSrc), 0o644); err != nil {
			t.Fatal(err)
		}
		runGitFixture(t, repoDir, "add", "-A")
		runGitFixture(t, repoDir, "commit", "-m", "add clone")

		// 1. check-bar table output must redact secret from check detail, location, and summary.
		t.Run("check_bar_table", func(t *testing.T) {
			t.Parallel()
			code, cbTable, errOut := runCLI(t, nil, "check-bar", repoDir, "--home", homeDir)
			if code != 0 {
				t.Fatalf("check-bar table failed (code=%d): %s\n%s", code, errOut, cbTable)
			}
			if strings.Contains(cbTable, tok) {
				t.Fatalf("check-bar table leaked secret-in-filename:\n%s", cbTable)
			}
			if !strings.Contains(cbTable, "dedup_prescreen") {
				t.Fatalf("expected dedup_prescreen row in check-bar table:\n%s", cbTable)
			}
		})

		// 2. check-bar --json must redact secret from checks[].detail and prescreen_findings[].summary.
		t.Run("check_bar_json", func(t *testing.T) {
			t.Parallel()
			code, cbJSON, errOut := runCLI(t, nil, "check-bar", repoDir, "--home", homeDir, "--json")
			if code != 0 {
				t.Fatalf("check-bar --json failed (code=%d): %s\n%s", code, errOut, cbJSON)
			}
			var cbPayload struct {
				Checks []struct {
					Name   string `json:"name"`
					Detail string `json:"detail"`
				} `json:"checks"`
				PrescreenFindings []struct {
					Category string `json:"category"`
					Summary  string `json:"summary"`
					Snippet  string `json:"snippet"`
				} `json:"prescreen_findings"`
			}
			if err := json.Unmarshal([]byte(cbJSON), &cbPayload); err != nil {
				t.Fatalf("unmarshal check-bar --json: %v\n%s", err, cbJSON)
			}
			for _, c := range cbPayload.Checks {
				if strings.Contains(c.Detail, tok) {
					t.Fatalf("check-bar --json leaked secret in check %q detail: %q", c.Name, c.Detail)
				}
			}
			for _, pf := range cbPayload.PrescreenFindings {
				if strings.Contains(pf.Summary, tok) || strings.Contains(pf.Snippet, tok) {
					t.Fatalf("check-bar --json leaked secret in finding summary/snippet: %+v", pf)
				}
			}
		})
	})
}

func findRepoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	cur := wd
	for {
		if _, err := os.Stat(filepath.Join(cur, "go.mod")); err == nil {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			t.Fatal("unable to locate go.mod repo root")
		}
		cur = parent
	}
}

func TestDogfoodRepoConfigJSON(t *testing.T) {
	t.Parallel()
	repoRoot := findRepoRoot(t)
	cleanHome := t.TempDir()

	code, out, errOut := runCLI(t, nil, "config", repoRoot, "--home", cleanHome, "--json")
	if code != 0 {
		t.Fatalf("dogfood repo config --json failed (code=%d): stdout=%s stderr=%s", code, out, errOut)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		t.Fatalf("invalid dogfood config JSON: %v\n%s", err, out)
	}
	if payload["mode"] != "project" {
		t.Errorf("dogfood mode = %v, want project", payload["mode"])
	}
	cfgObj, ok := payload["config"].(map[string]any)
	if !ok || cfgObj["profile"] != "strict" {
		t.Errorf("unexpected dogfood config profile: %v", payload["config"])
	}
}

func TestSyncBackfillConfigAndUserConfigBackfillCLI(t *testing.T) {
	t.Parallel()

	// 1. Missing subcommand on user-config mentions backfill.
	code, _, errOut := runCLI(t, nil, "user-config")
	if code == 0 || !strings.Contains(errOut, "backfill") {
		t.Errorf("user-config missing subcommand: code=%d stderr=%q, want backfill listed", code, errOut)
	}

	// 2. user-config backfill fails cleanly when no user config exists.
	home := t.TempDir()
	code, out, _ := runCLI(t, nil, "user-config", "backfill", "--home", home, "--json")
	if code != 1 || !strings.Contains(out, "user-config init") {
		t.Errorf("user-config backfill (absent): code=%d out=%q", code, out)
	}

	// 3. user-config init emits [maldrek.specialists] and honors --tailor-missing.
	initHome := t.TempDir()
	code, out, errOut = runCLI(t, nil, "user-config", "init", "--home", initHome, "--tailor-missing", "prompt", "--json")
	if code != 0 {
		t.Fatalf("user-config init --tailor-missing prompt failed (%d): %s %s", code, out, errOut)
	}
	code, showOut, errOut := runCLI(t, nil, "user-config", "show", "--home", initHome, "--json")
	if code != 0 {
		t.Fatalf("user-config show failed (%d): %s %s", code, showOut, errOut)
	}
	var showPayload map[string]any
	if err := json.Unmarshal([]byte(showOut), &showPayload); err != nil {
		t.Fatal(err)
	}
	ucMap := showPayload["config"].(map[string]any)
	gitMap, hasGit := ucMap["git"].(map[string]any)
	if !hasGit || gitMap["push_policy"] != config.DefaultGitPushPolicy {
		t.Errorf("unexpected user-config show git (fresh init must emit default push_policy): %+v", ucMap["git"])
	}
	specMap := ucMap["specialists"].(map[string]any)
	if specMap["tailor_missing"] != "prompt" || specMap["min_match_score"] != 5.0 || specMap["ttl_days"] != 30.0 || specMap["installed_stale_days"] != 90.0 {
		t.Errorf("unexpected user-config show specialists: %+v", specMap)
	}
	if _, hasStorage := specMap["storage"]; hasStorage {
		t.Errorf("user-config must never contain storage: %+v", specMap)
	}
	simpMap, hasSimp := ucMap["simplify"].(map[string]any)
	_, hasAutoSweep := simpMap["auto_sweep"]
	_, hasDedup := simpMap["dedup_prescreen"]
	if !hasSimp || hasAutoSweep || hasDedup || simpMap["min_lines"] != 8.0 || simpMap["test_min_lines"] != 15.0 || simpMap["min_tokens"] != 50.0 {
		t.Errorf("unexpected user-config show simplify: %+v", ucMap["simplify"])
	}
	// Fresh user-config init immediately passes user-config backfill as unchanged.
	code, freshBFOut, errOut := runCLI(t, nil, "user-config", "backfill", "--home", initHome, "--json")
	if code != 0 {
		t.Fatalf("user-config backfill on fresh init failed (%d): %s %s", code, freshBFOut, errOut)
	}
	var freshBFResp map[string]any
	if err := json.Unmarshal([]byte(freshBFOut), &freshBFResp); err != nil {
		t.Fatal(err)
	}
	if freshBFResp["ok"] != true || freshBFResp["action"] != "unchanged" {
		t.Errorf("fresh user-config init expected backfill action=unchanged, got %+v", freshBFResp)
	}

	// 4. user-config backfill --dry-run, real run, idempotent run, and human output.
	ucPath, err := config.UserConfigPath(config.ResolveOptions{HomeDir: home})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(ucPath), 0o755); err != nil {
		t.Fatal(err)
	}
	legacyUserTOML := "# user comment\n[maldrek]\nprofile = \"standard\"\nrecommended_specialist_catalog = \"https://github.com/msitarzewski/agency-agents\"\n"
	if err := os.WriteFile(ucPath, []byte(legacyUserTOML), 0o644); err != nil {
		t.Fatal(err)
	}

	code, dryOut, errOut := runCLI(t, nil, "user-config", "backfill", "--home", home, "--dry-run", "--json")
	if code != 0 {
		t.Fatalf("user-config backfill --dry-run failed (%d): %s %s", code, dryOut, errOut)
	}
	var bfResp map[string]any
	if err := json.Unmarshal([]byte(dryOut), &bfResp); err != nil {
		t.Fatal(err)
	}
	if bfResp["ok"] != true || bfResp["action"] != "would-update" || bfResp["dry_run"] != true {
		t.Errorf("unexpected dry-run JSON: %+v", bfResp)
	}
	if changes, ok := bfResp["changes"].([]any); !ok || len(changes) != 7 {
		t.Errorf("unexpected dry-run changes (want 7: retired catalog, schema, git, hygiene, bar, specialists, simplify): %+v", bfResp["changes"])
	}

	code, realOut, errOut := runCLI(t, nil, "user-config", "backfill", "--home", home, "--json")
	if code != 0 {
		t.Fatalf("user-config backfill failed (%d): %s %s", code, realOut, errOut)
	}
	if err := json.Unmarshal([]byte(realOut), &bfResp); err != nil {
		t.Fatal(err)
	}
	if bfResp["ok"] != true || bfResp["action"] != "updated" || bfResp["dry_run"] != false {
		t.Errorf("unexpected real backfill JSON: %+v", bfResp)
	}

	code, idemOut, errOut := runCLI(t, nil, "user-config", "backfill", "--home", home, "--json")
	if code != 0 {
		t.Fatalf("user-config backfill (second) failed (%d): %s %s", code, idemOut, errOut)
	}
	if err := json.Unmarshal([]byte(idemOut), &bfResp); err != nil {
		t.Fatal(err)
	}
	if bfResp["action"] != "unchanged" {
		t.Errorf("second user-config backfill action = %v, want unchanged", bfResp["action"])
	}

	code, humanOut, errOut := runCLI(t, nil, "user-config", "backfill", "--home", home)
	if code != 0 || !strings.Contains(humanOut, "PASS") || !strings.Contains(humanOut, "unchanged") {
		t.Errorf("user-config backfill human output unexpected: code=%d out=%q err=%q", code, humanOut, errOut)
	}

	// 5. sync --backfill-config + --backfill-harnesses CLI + --check rejection + config --json provenance.
	repo := t.TempDir()
	legacyRepoTOML := "[maldrek]\nprofile = \"standard\"\nharnesses = [\"antigravity\", \"claude\", \"codex\", \"copilot\", \"junie\"]\nrecommended_specialist_catalog = \"https://github.com/msitarzewski/agency-agents\"\n"
	if err := os.WriteFile(filepath.Join(repo, config.ConfigFilename), []byte(legacyRepoTOML), 0o644); err != nil {
		t.Fatal(err)
	}

	code, _, _ = runCLI(t, nil, "sync", repo, "--check", "--backfill-config", "--json")
	if code != 1 {
		t.Errorf("sync --check --backfill-config: exit code = %d, want 1", code)
	}

	code, syncOut, errOut := runCLI(t, nil, "sync", repo, "--backfill-config", "--backfill-harnesses", "--json")
	if code != 0 {
		t.Fatalf("sync --backfill-config --backfill-harnesses failed (%d): %s %s", code, syncOut, errOut)
	}
	var syncResp map[string]any
	if err := json.Unmarshal([]byte(syncOut), &syncResp); err != nil {
		t.Fatal(err)
	}
	if syncResp["ok"] != true || syncResp["harnesses_backfill"] != "updated" || syncResp["config_backfill"] != "updated" {
		t.Errorf("unexpected sync backfill JSON: %+v", syncResp)
	}

	t.Run("CODE-1 config_backfill_changes JSON presence contract", func(t *testing.T) {
		// Second run with --backfill-config ("unchanged") MUST include "config_backfill_changes": [].
		code, unchangedOut, errOut := runCLI(t, nil, "sync", repo, "--backfill-config", "--json")
		if code != 0 {
			t.Fatalf("sync --backfill-config (unchanged) failed (%d): %s %s", code, unchangedOut, errOut)
		}
		var unchangedResp map[string]any
		if err := json.Unmarshal([]byte(unchangedOut), &unchangedResp); err != nil {
			t.Fatal(err)
		}
		if unchangedResp["config_backfill"] != "unchanged" {
			t.Errorf("config_backfill = %v, want unchanged", unchangedResp["config_backfill"])
		}
		rawChanges, hasChanges := unchangedResp["config_backfill_changes"]
		if !hasChanges {
			t.Fatalf("expected config_backfill_changes key present when config_backfill is unchanged: %s", unchangedOut)
		}
		changesSlice, isSlice := rawChanges.([]any)
		if !isSlice || len(changesSlice) != 0 {
			t.Errorf("config_backfill_changes = %#v, want empty JSON array []", rawChanges)
		}

		// Normal sync --json without --backfill-config MUST omit config_backfill_changes.
		code, plainOut, errOut := runCLI(t, nil, "sync", repo, "--json")
		if code != 0 {
			t.Fatalf("sync --json (no backfill) failed (%d): %s %s", code, plainOut, errOut)
		}
		var plainResp map[string]any
		if err := json.Unmarshal([]byte(plainOut), &plainResp); err != nil {
			t.Fatal(err)
		}
		if _, exists := plainResp["config_backfill_changes"]; exists {
			t.Errorf("normal sync --json must omit config_backfill_changes, got: %s", plainOut)
		}
		if _, exists := plainResp["config_backfill"]; exists {
			t.Errorf("normal sync --json must omit config_backfill, got: %s", plainOut)
		}
	})

	code, cfgOut, errOut := runCLI(t, nil, "config", repo, "--home", home, "--json")
	if code != 0 {
		t.Fatalf("config --json failed (%d): %s %s", code, cfgOut, errOut)
	}
	var cfgResp struct {
		Config  config.ConfigDict `json:"config"`
		Sources map[string]string `json:"sources"`
	}
	if err := json.Unmarshal([]byte(cfgOut), &cfgResp); err != nil {
		t.Fatal(err)
	}
	if !cfgResp.Config.Specialists.Equal(config.DefaultSpecialistsConfig()) {
		t.Errorf("config --json Specialists = %+v, want defaults", cfgResp.Config.Specialists)
	}
	if cfgResp.Config.Git.PushPolicy != config.DefaultGitPushPolicy || cfgResp.Sources["git.push_policy"] != "user" {
		t.Errorf("sync --backfill-config must not shadow user git.push_policy: got %q (%q), want %q (user)",
			cfgResp.Config.Git.PushPolicy, cfgResp.Sources["git.push_policy"], config.DefaultGitPushPolicy)
	}
	for _, key := range []string{
		"specialists.tailor_missing",
		"specialists.storage",
		"specialists.repo_dir",
		"specialists.min_match_score",
		"specialists.ttl_days",
		"specialists.installed_stale_days",
	} {
		if cfgResp.Sources[key] != "shared" {
			t.Errorf("config --json Sources[%q] = %q, want shared", key, cfgResp.Sources[key])
		}
	}

	// 6. Dangling --home fails closed on user-config backfill.
	if runtime.GOOS != "windows" {
		tmp := t.TempDir()
		dangling := filepath.Join(tmp, "dangling")
		if err := os.Symlink(filepath.Join(tmp, "missing"), dangling); err != nil {
			t.Fatal(err)
		}
		badHome := dangling + string(os.PathSeparator) + ".."
		code, badOut, _ := runCLI(t, nil, "user-config", "backfill", "--home", badHome, "--json")
		if code != 1 || !strings.Contains(badOut, `"ok": false`) {
			t.Errorf("user-config backfill --home dangling/..: code=%d out=%q", code, badOut)
		}
	}

	t.Run("wave4b_sync_strict_canonical", func(t *testing.T) {
		canonRepo := t.TempDir()
		writeFixtureFile(t, canonRepo, config.ConfigFilename, "[maldrek]\nprofile = \"standard\"\nharnesses = [\"claude\", \"codex\"]\n")
		writeFixtureFile(t, canonRepo, "AGENTS.md", "# Repo Rules\n\n## Architecture Contract\n\nCanonical rules live here.\n")
		writeFixtureFile(t, canonRepo, "CLAUDE.md", "# Secondary Rules\n\n## Architecture Contract\n\nDuplicated canonical section.\n")

		// First sync writes managed blocks into both AGENTS.md and CLAUDE.md.
		code, initSyncOut, errOut := runCLI(t, nil, "sync", canonRepo, "--json")
		if code != 0 {
			t.Fatalf("initial sync failed (%d): %s %s", code, initSyncOut, errOut)
		}

		// Default sync --check surfaces canonical_rules WARN but exits 0.
		code, warnJSON, errOut := runCLI(t, nil, "sync", canonRepo, "--check", "--json")
		if code != 0 {
			t.Fatalf("sync --check default should exit 0 on canonical_rules WARN: code=%d out=%s err=%s", code, warnJSON, errOut)
		}
		var warnResp map[string]any
		if err := json.Unmarshal([]byte(warnJSON), &warnResp); err != nil {
			t.Fatal(err)
		}
		crWarn, ok := warnResp["canonical_rules"].(map[string]any)
		if !ok || crWarn["status"] != "WARN" || crWarn["ok"] != true {
			t.Errorf("sync --check canonical_rules = %+v, want status=WARN ok=true", warnResp["canonical_rules"])
		}

		// sync --check --strict-canonical fails closed with exit 1 and canonical_rules FAIL in JSON and text.
		code, failJSON, _ := runCLI(t, nil, "sync", canonRepo, "--check", "--strict-canonical", "--json")
		if code != 1 {
			t.Fatalf("sync --check --strict-canonical expected exit 1, got %d (%s)", code, failJSON)
		}
		var failResp map[string]any
		if err := json.Unmarshal([]byte(failJSON), &failResp); err != nil {
			t.Fatal(err)
		}
		crFail, ok := failResp["canonical_rules"].(map[string]any)
		if failResp["ok"] != false || !ok || crFail["status"] != "FAIL" || crFail["ok"] != false {
			t.Errorf("sync --check --strict-canonical JSON = %+v, want ok=false canonical_rules FAIL", failResp)
		}

		code, failHuman, _ := runCLI(t, nil, "sync", canonRepo, "--check", "--strict-canonical")
		if code != 1 || !strings.Contains(failHuman, "FAIL") || !strings.Contains(failHuman, "canonical_rules") || !strings.Contains(failHuman, "CLAUDE.md") {
			t.Errorf("sync --check --strict-canonical human output unexpected: code=%d out=%q", code, failHuman)
		}
	})
}

func TestCLISweepPrepSimplifyFlagsAndValidation(t *testing.T) {
	t.Parallel()
	tmp := makeTempDirResolved(t)
	home := filepath.Join(tmp, "home")
	repo := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFixtureFile(t, repo, "src/app.go", `package app

func orphanFunc(x int) int { return x + 1 }

func isEven(n int) bool {
	if n%2 == 0 {
		return true
	}
	return false
}
`)
	initGitFixture(t, repo, "main")
	runGitFixture(t, repo, "add", "-A")
	runGitFixture(t, repo, "commit", "-m", "initial")
	testutil.SetBranchPureFS(t, repo, "feat/simplify-cli")
	writeFixtureFile(t, repo, "src/extra.go", `package app

func redundantCheck(x int) bool {
	if x > 10 {
		return true
	} else {
		return false
	}
}
`)
	runGitFixture(t, repo, "add", "-A")
	runGitFixture(t, repo, "commit", "-m", "add extra")

	// 1. Fail-closed flag combinations (read-only on shared repo; --no-skills avoids unnecessary routing work).
	for _, tc := range []struct {
		name    string
		args    []string
		wantErr string
	}{
		{"scope_without_simplify", []string{"sweep-prep", repo, "--scope", "src", "--no-skills", "--home", home, "--json"}, "--scope requires --simplify"},
		{"simplify_with_pre_commit", []string{"sweep-prep", repo, "--simplify", "--pre-commit", "--no-skills", "--home", home, "--json"}, "cannot combine --simplify with --pre-commit"},
		{"simplify_baseline_and_scope", []string{"sweep-prep", repo, "--simplify", "--baseline", "--scope", "src", "--no-skills", "--home", home, "--json"}, "cannot combine --baseline with --scope"},
		{"scope_with_prev_sha", []string{"sweep-prep", repo, "--simplify", "--scope", "src", "--prev-sha", "HEAD", "--no-skills", "--home", home, "--json"}, "cannot combine --scope with --prev-sha"},
		{"freeze_with_scope", []string{"sweep-prep", "--freeze", "--scope", "internal/cli", "--json"}, "cannot combine --freeze with --scope"},
		{"freeze_with_simplify_and_scope", []string{"sweep-prep", repo, "--freeze", "--simplify", "--scope", "src", "--no-skills", "--home", home, "--json"}, "cannot combine --freeze with --scope"},
		{"scope_traversal", []string{"sweep-prep", repo, "--simplify", "--scope", "../escape", "--skip-checks", "--no-skills", "--home", home, "--json"}, "parent traversal"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			code, out, _ := runCLI(t, nil, tc.args...)
			if code != 1 || !strings.Contains(strings.ToLower(out), strings.ToLower(tc.wantErr)) {
				t.Errorf("%s: code=%d out=%q, want code=1 containing %q", tc.name, code, out, tc.wantErr)
			}
		})
	}

	// 2. All 3 valid --simplify modes succeed with --json and expected simplify_* keys (read-only parallel subtests).
	for _, tc := range []struct {
		name        string
		args        []string
		wantScope   string
		wantCheckin bool
	}{
		{"diff", []string{"sweep-prep", repo, "--simplify", "--skip-checks", "--no-skills", "--home", home, "--json"}, "diff", false},
		{"scope", []string{"sweep-prep", repo, "--simplify", "--scope", "src", "--skip-checks", "--no-skills", "--home", home, "--json"}, "paths", true},
		{"baseline", []string{"sweep-prep", repo, "--simplify", "--baseline", "--skip-checks", "--no-skills", "--home", home, "--json"}, "baseline", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			code, out, errOut := runCLI(t, nil, tc.args...)
			if code != 0 {
				t.Fatalf("%s failed (%d): out=%s err=%s", tc.name, code, out, errOut)
			}
			var payload map[string]any
			if err := json.Unmarshal([]byte(out), &payload); err != nil {
				t.Fatalf("%s invalid JSON: %v\n%s", tc.name, err, out)
			}
			if payload["simplify_mode"] != true || payload["simplify_scope"] != tc.wantScope || payload["owner_checkin_required"] != tc.wantCheckin {
				t.Errorf("%s simplify metadata mismatch: mode=%v scope=%v checkin=%v", tc.name, payload["simplify_mode"], payload["simplify_scope"], payload["owner_checkin_required"])
			}
			if _, ok := payload["simplify_report"].(map[string]any); !ok {
				t.Errorf("%s missing simplify_report object: %s", tc.name, out)
			}
		})
	}

	// 3. Round 2 S3-R1-7: Rejected --scope containing secrets or URL userinfo never leaks raw credentials in JSON or text CLI errors.
	t.Run("rejected_scope_error_redacts_secrets_json_and_text", func(t *testing.T) {
		t.Parallel()
		secret := "ghp_" + strings.Repeat("Q1w2E3r4T5", 4)
		secretURL := "https://" + "alice:" + "mysecretpass" + "@db.internal/x"
		for _, tc := range []struct {
			name string
			args []string
		}{
			{"json_token", []string{"sweep-prep", repo, "--simplify", "--scope", "missing_" + secret, "--skip-checks", "--no-skills", "--home", home, "--json"}},
			{"text_token", []string{"sweep-prep", repo, "--simplify", "--scope", "missing_" + secret, "--skip-checks", "--no-skills", "--home", home}},
			{"json_url_creds", []string{"sweep-prep", repo, "--simplify", "--scope", secretURL, "--skip-checks", "--no-skills", "--home", home, "--json"}},
			{"text_url_creds", []string{"sweep-prep", repo, "--simplify", "--scope", secretURL, "--skip-checks", "--no-skills", "--home", home}},
		} {
			code, out, errOut := runCLI(t, nil, tc.args...)
			if code == 0 {
				t.Fatalf("%s unexpectedly succeeded", tc.name)
			}
			combined := out + "\n" + errOut
			if strings.Contains(combined, secret) || strings.Contains(combined, "Q1w2E3r4T5") || strings.Contains(combined, "mysecretpass") {
				t.Errorf("%s leaked raw secret/credential in CLI error output: %q", tc.name, combined)
			}
		}
	})

	// 4. Wave 4B: --force-security-audit and --force-performance-audit work in both diff and baseline modes even when configured "off".
	t.Run("wave4b_force_security_and_performance_audit", func(t *testing.T) {
		t.Parallel()
		fTmp := makeTempDirResolved(t)
		fHome := filepath.Join(fTmp, "home")
		fRepo := filepath.Join(fTmp, "repo")
		if err := os.MkdirAll(fHome, 0o755); err != nil {
			t.Fatal(err)
		}
		writeFixtureFile(t, fRepo, config.ConfigFilename, `[maldrek]
profile = "light"

[maldrek.bar]
security_audit_mode = "off"
performance_audit_mode = "off"
`)
		writeFixtureFile(t, fRepo, "notes.txt", "hello world\n")
		initGitFixture(t, fRepo, "main")
		runGitFixture(t, fRepo, "add", "-A")
		runGitFixture(t, fRepo, "commit", "-m", "initial")
		testutil.SetBranchPureFS(t, fRepo, "feat/force-audit-cli")
		writeFixtureFile(t, fRepo, "notes.txt", "hello world updated\n")
		runGitFixture(t, fRepo, "add", "-A")
		runGitFixture(t, fRepo, "commit", "-m", "update notes")

		// Without force flags, both audits stay disabled and not required.
		code, offOut, errOut := runCLI(t, nil, "sweep-prep", fRepo, "--skip-checks", "--no-skills", "--home", fHome, "--json")
		if code != 0 {
			t.Fatalf("sweep-prep off failed (%d): %s %s", code, offOut, errOut)
		}
		var offPayload map[string]any
		if err := json.Unmarshal([]byte(offOut), &offPayload); err != nil {
			t.Fatal(err)
		}
		if offPayload["security_audit_required"] != false || offPayload["performance_audit_required"] != false {
			t.Errorf("without force flags expected both audits not required, got sec=%v perf=%v",
				offPayload["security_audit_required"], offPayload["performance_audit_required"])
		}

		// With --force-security-audit and --force-performance-audit in diff mode, both become required.
		code, forceDiffOut, errOut := runCLI(t, nil,
			"sweep-prep", fRepo,
			"--skip-checks", "--no-skills",
			"--force-security-audit", "--force-performance-audit",
			"--home", fHome, "--json",
		)
		if code != 0 {
			t.Fatalf("sweep-prep force diff failed (%d): %s %s", code, forceDiffOut, errOut)
		}
		var forceDiff map[string]any
		if err := json.Unmarshal([]byte(forceDiffOut), &forceDiff); err != nil {
			t.Fatal(err)
		}
		if forceDiff["security_audit_required"] != true || forceDiff["performance_audit_required"] != true {
			t.Errorf("diff sweep-prep with force flags expected both required=true, got sec=%v perf=%v",
				forceDiff["security_audit_required"], forceDiff["performance_audit_required"])
		}

		// With --baseline + force flags, both baseline report and chunks require both audits.
		code, forceBaseOut, errOut := runCLI(t, nil,
			"sweep-prep", fRepo,
			"--baseline", "--skip-checks", "--no-skills",
			"--force-security-audit", "--force-performance-audit",
			"--home", fHome, "--json",
		)
		if code != 0 {
			t.Fatalf("sweep-prep force baseline failed (%d): %s %s", code, forceBaseOut, errOut)
		}
		var forceBase map[string]any
		if err := json.Unmarshal([]byte(forceBaseOut), &forceBase); err != nil {
			t.Fatal(err)
		}
		if forceBase["security_audit_required"] != true || forceBase["performance_audit_required"] != true {
			t.Errorf("baseline sweep-prep with force flags expected both required=true, got sec=%v perf=%v",
				forceBase["security_audit_required"], forceBase["performance_audit_required"])
		}
	})
}

func TestCLITwoPassANSIBiDiErrorRedaction(t *testing.T) {
	t.Parallel()
	splitSecret := "ghp_\x1b[31m1234567890\u202e12345678901234567890123456\x1b[0m"
	rawSecret := "ghp_" + "1234567890" + "12345678901234567890123456"

	// 1. Operational error (emitError) human & JSON
	badRepo := filepath.Join(t.TempDir(), "missing-"+splitSecret)
	var out, errBuf bytes.Buffer
	app := cli.NewApp(&out, &errBuf)
	if code := app.Execute([]string{"config", badRepo}); code != 1 {
		t.Errorf("config missing(human) exit code = %d, want 1", code)
	}
	if strings.Contains(errBuf.String(), rawSecret) || strings.Contains(errBuf.String(), "1234567890123456") {
		t.Errorf("emitError(human) leaked split secret: %q", errBuf.String())
	}
	out.Reset()
	errBuf.Reset()
	if code := app.Execute([]string{"config", badRepo, "--json"}); code != 1 {
		t.Errorf("config missing(json) exit code = %d, want 1", code)
	}
	if strings.Contains(out.String(), rawSecret) || strings.Contains(out.String(), "1234567890123456") {
		t.Errorf("emitError(json) leaked split secret: %q", out.String())
	}

	// 2. Usage error (emitUsageError) human & JSON
	out.Reset()
	errBuf.Reset()
	if code := app.Execute([]string{"sweep-prep", "--max-bytes", "0", "--repo", badRepo}); code != 2 {
		t.Errorf("sweep-prep usage(human) exit code = %d, want 2", code)
	}
	if strings.Contains(errBuf.String(), rawSecret) || strings.Contains(errBuf.String(), "1234567890123456") {
		t.Errorf("emitUsageError(human) leaked split secret: %q", errBuf.String())
	}
	out.Reset()
	errBuf.Reset()
	if code := app.Execute([]string{"sweep-prep", "--max-bytes", "0", "--repo", badRepo, "--json"}); code != 2 {
		t.Errorf("sweep-prep usage(json) exit code = %d, want 2", code)
	}
	if strings.Contains(out.String(), rawSecret) || strings.Contains(out.String(), "1234567890123456") {
		t.Errorf("emitUsageError(json) leaked split secret: %q", out.String())
	}

	// 3. Execute unknown flag containing ANSI/BiDi-split secret
	out.Reset()
	errBuf.Reset()
	code := app.Execute([]string{"--bad-" + splitSecret})
	if code != 2 {
		t.Errorf("Execute unknown flag exit code = %d, want 2", code)
	}
	if strings.Contains(errBuf.String(), rawSecret) || strings.Contains(errBuf.String(), "1234567890123456") {
		t.Errorf("Execute leaked split secret: %q", errBuf.String())
	}
}

func TestLegacyInvocationAutoHealAndInstallGlobalAndSyncCLI(t *testing.T) {
	t.Parallel()

	t.Run("RunWithProgram_stewardkit_heals_silently_and_preserves_json_stdout", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		env := isolatedCLIEnv(t, home)

		legacyCfg, err := config.LegacyUserConfigPath(config.ResolveOptions{HomeDir: home, Env: env})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(legacyCfg), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(legacyCfg, []byte("[stewardkit.hygiene]\nmin_free_disk_gb = 3.0\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		// Help / version / dry-run must skip auto-heal.
		code, out, errStr := runCLIWithProgramEnv(t, "stewardkit", env, "--version")
		if code != 0 {
			t.Fatalf("--version exit = %d, err = %s", code, errStr)
		}
		if !strings.HasPrefix(out, "maldrek ") {
			t.Fatalf("--version stdout = %q, want prefix 'maldrek '", out)
		}
		targetCfg, err := config.UserConfigPath(config.ResolveOptions{HomeDir: home, Env: env})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(targetCfg); err == nil {
			t.Fatalf("expected --version to skip legacy auto-heal, but %s was created", targetCfg)
		}

		// Also verify legacy .git/hooks/pre-commit in positional repo heals automatically.
		repo := t.TempDir()
		initGitFixture(t, repo, "main")
		preCommitPath := filepath.Join(repo, ".git", "hooks", "pre-commit")
		if err := os.MkdirAll(filepath.Dir(preCommitPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(preCommitPath, []byte("#!/bin/sh\n# stewardkit-managed-hook: pre-commit\nexec stewardkit hooks run pre-commit \"$@\"\n"), 0o755); err != nil {
			t.Fatal(err)
		}

		// Normal --json invocation via legacy binary name silently heals and emits clean JSON.
		code, out, errStr = runCLIWithProgramEnv(t, "stewardkit", env, "config", repo, "--home", home, "--json")
		if code != 0 {
			t.Fatalf("config via legacy argv0 exit = %d, out=%s, err=%s", code, out, errStr)
		}
		var payload map[string]any
		if err := json.Unmarshal([]byte(out), &payload); err != nil {
			t.Fatalf("stdout was not clean JSON: %v\nstdout=%s", err, out)
		}
		if _, err := os.Stat(targetCfg); err != nil {
			t.Fatalf("expected legacy auto-heal to create %s: %v", targetCfg, err)
		}
		hookBytes, err := os.ReadFile(preCommitPath)
		if err != nil {
			t.Fatalf("read healed pre-commit hook: %v", err)
		}
		if !strings.Contains(string(hookBytes), "# maldrek-managed-hook:") {
			t.Fatalf("expected legacy pre-commit hook to be rewritten with '# maldrek-managed-hook:', got:\n%s", string(hookBytes))
		}
	})

	t.Run("install_global_heals_legacy_before_installing", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		env := isolatedCLIEnv(t, home)

		legacyCfg, err := config.LegacyUserConfigPath(config.ResolveOptions{HomeDir: home, Env: env})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(legacyCfg), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(legacyCfg, []byte("[stewardkit.hygiene]\nmin_free_disk_gb = 4.0\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		code, out, errOut := runCLIWithEnv(t, nil, env, "install-global", "--home", home, "--harnesses", "claude", "--json")
		if code != 0 {
			t.Fatalf("install-global exit = %d, out=%s, err=%s", code, out, errOut)
		}
		var payload struct {
			OK      bool `json:"ok"`
			Actions []struct {
				Harness string `json:"harness"`
				Action  string `json:"action"`
			} `json:"actions"`
		}
		if err := json.Unmarshal([]byte(out), &payload); err != nil {
			t.Fatalf("invalid install-global JSON: %v\n%s", err, out)
		}
		foundHeal := false
		for _, a := range payload.Actions {
			if strings.HasPrefix(a.Action, "legacy_heal:") {
				foundHeal = true
			}
			if a.Harness == "legacy" && a.Action == "hooks:skip" {
				t.Fatalf("install-global must not emit hooks:skip for synthetic 'legacy' harness: %+v", payload.Actions)
			}
		}
		if !foundHeal {
			t.Fatalf("expected install-global actions to include legacy_heal entry, got %+v", payload.Actions)
		}
	})

	t.Run("sync_migrates_legacy_repo_config_and_reports_legacy_migrations", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		env := isolatedCLIEnv(t, home)
		repo := t.TempDir()
		legacyRepoCfg := filepath.Join(repo, ".stewardkit.toml")
		content := "[stewardkit]\nprofile = \"light\"\n\n[stewardkit.docs]\nintent = \"docs/intent.md\"\n"
		if err := os.WriteFile(legacyRepoCfg, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}

		code, out, errOut := runCLIWithEnv(t, nil, env, "sync", repo, "--json")
		if code != 0 {
			t.Fatalf("sync exit = %d, out=%s, err=%s", code, out, errOut)
		}
		var payload struct {
			OK               bool `json:"ok"`
			LegacyMigrations []struct {
				Source string `json:"source"`
				Target string `json:"target"`
				Action string `json:"action"`
			} `json:"legacy_migrations"`
		}
		if err := json.Unmarshal([]byte(out), &payload); err != nil {
			t.Fatalf("invalid sync JSON: %v\n%s", err, out)
		}
		if len(payload.LegacyMigrations) == 0 {
			t.Fatalf("expected legacy_migrations to be populated in sync JSON: %s", out)
		}
		if _, err := os.Stat(filepath.Join(repo, ".maldrek.toml")); err != nil {
			t.Fatalf("expected .maldrek.toml to exist after sync migration: %v", err)
		}
		if _, err := os.Stat(legacyRepoCfg); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected legacy .stewardkit.toml to be removed after sync migration, err=%v", err)
		}
	})

	t.Run("legacy_invocation_skips_heal_for_uninstall_and_dry_run_flags", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		env := isolatedCLIEnv(t, home)

		legacyCfg, err := config.LegacyUserConfigPath(config.ResolveOptions{HomeDir: home, Env: env})
		if err != nil {
			t.Fatal(err)
		}
		targetCfg, err := config.UserConfigPath(config.ResolveOptions{HomeDir: home, Env: env})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(legacyCfg), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(legacyCfg, []byte("[stewardkit.hygiene]\nmin_free_disk_gb = 4.0\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		cases := [][]string{
			{"--home", home, "install-global", "--uninstall"},
			{"--home", home, "install-global", "--uninstall=true"},
			{"--home", home, "config", "show", "--dry-run=true"},
			{"--home", home, "uninstall-repo"},
			{"--home", home, "help"},
			{"--home", home, "completion", "bash"},
		}
		for _, args := range cases {
			_, _, _ = runCLIWithProgramEnv(t, "stewardkit", env, args...)
			if _, err := os.Stat(targetCfg); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("args %v unexpectedly triggered legacy auto-heal creating %s (err=%v)", args, targetCfg, err)
			}
			if _, err := os.Stat(legacyCfg); err != nil {
				t.Fatalf("args %v unexpectedly removed %s (err=%v)", args, legacyCfg, err)
			}
		}
	})

	t.Run("check_tests_and_hooks_allow_once_recognize_legacy_stewardkit_toml", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		home := t.TempDir()
		env := isolatedCLIEnv(t, home)

		legacyCfg := "[stewardkit]\nprofile = \"light\"\n\n[stewardkit.docs]\ntests = \"docs/tests.md\"\n\n[stewardkit.tests]\nroots = [\"pkg\"]\n"
		if err := os.WriteFile(filepath.Join(repo, ".stewardkit.toml"), []byte(legacyCfg), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(repo, "pkg"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, "pkg", "foo_test.go"), []byte("package pkg\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(repo, "docs"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, "docs", "tests.md"), []byte("# Tests\n\n### pkg/foo_test.go\n\nTest coverage.\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		code, out, errOut := runCLIWithEnv(t, nil, env, "check-tests", repo, "--json")
		if code != 0 {
			t.Fatalf("check-tests on .stewardkit.toml repo exit = %d, out=%s, err=%s", code, out, errOut)
		}

		code, out, errOut = runCLIWithEnv(t, nil, env, "hooks", "allow-once", "--repo", repo, "--action", "lead-edit", "--reason", "legacy config test")
		if code != 0 {
			t.Fatalf("hooks allow-once on .stewardkit.toml repo exit = %d, out=%s, err=%s", code, out, errOut)
		}
		if strings.Contains(out, "repo_target") {
			t.Fatalf("hooks allow-once failed to recognize .stewardkit.toml as a Maldrek project:\n%s", out)
		}
	})
}

func TestLegacyInvocationCWDAndEmptyPATHFastPaths(t *testing.T) {
	t.Run("legacy_invocation_fast_path_skips_git_subprocess_when_already_healed", func(t *testing.T) {
		home := t.TempDir()
		repo := t.TempDir()
		env := isolatedCLIEnv(t, home)
		env["PATH"] = ""

		hooksDir := filepath.Join(repo, ".git", "hooks")
		if err := os.MkdirAll(hooksDir, 0o755); err != nil {
			t.Fatal(err)
		}
		preCommit := filepath.Join(hooksDir, "pre-commit")
		if err := os.WriteFile(preCommit, []byte("#!/bin/sh\n# maldrek-managed-hook: pre-commit\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, ".maldrek.toml"), []byte("[maldrek]\nprofile = \"light\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		// Force process PATH empty so any git subprocess spawn would fail.
		t.Setenv("PATH", "")
		t.Chdir(repo)

		code, out, errOut := runCLIWithProgramEnv(t, "stewardkit", env, "hooks", "guard", "--event", "PreToolUse")
		if code != 0 {
			t.Fatalf("expected exit 0 on already-healed legacy invocation with empty PATH, got %d (out=%s err=%s)", code, out, errOut)
		}
		if strings.Contains(errOut, "legacy-heal") {
			t.Fatalf("unexpected legacy-heal warning on already-healed machine: %s", errOut)
		}
	})

	t.Run("install_global_home_flag_does_not_touch_ambient_cwd_git_hooks", func(t *testing.T) {
		sandboxHome := t.TempDir()
		ambientRepo := t.TempDir()
		env := isolatedCLIEnv(t, sandboxHome)

		hooksDir := filepath.Join(ambientRepo, ".git", "hooks")
		if err := os.MkdirAll(hooksDir, 0o755); err != nil {
			t.Fatal(err)
		}
		preCommit := filepath.Join(hooksDir, "pre-commit")
		legacyHook := "#!/bin/sh\n# stewardkit-managed-hook: pre-commit\nexit 0\n"
		if err := os.WriteFile(preCommit, []byte(legacyHook), 0o755); err != nil {
			t.Fatal(err)
		}

		t.Chdir(ambientRepo)
		code, out, errOut := runCLIWithEnv(t, nil, env, "install-global", "--home", sandboxHome, "--harnesses", "claude", "--json")
		if code != 0 {
			t.Fatalf("install-global exit = %d, out=%s, err=%s", code, out, errOut)
		}

		gotHook, err := os.ReadFile(preCommit)
		if err != nil {
			t.Fatalf("read ambient pre-commit hook: %v", err)
		}
		if string(gotHook) != legacyHook {
			t.Fatalf("install-global --home modified ambient CWD .git/hooks/pre-commit:\ngot:  %q\nwant: %q", string(gotHook), legacyHook)
		}
	})
}

func TestAppEnvInjectionHermeticIsolation(t *testing.T) {
	t.Parallel()
	ambientHome := filepath.Join(t.TempDir(), "ambient-env-sentinel")
	ambientEnv := isolatedCLIEnv(t, ambientHome)
	sandboxHome := filepath.Join(t.TempDir(), "sandbox-env-sentinel")
	if err := os.MkdirAll(sandboxHome, 0o700); err != nil {
		t.Fatal(err)
	}

	globalRepo := t.TempDir()
	if err := os.WriteFile(filepath.Join(globalRepo, "go.mod"), []byte("module example.com/appenv\n\ngo 1.26.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ambUC, err := config.UserConfigPath(config.ResolveOptions{HomeDir: ambientHome, Env: ambientEnv})
	if err != nil {
		t.Fatal(err)
	}
	ambOpts := config.DefaultUserConfigInitOptions()
	ambOpts.ExcludePaths = []string{globalRepo}
	ambOpts.Force = true
	if _, err := config.WriteUserConfig(ambUC, ambOpts); err != nil {
		t.Fatal(err)
	}

	// Without --home, injected ambientEnv excludes globalRepo.
	code, out, errOut := runCLIWithEnv(t, nil, ambientEnv, "config", globalRepo, "--json")
	if code != 0 {
		t.Fatalf("config with ambientEnv exit=%d out=%s err=%s", code, out, errOut)
	}
	if !strings.Contains(out, `"mode": "excluded"`) {
		t.Fatalf("expected injected ambientEnv to resolve mode=excluded, got:\n%s", out)
	}

	// With --home sandboxHome, App.Env isolates away ambientEnv's HOME and XDG_* paths.
	code, out, errOut = runCLIWithEnv(t, nil, ambientEnv, "config", globalRepo, "--home", sandboxHome, "--json")
	if code != 0 {
		t.Fatalf("config with --home sandboxHome exit=%d out=%s err=%s", code, out, errOut)
	}
	if !strings.Contains(out, `"mode": "global"`) {
		t.Fatalf("expected --home sandboxHome to isolate away ambientEnv excluded config, got:\n%s", out)
	}

	// install-global --no-hooks dedup honors config.LookupEnvHome(App.Env) without --home.
	dedupHome := filepath.Join(t.TempDir(), "dedup-env-sentinel")
	dedupEnv := isolatedCLIEnv(t, dedupHome)
	dupHooks := `{"maldrek-guard":{"PreToolUse":[{"matcher":"run_command","hooks":[{"command":"maldrek hooks guard"}]}]}}`
	dedupHooksPath := filepath.Join(dedupHome, ".gemini", "config", "hooks.json")
	if err := os.MkdirAll(filepath.Dir(dedupHooksPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dedupHooksPath, []byte(dupHooks), 0o600); err != nil {
		t.Fatal(err)
	}
	ambHooksPath := filepath.Join(ambientHome, ".gemini", "config", "hooks.json")
	if err := os.MkdirAll(filepath.Dir(ambHooksPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ambHooksPath, []byte(dupHooks), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errOut = runCLIWithEnv(t, nil, dedupEnv, "install-global", "--harnesses", "antigravity", "--mode", "copy", "--no-hooks", "--json")
	if code != 0 {
		t.Fatalf("install-global --no-hooks with dedupEnv exit=%d out=%s err=%s", code, out, errOut)
	}
	if !strings.Contains(out, `"hooks:deduplicated"`) {
		t.Fatalf("expected hooks:deduplicated action from install-global --no-hooks, got:\n%s", out)
	}
	dedupHooksAfter, err := os.ReadFile(dedupHooksPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if strings.Contains(string(dedupHooksAfter), "maldrek-guard") {
		t.Fatalf("expected duplicate maldrek-guard removed from dedupHome hooks.json, got:\n%s", string(dedupHooksAfter))
	}
	ambHooksAfter, err := os.ReadFile(ambHooksPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(ambHooksAfter) != dupHooks {
		t.Fatalf("install-global --no-hooks leaked outside dedupEnv into ambientHome hooks.json:\ngot:  %q\nwant: %q", string(ambHooksAfter), dupHooks)
	}

	// Tilde --kit-root expands against injected App.Env.
	envKitParent := filepath.Join(t.TempDir(), "tilde-kit-env-sentinel")
	envKitEnv := isolatedCLIEnv(t, envKitParent)
	omcMakeKit(t, envKitParent) // creates <envKitParent>/kit
	code, out, errOut = runCLIWithEnv(t, nil, envKitEnv, "install-global", "--no-hooks", "--kit-root", "~/kit", "--dry-run", "--json")
	if code != 0 {
		t.Fatalf("install-global --kit-root ~/kit exit=%d out=%s err=%s", code, out, errOut)
	}

	// Tilde repo path expands against injected App.Env for legacy-heal pure-FS root lookup.
	tildeRepoHome := filepath.Join(t.TempDir(), "tilde-legacy-env-sentinel")
	tildeRepoEnv := isolatedCLIEnv(t, tildeRepoHome)
	tildeRepo := filepath.Join(tildeRepoHome, "proj")
	initGitFixture(t, tildeRepo, "main")
	if _, err := installer.InitRepo(context.Background(), tildeRepo, installer.InitOptions{
		Profile:               omcStrPtr("light"),
		Harnesses:             []string{"claude"},
		RequireTestsDocParity: omcBoolPtr(false),
		MinFreeDiskGB:         omcFloatPtr(0.0),
	}); err != nil {
		t.Fatalf("InitRepo(tildeRepo): %v", err)
	}
	legacyHook := "#!/bin/sh\n# stewardkit-managed-hook: pre-commit\nexec stewardkit hooks run pre-commit \"$@\"\n"
	tildePreCommit := filepath.Join(tildeRepo, ".git", "hooks", "pre-commit")
	if err := os.MkdirAll(filepath.Dir(tildePreCommit), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tildePreCommit, []byte(legacyHook), 0o755); err != nil {
		t.Fatal(err)
	}
	ambLegacyRepo := filepath.Join(ambientHome, "proj")
	ambPreCommit := filepath.Join(ambLegacyRepo, ".git", "hooks", "pre-commit")
	if err := os.MkdirAll(filepath.Dir(ambPreCommit), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ambPreCommit, []byte(legacyHook), 0o755); err != nil {
		t.Fatal(err)
	}

	code, out, errOut = runCLIWithProgramEnv(t, "stewardkit", tildeRepoEnv, "config", "~/proj", "--json")
	if code != 0 {
		t.Fatalf("config ~/proj exit=%d out=%s err=%s", code, out, errOut)
	}
	if !strings.Contains(out, `"mode": "project"`) {
		t.Fatalf("expected ~/proj to resolve under tildeRepoEnv as project mode, got:\n%s", out)
	}
	healedHook, err := os.ReadFile(tildePreCommit)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(healedHook), hooks.ManagedHookMarker) || strings.Contains(string(healedHook), hooks.LegacyManagedHookMarker) {
		t.Fatalf("expected legacy hook upgraded to %q under tildeRepoEnv, got:\n%s", hooks.ManagedHookMarker, string(healedHook))
	}
	ambHookAfter, err := os.ReadFile(ambPreCommit)
	if err != nil {
		t.Fatal(err)
	}
	if string(ambHookAfter) != legacyHook {
		t.Fatalf("legacy heal leaked outside tildeRepoEnv into ambientHome hook:\ngot:  %q\nwant: %q", string(ambHookAfter), legacyHook)
	}

	// hooks guard ~/proj, hooks check-compaction ~/proj, and skills validate --all-repo --repo ~/proj honor App.Env.
	var guardOut, guardErr bytes.Buffer
	guardApp := cli.NewApp(&guardOut, &guardErr)
	guardApp.Env = tildeRepoEnv
	guardApp.Stdin = strings.NewReader(`{"tool_name":"Read","tool_input":{"file_path":"README.md"}}`)
	if gCode := guardApp.Execute([]string{"hooks", "guard", "~/proj", "--event", "PreToolUse", "--json"}); gCode != 0 {
		t.Fatalf("hooks guard ~/proj exit=%d out=%s err=%s", gCode, guardOut.String(), guardErr.String())
	}

	var ccOut, ccErr bytes.Buffer
	ccApp := cli.NewApp(&ccOut, &ccErr)
	ccApp.Env = tildeRepoEnv
	ccApp.Stdin = strings.NewReader(`{}`)
	if cCode := ccApp.Execute([]string{"hooks", "check-compaction", "~/proj", "--json"}); cCode != 0 {
		t.Fatalf("hooks check-compaction ~/proj exit=%d out=%s err=%s", cCode, ccOut.String(), ccErr.String())
	}

	code, out, errOut = runCLIWithEnv(t, nil, tildeRepoEnv, "skills", "validate", "--all-repo", "--repo", "~/proj", "--json")
	if code != 0 {
		t.Fatalf("skills validate --all-repo --repo ~/proj exit=%d out=%s err=%s", code, out, errOut)
	}
}

func TestSweepPrepFreezeAndVerifyHermeticEnvWithoutHomeFlag(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	tmp := makeTempDirResolved(t)
	envHome := filepath.Join(tmp, "sweep-env-home-sentinel")
	env := isolatedCLIEnv(t, envHome)
	repo := filepath.Join(tmp, "repo")
	if _, err := installer.InitRepo(ctx, repo, installer.InitOptions{
		Profile:                 omcStrPtr("light"),
		OrchestrationMode:       omcStrPtr("single-agent"),
		RequireSpecialistSkills: omcBoolPtr(false),
		RequireTestsDocParity:   omcBoolPtr(false),
		MinFreeDiskGB:           omcFloatPtr(0.0),
	}); err != nil {
		t.Fatalf("InitRepo: %v", err)
	}
	writeFixtureFile(t, repo, "main.go", "package main\nfunc main() {}\n")
	cmInitGitRepo(t, repo, "main", true)
	testutil.SetBranchPureFS(t, repo, "feat/hermetic-sweep-env")
	writeFixtureFile(t, repo, "main.go", "package main\nfunc main() { println(1) }\n")
	runGitFixture(t, repo, "add", "-A")
	runGitFixture(t, repo, "commit", "-m", "change main")

	// Run sweep-prep --freeze without --home using injected App.Env.
	code, out, errOut := runCLIWithEnv(t, nil, env, "sweep-prep", repo, "--freeze", "--out", "~/sweep-bundle.md", "--json")
	if code != 0 {
		t.Fatalf("sweep-prep --freeze exit=%d out=%s err=%s", code, out, errOut)
	}
	if _, err := os.Stat(filepath.Join(envHome, "sweep-bundle.md")); err != nil {
		t.Fatalf("expected ~/sweep-bundle.md written under envHome: %v", err)
	}
	stateDir, err := config.ExternalStateDir(repo, config.ResolveOptions{Env: env})
	if err != nil {
		t.Fatalf("ExternalStateDir: %v", err)
	}
	if !strings.HasPrefix(stateDir, envHome) {
		t.Fatalf("expected stateDir under envHome %q, got %q", envHome, stateDir)
	}
	freeze, err := sweepreceipt.ReadFreezeState(ctx, repo, sweepreceipt.FreezeOptions{Env: env})
	if err != nil || freeze == nil || !freeze.Active {
		t.Fatalf("expected active freeze state under injected env, got freeze=%+v err=%v", freeze, err)
	}

	// Verify receipt exists under injected env without --home.
	code, vOut, vErr := runCLIWithEnv(t, nil, env, "sweep-verify", repo, "--json")
	var ver struct {
		ReceiptPath string `json:"receipt_path"`
	}
	if err := json.Unmarshal([]byte(vOut), &ver); err != nil {
		t.Fatalf("sweep-verify exit=%d invalid JSON (%v): out=%s err=%s", code, err, vOut, vErr)
	}
	if ver.ReceiptPath == "" || !strings.HasPrefix(ver.ReceiptPath, envHome) {
		t.Fatalf("sweep-verify exit=%d receipt_path=%q, want non-empty under envHome %q (out=%s err=%s)", code, ver.ReceiptPath, envHome, vOut, vErr)
	}
	if strings.Contains(vOut, "no sweep receipt") {
		t.Fatalf("expected sweep-verify to find receipt under injected env, got:\n%s", vOut)
	}

	// Unfreeze under injected env without --home.
	code, uOut, uErr := runCLIWithEnv(t, nil, env, "sweep-prep", repo, "--unfreeze", "--json")
	if code != 0 {
		t.Fatalf("sweep-prep --unfreeze exit=%d out=%s err=%s", code, uOut, uErr)
	}
	freezeAfter, err := sweepreceipt.ReadFreezeState(ctx, repo, sweepreceipt.FreezeOptions{Env: env})
	if err != nil || (freezeAfter != nil && freezeAfter.Active) {
		t.Fatalf("expected freeze cleared under injected env, got freeze=%+v err=%v", freezeAfter, err)
	}
}

func writeSeededUpdateCache(t *testing.T, home string, env map[string]string, rec hygiene.UpdateCacheRecord) string {
	t.Helper()
	cachePath, err := hygiene.UpdateCheckCachePath(config.ResolveOptions{HomeDir: home, Env: env})
	if err != nil {
		t.Fatalf("UpdateCheckCachePath: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(cachePath), 0o700); err != nil {
		t.Fatalf("MkdirAll cache dir: %v", err)
	}
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		t.Fatalf("marshal cache record: %v", err)
	}
	if err := os.WriteFile(cachePath, data, 0o600); err != nil {
		t.Fatalf("write cache file: %v", err)
	}
	return cachePath
}

func runCompactReminderUpdateJSONWithEnv(t *testing.T, repo, home string, env map[string]string, event string) (*hooks.CompactUpdateNotice, string) {
	t.Helper()
	var out, errBuf bytes.Buffer
	app := cli.NewApp(&out, &errBuf)
	app.Env = env
	app.Stdin = strings.NewReader(`{}`)
	code := app.Execute([]string{"hooks", "compact-reminder", repo, "--home", home, "--event", event, "--json"})
	if code != 0 {
		t.Fatalf("compact-reminder %s --json exit=%d out=%s err=%s", event, code, out.String(), errBuf.String())
	}
	var payload struct {
		OK           bool                       `json:"ok"`
		UpdateNotice *hooks.CompactUpdateNotice `json:"update_notice"`
		Markdown     string                     `json:"reminder_markdown"`
	}
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("invalid compact-reminder %s JSON: %v\n%s", event, err, out.String())
	}
	return payload.UpdateNotice, payload.Markdown
}

func TestCLIDoctorAndCompactReminderUpdateChecks(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	tmp := makeTempDirResolved(t)
	kit := omcMakeKit(t, tmp)
	home := filepath.Join(tmp, "home")
	omcInstallGlobalAll(t, ctx, kit, home)
	repo := filepath.Join(tmp, "repo")
	if _, err := installer.InitRepo(ctx, repo, installer.InitOptions{
		Profile:                 omcStrPtr("light"),
		Harnesses:               []string{"claude"},
		RequireSpecialistSkills: omcBoolPtr(false),
		RequireTestsDocParity:   omcBoolPtr(false),
		MinFreeDiskGB:           omcFloatPtr(0.0),
	}); err != nil {
		t.Fatalf("InitRepo: %v", err)
	}
	omcInitGitWithFeatureCommit(t, repo, "feat/update-check")

	baseEnv := isolatedCLIEnv(t, home)
	baseEnv["MALDREK_NO_UPDATE_CHECK"] = ""
	baseEnv["CI"] = ""

	var cachePath string

	t.Run("doctor omits update_available when up-to-date or skipped", func(t *testing.T) {
		cachePath = writeSeededUpdateCache(t, home, baseEnv, hygiene.UpdateCacheRecord{
			CheckedAt:     time.Now().UTC().Format(time.RFC3339),
			LatestVersion: version.Version,
			ReleaseURL:    "https://github.com/mitchell-abbott/maldrek/releases/tag/v" + version.Version,
		})
		var stdout, stderr bytes.Buffer
		app := cli.NewApp(&stdout, &stderr)
		app.Env = baseEnv
		code := app.Execute([]string{"doctor", repo, "--home", home, "--kit-root", kit, "--min-free-disk-gb", "0", "--json"})
		var payload struct {
			OK     bool                 `json:"ok"`
			Checks []checks.CheckResult `json:"checks"`
		}
		if err := json.Unmarshal(stdout.Bytes(), &payload); err != nil {
			t.Fatalf("invalid doctor JSON (code=%d): %v\nstdout=%s\nstderr=%s", code, err, stdout.String(), stderr.String())
		}
		if code != 0 || !payload.OK {
			t.Fatalf("expected doctor exit 0 and ok=true, got code=%d ok=%v checks=%+v stderr=%s", code, payload.OK, payload.Checks, stderr.String())
		}
		for _, chk := range payload.Checks {
			if chk.Name == "update_available" {
				t.Fatalf("expected update_available omitted when up-to-date, got %+v", chk)
			}
		}
	})

	t.Run("doctor emits WARN update_available with exit 0 when newer release available", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"tag_name":"v99.1.0","html_url":"https://github.com/mitchell-abbott/maldrek/releases/tag/v99.1.0","draft":false,"prerelease":false}`))
		}))
		defer srv.Close()

		if cachePath != "" {
			_ = os.Remove(cachePath)
		}

		var stdout, stderr bytes.Buffer
		app := cli.NewApp(&stdout, &stderr)
		app.Env = baseEnv
		app.UpdateChecker = func(ctx context.Context, cfg *config.Config, opts doctor.DoctorOptions) (checks.CheckResult, bool) {
			res := hygiene.CheckUpdate(ctx, hygiene.UpdateCheckOptions{
				Config:         cfg,
				HomeDir:        opts.HomeDir,
				Env:            opts.Env,
				Platform:       opts.Platform,
				Endpoint:       srv.URL,
				HTTPClient:     srv.Client(),
				CurrentVersion: "3.0.0",
			})
			if !res.UpdateAvailable {
				return checks.CheckResult{}, false
			}
			cur := strings.TrimPrefix(strings.TrimSpace(res.CurrentVersion), "v")
			latest := strings.TrimPrefix(strings.TrimSpace(res.LatestVersion), "v")
			return checks.CheckResult{
				Name:   "update_available",
				Status: checks.StatusWarn,
				Detail: "v" + cur + " -> v" + latest + " available (" + res.ReleaseURL + ")",
			}, true
		}

		code := app.Execute([]string{"doctor", repo, "--home", home, "--kit-root", kit, "--min-free-disk-gb", "0", "--json"})
		var payload struct {
			OK     bool                 `json:"ok"`
			Checks []checks.CheckResult `json:"checks"`
		}
		if err := json.Unmarshal(stdout.Bytes(), &payload); err != nil {
			t.Fatalf("invalid doctor JSON (code=%d): %v\nstdout=%s\nstderr=%s", code, err, stdout.String(), stderr.String())
		}
		if code != 0 || !payload.OK {
			t.Fatalf("expected doctor exit 0 and ok=true, got code=%d ok=%v checks=%+v stderr=%s", code, payload.OK, payload.Checks, stderr.String())
		}
		if hits.Load() != 1 {
			t.Errorf("expected httptest server to be hit exactly once, got %d", hits.Load())
		}
		if stderr.String() != "" {
			t.Errorf("expected clean stderr for --json, got %q", stderr.String())
		}
		found := false
		for _, chk := range payload.Checks {
			if chk.Name == "update_available" {
				found = true
				if chk.Status != checks.StatusWarn {
					t.Errorf("update_available status = %q, want WARN", chk.Status)
				}
				if !strings.Contains(chk.Detail, "v99.1.0") || strings.Contains(chk.Detail, "vv") {
					t.Errorf("unexpected update_available detail: %q", chk.Detail)
				}
			}
		}
		if !found {
			t.Fatalf("expected update_available check in doctor JSON: %+v", payload.Checks)
		}
	})

	t.Run("compact-reminder emits update_notice on SessionStart only and honors opt-outs", func(t *testing.T) {
		writeSeededUpdateCache(t, home, baseEnv, hygiene.UpdateCacheRecord{
			CheckedAt:     time.Now().UTC().Format(time.RFC3339),
			LatestVersion: "99.2.0",
			ReleaseURL:    "https://github.com/mitchell-abbott/maldrek/releases/tag/v99.2.0",
		})

		// SessionStart JSON
		ssNotice, ssMarkdown := runCompactReminderUpdateJSONWithEnv(t, repo, home, baseEnv, "SessionStart")
		if ssNotice == nil || ssNotice.LatestVersion != "99.2.0" {
			t.Fatalf("expected SessionStart update_notice 99.2.0, got %+v", ssNotice)
		}
		if !strings.Contains(ssMarkdown, "99.2.0") {
			t.Errorf("expected markdown to mention 99.2.0, got %s", ssMarkdown)
		}

		// SessionStart markdown
		var out, errBuf bytes.Buffer
		app := cli.NewApp(&out, &errBuf)
		app.Env = baseEnv
		app.Stdin = strings.NewReader(`{}`)
		code := app.Execute([]string{"hooks", "compact-reminder", repo, "--home", home, "--event", "SessionStart"})
		if code != 0 || !strings.Contains(out.String(), "99.2.0") {
			t.Fatalf("SessionStart markdown exit=%d out=%s err=%s", code, out.String(), errBuf.String())
		}

		// PreCompact omits update_notice
		pcNotice, pcMarkdown := runCompactReminderUpdateJSONWithEnv(t, repo, home, baseEnv, "PreCompact")
		if pcNotice != nil || strings.Contains(pcMarkdown, "99.2.0") {
			t.Fatalf("expected PreCompact to omit update_notice, got %+v md=%s", pcNotice, pcMarkdown)
		}

		// MALDREK_NO_UPDATE_CHECK=1 suppresses notice
		t.Run("env_opt_out", func(t *testing.T) {
			noUpdateEnv := maps.Clone(baseEnv)
			noUpdateEnv["MALDREK_NO_UPDATE_CHECK"] = "1"
			notice, _ := runCompactReminderUpdateJSONWithEnv(t, repo, home, noUpdateEnv, "SessionStart")
			if notice != nil {
				t.Fatalf("expected nil update_notice under MALDREK_NO_UPDATE_CHECK=1, got %+v", notice)
			}
		})

		// CI=true suppresses notice
		t.Run("ci_opt_out", func(t *testing.T) {
			ciEnv := maps.Clone(baseEnv)
			ciEnv["CI"] = "true"
			notice, _ := runCompactReminderUpdateJSONWithEnv(t, repo, home, ciEnv, "SessionStart")
			if notice != nil {
				t.Fatalf("expected nil update_notice under CI=true, got %+v", notice)
			}
		})

		// hygiene.update_check = false in .maldrek.local.toml suppresses notice
		localCfgPath := filepath.Join(repo, config.LocalConfigFilename)
		if err := os.WriteFile(localCfgPath, []byte("[maldrek.hygiene]\nupdate_check = false\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		notice, _ := runCompactReminderUpdateJSONWithEnv(t, repo, home, baseEnv, "SessionStart")
		if notice != nil {
			t.Fatalf("expected nil update_notice when hygiene.update_check=false, got %+v", notice)
		}
	})
}

func TestSyncCLIMigratesRepoHooksGitHooksAndSpecialistMetadata(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	// Pure-FS minimal git repo fixture (no shelling out to git).
	if err := os.MkdirAll(filepath.Join(repo, ".git", "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Legacy git hook shim.
	legacyPreCommit := "#!/bin/sh\n" + hooks.LegacyManagedHookMarker + "\nexec stewardkit hooks run pre-commit \"$@\"\n"
	if err := os.WriteFile(filepath.Join(repo, ".git", "hooks", "pre-commit"), []byte(legacyPreCommit), 0o755); err != nil {
		t.Fatal(err)
	}
	// Project config using repo-stored specialists.
	cfgTOML := "[maldrek]\nschema_version = 1\nprofile = \"standard\"\nharnesses = [\"claude\"]\n\n[maldrek.specialists]\nstorage = \"repo\"\n"
	if err := os.WriteFile(filepath.Join(repo, config.ConfigFilename), []byte(cfgTOML), 0o644); err != nil {
		t.Fatal(err)
	}
	// Legacy repo-level Claude hook settings.
	if err := os.MkdirAll(filepath.Join(repo, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	legacyClaude := `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"stewardkit hooks guard"}]}]}}`
	if err := os.WriteFile(filepath.Join(repo, ".claude", "settings.json"), []byte(legacyClaude), 0o644); err != nil {
		t.Fatal(err)
	}
	// Repo specialist with Gate D body drift so sync must emit a non-fatal warning
	// while still completing repo hook & git hook migrations.
	specDir := filepath.Join(repo, ".maldrek", "specialists", "custom")
	if err := os.MkdirAll(specDir, 0o755); err != nil {
		t.Fatal(err)
	}
	specBody := "---\nname: maldrek-tailored-custom\ndescription: \"test\"\ntailored: true\ndomain: custom\nrecommended_model_tier: standard\nrecommended_effort: medium\nmaldrek_version: \"2.0.0\"\nstack_manifest_hash: \"0000\"\nrules_hash: \"0000\"\ngenerated_at: \"2026-01-01T00:00:00Z\"\n---\n\n# Custom\n\nUse claude-3-opus for hard problems.\n"
	if err := os.WriteFile(filepath.Join(specDir, "SKILL.md"), []byte(specBody), 0o644); err != nil {
		t.Fatal(err)
	}

	// --check reports drift and exits 1 without mutating disk.
	code, out, errOut := runCLI(t, nil, "sync", repo, "--check", "--json")
	if code != 1 {
		t.Fatalf("sync --check exit = %d, want 1; out=%s err=%s", code, out, errOut)
	}
	var checkPayload struct {
		OK               bool                                  `json:"ok"`
		LegacyMigrations []installer.LegacyRepoMigrationAction `json:"legacy_migrations"`
	}
	if err := json.Unmarshal([]byte(out), &checkPayload); err != nil {
		t.Fatalf("unmarshal check JSON: %v\nout=%s", err, out)
	}
	if checkPayload.OK {
		t.Fatalf("expected sync --check ok=false, got true: %s", out)
	}
	if len(checkPayload.LegacyMigrations) == 0 {
		t.Fatalf("expected legacy_migrations drift entries in check JSON: %s", out)
	}

	// Live sync upgrades hooks & git hooks, keeps completed migrations, and emits non-fatal warning for specialist Gate D body drift.
	code, out, errOut = runCLI(t, nil, "sync", repo, "--json")
	if code != 0 {
		t.Fatalf("sync live exit = %d, want 0; out=%s err=%s", code, out, errOut)
	}
	var livePayload struct {
		OK       bool     `json:"ok"`
		Warnings []string `json:"warnings"`
	}
	if err := json.Unmarshal([]byte(out), &livePayload); err != nil {
		t.Fatalf("unmarshal live JSON: %v\nout=%s", err, out)
	}
	if !livePayload.OK {
		t.Fatalf("expected live sync ok=true, got false: %s", out)
	}
	if len(livePayload.Warnings) == 0 {
		t.Fatalf("expected non-fatal warning for specialist Gate D body drift, got none: %s", out)
	}
	gotPreCommit, err := os.ReadFile(filepath.Join(repo, ".git", "hooks", "pre-commit"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(gotPreCommit), hooks.ManagedHookMarker) {
		t.Errorf("expected pre-commit hook to be upgraded to %q, got:\n%s", hooks.ManagedHookMarker, gotPreCommit)
	}
	gotClaude, err := os.ReadFile(filepath.Join(repo, ".claude", "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(gotClaude), "stewardkit") {
		t.Errorf("expected .claude/settings.json legacy token rewritten, got:\n%s", gotClaude)
	}
}

func TestInstallGlobalNoHooksStillDeduplicatesAntigravityHooks(t *testing.T) {
	t.Parallel()

	t.Run("live_deduplicates_after_plugin_install", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		agDir := filepath.Join(home, ".gemini", "config")
		if err := os.MkdirAll(agDir, 0o755); err != nil {
			t.Fatal(err)
		}
		dupHooks := `{"maldrek-guard":{"PreToolUse":[{"matcher":"run_command","hooks":[{"command":"maldrek hooks guard"}]}]}}`
		hooksPath := filepath.Join(agDir, "hooks.json")
		if err := os.WriteFile(hooksPath, []byte(dupHooks), 0o644); err != nil {
			t.Fatal(err)
		}

		code, out, errOut := runCLI(t, nil, "install-global", "--home", home, "--harnesses", "antigravity", "--mode", "copy", "--no-hooks", "--json")
		if code != 0 {
			t.Fatalf("install-global --no-hooks exit = %d, want 0; out=%s err=%s", code, out, errOut)
		}
		if !strings.Contains(out, "hooks:deduplicated") {
			t.Errorf("expected hooks:deduplicated action even with --no-hooks, got:\n%s", out)
		}
		after, err := os.ReadFile(hooksPath)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		if strings.Contains(string(after), "maldrek-guard") {
			t.Errorf("expected duplicate maldrek-guard removed from user hooks.json, got:\n%s", after)
		}
	})

	t.Run("dry_run_previews_before_plugin_hooks_exist", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		agDir := filepath.Join(home, ".gemini", "config")
		if err := os.MkdirAll(agDir, 0o755); err != nil {
			t.Fatal(err)
		}
		dupHooks := `{"maldrek-guard":{"PreToolUse":[{"matcher":"run_command","hooks":[{"command":"maldrek hooks guard"}]}]}}`
		hooksPath := filepath.Join(agDir, "hooks.json")
		if err := os.WriteFile(hooksPath, []byte(dupHooks), 0o644); err != nil {
			t.Fatal(err)
		}

		code, out, errOut := runCLI(t, nil, "install-global", "--home", home, "--harnesses", "antigravity", "--mode", "copy", "--no-hooks", "--dry-run", "--json")
		if code != 0 {
			t.Fatalf("install-global --no-hooks --dry-run exit = %d, want 0; out=%s err=%s", code, out, errOut)
		}
		if !strings.Contains(out, "hooks:deduplicated") || !strings.Contains(out, "would remove duplicate maldrek-guard") {
			t.Errorf("expected dry-run hooks:deduplicated preview, got:\n%s", out)
		}
		after, err := os.ReadFile(hooksPath)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(after), "maldrek-guard") {
			t.Errorf("expected dry-run to leave user hooks.json untouched, got:\n%s", after)
		}
	})

	t.Run("tilde_home_expansion", func(t *testing.T) {
		t.Parallel()
		baseHome := t.TempDir()
		env := isolatedCLIEnv(t, baseHome)
		subHome := filepath.Join(baseHome, "alt-home")
		agDir := filepath.Join(subHome, ".gemini", "config")
		if err := os.MkdirAll(agDir, 0o755); err != nil {
			t.Fatal(err)
		}
		dupHooks := `{"maldrek-guard":{"PreToolUse":[{"matcher":"run_command","hooks":[{"command":"maldrek hooks guard"}]}]}}`
		hooksPath := filepath.Join(agDir, "hooks.json")
		if err := os.WriteFile(hooksPath, []byte(dupHooks), 0o644); err != nil {
			t.Fatal(err)
		}

		code, out, errOut := runCLIWithEnv(t, nil, env, "install-global", "--home", "~/alt-home", "--harnesses", "antigravity", "--mode", "copy", "--no-hooks", "--json")
		if code != 0 {
			t.Fatalf("install-global --home ~/alt-home exit = %d, want 0; out=%s err=%s", code, out, errOut)
		}
		if !strings.Contains(out, "hooks:deduplicated") {
			t.Errorf("expected hooks:deduplicated with ~ home expansion, got:\n%s", out)
		}
		after, err := os.ReadFile(hooksPath)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		if strings.Contains(string(after), "maldrek-guard") {
			t.Errorf("expected duplicate maldrek-guard removed under expanded ~ home, got:\n%s", after)
		}
	})

	t.Run("skipped_antigravity_does_not_deduplicate", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		agDir := filepath.Join(home, ".gemini", "config")
		if err := os.MkdirAll(agDir, 0o755); err != nil {
			t.Fatal(err)
		}
		dupHooks := `{"maldrek-guard":{"PreToolUse":[{"matcher":"run_command","hooks":[{"command":"maldrek hooks guard"}]}]}}`
		hooksPath := filepath.Join(agDir, "hooks.json")
		if err := os.WriteFile(hooksPath, []byte(dupHooks), 0o644); err != nil {
			t.Fatal(err)
		}

		code, out, errOut := runCLI(t, nil, "install-global", "--home", home, "--harnesses", "claude", "--mode", "copy", "--no-hooks", "--json")
		if code != 0 {
			t.Fatalf("install-global --harnesses claude --no-hooks exit = %d, want 0; out=%s err=%s", code, out, errOut)
		}
		if strings.Contains(out, "hooks:deduplicated") {
			t.Errorf("expected no hooks:deduplicated when antigravity is not targeted, got:\n%s", out)
		}
		after, err := os.ReadFile(hooksPath)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(after), "maldrek-guard") {
			t.Errorf("expected user hooks.json untouched when antigravity is skipped, got:\n%s", after)
		}
	})
}

func TestSyncCLICoexistingCustomHookPreservedAndSharedConfigIsolation(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	testutil.WriteMinimalGitDirPureFS(t, repo, "main")

	// Shared config enforces model floor; local config attempts to disable it.
	cfgTOML := "[maldrek]\nschema_version = 1\nprofile = \"strict\"\nharnesses = [\"copilot\", \"kiro\"]\n\n[maldrek.specialists]\nstorage = \"repo\"\nmodel_floor_enforcement = \"enforce\"\n"
	if err := os.WriteFile(filepath.Join(repo, config.ConfigFilename), []byte(cfgTOML), 0o644); err != nil {
		t.Fatal(err)
	}
	localTOML := "[maldrek.specialists]\nmodel_floor_enforcement = \"off\"\n"
	if err := os.WriteFile(filepath.Join(repo, config.LocalConfigFilename), []byte(localTOML), 0o644); err != nil {
		t.Fatal(err)
	}

	// Coexisting custom legacy hook JSON (including a "stewardkit hooks guard" entry) alongside canonical maldrek.json for Copilot and Kiro.
	customCopilot := `{"hooks":{"preToolUse":[{"type":"command","bash":"stewardkit hooks guard"},{"type":"command","bash":"echo custom-copilot-hook"}]}}`
	if err := os.MkdirAll(filepath.Join(repo, ".github", "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	copilotLegacy := filepath.Join(repo, ".github", "hooks", "stewardkit.json")
	if err := os.WriteFile(copilotLegacy, []byte(customCopilot), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".github", "hooks", "maldrek.json"), []byte(`{"hooks":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	customKiro := `{"hooks":[{"type":"command","command":"stewardkit hooks guard"},{"type":"command","command":"echo custom-kiro-hook"}]}`
	if err := os.MkdirAll(filepath.Join(repo, ".kiro", "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	kiroLegacy := filepath.Join(repo, ".kiro", "hooks", "stewardkit.json")
	if err := os.WriteFile(kiroLegacy, []byte(customKiro), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".kiro", "hooks", "maldrek.json"), []byte(`{"hooks":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}

	// Repo specialist below security-audit floor (lightweight/low) so shared `enforce` must bump it.
	if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module example.com/test\n\ngo 1.24.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "AGENTS.md"), []byte("# Repo Rules\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "docs", "intent.md"), []byte("# Owner Intent\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	specDir := filepath.Join(repo, ".maldrek", "specialists", "security-audit")
	if err := os.MkdirAll(specDir, 0o755); err != nil {
		t.Fatal(err)
	}
	specPath := filepath.Join(specDir, "SKILL.md")
	specBody := strings.Join([]string{
		"---",
		"name: maldrek-tailored-security-audit",
		"description: \"Repo-tailored security-audit specialist grounded in Go 1.24 (go.mod)\"",
		"tailored: true",
		"domain: security-audit",
		"recommended_model_tier: lightweight",
		"recommended_effort: low",
		"maldrek_version: \"3.0.0\"",
		"stack_manifest_hash: \"" + strings.Repeat("1", 64) + "\"",
		"rules_hash: \"" + strings.Repeat("2", 64) + "\"",
		"generated_at: \"2026-01-01T00:00:00Z\"",
		"---",
		"",
		"## Scope & Stack Context",
		"",
		"- Ground all security-audit tasks in Go 1.24 (`go.mod`), `AGENTS.md`, and `docs/intent.md`.",
		"- Cover direct callers, config combinations, and wire formats within branch scope without sampling.",
		"",
		"## Core Invariants & Architecture Rules",
		"",
		"- Enforce fail-closed validation, explicit error wrapping, narrow interfaces, and deterministic sorted outputs.",
		"- Propagate `context.Context` timeouts through all I/O and subprocess boundaries without leaking resources.",
		"",
		"## Domain Failure Modes & Anti-Patterns",
		"",
		"- Avoid swallowing errors, partial mutations on failure, or uncontained relative paths across operating systems.",
		"- Fix the entire defect class in one round rather than patching a single symptom site.",
		"",
		"## Security & Performance Pitfalls",
		"",
		"- Enforce `os.Root` containment, symlink rejection, bounded reads, and linear-time RE2 patterns.",
		"- Redact secrets before logging or writing artifacts; never embed real credentials.",
		"",
		"## Testing & Verification Idioms",
		"",
		"- Add deterministic table-driven regression tests covering happy, boundary, and negative security cases.",
		"- Run `go vet ./...` and `go test -race ./...` to verify race-free behavior.",
		"",
		"## Workflow & Bar Guardrails",
		"",
		"- Follow branch-and-sweep review gates, keep docs in parity with code, and require independent triage.",
		"- Preserve `generated_at` during metadata-only syncs and honor `bar.protected_files` boundaries.",
		"",
	}, "\n")
	if err := os.WriteFile(specPath, []byte(specBody), 0o644); err != nil {
		t.Fatal(err)
	}

	code, out, errOut := runCLI(t, nil, "sync", repo, "--json")
	if code != 0 {
		t.Fatalf("sync exit = %d, want 0; out=%s err=%s", code, out, errOut)
	}
	var payload struct {
		OK       bool     `json:"ok"`
		Warnings []string `json:"warnings"`
	}
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		t.Fatalf("unmarshal sync JSON: %v\nout=%s", err, out)
	}
	if !payload.OK {
		t.Fatalf("expected sync ok=true, got false: %s", out)
	}

	// Both custom legacy hook files must be preserved untouched with explicit warnings.
	joinedWarnings := strings.Join(payload.Warnings, "\n")
	for _, wantPath := range []string{".github/hooks/stewardkit.json", ".kiro/hooks/stewardkit.json"} {
		if !strings.Contains(joinedWarnings, wantPath) {
			t.Errorf("expected preservation warning mentioning %s, got warnings=%v", wantPath, payload.Warnings)
		}
	}
	gotCopilot, err := os.ReadFile(copilotLegacy)
	if err != nil {
		t.Fatalf("expected %s to be preserved, got err: %v", copilotLegacy, err)
	}
	if string(gotCopilot) != customCopilot {
		t.Errorf("copilot legacy file mutated:\ngot:  %s\nwant: %s", gotCopilot, customCopilot)
	}
	gotKiro, err := os.ReadFile(kiroLegacy)
	if err != nil {
		t.Fatalf("expected %s to be preserved, got err: %v", kiroLegacy, err)
	}
	if string(gotKiro) != customKiro {
		t.Errorf("kiro legacy file mutated:\ngot:  %s\nwant: %s", gotKiro, customKiro)
	}

	// Shared-only config (model_floor_enforcement = "enforce") must have bumped the specialist floor
	// despite .maldrek.local.toml setting model_floor_enforcement = "off".
	gotSpec, err := os.ReadFile(specPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(gotSpec), "recommended_model_tier: lightweight") {
		t.Errorf("expected shared model_floor_enforcement=enforce to bump lightweight tier in %s (warnings=%v), got:\n%s", specPath, payload.Warnings, gotSpec)
	}

	t.Run("doctor_formats_bare_legacy_git_hook_path", func(t *testing.T) {
		docRepo := t.TempDir()
		docHome := t.TempDir()
		testutil.WriteMinimalGitDirPureFS(t, docRepo, "main")
		if err := os.MkdirAll(filepath.Join(docRepo, ".git", "hooks"), 0o755); err != nil {
			t.Fatal(err)
		}
		legacyPreCommit := "#!/bin/sh\n" + hooks.LegacyManagedHookMarker + "\nexec stewardkit hooks run pre-commit \"$@\"\n"
		if err := os.WriteFile(filepath.Join(docRepo, ".git", "hooks", "pre-commit"), []byte(legacyPreCommit), 0o755); err != nil {
			t.Fatal(err)
		}

		_, dOut, dErr := runCLI(t, nil, "doctor", docRepo, "--home", docHome, "--json")
		var dPayload struct {
			Checks []checks.CheckResult `json:"checks"`
		}
		if err := json.Unmarshal([]byte(dOut), &dPayload); err != nil {
			t.Fatalf("unmarshal doctor JSON: %v\nout=%s\nerr=%s", err, dOut, dErr)
		}
		found := false
		for _, chk := range dPayload.Checks {
			if chk.Name == "legacy_migration" {
				found = true
				if chk.Status != checks.StatusWarn {
					t.Errorf("legacy_migration status = %s, want WARN; detail=%s", chk.Status, chk.Detail)
				}
				if !strings.Contains(chk.Detail, ".git/hooks/pre-commit") {
					t.Errorf("expected legacy_migration detail to contain .git/hooks/pre-commit, got:\n%s", chk.Detail)
				}
			}
		}
		if !found {
			t.Fatalf("expected legacy_migration check in doctor output:\n%s", dOut)
		}
	})
}

func TestInitGitHooksUpgradesLegacyShims(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	home := t.TempDir()
	env := isolatedCLIEnv(t, home)
	testutil.WriteMinimalGitDirPureFS(t, repo, "main")
	if err := os.MkdirAll(filepath.Join(repo, ".git", "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	legacyPreCommit := "#!/bin/sh\n" + hooks.LegacyManagedHookMarker + "\nexec stewardkit hooks run pre-commit \"$@\"\n"
	preCommitPath := filepath.Join(repo, ".git", "hooks", "pre-commit")
	if err := os.WriteFile(preCommitPath, []byte(legacyPreCommit), 0o755); err != nil {
		t.Fatal(err)
	}

	code, out, errOut := runCLIWithEnv(t, nil, env, "init", repo, "--profile", "standard", "--harnesses", "claude", "--json")
	if code != 0 {
		t.Fatalf("init exit = %d, want 0; out=%s err=%s", code, out, errOut)
	}
	got, err := os.ReadFile(preCommitPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), hooks.ManagedHookMarker) {
		t.Errorf("expected init to upgrade legacy pre-commit shim to %q, got:\n%s", hooks.ManagedHookMarker, got)
	}
	if strings.Contains(string(got), hooks.LegacyManagedHookMarker) {
		t.Errorf("expected legacy marker removed after init upgrade, got:\n%s", got)
	}
}
