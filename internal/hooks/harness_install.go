package hooks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/fsutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/harnesses"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
)

const (
	maldrekHookCmdPrefix         = "maldrek hooks "
	clineManagedHookSentinel     = "# maldrek:managed-hook"
	antigravityMaldrekHookName   = "maldrek-guard"
	antigravityPreToolUseMatcher = "write_file|edit_file|write_to_file|replace_file_content|multi_replace_file_content|run_command|invoke_subagent|swarm|send_message"
	antigravityPreToolUseCommand = "maldrek hooks guard --event PreToolUse --format antigravity"
	antigravityPreInvocationCmd  = "maldrek hooks check-compaction --format antigravity"
	antigravitySessionStartCmd   = "maldrek hooks compact-reminder --event SessionStart --format antigravity --harness antigravity"
	antigravityStopCommand       = "maldrek hooks guard --event Stop --format antigravity"
)

type claudeCanonicalEventSpec struct {
	event   string
	matcher string
	command string
	timeout int
}

type flatCanonicalEventSpec struct {
	event      string
	command    string
	cmdField   string
	timeout    int
	timeoutKey string
	hookType   string
	powershell bool
	showOutput bool
}

type flatHarnessProfile struct {
	topVersion int
	events     []flatCanonicalEventSpec
}

type hermesCanonicalEventSpec struct {
	event      string
	command    string
	failClosed bool
	timeout    int
}

type jsonMapEventSpec struct {
	event      string
	command    string
	hasSpec    func(existing []any) bool
	stripOwned func(existing []any) []any
	buildEntry func() map[string]any
}

var canonicalClaudeEvents = []claudeCanonicalEventSpec{
	{
		event:   GuardEventPreToolUse,
		matcher: "Write|Edit|MultiEdit|NotebookEdit|Bash|Agent|Task|invoke_subagent|SendMessage|send_message",
		command: "maldrek hooks guard --event PreToolUse --format claude",
		timeout: 10,
	},
	{
		event:   GuardEventPostToolUse,
		matcher: "Write|Edit|MultiEdit|NotebookEdit|Agent|Task|invoke_subagent",
		command: "maldrek hooks guard --event PostToolUse --format claude",
		timeout: 15,
	},
	{
		event:   GuardEventPreCompact,
		matcher: "",
		command: "maldrek hooks compact-reminder --event PreCompact --format claude --harness claude",
		timeout: 10,
	},
	{
		event:   GuardEventSessionStart,
		matcher: "",
		command: "maldrek hooks compact-reminder --event SessionStart --format claude --harness claude",
		timeout: 10,
	},
}

var groupedJSONHarnessSpecs = map[string][]claudeCanonicalEventSpec{
	"claude": canonicalClaudeEvents,
	"codex": {
		{
			event:   GuardEventPreToolUse,
			matcher: "Write|Edit|MultiEdit|NotebookEdit|Bash|Agent|Task|invoke_subagent|shell|apply_patch|spawn_agent|SendMessage|send_message",
			command: "maldrek hooks guard --event PreToolUse --format codex",
			timeout: 10,
		},
		{
			event:   GuardEventPostToolUse,
			matcher: "Write|Edit|MultiEdit|NotebookEdit|Agent|Task|invoke_subagent|apply_patch|spawn_agent",
			command: "maldrek hooks guard --event PostToolUse --format codex",
			timeout: 15,
		},
		{
			event:   GuardEventSessionStart,
			matcher: "",
			command: "maldrek hooks compact-reminder --event SessionStart --format codex --harness codex",
			timeout: 10,
		},
		{
			event:   GuardEventStop,
			matcher: "",
			command: "maldrek hooks guard --event Stop --format codex",
			timeout: 10,
		},
	},
	"junie": {
		{
			event:   GuardEventPreToolUse,
			matcher: "Write|Edit|Bash|execute|create_file|update_file|edit_file|Agent|Task|SendMessage|send_message",
			command: "maldrek hooks guard --event PreToolUse --format junie",
			timeout: 10,
		},
		{
			event:   GuardEventPostToolUse,
			matcher: "Write|Edit|create_file|update_file|edit_file|Agent|Task",
			command: "maldrek hooks guard --event PostToolUse --format junie",
			timeout: 15,
		},
		{
			event:   GuardEventStop,
			matcher: "",
			command: "maldrek hooks guard --event Stop --format junie",
			timeout: 10,
		},
	},
	"qwen": {
		{
			event:   GuardEventPreToolUse,
			matcher: "write_file|edit_file|replace|run_shell_command|Bash|Agent|Task|SendMessage|send_message",
			command: "maldrek hooks guard --event PreToolUse --format qwen",
			timeout: 10,
		},
		{
			event:   GuardEventPostToolUse,
			matcher: "write_file|edit_file|replace|Agent|Task",
			command: "maldrek hooks guard --event PostToolUse --format qwen",
			timeout: 15,
		},
		{
			event:   GuardEventPreCompact,
			matcher: "",
			command: "maldrek hooks compact-reminder --event PreCompact --format qwen --harness qwen",
			timeout: 10,
		},
		{
			event:   GuardEventSessionStart,
			matcher: "",
			command: "maldrek hooks compact-reminder --event SessionStart --format qwen --harness qwen",
			timeout: 10,
		},
		{
			event:   GuardEventStop,
			matcher: "",
			command: "maldrek hooks guard --event Stop --format qwen",
			timeout: 10,
		},
	},
	"devin": {
		{
			event:   GuardEventPreToolUse,
			matcher: "Write|Edit|MultiEdit|NotebookEdit|Bash|Agent|Task|invoke_subagent|SendMessage|send_message",
			command: "maldrek hooks guard --event PreToolUse --format devin",
			timeout: 10,
		},
		{
			event:   GuardEventPostToolUse,
			matcher: "Write|Edit|MultiEdit|NotebookEdit|Agent|Task|invoke_subagent",
			command: "maldrek hooks guard --event PostToolUse --format devin",
			timeout: 15,
		},
		{
			event:   GuardEventPreCompact,
			matcher: "",
			command: "maldrek hooks compact-reminder --event PreCompact --format devin --harness devin",
			timeout: 10,
		},
		{
			event:   GuardEventSessionStart,
			matcher: "",
			command: "maldrek hooks compact-reminder --event SessionStart --format devin --harness devin",
			timeout: 10,
		},
		{
			event:   GuardEventStop,
			matcher: "",
			command: "maldrek hooks guard --event Stop --format devin",
			timeout: 10,
		},
	},
	"kiro": {
		{
			event:   GuardEventPreToolUse,
			matcher: "fs_write|execute_bash|Write|Edit|Bash|subagent|Agent|Task|invoke_subagent|use_subagent|delegate_task|run_subagent|call_subagent|create_subagent|SendMessage|send_message",
			command: "maldrek hooks guard --event PreToolUse --format kiro",
			timeout: 10,
		},
		{
			event:   GuardEventPostToolUse,
			matcher: "fs_write|Write|Edit|subagent|Agent|Task|invoke_subagent|use_subagent|delegate_task|run_subagent|call_subagent|create_subagent",
			command: "maldrek hooks guard --event PostToolUse --format kiro",
			timeout: 15,
		},
	},
	"factory": {
		{
			event:   GuardEventPreToolUse,
			matcher: "Write|Edit|MultiEdit|Create|Execute|Bash|Task|Agent|SendMessage|send_message",
			command: "maldrek hooks guard --event PreToolUse --format factory",
			timeout: 10,
		},
		{
			event:   GuardEventPostToolUse,
			matcher: "Write|Edit|MultiEdit|Create|Task|Agent",
			command: "maldrek hooks guard --event PostToolUse --format factory",
			timeout: 15,
		},
		{
			event:   GuardEventPreCompact,
			matcher: "",
			command: "maldrek hooks compact-reminder --event PreCompact --format factory --harness factory",
			timeout: 10,
		},
		{
			event:   GuardEventSessionStart,
			matcher: "",
			command: "maldrek hooks compact-reminder --event SessionStart --format factory --harness factory",
			timeout: 10,
		},
		{
			event:   GuardEventStop,
			matcher: "",
			command: "maldrek hooks guard --event Stop --format factory",
			timeout: 10,
		},
	},
}

var flatJSONHarnessProfiles = map[string]flatHarnessProfile{
	"cursor": {
		topVersion: 1,
		events: []flatCanonicalEventSpec{
			{event: "beforeShellExecution", command: "maldrek hooks guard --event PreToolUse --format cursor", cmdField: "command"},
			{event: "beforeMCPExecution", command: "maldrek hooks guard --event PreToolUse --format cursor", cmdField: "command"},
			{event: "afterFileEdit", command: "maldrek hooks guard --event PostToolUse --format cursor", cmdField: "command"},
			{event: "stop", command: "maldrek hooks guard --event Stop --format cursor", cmdField: "command"},
		},
	},
	"copilot": {
		topVersion: 1,
		events: []flatCanonicalEventSpec{
			{event: "preToolUse", command: "maldrek hooks guard --event PreToolUse --format copilot", cmdField: "bash", hookType: "command", powershell: true, timeout: 10, timeoutKey: "timeoutSec"},
			{event: "postToolUse", command: "maldrek hooks guard --event PostToolUse --format copilot", cmdField: "bash", hookType: "command", powershell: true, timeout: 15, timeoutKey: "timeoutSec"},
			{event: "sessionStart", command: "maldrek hooks compact-reminder --event SessionStart --format copilot --harness copilot", cmdField: "bash", hookType: "command", powershell: true, timeout: 10, timeoutKey: "timeoutSec"},
			{event: "agentStop", command: "maldrek hooks guard --event Stop --format copilot", cmdField: "bash", hookType: "command", powershell: true, timeout: 10, timeoutKey: "timeoutSec"},
			{event: "subagentStop", command: "maldrek hooks guard --event subagentStop --format copilot", cmdField: "bash", hookType: "command", powershell: true, timeout: 10, timeoutKey: "timeoutSec"},
		},
	},
}

var canonicalHermesEvents = []hermesCanonicalEventSpec{
	{
		event:      "pre_tool_call",
		command:    "maldrek hooks guard --event PreToolUse --format hermes",
		failClosed: true,
		timeout:    10,
	},
	{
		event:      "post_tool_call",
		command:    "maldrek hooks guard --event PostToolUse --format hermes",
		failClosed: false,
		timeout:    15,
	},
	{
		event:      "on_session_start",
		command:    "maldrek hooks compact-reminder --event SessionStart --format hermes --harness hermes",
		failClosed: false,
		timeout:    10,
	},
	{
		event:      "subagent_stop",
		command:    "maldrek hooks guard --event subagent_stop --format hermes",
		failClosed: false,
		timeout:    10,
	},
}

var canonicalClineEvents = []string{
	GuardEventPreToolUse,
	GuardEventPostToolUse,
}

func buildCanonicalEventEntry(spec claudeCanonicalEventSpec) map[string]any {
	return map[string]any{
		"matcher": spec.matcher,
		"hooks": []any{
			map[string]any{
				"type":    "command",
				"command": spec.command,
				"timeout": spec.timeout,
			},
		},
	}
}

func buildFlatEventEntry(spec flatCanonicalEventSpec) map[string]any {
	entry := make(map[string]any, 4)
	if spec.hookType != "" {
		entry["type"] = spec.hookType
	}
	field := spec.cmdField
	if field == "" {
		field = "command"
	}
	entry[field] = spec.command
	if spec.powershell {
		entry["powershell"] = spec.command
	}
	if spec.timeout > 0 && spec.timeoutKey != "" {
		entry[spec.timeoutKey] = spec.timeout
	}
	if spec.showOutput {
		entry["show_output"] = true
	}
	return entry
}

// CanonicalClaudeHooksConfig returns a fresh copy of StewardKit's canonical
// Claude Code `"hooks"` map matching `hooks/hooks.json` 1:1 across PreToolUse,
// PostToolUse, PreCompact, and SessionStart.
func CanonicalClaudeHooksConfig() map[string]any {
	hooksMap := make(map[string]any, len(canonicalClaudeEvents))
	for _, spec := range canonicalClaudeEvents {
		hooksMap[spec.event] = []any{buildCanonicalEventEntry(spec)}
	}
	return hooksMap
}

func canonicalAntigravityGuardEntry() map[string]any {
	return map[string]any{
		GuardEventPreToolUse: []any{
			map[string]any{
				"matcher": antigravityPreToolUseMatcher,
				"hooks": []any{
					map[string]any{
						"type":    "command",
						"command": antigravityPreToolUseCommand,
						"timeout": 10,
					},
				},
			},
		},
		GuardEventPreInvocation: []any{
			map[string]any{
				"type":    "command",
				"command": antigravityPreInvocationCmd,
				"timeout": 10,
			},
		},
		GuardEventSessionStart: []any{
			map[string]any{
				"type":    "command",
				"command": antigravitySessionStartCmd,
				"timeout": 10,
			},
		},
		GuardEventStop: []any{
			map[string]any{
				"type":    "command",
				"command": antigravityStopCommand,
				"timeout": 10,
			},
		},
	}
}

// CanonicalAntigravityHooksConfig returns a fresh copy of StewardKit's canonical
// Antigravity root `hooks.json` object matching `hooks.json` 1:1 across
// PreToolUse (grouped), SessionStart (flat), and Stop (flat).
func CanonicalAntigravityHooksConfig() map[string]any {
	return map[string]any{
		antigravityMaldrekHookName: canonicalAntigravityGuardEntry(),
	}
}

func validateHarnessCapability(raw string) (HarnessHookCapability, error) {
	h := strings.ToLower(strings.TrimSpace(raw))
	if h == "" {
		h = "claude"
	}
	if reason, retired := config.RetiredHarnessReason(h); retired {
		return HarnessHookCapability{}, newHooksError("%s", reason)
	}
	h = config.ResolveHarnessAlias(h)
	capEntry, ok := LookupHarnessHookCapability(h)
	if !ok {
		return HarnessHookCapability{}, newHooksError(
			"unsupported harness %q for harness hooks (supported: %s)",
			prescreens.RedactSecretsInText(raw),
			strings.Join(SupportedHookHarnesses(), ", "),
		)
	}
	if capEntry.Status != HarnessHookSupported {
		return HarnessHookCapability{}, newHooksError(
			"harness %q (%s) does not support declarative Maldrek lifecycle hooks (%s): %s",
			prescreens.RedactSecretsInText(capEntry.ID),
			capEntry.DisplayName,
			capEntry.Status,
			capEntry.Rationale,
		)
	}
	return capEntry, nil
}

type resolvedHarnessTarget struct {
	baseDir  string
	segments []string
	fileName string // empty for directory targets (e.g. Cline scripts)
	dirPerm  os.FileMode
	filePerm os.FileMode
}

func (t resolvedHarnessTarget) relFilePath() string {
	parts := make([]string, 0, len(t.segments)+1)
	parts = append(parts, t.segments...)
	if t.fileName != "" {
		parts = append(parts, t.fileName)
	}
	return filepath.Join(parts...)
}

func (t resolvedHarnessTarget) expectedPath() string {
	parts := make([]string, 0, len(t.segments)+2)
	parts = append(parts, t.baseDir)
	parts = append(parts, t.segments...)
	if t.fileName != "" {
		parts = append(parts, t.fileName)
	}
	return filepath.Join(parts...)
}

func rawTrailingSepOrDotLeaf(raw, platform string) bool {
	if raw == "" || raw == "~" {
		return true
	}
	win := isWinPlatform(platform) || runtime.GOOS == "windows"
	if strings.HasSuffix(raw, "/") || (win && strings.HasSuffix(raw, `\`)) {
		return true
	}
	idx := strings.LastIndexByte(raw, '/')
	if win {
		if bIdx := strings.LastIndexByte(raw, '\\'); bIdx > idx {
			idx = bIdx
		}
	}
	leaf := raw[idx+1:]
	return leaf == "" || leaf == "." || leaf == ".."
}

func lookupEnvHomeForPlatform(env map[string]string, platform string) string {
	plat := platform
	if plat == "" {
		plat = runtime.GOOS
	}
	if fsutil.IsWindowsPlatform(plat) {
		if up := strings.TrimSpace(env["USERPROFILE"]); up != "" {
			return up
		}
	}
	if h := strings.TrimSpace(env["HOME"]); h != "" {
		return h
	}
	if fsutil.IsWindowsPlatform(plat) {
		if d, p := strings.TrimSpace(env["HOMEDRIVE"]), strings.TrimSpace(env["HOMEPATH"]); d != "" && p != "" {
			return d + p
		}
	}
	return ""
}

func resolveHomeBaseForOptions(opts HarnessHookOptions) (rawHome, resolvedHome string, err error) {
	rawHome = strings.TrimSpace(opts.HomeDir)
	if rawHome == "" && opts.Env != nil {
		rawHome = lookupEnvHomeForPlatform(opts.Env, opts.Platform)
	}
	if rawHome == "" {
		rawHome, err = os.UserHomeDir()
		if err != nil {
			return "", "", wrapHooksError(err, "unable to determine user home directory: %s", prescreens.RedactSecretsInText(err.Error()))
		}
	}
	expandedHome, err := config.ExpandUserWithEnv(rawHome, opts.Env, opts.Platform)
	if err != nil {
		return "", "", wrapHooksError(err, "unable to expand home directory: %s", prescreens.RedactSecretsInText(err.Error()))
	}
	absHome, err := filepath.Abs(expandedHome)
	if err != nil {
		return "", "", wrapHooksError(err, "invalid home directory %q: %s", prescreens.RedactSecretsInText(rawHome), prescreens.RedactSecretsInText(err.Error()))
	}
	cleaned := filepath.Clean(absHome)
	if resolved, rerr := fsutil.ResolveExistingPrefix(cleaned); rerr == nil {
		return cleaned, resolved, nil
	}
	return cleaned, cleaned, nil
}

func resolveRepoBaseForOptions(repoRoot string) (rawRepo, resolvedRepo string, err error) {
	expandedRepo, err := config.ExpandUser(repoRoot)
	if err != nil {
		return "", "", wrapHooksError(err, "unable to expand repository root: %s", prescreens.RedactSecretsInText(err.Error()))
	}
	absRepo, err := filepath.Abs(expandedRepo)
	if err != nil {
		return "", "", wrapHooksError(err, "invalid repository root %q: %s", prescreens.RedactSecretsInText(repoRoot), prescreens.RedactSecretsInText(err.Error()))
	}
	cleaned := filepath.Clean(absRepo)
	if resolved, rerr := fsutil.ResolveExistingPrefix(cleaned); rerr == nil {
		return cleaned, resolved, nil
	}
	return cleaned, cleaned, nil
}

func resolveHarnessSettingsBase(repoRoot string, opts HarnessHookOptions) (baseDir string, dirPerm, filePerm os.FileMode, err error) {
	if opts.UserLevel {
		_, resolvedHome, herr := resolveHomeBaseForOptions(opts)
		if herr != nil {
			return "", 0, 0, herr
		}
		return resolvedHome, 0o700, 0o600, nil
	}
	_, resolvedRepo, rerr := resolveRepoBaseForOptions(repoRoot)
	if rerr != nil {
		return "", 0, 0, rerr
	}
	return resolvedRepo, 0o755, 0o644, nil
}

func equalCleanHomePath(a, b, platform string) bool {
	ca := filepath.Clean(a)
	cb := filepath.Clean(b)
	plat := platform
	if plat == "" {
		plat = runtime.GOOS
	}
	if fsutil.IsWindowsPlatform(plat) {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

func resolveHermesHomeOverride(opts HarnessHookOptions, resolvedHome string) string {
	var raw string
	if opts.Env != nil {
		raw = strings.TrimSpace(opts.Env["HERMES_HOME"])
	} else {
		raw = strings.TrimSpace(os.Getenv("HERMES_HOME"))
	}
	if raw == "" || strings.ContainsRune(raw, 0) || !filepath.IsAbs(raw) {
		return ""
	}
	cleaned := filepath.Clean(raw)
	if strings.TrimSpace(opts.HomeDir) != "" && resolvedHome != "" {
		resolvedHermes := cleaned
		if r, rerr := fsutil.ResolveExistingPrefix(cleaned); rerr == nil {
			resolvedHermes = r
		}
		if fsutil.IsWithinRoot(resolvedHome, resolvedHermes) {
			return cleaned
		}
		if opts.Env != nil {
			envHome := lookupEnvHomeForPlatform(opts.Env, opts.Platform)
			if envHome == "" {
				return cleaned
			}
			resolvedEnvHome := filepath.Clean(envHome)
			if r, rerr := fsutil.ResolveExistingPrefix(envHome); rerr == nil {
				resolvedEnvHome = r
			}
			if !equalCleanHomePath(resolvedHome, resolvedEnvHome, opts.Platform) {
				return ""
			}
		} else {
			realHome, err := os.UserHomeDir()
			if err != nil {
				return ""
			}
			realHome = filepath.Clean(realHome)
			if r, rerr := fsutil.ResolveExistingPrefix(realHome); rerr == nil {
				realHome = r
			}
			if !strings.EqualFold(filepath.Clean(resolvedHome), realHome) && filepath.Clean(resolvedHome) != realHome {
				return ""
			}
		}
	}
	return cleaned
}

func targetContainsDotGit(t resolvedHarnessTarget) bool {
	if isDotGitRelPath(t.baseDir) || isDotGitSegment(t.fileName) {
		return true
	}
	for _, seg := range t.segments {
		if isDotGitSegment(seg) {
			return true
		}
	}
	dirAbs := targetDirAbs(t)
	resolved, err := fsutil.ResolveExistingPrefix(dirAbs)
	return err == nil && isDotGitRelPath(resolved)
}

func buildResolvedTargetFromPath(fullPath string, isScript bool, dirPerm, filePerm os.FileMode) (resolvedHarnessTarget, error) {
	cleaned := filepath.Clean(fullPath)
	if isScript {
		return resolvedHarnessTarget{
			baseDir:  cleaned,
			segments: nil,
			dirPerm:  dirPerm,
			filePerm: dirPerm,
		}, nil
	}
	fileName := filepath.Base(cleaned)
	if fileName == "" || fileName == "." || fileName == ".." {
		return resolvedHarnessTarget{}, newHooksError("invalid settings file path %q", prescreens.RedactSecretsInText(fullPath))
	}
	return resolvedHarnessTarget{
		baseDir:  filepath.Dir(cleaned),
		segments: nil,
		fileName: fileName,
		dirPerm:  dirPerm,
		filePerm: filePerm,
	}, nil
}

func resolveCustomHarnessTarget(capEntry HarnessHookCapability, repoRoot, customPath string, opts HarnessHookOptions) (resolvedHarnessTarget, error) {
	if strings.ContainsRune(customPath, 0) {
		return resolvedHarnessTarget{}, newHooksError("invalid custom settings path containing NUL byte")
	}
	if isDotGitRelPath(customPath) {
		return resolvedHarnessTarget{}, newHooksError(
			"invalid settings path %q: targeting .git control directories is forbidden",
			prescreens.RedactSecretsInText(customPath),
		)
	}
	isScript := capEntry.ConfigKind == "script"
	if !isScript && rawTrailingSepOrDotLeaf(customPath, opts.Platform) {
		return resolvedHarnessTarget{}, newHooksError("invalid settings file path %q", prescreens.RedactSecretsInText(customPath))
	}

	dirPerm, filePerm := os.FileMode(0o755), os.FileMode(0o644)
	if opts.UserLevel {
		dirPerm, filePerm = 0o700, 0o600
	}

	var expanded string
	if customPath == "~" || strings.HasPrefix(customPath, "~/") || strings.HasPrefix(customPath, `~\`) {
		_, resolvedHome, err := resolveHomeBaseForOptions(opts)
		if err != nil {
			return resolvedHarnessTarget{}, err
		}
		if customPath == "~" {
			expanded = resolvedHome
		} else {
			rel := customPath[2:]
			if strings.HasPrefix(customPath, `~\`) {
				rel = strings.ReplaceAll(rel, `\`, "/")
			}
			expanded = filepath.Join(resolvedHome, filepath.FromSlash(rel))
		}
	} else if !fsutil.IsAnchoredPath(customPath) {
		base, _, _, err := resolveHarnessSettingsBase(repoRoot, opts)
		if err != nil {
			return resolvedHarnessTarget{}, err
		}
		expanded = filepath.Join(base, customPath)
	} else {
		absPath, err := filepath.Abs(customPath)
		if err != nil {
			return resolvedHarnessTarget{}, wrapHooksError(err, "invalid settings path %q: %s", prescreens.RedactSecretsInText(customPath), prescreens.RedactSecretsInText(err.Error()))
		}
		expanded = absPath
	}

	target, err := buildResolvedTargetFromPath(expanded, isScript, dirPerm, filePerm)
	if err != nil {
		return resolvedHarnessTarget{}, err
	}
	if targetContainsDotGit(target) {
		return resolvedHarnessTarget{}, newHooksError(
			"invalid settings path %q: resolved target enters .git control directory",
			prescreens.RedactSecretsInText(customPath),
		)
	}
	return target, nil
}

func resolveHarnessTarget(capEntry HarnessHookCapability, repoRoot string, opts HarnessHookOptions) (resolvedHarnessTarget, error) {
	target, err := resolveHarnessTargetInner(capEntry, repoRoot, opts)
	if err != nil {
		return resolvedHarnessTarget{}, err
	}
	if targetContainsDotGit(target) {
		return resolvedHarnessTarget{}, newHooksError(
			"invalid settings target for harness %q: resolved target enters .git control directory",
			prescreens.RedactSecretsInText(capEntry.ID),
		)
	}
	return target, nil
}

func resolveHarnessTargetInner(capEntry HarnessHookCapability, repoRoot string, opts HarnessHookOptions) (resolvedHarnessTarget, error) {
	if customPath := strings.TrimSpace(opts.SettingsPath); customPath != "" {
		return resolveCustomHarnessTarget(capEntry, repoRoot, customPath, opts)
	}

	if capEntry.ID == "copilot" && opts.UserLevel {
		return resolvedHarnessTarget{}, newHooksError(
			"GitHub Copilot hooks are repository-scoped under .github/hooks/*.json (no user-level settings path; omit --user or pass --settings for a custom path)",
		)
	}

	baseDir, dirPerm, filePerm, err := resolveHarnessSettingsBase(repoRoot, opts)
	if err != nil {
		return resolvedHarnessTarget{}, err
	}

	if capEntry.ID == "hermes" && opts.UserLevel {
		if hermesHome := resolveHermesHomeOverride(opts, baseDir); hermesHome != "" {
			return resolvedHarnessTarget{
				baseDir:  hermesHome,
				segments: nil,
				fileName: "config.yaml",
				dirPerm:  dirPerm,
				filePerm: filePerm,
			}, nil
		}
	}

	if opts.UserLevel && (capEntry.ID == "opencode" || capEntry.ID == "amp" || capEntry.ID == "devin") {
		if paths, rerr := harnesses.ResolvePaths(capEntry.ID, config.ResolveOptions{
			HomeDir:  opts.HomeDir,
			Env:      opts.Env,
			Platform: opts.Platform,
		}); rerr == nil && strings.TrimSpace(paths.GlobalDir) != "" {
			cfgBase := filepath.Dir(filepath.Clean(paths.GlobalDir))
			if capEntry.ID == "devin" {
				return resolvedHarnessTarget{
					baseDir:  cfgBase,
					segments: nil,
					fileName: "hooks.v1.json",
					dirPerm:  dirPerm,
					filePerm: filePerm,
				}, nil
			}
			return resolvedHarnessTarget{
				baseDir:  cfgBase,
				segments: []string{"plugins"},
				fileName: "maldrek.ts",
				dirPerm:  dirPerm,
				filePerm: filePerm,
			}, nil
		}
	}

	rel := capEntry.RepoPathRel
	if opts.UserLevel {
		rel = capEntry.UserPathRel
	}
	if rel == "" {
		return resolvedHarnessTarget{}, newHooksError(
			"harness %q does not define a default settings path for user=%v (pass --settings for a custom path)",
			prescreens.RedactSecretsInText(capEntry.ID),
			opts.UserLevel,
		)
	}
	parts := strings.Split(rel, "/")
	dirSegments := parts[:len(parts)-1]
	fileName := parts[len(parts)-1]
	effectiveFilePerm := filePerm
	if capEntry.ConfigKind == "script" {
		dirSegments = parts
		fileName = ""
		effectiveFilePerm = dirPerm
	}
	return resolvedHarnessTarget{
		baseDir:  baseDir,
		segments: dirSegments,
		fileName: fileName,
		dirPerm:  dirPerm,
		filePerm: effectiveFilePerm,
	}, nil
}

func targetDirAbs(target resolvedHarnessTarget) string {
	if len(target.segments) == 0 {
		return target.baseDir
	}
	parts := make([]string, 0, len(target.segments)+1)
	parts = append(parts, target.baseDir)
	parts = append(parts, target.segments...)
	return filepath.Join(parts...)
}

func ensureVerifiedHarnessDirAbs(target resolvedHarnessTarget, dirLabel string) (string, error) {
	dirAbs := targetDirAbs(target)
	if err := os.MkdirAll(dirAbs, target.dirPerm); err != nil {
		return "", wrapHooksError(
			err,
			"unable to prepare %s %q: %s",
			dirLabel,
			prescreens.RedactSecretsInText(dirAbs),
			prescreens.RedactSecretsInText(err.Error()),
		)
	}
	return dirAbs, nil
}

func readExistingHarnessRaw(
	target resolvedHarnessTarget,
	_ string,
	fileLabel string,
) (raw string, settingsPath string, exists bool, err error) {
	fullPath := target.expectedPath()
	content, readErr := fsutil.ReadRegularUTF8Bounded(fullPath, MaxHookSettingsBytes)
	if readErr != nil {
		if errors.Is(readErr, os.ErrNotExist) {
			return "", fullPath, false, nil
		}
		return "", fullPath, false, wrapHooksError(
			readErr,
			"unable to read %s %q: %s",
			fileLabel,
			prescreens.RedactSecretsInText(fullPath),
			prescreens.RedactSecretsInText(readErr.Error()),
		)
	}
	return content, fullPath, true, nil
}

func readExistingHarnessJSON(
	target resolvedHarnessTarget,
	dirLabel, fileLabel string,
) (doc map[string]any, settingsPath string, exists bool, err error) {
	raw, fullPath, exists, err := readExistingHarnessRaw(target, dirLabel, fileLabel)
	if err != nil || !exists {
		return nil, fullPath, exists, err
	}

	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return map[string]any{}, fullPath, true, nil
	}
	var parsed map[string]any
	if jerr := json.Unmarshal([]byte(trimmed), &parsed); jerr != nil {
		return nil, fullPath, true, wrapHooksError(
			jerr,
			"invalid JSON in %s %q: %s",
			fileLabel,
			prescreens.RedactSecretsInText(fullPath),
			prescreens.RedactSecretsInText(jerr.Error()),
		)
	}
	if parsed == nil {
		return nil, fullPath, true, newHooksError("%s %q must be a JSON object", fileLabel, prescreens.RedactSecretsInText(fullPath))
	}
	return parsed, fullPath, true, nil
}

func writeHarnessTargetAtomic(target resolvedHarnessTarget, data []byte, dirLabel, fileLabel string) (string, error) {
	dirAbs, err := ensureVerifiedHarnessDirAbs(target, dirLabel)
	if err != nil {
		return "", err
	}

	fullPath := filepath.Join(dirAbs, target.fileName)
	if werr := fsutil.WriteFileAtomic(fullPath, data, target.filePerm); werr != nil {
		return "", wrapHooksError(
			werr,
			"unable to write %s %q: %s",
			fileLabel,
			prescreens.RedactSecretsInText(fullPath),
			prescreens.RedactSecretsInText(werr.Error()),
		)
	}
	return fullPath, nil
}

func isStewardKitHookCommand(cmd string) bool {
	trimmed := strings.TrimSpace(cmd)
	return strings.HasPrefix(trimmed, maldrekHookCmdPrefix) || strings.HasPrefix(trimmed, legacyHookCmdPrefix)
}

func stripStewardKitEntriesFromEventList(existing []any) []any {
	out := make([]any, 0, len(existing)+1)
	for _, rawEntry := range existing {
		entryMap, ok := rawEntry.(map[string]any)
		if !ok {
			out = append(out, rawEntry)
			continue
		}
		hooksSlice, hasHooks := entryMap["hooks"].([]any)
		if !hasHooks {
			out = append(out, rawEntry)
			continue
		}
		keptHooks := make([]any, 0, len(hooksSlice))
		hadStewardKit := false
		for _, rawHook := range hooksSlice {
			hookMap, ok := rawHook.(map[string]any)
			if !ok {
				keptHooks = append(keptHooks, rawHook)
				continue
			}
			if cmdStr, ok := hookMap["command"].(string); ok && isStewardKitHookCommand(cmdStr) {
				hadStewardKit = true
				continue
			}
			keptHooks = append(keptHooks, rawHook)
		}
		if hadStewardKit {
			if len(keptHooks) == 0 {
				continue
			}
			cloned := make(map[string]any, len(entryMap))
			for k, v := range entryMap {
				cloned[k] = v
			}
			cloned["hooks"] = keptHooks
			out = append(out, cloned)
			continue
		}
		out = append(out, rawEntry)
	}
	return out
}

func stripStewardKitEntriesFromFlatEventList(existing []any, cmdField string) []any {
	out := make([]any, 0, len(existing)+1)
	for _, rawEntry := range existing {
		entryMap, ok := rawEntry.(map[string]any)
		if !ok {
			out = append(out, rawEntry)
			continue
		}
		if cmdField != "" {
			if cmdStr, ok := entryMap[cmdField].(string); ok && isStewardKitHookCommand(cmdStr) {
				continue
			}
		}
		if cmdStr, ok := entryMap["command"].(string); ok && isStewardKitHookCommand(cmdStr) {
			continue
		}
		out = append(out, rawEntry)
	}
	return out
}

func eventHasCanonicalSpec(existing []any, spec claudeCanonicalEventSpec) bool {
	for _, rawEntry := range existing {
		entryMap, ok := rawEntry.(map[string]any)
		if !ok {
			continue
		}
		matcher, _ := entryMap["matcher"].(string)
		if matcher != spec.matcher {
			continue
		}
		hooksSlice, ok := entryMap["hooks"].([]any)
		if !ok {
			continue
		}
		for _, rawHook := range hooksSlice {
			hookMap, ok := rawHook.(map[string]any)
			if !ok {
				continue
			}
			hookType, _ := hookMap["type"].(string)
			cmdStr, _ := hookMap["command"].(string)
			if hookType == "command" && strings.TrimSpace(cmdStr) == spec.command {
				return true
			}
		}
	}
	return false
}

func flatEventHasSpec(existing []any, spec flatCanonicalEventSpec) bool {
	field := spec.cmdField
	if field == "" {
		field = "command"
	}
	for _, rawEntry := range existing {
		m, ok := rawEntry.(map[string]any)
		if !ok {
			continue
		}
		if spec.hookType != "" {
			hookType, _ := m["type"].(string)
			if hookType != spec.hookType {
				continue
			}
		}
		cmdStr, _ := m[field].(string)
		if strings.TrimSpace(cmdStr) != spec.command {
			continue
		}
		if spec.powershell {
			psStr, _ := m["powershell"].(string)
			if strings.TrimSpace(psStr) != spec.command {
				continue
			}
		}
		return true
	}
	return false
}

func groupedJSONEventSpecs(specs []claudeCanonicalEventSpec) []jsonMapEventSpec {
	out := make([]jsonMapEventSpec, len(specs))
	for i, s := range specs {
		spec := s
		out[i] = jsonMapEventSpec{
			event:      spec.event,
			command:    spec.command,
			hasSpec:    func(existing []any) bool { return eventHasCanonicalSpec(existing, spec) },
			stripOwned: stripStewardKitEntriesFromEventList,
			buildEntry: func() map[string]any { return buildCanonicalEventEntry(spec) },
		}
	}
	return out
}

func flatJSONEventSpecs(profile flatHarnessProfile) []jsonMapEventSpec {
	out := make([]jsonMapEventSpec, len(profile.events))
	for i, s := range profile.events {
		spec := s
		out[i] = jsonMapEventSpec{
			event:   spec.event,
			command: spec.command,
			hasSpec: func(existing []any) bool { return flatEventHasSpec(existing, spec) },
			stripOwned: func(existing []any) []any {
				return stripStewardKitEntriesFromFlatEventList(existing, spec.cmdField)
			},
			buildEntry: func() map[string]any { return buildFlatEventEntry(spec) },
		}
	}
	return out
}

func evaluateJSONHooksMapDrift(settings map[string]any, specs []jsonMapEventSpec, hooksOwnerLabel string) (presentEvents []string, issues []string) {
	presentEvents = []string{}
	issues = []string{}
	rawHooks, ok := settings["hooks"]
	if !ok || rawHooks == nil {
		for _, spec := range specs {
			issues = append(issues, fmt.Sprintf("missing Maldrek hook for event %s", spec.event))
		}
		return presentEvents, issues
	}
	hooksMap, ok := rawHooks.(map[string]any)
	if !ok {
		return presentEvents, []string{fmt.Sprintf(`"hooks" field in %s must be a JSON object`, hooksOwnerLabel)}
	}
	for _, spec := range specs {
		rawList, exists := hooksMap[spec.event]
		if !exists {
			issues = append(issues, fmt.Sprintf("missing Maldrek hook for event %s", spec.event))
			continue
		}
		list, ok := rawList.([]any)
		if !ok {
			issues = append(issues, fmt.Sprintf("hook entry for event %s is not a JSON array", spec.event))
			continue
		}
		if spec.hasSpec(list) {
			presentEvents = append(presentEvents, spec.event)
		} else {
			issues = append(issues, fmt.Sprintf("event %s is missing canonical Maldrek command (%s)", spec.event, spec.command))
		}
	}
	return presentEvents, issues
}

func marshalPrettyJSONNoEscape(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func installJSONHooksMap(
	capEntry HarnessHookCapability,
	mode string,
	target resolvedHarnessTarget,
	specs []jsonMapEventSpec,
	topVersion int,
	fileLabel, encodeLabel string,
	dryRun bool,
) (*HarnessHookResult, error) {
	dirLabel := capEntry.DisplayName + " hooks directory"
	existing, settingsPath, exists, err := readExistingHarnessJSON(target, dirLabel, fileLabel)
	if err != nil {
		return nil, err
	}

	eventNames := make([]string, 0, len(specs))
	for _, spec := range specs {
		eventNames = append(eventNames, spec.event)
	}

	if exists {
		present, issues := evaluateJSONHooksMapDrift(existing, specs, fileLabel)
		if len(issues) == 0 && len(present) == len(specs) {
			return &HarnessHookResult{
				OK:           true,
				Mode:         mode,
				Harness:      capEntry.ID,
				SettingsPath: settingsPath,
				Action:       HarnessActionUpToDate,
				Events:       slices.Clone(eventNames),
				Issues:       []string{},
			}, nil
		}
	}

	doc := make(map[string]any, len(existing)+2)
	for k, v := range existing {
		doc[k] = v
	}
	if topVersion > 0 {
		if _, hasVer := doc["version"]; !hasVer {
			doc["version"] = topVersion
		}
	}

	var hooksMap map[string]any
	if rawHooks, ok := doc["hooks"]; ok && rawHooks != nil {
		hm, ok := rawHooks.(map[string]any)
		if !ok {
			return nil, newHooksError(`existing "hooks" key in %q is not a JSON object`, prescreens.RedactSecretsInText(settingsPath))
		}
		hooksMap = make(map[string]any, len(hm)+len(specs))
		for k, v := range hm {
			hooksMap[k] = v
		}
	} else {
		hooksMap = make(map[string]any, len(specs))
	}

	for _, spec := range specs {
		var currentList []any
		if rawList, ok := hooksMap[spec.event]; ok && rawList != nil {
			lst, ok := rawList.([]any)
			if !ok {
				return nil, newHooksError(
					"existing hooks.%s in %q is not a JSON array",
					spec.event,
					prescreens.RedactSecretsInText(settingsPath),
				)
			}
			currentList = lst
		}
		cleaned := spec.stripOwned(currentList)
		cleaned = append(cleaned, spec.buildEntry())
		hooksMap[spec.event] = cleaned
	}
	doc["hooks"] = hooksMap

	encoded, err := marshalPrettyJSONNoEscape(doc)
	if err != nil {
		return nil, wrapHooksError(err, "unable to encode %s JSON: %s", encodeLabel, prescreens.RedactSecretsInText(err.Error()))
	}

	fullPath := settingsPath
	if !dryRun {
		var werr error
		fullPath, werr = writeHarnessTargetAtomic(target, encoded, dirLabel, fileLabel)
		if werr != nil {
			return nil, werr
		}
	}

	return &HarnessHookResult{
		OK:           true,
		Mode:         mode,
		Harness:      capEntry.ID,
		SettingsPath: fullPath,
		Action:       HarnessActionInstalled,
		Events:       eventNames,
		Issues:       []string{},
	}, nil
}

func checkJSONHarnessHooks(
	harnessID, mode string,
	target resolvedHarnessTarget,
	dirLabel, fileLabel, missingFileLabel string,
	evalDrift func(map[string]any) ([]string, []string),
) (*HarnessHookResult, error) {
	existing, settingsPath, exists, err := readExistingHarnessJSON(target, dirLabel, fileLabel)
	if err != nil {
		if exists {
			return &HarnessHookResult{
				OK:           false,
				Mode:         mode,
				Harness:      harnessID,
				SettingsPath: settingsPath,
				Action:       HarnessActionDrifted,
				Events:       []string{},
				Issues:       []string{prescreens.RedactSecretsInText(err.Error())},
			}, nil
		}
		return nil, err
	}
	if !exists {
		return &HarnessHookResult{
			OK:           false,
			Mode:         mode,
			Harness:      harnessID,
			SettingsPath: settingsPath,
			Action:       HarnessActionMissing,
			Events:       []string{},
			Issues:       []string{fmt.Sprintf("%s not found: %s", missingFileLabel, prescreens.RedactSecretsInText(settingsPath))},
		}, nil
	}

	presentEvents, issues := evalDrift(existing)
	if len(issues) == 0 {
		return &HarnessHookResult{
			OK:           true,
			Mode:         mode,
			Harness:      harnessID,
			SettingsPath: settingsPath,
			Action:       HarnessActionUpToDate,
			Events:       presentEvents,
			Issues:       []string{},
		}, nil
	}

	return &HarnessHookResult{
		OK:           false,
		Mode:         mode,
		Harness:      harnessID,
		SettingsPath: settingsPath,
		Action:       HarnessActionDrifted,
		Events:       presentEvents,
		Issues:       issues,
	}, nil
}

// InstallHarnessHooks merges StewardKit's canonical lifecycle hook entries into
// the selected coding harness configuration (15 supported harnesses across JSON,
// YAML, executable wrapper scripts, and TypeScript plugins) while preserving all existing user
// settings, comments, and non-StewardKit hook entries verbatim. Rejects
// not_applicable harnesses and config.ModeExcluded fail-closed.
func InstallHarnessHooks(
	ctx context.Context,
	repoRoot string,
	opts HarnessHookOptions,
) (*HarnessHookResult, error) {
	resolveOpts := config.ResolveOptions{
		HomeDir:  opts.HomeDir,
		Env:      opts.Env,
		Platform: opts.Platform,
	}
	providedCfg := opts.Config
	if providedCfg == nil && strings.TrimSpace(repoRoot) == "" {
		providedCfg = defaultGlobalConfig()
	}
	ctx, cfg, err := prepareMutatingHookConfig(ctx, repoRoot, providedCfg, resolveOpts, true)
	if err != nil {
		return nil, err
	}

	capEntry, err := validateHarnessCapability(opts.Harness)
	if err != nil {
		return nil, err
	}

	target, err := resolveHarnessTarget(capEntry, repoRoot, opts)
	if err != nil {
		return nil, err
	}

	switch {
	case capEntry.ID == "antigravity":
		if opts.UserLevel && strings.TrimSpace(opts.SettingsPath) == "" {
			if pluginHooksPath, upToDate := antigravityPluginHooksUpToDate(opts); upToDate {
				if _, _, derr := DeduplicateAntigravityUserHooks(opts.HomeDir, opts.Env, opts.Platform, opts.DryRun); derr != nil {
					return nil, derr
				}
				return &HarnessHookResult{
					OK:           true,
					Mode:         cfg.Mode,
					Harness:      "antigravity",
					SettingsPath: pluginHooksPath,
					Action:       HarnessActionUpToDate,
					Events:       allAntigravityEvents(),
					Issues:       []string{},
				}, nil
			}
		}
		return installAntigravityHooks(cfg.Mode, target, opts.DryRun)
	case capEntry.ID == "hermes":
		return installHermesYAMLHooks(capEntry, cfg.Mode, target, opts.DryRun)
	case capEntry.ID == "cline":
		return installClineScriptHooks(capEntry, cfg.Mode, target, opts.DryRun)
	case capEntry.ConfigKind == "plugin":
		return installPluginHooks(capEntry, cfg.Mode, target, opts.DryRun)
	case groupedJSONHarnessSpecs[capEntry.ID] != nil:
		fileLabel := capEntry.DisplayName + " settings"
		return installJSONHooksMap(
			capEntry,
			cfg.Mode,
			target,
			groupedJSONEventSpecs(groupedJSONHarnessSpecs[capEntry.ID]),
			0,
			fileLabel,
			fileLabel,
			opts.DryRun,
		)
	default:
		if profile, ok := flatJSONHarnessProfiles[capEntry.ID]; ok {
			return installJSONHooksMap(
				capEntry,
				cfg.Mode,
				target,
				flatJSONEventSpecs(profile),
				profile.topVersion,
				capEntry.DisplayName+" hooks config",
				capEntry.DisplayName+" hooks",
				opts.DryRun,
			)
		}
		return nil, newHooksError("no installer registered for harness %q", prescreens.RedactSecretsInText(capEntry.ID))
	}
}

// CheckHarnessHooks verifies that all required StewardKit lifecycle hook entries
// for the selected coding harness are present, valid, and up-to-date. Rejects
// not_applicable harnesses fail-closed and honors config.ModeExcluded cleanly.
func CheckHarnessHooks(
	ctx context.Context,
	repoRoot string,
	opts HarnessHookOptions,
) (*HarnessHookResult, error) {
	capEntry, err := validateHarnessCapability(opts.Harness)
	if err != nil {
		return nil, err
	}

	resolveOpts := config.ResolveOptions{
		HomeDir:  opts.HomeDir,
		Env:      opts.Env,
		Platform: opts.Platform,
	}
	providedCfg := opts.Config
	if providedCfg == nil && strings.TrimSpace(repoRoot) == "" {
		providedCfg = defaultGlobalConfig()
	}
	ctx, cfg, excluded, err := prepareHookConfig(ctx, repoRoot, providedCfg, resolveOpts, true)
	if err != nil {
		return nil, err
	}
	if excluded {
		return &HarnessHookResult{
			OK:      true,
			Mode:    config.ModeExcluded,
			Harness: capEntry.ID,
			Action:  HarnessActionExcluded,
			Events:  []string{},
			Issues:  []string{},
		}, nil
	}

	target, err := resolveHarnessTarget(capEntry, repoRoot, opts)
	if err != nil {
		return nil, err
	}

	switch {
	case capEntry.ID == "antigravity":
		if opts.UserLevel && strings.TrimSpace(opts.SettingsPath) == "" {
			if pluginHooksPath, upToDate := antigravityPluginHooksUpToDate(opts); upToDate {
				hasDup, userHooksPath, derr := DeduplicateAntigravityUserHooks(opts.HomeDir, opts.Env, opts.Platform, true)
				if derr != nil {
					return nil, derr
				}
				if hasDup {
					return &HarnessHookResult{
						OK:           false,
						Mode:         cfg.Mode,
						Harness:      "antigravity",
						SettingsPath: userHooksPath,
						Action:       HarnessActionDrifted,
						Events:       allAntigravityEvents(),
						Issues: []string{
							fmt.Sprintf(
								"duplicate %q hook group present in %s alongside managed plugin hooks %s (run 'maldrek hooks harness install --harness antigravity --user' to deduplicate)",
								prescreens.RedactSecretsInText(antigravityMaldrekHookName),
								prescreens.RedactSecretsInText(userHooksPath),
								prescreens.RedactSecretsInText(pluginHooksPath),
							),
						},
					}, nil
				}
				return &HarnessHookResult{
					OK:           true,
					Mode:         cfg.Mode,
					Harness:      "antigravity",
					SettingsPath: pluginHooksPath,
					Action:       HarnessActionUpToDate,
					Events:       allAntigravityEvents(),
					Issues:       []string{},
				}, nil
			}
		}
		return checkJSONHarnessHooks(
			"antigravity",
			cfg.Mode,
			target,
			"Antigravity hooks directory",
			"Antigravity hooks",
			"Antigravity hooks file",
			evaluateAntigravityHooksDrift,
		)
	case capEntry.ID == "hermes":
		return checkHermesYAMLHooks(capEntry, cfg.Mode, target)
	case capEntry.ID == "cline":
		return checkClineScriptHooks(capEntry, cfg.Mode, target)
	case capEntry.ConfigKind == "plugin":
		return checkPluginHooks(capEntry, cfg.Mode, target)
	case groupedJSONHarnessSpecs[capEntry.ID] != nil:
		specs := groupedJSONEventSpecs(groupedJSONHarnessSpecs[capEntry.ID])
		fileLabel := capEntry.DisplayName + " settings"
		return checkJSONHarnessHooks(
			capEntry.ID,
			cfg.Mode,
			target,
			capEntry.DisplayName+" hooks directory",
			fileLabel,
			capEntry.DisplayName+" settings file",
			func(existing map[string]any) ([]string, []string) {
				return evaluateJSONHooksMapDrift(existing, specs, fileLabel)
			},
		)
	default:
		if profile, ok := flatJSONHarnessProfiles[capEntry.ID]; ok {
			specs := flatJSONEventSpecs(profile)
			fileLabel := capEntry.DisplayName + " hooks config"
			return checkJSONHarnessHooks(
				capEntry.ID,
				cfg.Mode,
				target,
				capEntry.DisplayName+" hooks directory",
				fileLabel,
				capEntry.DisplayName+" hooks file",
				func(existing map[string]any) ([]string, []string) {
					return evaluateJSONHooksMapDrift(existing, specs, fileLabel)
				},
			)
		}
		return nil, newHooksError("no checker registered for harness %q", prescreens.RedactSecretsInText(capEntry.ID))
	}
}

// --- Antigravity JSON Engine ---

func flatEventHasCommand(list []any, wantCmd string) bool {
	for _, rawEntry := range list {
		m, ok := rawEntry.(map[string]any)
		if !ok {
			continue
		}
		hookType, _ := m["type"].(string)
		cmdStr, _ := m["command"].(string)
		if hookType == "command" && strings.TrimSpace(cmdStr) == wantCmd {
			return true
		}
	}
	return false
}

func allAntigravityEvents() []string {
	return []string{GuardEventPreToolUse, GuardEventPreInvocation, GuardEventSessionStart, GuardEventStop}
}

func antigravityPluginHooksUpToDate(opts HarnessHookOptions) (string, bool) {
	spec, ok := harnesses.Lookup("antigravity")
	if !ok {
		return "", false
	}
	paths, err := harnesses.ResolveSpecPaths(spec, config.ResolveOptions{
		HomeDir:  opts.HomeDir,
		Env:      opts.Env,
		Platform: opts.Platform,
	})
	if err != nil || strings.TrimSpace(paths.GlobalDir) == "" {
		return "", false
	}
	pluginTarget := resolvedHarnessTarget{
		baseDir:  filepath.Clean(paths.GlobalDir),
		fileName: "hooks.json",
		dirPerm:  0o700,
		filePerm: 0o600,
	}
	doc, fullPath, exists, rerr := readExistingHarnessJSON(pluginTarget, "Antigravity plugin directory", "Antigravity plugin hooks")
	if rerr != nil || !exists || doc == nil {
		return "", false
	}
	present, issues := evaluateAntigravityHooksDrift(doc)
	if len(issues) > 0 || len(present) != len(allAntigravityEvents()) {
		return "", false
	}
	return fullPath, true
}

// DeduplicateAntigravityUserHooks removes only Maldrek-owned hook groups
// (`maldrek-guard` and legacy `stewardkit-guard`) from the user-level
// Antigravity hooks.json when the plugin hooks.json is canonical, preserving
// all custom user hook groups verbatim.
func DeduplicateAntigravityUserHooks(
	homeDir string,
	env map[string]string,
	platform string,
	dryRun bool,
) (deduplicated bool, userHooksPath string, err error) {
	capEntry, ok := LookupHarnessHookCapability("antigravity")
	if !ok {
		return false, "", newHooksError("antigravity harness capability not registered")
	}
	target, err := resolveHarnessTarget(capEntry, "", HarnessHookOptions{
		Harness:   "antigravity",
		UserLevel: true,
		HomeDir:   homeDir,
		Env:       env,
		Platform:  platform,
	})
	if err != nil {
		return false, "", err
	}
	existing, settingsPath, exists, err := readExistingHarnessJSON(target, "Antigravity hooks directory", "Antigravity hooks")
	if err != nil {
		return false, settingsPath, err
	}
	if !exists || existing == nil {
		return false, settingsPath, nil
	}
	_, hasCurrent := existing[antigravityMaldrekHookName]
	_, hasLegacy := existing[legacyAntigravityHookName]
	if !hasCurrent && !hasLegacy {
		return false, settingsPath, nil
	}
	if dryRun {
		return true, settingsPath, nil
	}
	cleaned := make(map[string]any, len(existing))
	for k, v := range existing {
		if k == antigravityMaldrekHookName || k == legacyAntigravityHookName {
			continue
		}
		cleaned[k] = v
	}
	encoded, err := marshalPrettyJSONNoEscape(cleaned)
	if err != nil {
		return false, settingsPath, wrapHooksError(err, "unable to encode Antigravity hooks JSON: %s", prescreens.RedactSecretsInText(err.Error()))
	}
	fullPath, werr := writeHarnessTargetAtomic(target, encoded, "Antigravity hooks directory", "Antigravity hooks")
	if werr != nil {
		return false, settingsPath, werr
	}
	return true, fullPath, nil
}

func evaluateAntigravityHooksDrift(doc map[string]any) (presentEvents []string, issues []string) {
	presentEvents = []string{}
	issues = []string{}
	rawEntry, exists := doc[antigravityMaldrekHookName]
	if !exists || rawEntry == nil {
		return presentEvents, []string{
			fmt.Sprintf("missing %q hook group in Antigravity hooks.json", prescreens.RedactSecretsInText(antigravityMaldrekHookName)),
		}
	}
	guardMap, ok := rawEntry.(map[string]any)
	if !ok {
		return presentEvents, []string{
			fmt.Sprintf("%q entry in Antigravity hooks.json must be a JSON object", prescreens.RedactSecretsInText(antigravityMaldrekHookName)),
		}
	}

	preSpec := claudeCanonicalEventSpec{
		event:   GuardEventPreToolUse,
		matcher: antigravityPreToolUseMatcher,
		command: antigravityPreToolUseCommand,
		timeout: 10,
	}
	if preList, ok := guardMap[GuardEventPreToolUse].([]any); ok && eventHasCanonicalSpec(preList, preSpec) {
		presentEvents = append(presentEvents, GuardEventPreToolUse)
	} else {
		issues = append(issues, fmt.Sprintf("event %s is missing canonical Maldrek command (%s)", GuardEventPreToolUse, antigravityPreToolUseCommand))
	}

	flatChecks := []struct {
		event string
		cmd   string
	}{
		{GuardEventPreInvocation, antigravityPreInvocationCmd},
		{GuardEventSessionStart, antigravitySessionStartCmd},
		{GuardEventStop, antigravityStopCommand},
	}
	for _, fc := range flatChecks {
		if list, ok := guardMap[fc.event].([]any); ok && flatEventHasCommand(list, fc.cmd) {
			presentEvents = append(presentEvents, fc.event)
		} else {
			issues = append(issues, fmt.Sprintf("event %s is missing canonical Maldrek command (%s)", fc.event, fc.cmd))
		}
	}
	return presentEvents, issues
}

func installAntigravityHooks(mode string, target resolvedHarnessTarget, dryRun bool) (*HarnessHookResult, error) {
	existing, settingsPath, exists, err := readExistingHarnessJSON(target, "Antigravity hooks directory", "Antigravity hooks")
	if err != nil {
		return nil, err
	}

	allEvents := allAntigravityEvents()
	if exists {
		present, issues := evaluateAntigravityHooksDrift(existing)
		if len(issues) == 0 && len(present) == len(allEvents) {
			return &HarnessHookResult{
				OK:           true,
				Mode:         mode,
				Harness:      "antigravity",
				SettingsPath: settingsPath,
				Action:       HarnessActionUpToDate,
				Events:       allEvents,
				Issues:       []string{},
			}, nil
		}
	}

	merged := make(map[string]any, len(existing)+1)
	for k, v := range existing {
		merged[k] = v
	}
	delete(merged, legacyAntigravityHookName)
	merged[antigravityMaldrekHookName] = canonicalAntigravityGuardEntry()

	encoded, err := marshalPrettyJSONNoEscape(merged)
	if err != nil {
		return nil, wrapHooksError(err, "unable to encode Antigravity hooks JSON: %s", prescreens.RedactSecretsInText(err.Error()))
	}

	fullPath := settingsPath
	if !dryRun {
		var werr error
		fullPath, werr = writeHarnessTargetAtomic(target, encoded, "Antigravity hooks directory", "Antigravity hooks")
		if werr != nil {
			return nil, werr
		}
	}

	return &HarnessHookResult{
		OK:           true,
		Mode:         mode,
		Harness:      "antigravity",
		SettingsPath: fullPath,
		Action:       HarnessActionInstalled,
		Events:       allEvents,
		Issues:       []string{},
	}, nil
}

// --- Hermes YAML Engine (go.yaml.in/yaml/v4 surgical yaml.Node merge) ---

func findYAMLMapValue(m *yaml.Node, key string) (*yaml.Node, int) {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil, -1
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Kind == yaml.ScalarNode && m.Content[i].Value == key {
			return m.Content[i+1], i + 1
		}
	}
	return nil, -1
}

func parseHermesYAMLDoc(raw, fullPath string) (*yaml.Node, *yaml.Node, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		rootMap := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		doc := &yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{rootMap}}
		return doc, rootMap, nil
	}

	dec := yaml.NewDecoder(strings.NewReader(raw))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		if errors.Is(err, io.EOF) {
			rootMap := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			emptyDoc := &yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{rootMap}}
			return emptyDoc, rootMap, nil
		}
		return nil, nil, wrapHooksError(
			err,
			"invalid YAML in Hermes config %q: %s",
			prescreens.RedactSecretsInText(fullPath),
			prescreens.RedactSecretsInText(err.Error()),
		)
	}
	var extra yaml.Node
	if extraErr := dec.Decode(&extra); !errors.Is(extraErr, io.EOF) {
		if extraErr == nil {
			return nil, nil, newHooksError(
				"Hermes config %q contains multiple YAML documents; only a single mapping document is allowed",
				prescreens.RedactSecretsInText(fullPath),
			)
		}
		return nil, nil, wrapHooksError(
			extraErr,
			"invalid YAML in Hermes config %q: %s",
			prescreens.RedactSecretsInText(fullPath),
			prescreens.RedactSecretsInText(extraErr.Error()),
		)
	}

	if doc.Kind == 0 || len(doc.Content) == 0 {
		rootMap := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		doc = yaml.Node{Kind: yaml.DocumentNode, HeadComment: doc.HeadComment, Content: []*yaml.Node{rootMap}}
		return &doc, rootMap, nil
	}
	root := doc.Content[0]
	if root.Kind == yaml.ScalarNode && root.Tag == "!!null" {
		root.Kind = yaml.MappingNode
		root.Tag = "!!map"
		root.Value = ""
		return &doc, root, nil
	}
	if root.Kind != yaml.MappingNode {
		return nil, nil, newHooksError("Hermes config %q must be a YAML mapping", prescreens.RedactSecretsInText(fullPath))
	}
	return &doc, root, nil
}

func yamlItemCommand(item *yaml.Node) (string, bool) {
	if item == nil || item.Kind != yaml.MappingNode {
		return "", false
	}
	cmdNode, _ := findYAMLMapValue(item, "command")
	if cmdNode == nil || cmdNode.Kind != yaml.ScalarNode || cmdNode.Tag != "!!str" {
		return "", false
	}
	return strings.TrimSpace(cmdNode.Value), true
}

func hermesSeqHasSpec(seq *yaml.Node, spec hermesCanonicalEventSpec) bool {
	if seq == nil || seq.Kind != yaml.SequenceNode {
		return false
	}
	for _, item := range seq.Content {
		cmd, ok := yamlItemCommand(item)
		if !ok || cmd != spec.command {
			continue
		}
		if spec.failClosed {
			fcNode, _ := findYAMLMapValue(item, "fail_closed")
			if fcNode == nil || fcNode.Kind != yaml.ScalarNode || fcNode.Tag != "!!bool" || !strings.EqualFold(strings.TrimSpace(fcNode.Value), "true") {
				continue
			}
		}
		return true
	}
	return false
}

func evaluateHermesYAMLDrift(root *yaml.Node) (presentEvents []string, issues []string) {
	presentEvents = []string{}
	issues = []string{}
	hooksNode, _ := findYAMLMapValue(root, "hooks")
	if hooksNode == nil || (hooksNode.Kind == yaml.ScalarNode && hooksNode.Tag == "!!null") {
		for _, spec := range canonicalHermesEvents {
			issues = append(issues, fmt.Sprintf("missing Maldrek hook for event %s", spec.event))
		}
		return presentEvents, issues
	}
	if hooksNode.Kind != yaml.MappingNode {
		return presentEvents, []string{`"hooks" field in Hermes config must be a YAML mapping`}
	}
	for _, spec := range canonicalHermesEvents {
		evNode, _ := findYAMLMapValue(hooksNode, spec.event)
		if evNode == nil {
			issues = append(issues, fmt.Sprintf("missing Maldrek hook for event %s", spec.event))
			continue
		}
		if evNode.Kind != yaml.SequenceNode {
			issues = append(issues, fmt.Sprintf("hook entry for event %s is not a YAML sequence", spec.event))
			continue
		}
		if hermesSeqHasSpec(evNode, spec) {
			presentEvents = append(presentEvents, spec.event)
		} else {
			if spec.failClosed {
				issues = append(issues, fmt.Sprintf("event %s is missing canonical Maldrek command (%s with fail_closed: true)", spec.event, spec.command))
			} else {
				issues = append(issues, fmt.Sprintf("event %s is missing canonical Maldrek command (%s)", spec.event, spec.command))
			}
		}
	}
	return presentEvents, issues
}

func buildHermesYAMLHookNode(spec hermesCanonicalEventSpec) *yaml.Node {
	content := []*yaml.Node{
		{Kind: yaml.ScalarNode, Tag: "!!str", Value: "command"},
		{Kind: yaml.ScalarNode, Tag: "!!str", Value: spec.command},
	}
	if spec.failClosed {
		content = append(content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "fail_closed"},
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: "true"},
		)
	}
	if spec.timeout > 0 {
		content = append(content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "timeout"},
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: fmt.Sprintf("%d", spec.timeout)},
		)
	}
	return &yaml.Node{
		Kind:    yaml.MappingNode,
		Tag:     "!!map",
		Content: content,
	}
}

func encodeYAMLNode(doc *yaml.Node) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		_ = enc.Close()
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func installHermesYAMLHooks(
	capEntry HarnessHookCapability,
	mode string,
	target resolvedHarnessTarget,
	dryRun bool,
) (*HarnessHookResult, error) {
	raw, settingsPath, exists, err := readExistingHarnessRaw(target, "Hermes config directory", "Hermes config")
	if err != nil {
		return nil, err
	}

	doc, root, err := parseHermesYAMLDoc(raw, settingsPath)
	if err != nil {
		return nil, err
	}

	eventNames := make([]string, 0, len(canonicalHermesEvents))
	for _, spec := range canonicalHermesEvents {
		eventNames = append(eventNames, spec.event)
	}

	if exists {
		present, issues := evaluateHermesYAMLDrift(root)
		if len(issues) == 0 && len(present) == len(canonicalHermesEvents) {
			return &HarnessHookResult{
				OK:           true,
				Mode:         mode,
				Harness:      capEntry.ID,
				SettingsPath: settingsPath,
				Action:       HarnessActionUpToDate,
				Events:       eventNames,
				Issues:       []string{},
			}, nil
		}
	}

	hooksNode, hooksIdx := findYAMLMapValue(root, "hooks")
	if hooksNode == nil {
		hooksNode = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		root.Content = append(root.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "hooks"},
			hooksNode,
		)
	} else if hooksNode.Kind == yaml.ScalarNode && hooksNode.Tag == "!!null" {
		hooksNode = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		root.Content[hooksIdx] = hooksNode
	} else if hooksNode.Kind != yaml.MappingNode {
		return nil, newHooksError(`existing "hooks" key in %q is not a YAML mapping`, prescreens.RedactSecretsInText(settingsPath))
	}

	for _, spec := range canonicalHermesEvents {
		evNode, evIdx := findYAMLMapValue(hooksNode, spec.event)
		if evNode == nil {
			evNode = &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
			hooksNode.Content = append(hooksNode.Content,
				&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: spec.event},
				evNode,
			)
		} else if evNode.Kind == yaml.ScalarNode && evNode.Tag == "!!null" {
			evNode = &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
			hooksNode.Content[evIdx] = evNode
		} else if evNode.Kind != yaml.SequenceNode {
			return nil, newHooksError(
				"existing hooks.%s in %q is not a YAML sequence",
				spec.event,
				prescreens.RedactSecretsInText(settingsPath),
			)
		}

		kept := make([]*yaml.Node, 0, len(evNode.Content)+1)
		for _, item := range evNode.Content {
			if cmd, ok := yamlItemCommand(item); ok && isStewardKitHookCommand(cmd) {
				continue
			}
			kept = append(kept, item)
		}
		kept = append(kept, buildHermesYAMLHookNode(spec))
		evNode.Content = kept
	}

	encoded, err := encodeYAMLNode(doc)
	if err != nil {
		return nil, wrapHooksError(err, "unable to encode Hermes config YAML: %s", prescreens.RedactSecretsInText(err.Error()))
	}

	fullPath := settingsPath
	if !dryRun {
		var werr error
		fullPath, werr = writeHarnessTargetAtomic(target, encoded, "Hermes config directory", "Hermes config")
		if werr != nil {
			return nil, werr
		}
	}

	return &HarnessHookResult{
		OK:           true,
		Mode:         mode,
		Harness:      capEntry.ID,
		SettingsPath: fullPath,
		Action:       HarnessActionInstalled,
		Events:       eventNames,
		Issues:       []string{},
	}, nil
}

func checkHermesYAMLHooks(
	capEntry HarnessHookCapability,
	mode string,
	target resolvedHarnessTarget,
) (*HarnessHookResult, error) {
	raw, settingsPath, exists, err := readExistingHarnessRaw(target, "Hermes config directory", "Hermes config")
	if err != nil {
		return nil, err
	}
	if !exists {
		return &HarnessHookResult{
			OK:           false,
			Mode:         mode,
			Harness:      capEntry.ID,
			SettingsPath: settingsPath,
			Action:       HarnessActionMissing,
			Events:       []string{},
			Issues:       []string{fmt.Sprintf("Hermes config file not found: %s", prescreens.RedactSecretsInText(settingsPath))},
		}, nil
	}

	_, root, parseErr := parseHermesYAMLDoc(raw, settingsPath)
	if parseErr != nil {
		return &HarnessHookResult{
			OK:           false,
			Mode:         mode,
			Harness:      capEntry.ID,
			SettingsPath: settingsPath,
			Action:       HarnessActionDrifted,
			Events:       []string{},
			Issues:       []string{prescreens.RedactSecretsInText(parseErr.Error())},
		}, nil
	}

	presentEvents, issues := evaluateHermesYAMLDrift(root)
	if len(issues) == 0 {
		return &HarnessHookResult{
			OK:           true,
			Mode:         mode,
			Harness:      capEntry.ID,
			SettingsPath: settingsPath,
			Action:       HarnessActionUpToDate,
			Events:       presentEvents,
			Issues:       []string{},
		}, nil
	}

	return &HarnessHookResult{
		OK:           false,
		Mode:         mode,
		Harness:      capEntry.ID,
		SettingsPath: settingsPath,
		Action:       HarnessActionDrifted,
		Events:       presentEvents,
		Issues:       issues,
	}, nil
}

// --- Cline Executable Wrapper Script Engine ---

func clineCanonicalScript(event string) string {
	return fmt.Sprintf("#!/usr/bin/env bash\n%s\nexec maldrek hooks guard --event %s --format cline\n", clineManagedHookSentinel, event)
}

func hasExactLine(content, want string) bool {
	for _, line := range strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) == want {
			return true
		}
	}
	return false
}

func installClineScriptHooks(
	capEntry HarnessHookCapability,
	mode string,
	target resolvedHarnessTarget,
	dryRun bool,
) (*HarnessHookResult, error) {
	scriptPerm := target.dirPerm
	if scriptPerm == 0 {
		scriptPerm = 0o755
	}

	// Pre-validate all existing scripts BEFORE mutating any file so we never
	// partially clobber or leave a half-installed directory.
	dirAbs := targetDirAbs(target)
	_, statErr := os.Stat(dirAbs)
	dirExists := statErr == nil
	if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return nil, wrapHooksError(statErr, "unable to inspect Cline hooks directory %q: %s", prescreens.RedactSecretsInText(dirAbs), prescreens.RedactSecretsInText(statErr.Error()))
	}
	allUpToDate := dirExists
	if dirExists {
		for _, ev := range canonicalClineEvents {
			scriptPath := filepath.Join(dirAbs, ev)
			info, lerr := os.Lstat(scriptPath)
			if lerr != nil {
				if errors.Is(lerr, os.ErrNotExist) {
					allUpToDate = false
					continue
				}
				return nil, wrapHooksError(lerr, "unable to inspect Cline hook script %q: %s", prescreens.RedactSecretsInText(scriptPath), prescreens.RedactSecretsInText(lerr.Error()))
			}
			if fsutil.IsInfoSymlinkOrJunction(info) || !info.Mode().IsRegular() {
				return nil, newHooksError("Cline hook script %q is a symlink or non-regular file", prescreens.RedactSecretsInText(scriptPath))
			}
			existing, rerr := fsutil.ReadRegularUTF8Bounded(scriptPath, MaxHookSettingsBytes)
			if rerr != nil {
				return nil, wrapHooksError(rerr, "unable to read Cline hook script %q: %s", prescreens.RedactSecretsInText(scriptPath), prescreens.RedactSecretsInText(rerr.Error()))
			}
			if !hasExactLine(existing, clineManagedHookSentinel) && !hasExactLine(existing, legacyClineManagedHookSentinel) {
				return nil, newHooksError(
					"refusing to overwrite unmanaged Cline hook script %q (missing %q sentinel)",
					prescreens.RedactSecretsInText(scriptPath),
					prescreens.RedactSecretsInText(clineManagedHookSentinel),
				)
			}
			want := clineCanonicalScript(ev)
			if existing != want || (runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0) {
				allUpToDate = false
			}
		}
		if allUpToDate {
			return &HarnessHookResult{
				OK:           true,
				Mode:         mode,
				Harness:      capEntry.ID,
				SettingsPath: dirAbs,
				Action:       HarnessActionUpToDate,
				Events:       slices.Clone(canonicalClineEvents),
				Issues:       []string{},
			}, nil
		}
	}

	if dryRun {
		return &HarnessHookResult{
			OK:           true,
			Mode:         mode,
			Harness:      capEntry.ID,
			SettingsPath: dirAbs,
			Action:       HarnessActionInstalled,
			Events:       slices.Clone(canonicalClineEvents),
			Issues:       []string{},
		}, nil
	}

	ensuredAbs, err := ensureVerifiedHarnessDirAbs(target, "Cline hooks directory")
	if err != nil {
		return nil, err
	}

	for _, ev := range canonicalClineEvents {
		scriptPath := filepath.Join(ensuredAbs, ev)
		if werr := fsutil.WriteFileAtomic(scriptPath, []byte(clineCanonicalScript(ev)), scriptPerm); werr != nil {
			return nil, wrapHooksError(werr, "unable to write Cline hook script %q: %s", prescreens.RedactSecretsInText(scriptPath), prescreens.RedactSecretsInText(werr.Error()))
		}
	}

	return &HarnessHookResult{
		OK:           true,
		Mode:         mode,
		Harness:      capEntry.ID,
		SettingsPath: ensuredAbs,
		Action:       HarnessActionInstalled,
		Events:       slices.Clone(canonicalClineEvents),
		Issues:       []string{},
	}, nil
}

func checkClineScriptHooks(
	capEntry HarnessHookCapability,
	mode string,
	target resolvedHarnessTarget,
) (*HarnessHookResult, error) {
	dirAbs := targetDirAbs(target)
	if _, statErr := os.Stat(dirAbs); statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			return &HarnessHookResult{
				OK:           false,
				Mode:         mode,
				Harness:      capEntry.ID,
				SettingsPath: dirAbs,
				Action:       HarnessActionMissing,
				Events:       []string{},
				Issues:       []string{fmt.Sprintf("Cline hooks directory not found: %s", prescreens.RedactSecretsInText(dirAbs))},
			}, nil
		}
		return nil, wrapHooksError(statErr, "unable to inspect Cline hooks directory %q: %s", prescreens.RedactSecretsInText(dirAbs), prescreens.RedactSecretsInText(statErr.Error()))
	}

	presentEvents := []string{}
	issues := []string{}
	missingCount := 0
	for _, ev := range canonicalClineEvents {
		scriptPath := filepath.Join(dirAbs, ev)
		info, lerr := os.Lstat(scriptPath)
		if lerr != nil {
			if errors.Is(lerr, os.ErrNotExist) {
				missingCount++
				issues = append(issues, fmt.Sprintf("missing Cline hook script for event %s (%s)", ev, prescreens.RedactSecretsInText(scriptPath)))
				continue
			}
			return nil, wrapHooksError(lerr, "unable to inspect Cline hook script %q: %s", prescreens.RedactSecretsInText(scriptPath), prescreens.RedactSecretsInText(lerr.Error()))
		}
		if fsutil.IsInfoSymlinkOrJunction(info) || !info.Mode().IsRegular() {
			return nil, newHooksError("Cline hook script %q is a symlink or non-regular file", prescreens.RedactSecretsInText(scriptPath))
		}
		content, rerr := fsutil.ReadRegularUTF8Bounded(scriptPath, MaxHookSettingsBytes)
		if rerr != nil {
			return nil, wrapHooksError(rerr, "unable to read Cline hook script %q: %s", prescreens.RedactSecretsInText(scriptPath), prescreens.RedactSecretsInText(rerr.Error()))
		}
		wantCmd := fmt.Sprintf("exec maldrek hooks guard --event %s --format cline", ev)
		hasSentinel := hasExactLine(content, clineManagedHookSentinel)
		hasCmd := hasExactLine(content, wantCmd)
		evOK := true
		if !hasSentinel {
			issues = append(issues, fmt.Sprintf("Cline hook script %s is missing managed sentinel (%s)", ev, clineManagedHookSentinel))
			evOK = false
		}
		if !hasCmd {
			issues = append(issues, fmt.Sprintf("Cline hook script %s is missing canonical Maldrek command (%s)", ev, wantCmd))
			evOK = false
		}
		if hasSentinel && hasCmd && content != clineCanonicalScript(ev) {
			issues = append(issues, fmt.Sprintf("Cline hook script %s content drifted from canonical Maldrek wrapper (%s)", ev, prescreens.RedactSecretsInText(scriptPath)))
			evOK = false
		}
		if runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0 {
			issues = append(issues, fmt.Sprintf("Cline hook script %s is not executable (%s)", ev, prescreens.RedactSecretsInText(scriptPath)))
			evOK = false
		}
		if evOK {
			presentEvents = append(presentEvents, ev)
		}
	}

	if len(issues) == 0 {
		return &HarnessHookResult{
			OK:           true,
			Mode:         mode,
			Harness:      capEntry.ID,
			SettingsPath: dirAbs,
			Action:       HarnessActionUpToDate,
			Events:       presentEvents,
			Issues:       []string{},
		}, nil
	}

	action := HarnessActionDrifted
	if missingCount == len(canonicalClineEvents) {
		action = HarnessActionMissing
	}
	return &HarnessHookResult{
		OK:           false,
		Mode:         mode,
		Harness:      capEntry.ID,
		SettingsPath: dirAbs,
		Action:       action,
		Events:       presentEvents,
		Issues:       issues,
	}, nil
}

func isStewardKitGuardHookCommand(cmd string) bool {
	trimmed := strings.TrimSpace(cmd)
	return strings.HasPrefix(trimmed, "maldrek hooks guard") || strings.HasPrefix(trimmed, "stewardkit hooks guard")
}

func groupedMatcherCoversSubagentSpawn(rawMatcher any) bool {
	if rawMatcher == nil {
		return true
	}
	str, ok := rawMatcher.(string)
	if !ok {
		return false
	}
	m := strings.TrimSpace(str)
	if m == "" || m == "*" {
		return true
	}
	for _, part := range strings.Split(m, "|") {
		tok := strings.TrimSpace(part)
		tok = strings.TrimPrefix(tok, "^")
		tok = strings.TrimSuffix(tok, "$")
		tok = strings.TrimPrefix(tok, "(")
		tok = strings.TrimSuffix(tok, ")")
		if subagentSpawnTools[strings.ToLower(strings.TrimSpace(tok))] {
			return true
		}
	}
	return false
}

func hookListHasStewardKitGuard(rawList any, grouped bool) bool {
	list, ok := rawList.([]any)
	if !ok {
		return false
	}
	for _, rawEntry := range list {
		entryMap, ok := rawEntry.(map[string]any)
		if !ok {
			continue
		}
		if grouped {
			if !groupedMatcherCoversSubagentSpawn(entryMap["matcher"]) {
				continue
			}
			hooksSlice, ok := entryMap["hooks"].([]any)
			if !ok {
				continue
			}
			for _, rawHook := range hooksSlice {
				hookMap, ok := rawHook.(map[string]any)
				if !ok {
					continue
				}
				if cmdStr, ok := hookMap["command"].(string); ok && isStewardKitGuardHookCommand(cmdStr) {
					return true
				}
			}
			continue
		}
		for _, field := range []string{"command", "bash", "powershell"} {
			if cmdStr, ok := entryMap[field].(string); ok && isStewardKitGuardHookCommand(cmdStr) {
				return true
			}
		}
	}
	return false
}

func targetHasStewardKitPreToolGuard(capEntry HarnessHookCapability, target resolvedHarnessTarget, preToolEvent string) bool {
	switch capEntry.ConfigKind {
	case "json":
		doc, _, exists, err := readExistingHarnessJSON(target, capEntry.DisplayName+" hooks directory", capEntry.DisplayName+" hooks")
		if err != nil || !exists || doc == nil {
			return false
		}
		if capEntry.ID == "antigravity" {
			guardMap, ok := doc[antigravityMaldrekHookName].(map[string]any)
			if !ok {
				guardMap, ok = doc[legacyAntigravityHookName].(map[string]any)
			}
			if !ok {
				return false
			}
			return hookListHasStewardKitGuard(guardMap[preToolEvent], true)
		}
		hooksMap, ok := doc["hooks"].(map[string]any)
		if !ok {
			return false
		}
		_, isGrouped := groupedJSONHarnessSpecs[capEntry.ID]
		return hookListHasStewardKitGuard(hooksMap[preToolEvent], isGrouped)
	case "yaml":
		raw, settingsPath, exists, err := readExistingHarnessRaw(target, capEntry.DisplayName+" config directory", capEntry.DisplayName+" config")
		if err != nil || !exists {
			return false
		}
		_, root, parseErr := parseHermesYAMLDoc(raw, settingsPath)
		if parseErr != nil || root == nil {
			return false
		}
		hooksNode, _ := findYAMLMapValue(root, "hooks")
		if hooksNode == nil || hooksNode.Kind != yaml.MappingNode {
			return false
		}
		evNode, _ := findYAMLMapValue(hooksNode, preToolEvent)
		if evNode == nil || evNode.Kind != yaml.SequenceNode {
			return false
		}
		for _, item := range evNode.Content {
			if cmd, ok := yamlItemCommand(item); ok && isStewardKitGuardHookCommand(cmd) {
				return true
			}
		}
		return false
	case "script":
		scriptPath := filepath.Join(targetDirAbs(target), preToolEvent)
		info, lerr := os.Lstat(scriptPath)
		if lerr != nil || fsutil.IsInfoSymlinkOrJunction(info) || !info.Mode().IsRegular() {
			return false
		}
		content, rerr := fsutil.ReadRegularUTF8Bounded(scriptPath, MaxHookSettingsBytes)
		if rerr != nil {
			return false
		}
		return strings.Contains(content, "maldrek hooks guard") || strings.Contains(content, "stewardkit hooks guard")
	case "plugin":
		return pluginTargetHasMaldrekGuard(target)
	default:
		return false
	}
}

// HasInstalledSubagentSpawnHook performs a read-only scan across repo and user
// hook targets for all subagent-spawn-capable harnesses derived from the
// canonical 17-harness HarnessHookRegistry(). Returns true iff at least one
// target contains a StewardKit `hooks guard` entry under its pre-tool event.
// Never mutates or creates directories/files on disk.
func HasInstalledSubagentSpawnHook(repoRoot, homeDir string, env map[string]string, platform string) bool {
	baseOpts := HarnessHookOptions{
		HomeDir:  homeDir,
		Env:      env,
		Platform: platform,
	}
	for _, capEntry := range HarnessHookRegistry() {
		ev := SubagentSpawnPreToolEvent(capEntry)
		if ev == "" {
			continue
		}
		if strings.TrimSpace(repoRoot) != "" && capEntry.RepoPathRel != "" {
			repoOpts := baseOpts
			repoOpts.UserLevel = false
			if target, err := resolveHarnessTarget(capEntry, repoRoot, repoOpts); err == nil {
				if targetHasStewardKitPreToolGuard(capEntry, target, ev) {
					return true
				}
			}
		}
		if capEntry.UserPathRel != "" {
			userOpts := baseOpts
			userOpts.UserLevel = true
			if target, err := resolveHarnessTarget(capEntry, repoRoot, userOpts); err == nil {
				if targetHasStewardKitPreToolGuard(capEntry, target, ev) {
					return true
				}
			}
		}
		if capEntry.ID == "antigravity" {
			if spec, ok := harnesses.Lookup("antigravity"); ok {
				if paths, err := harnesses.ResolveSpecPaths(spec, config.ResolveOptions{
					HomeDir:  homeDir,
					Env:      env,
					Platform: platform,
				}); err == nil && strings.TrimSpace(paths.GlobalDir) != "" {
					pluginTarget := resolvedHarnessTarget{
						baseDir:  filepath.Clean(paths.GlobalDir),
						fileName: "hooks.json",
						dirPerm:  0o700,
						filePerm: 0o600,
					}
					if targetHasStewardKitPreToolGuard(capEntry, pluginTarget, ev) {
						return true
					}
				}
			}
		}
	}
	return false
}
