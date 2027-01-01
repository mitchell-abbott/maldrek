package hooks

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/mitchell-abbott/maldrek/v3/internal/fsutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
)

const tsPluginManagedHookSentinel = "// maldrek:managed-hook"

func sortedToolSetKeys(maps ...map[string]bool) []string {
	seen := make(map[string]bool)
	var out []string
	for _, m := range maps {
		for k, enabled := range m {
			if !enabled {
				continue
			}
			norm := strings.ToLower(strings.TrimSpace(k))
			if norm == "" || seen[norm] {
				continue
			}
			seen[norm] = true
			out = append(out, norm)
		}
	}
	slices.Sort(out)
	return out
}

func renderTSToolSetLiteral(keys []string) string {
	var b strings.Builder
	b.WriteString("new Set<string>([\n")
	for _, k := range keys {
		b.WriteString("  ")
		b.WriteString(strconv.Quote(k))
		b.WriteString(",\n")
	}
	b.WriteString("])")
	return b.String()
}

func buildTSPluginRuntimePrelude(includePostTool bool) string {
	var b strings.Builder
	b.WriteString("// maldrek:managed-hook\n")
	b.WriteString("import { Buffer } from \"node:buffer\";\n")
	b.WriteString("import { spawnSync } from \"node:child_process\";\n\n")
	b.WriteString("const TIMEOUT_MS = 10_000;\n")
	b.WriteString("const MAX_BUFFER = 1024 * 1024;\n")
	b.WriteString("const PRE_TOOL_GUARDED = ")
	b.WriteString(renderTSToolSetLiteral(sortedToolSetKeys(fileWriteTools, shellExecTools, subagentSpawnTools, subagentMessageTools)))
	b.WriteString(";\n")
	if includePostTool {
		b.WriteString("const POST_TOOL_GUARDED = ")
		b.WriteString(renderTSToolSetLiteral(sortedToolSetKeys(fileWriteTools, subagentSpawnTools)))
		b.WriteString(";\n")
		b.WriteString("const SUBAGENT_SPAWN_TOOLS = ")
		b.WriteString(renderTSToolSetLiteral(sortedToolSetKeys(subagentSpawnTools)))
		b.WriteString(";\n")
		b.WriteString(`const MAX_TOOL_RESPONSE_CHARS = 256 * 1024;
const MAX_TOOL_RESPONSE_DEPTH = 8;

function boundToolResponse(resp: unknown): string | null {
  if (resp == null) return null;
  const seen = new WeakSet<object>();
  const chunks: string[] = [];
  let total = 0;
  const visit = (val: unknown, depth: number): void => {
    if (total >= MAX_TOOL_RESPONSE_CHARS || depth > MAX_TOOL_RESPONSE_DEPTH || val == null) return;
    if (typeof val === "string") {
      if (val.length === 0) return;
      const sep = chunks.length > 0 ? 1 : 0;
      const remaining = MAX_TOOL_RESPONSE_CHARS - total - sep;
      if (remaining <= 0) {
        total = MAX_TOOL_RESPONSE_CHARS;
        return;
      }
      const slice = val.length > remaining ? val.slice(0, remaining) : val;
      chunks.push(slice);
      total += sep + slice.length;
      return;
    }
    if (typeof val !== "object") return;
    if (seen.has(val)) return;
    seen.add(val);
    if (Array.isArray(val)) {
      for (const item of val) {
        visit(item, depth + 1);
        if (total >= MAX_TOOL_RESPONSE_CHARS) break;
      }
      return;
    }
    for (const v of Object.values(val as Record<string, unknown>)) {
      visit(v, depth + 1);
      if (total >= MAX_TOOL_RESPONSE_CHARS) break;
    }
  };
  visit(resp, 0);
  return chunks.length > 0 ? chunks.join("\n") : null;
}
`)
	}
	b.WriteString(`
function runMaldrek(args: string[], payload: Record<string, unknown>, cwd: string) {
  let input: string;
  try {
    input = JSON.stringify(payload);
  } catch {
    return { blocked: false, reason: "", stdout: "" };
  }
  if (typeof input !== "string" || input.length > MAX_BUFFER || Buffer.byteLength(input, "utf8") > MAX_BUFFER) {
    return { blocked: false, reason: "", stdout: "" };
  }
  const res = spawnSync("maldrek", args, {
    cwd,
    input,
    encoding: "utf8",
    timeout: TIMEOUT_MS,
    maxBuffer: MAX_BUFFER,
    windowsHide: true,
  });
  if (res.error) {
    return { blocked: false, reason: "", stdout: "" };
  }
  const stdout = typeof res.stdout === "string" ? res.stdout : "";
  const stderr = typeof res.stderr === "string" ? res.stderr.trim() : "";
  if (res.status === 2) {
    let reason = "";
    try {
      const parsed = JSON.parse(stdout);
      if (parsed && typeof parsed.reason === "string") reason = parsed.reason;
    } catch {}
    return { blocked: true, reason: reason || stderr || "Blocked by Maldrek hook guardrail.", stdout };
  }
  return { blocked: false, reason: "", stdout };
}

function extractReminder(stdout: string): string {
  try {
    const parsed = JSON.parse(stdout);
    if (parsed && typeof parsed.reminder_markdown === "string" && parsed.reminder_markdown.trim()) {
      return parsed.reminder_markdown;
    }
    if (parsed && typeof parsed.additionalContext === "string" && parsed.additionalContext.trim()) {
      return parsed.additionalContext;
    }
  } catch {}
  return "";
}
`)
	return b.String()
}

const opencodePluginBody = `
export const MaldrekPlugin = async ({ directory, worktree }: { directory?: string; worktree?: string }) => {
  const cwd = worktree || directory || process.cwd();
  return {
    "tool.execute.before": async (input: any, output: any) => {
      const toolName = String(input?.tool ?? "");
      const toolLower = toolName.trim().toLowerCase();
      if (!PRE_TOOL_GUARDED.has(toolLower)) return;
      const res = runMaldrek(
        ["hooks", "guard", "--event", "PreToolUse", "--format", "opencode"],
        {
          hook_event_name: "PreToolUse",
          tool_name: toolName,
          tool_call_id: String(input?.callID ?? ""),
          tool_input: output?.args && typeof output.args === "object" ? output.args : {},
          session_id: String(input?.sessionID ?? ""),
          cwd,
        },
        cwd,
      );
      if (res.blocked) throw new Error(res.reason);
    },
    "tool.execute.after": async (input: any, output: any) => {
      const toolName = String(input?.tool ?? "");
      const toolLower = toolName.trim().toLowerCase();
      if (!POST_TOOL_GUARDED.has(toolLower)) return;
      runMaldrek(
        ["hooks", "guard", "--event", "PostToolUse", "--format", "opencode"],
        {
          hook_event_name: "PostToolUse",
          tool_name: toolName,
          tool_call_id: String(input?.callID ?? ""),
          tool_input: input?.args && typeof input.args === "object" ? input.args : {},
          tool_response: SUBAGENT_SPAWN_TOOLS.has(toolLower) ? boundToolResponse(output?.output ?? output ?? null) : null,
          session_id: String(input?.sessionID ?? ""),
          cwd,
        },
        cwd,
      );
    },
    "experimental.session.compacting": async (input: any, output: any) => {
      const res = runMaldrek(
        ["hooks", "compact-reminder", "--event", "PreCompact", "--harness", "opencode", "--format", "opencode"],
        { hook_event_name: "PreCompact", session_id: String(input?.sessionID ?? ""), cwd },
        cwd,
      );
      const msg = extractReminder(res.stdout);
      if (msg && output && Array.isArray(output.context)) output.context.push(msg);
    },
    event: async ({ event }: { event?: any }) => {
      if (event?.type !== "session.created") return;
      const sessionId = String(event?.properties?.info?.id ?? event?.properties?.sessionID ?? "");
      runMaldrek(
        ["hooks", "compact-reminder", "--event", "SessionStart", "--harness", "opencode", "--format", "opencode"],
        { hook_event_name: "SessionStart", session_id: sessionId, cwd },
        cwd,
      );
    },
  };
};
`

const piPluginBody = `
export default function (pi: any) {
  let pendingReminder = "";
  const fetchReminder = (eventName: string, ctx: any) => {
    const cwd = String(ctx?.cwd || process.cwd());
    const sessionId = String(ctx?.sessionManager?.getSessionId?.() ?? "");
    const res = runMaldrek(
      ["hooks", "compact-reminder", "--event", eventName, "--harness", "pi", "--format", "pi"],
      { hook_event_name: eventName, session_id: sessionId, cwd },
      cwd,
    );
    const msg = extractReminder(res.stdout);
    if (msg) pendingReminder = msg;
  };
  pi.on("tool_call", (event: any, ctx: any) => {
    const toolName = String(event?.toolName ?? "");
    const toolLower = toolName.trim().toLowerCase();
    if (!PRE_TOOL_GUARDED.has(toolLower)) return undefined;
    const cwd = String(ctx?.cwd || process.cwd());
    const sessionId = String(ctx?.sessionManager?.getSessionId?.() ?? "");
    const res = runMaldrek(
      ["hooks", "guard", "--event", "PreToolUse", "--format", "pi"],
      {
        hook_event_name: "PreToolUse",
        tool_name: toolName,
        tool_call_id: String(event?.toolCallId ?? ""),
        tool_input: event?.input && typeof event.input === "object" ? event.input : {},
        session_id: sessionId,
        cwd,
      },
      cwd,
    );
    if (res.blocked) return { block: true, reason: res.reason };
    return undefined;
  });
  pi.on("session_start", (_event: any, ctx: any) => { fetchReminder("SessionStart", ctx); });
  pi.on("session_before_compact", (_event: any, ctx: any) => { fetchReminder("PreCompact", ctx); });
  pi.on("before_agent_start", (event: any) => {
    if (!pendingReminder || !event || typeof event !== "object") return;
    const msg = pendingReminder;
    pendingReminder = "";
    if (!event.systemPromptOptions || typeof event.systemPromptOptions !== "object") {
      event.systemPromptOptions = {};
    }
    const existing = typeof event.systemPromptOptions.additionalContext === "string"
      ? event.systemPromptOptions.additionalContext : "";
    event.systemPromptOptions.additionalContext = existing ? ` + "`${existing}\\n\\n${msg}`" + ` : msg;
  });
}
`

const ampPluginBody = `
export default function (amp: any) {
  amp.on("tool.call", (event: any, ctx: any) => {
    const toolName = String(event?.tool ?? event?.toolName ?? "");
    const toolLower = toolName.trim().toLowerCase();
    if (!PRE_TOOL_GUARDED.has(toolLower)) return { action: "allow" };
    const cwd = String(ctx?.cwd || event?.cwd || process.cwd());
    const res = runMaldrek(
      ["hooks", "guard", "--event", "PreToolUse", "--format", "amp"],
      {
        hook_event_name: "PreToolUse",
        tool_name: toolName,
        tool_call_id: String(event?.callId ?? event?.toolCallId ?? ""),
        tool_input: event?.input && typeof event.input === "object" ? event.input : {},
        session_id: String(event?.sessionId ?? ctx?.sessionId ?? ""),
        cwd,
      },
      cwd,
    );
    if (res.blocked) return { action: "reject-and-continue", message: res.reason };
    return { action: "allow" };
  });
  amp.on("tool.result", (event: any, ctx: any) => {
    const toolName = String(event?.tool ?? event?.toolName ?? "");
    const toolLower = toolName.trim().toLowerCase();
    if (!POST_TOOL_GUARDED.has(toolLower)) return;
    const cwd = String(ctx?.cwd || event?.cwd || process.cwd());
    runMaldrek(
      ["hooks", "guard", "--event", "PostToolUse", "--format", "amp"],
      {
        hook_event_name: "PostToolUse",
        tool_name: toolName,
        tool_call_id: String(event?.callId ?? event?.toolCallId ?? ""),
        tool_input: event?.input && typeof event.input === "object" ? event.input : {},
        tool_response: SUBAGENT_SPAWN_TOOLS.has(toolLower) ? boundToolResponse(event?.output ?? event?.result ?? null) : null,
        session_id: String(event?.sessionId ?? ctx?.sessionId ?? ""),
        cwd,
      },
      cwd,
    );
  });
  amp.on("session.start", (event: any, ctx: any) => {
    const cwd = String(ctx?.cwd || event?.cwd || process.cwd());
    const res = runMaldrek(
      ["hooks", "compact-reminder", "--event", "SessionStart", "--harness", "amp", "--format", "amp"],
      { hook_event_name: "SessionStart", session_id: String(event?.sessionId ?? ctx?.sessionId ?? ""), cwd },
      cwd,
    );
    const msg = extractReminder(res.stdout);
    if (msg) return { message: msg };
    return undefined;
  });
}
`

func canonicalTSPluginSource(harnessID string) (string, error) {
	switch harnessID {
	case "opencode":
		return buildTSPluginRuntimePrelude(true) + opencodePluginBody, nil
	case "pi":
		return buildTSPluginRuntimePrelude(false) + piPluginBody, nil
	case "amp":
		return buildTSPluginRuntimePrelude(true) + ampPluginBody, nil
	default:
		return "", newHooksError("no TypeScript plugin template registered for harness %q", prescreens.RedactSecretsInText(harnessID))
	}
}

func installPluginHooks(
	capEntry HarnessHookCapability,
	mode string,
	target resolvedHarnessTarget,
	dryRun bool,
) (*HarnessHookResult, error) {
	want, err := canonicalTSPluginSource(capEntry.ID)
	if err != nil {
		return nil, err
	}

	dirLabel := capEntry.DisplayName + " plugins directory"
	fileLabel := capEntry.DisplayName + " hook plugin"
	fullPath := target.expectedPath()

	if targetContainsDotGit(target) {
		return nil, newHooksError(
			"invalid settings path %q: targeting .git control directories is forbidden",
			prescreens.RedactSecretsInText(fullPath),
		)
	}

	info, lerr := os.Lstat(fullPath)
	exists := false
	if lerr != nil {
		if !errors.Is(lerr, os.ErrNotExist) {
			return nil, wrapHooksError(
				lerr,
				"unable to inspect %s %q: %s",
				fileLabel,
				prescreens.RedactSecretsInText(fullPath),
				prescreens.RedactSecretsInText(lerr.Error()),
			)
		}
	} else {
		exists = true
		if fsutil.IsInfoSymlinkOrJunction(info) || !info.Mode().IsRegular() {
			return nil, newHooksError(
				"%s %q is a symlink or non-regular file",
				fileLabel,
				prescreens.RedactSecretsInText(fullPath),
			)
		}
	}

	if exists {
		existing, rerr := fsutil.ReadRegularUTF8Bounded(fullPath, MaxHookSettingsBytes)
		if rerr != nil {
			return nil, wrapHooksError(
				rerr,
				"unable to read %s %q: %s",
				fileLabel,
				prescreens.RedactSecretsInText(fullPath),
				prescreens.RedactSecretsInText(rerr.Error()),
			)
		}
		if !hasExactLine(existing, tsPluginManagedHookSentinel) {
			return nil, newHooksError(
				"refusing to overwrite unmanaged %s %q (missing %q sentinel)",
				fileLabel,
				prescreens.RedactSecretsInText(fullPath),
				prescreens.RedactSecretsInText(tsPluginManagedHookSentinel),
			)
		}
		if existing == want {
			return &HarnessHookResult{
				OK:           true,
				Mode:         mode,
				Harness:      capEntry.ID,
				SettingsPath: fullPath,
				Action:       HarnessActionUpToDate,
				Events:       slices.Clone(capEntry.Events),
				Issues:       []string{},
			}, nil
		}
	}

	writtenPath := fullPath
	if !dryRun {
		var werr error
		writtenPath, werr = writeHarnessTargetAtomic(target, []byte(want), dirLabel, fileLabel)
		if werr != nil {
			return nil, werr
		}
	}

	return &HarnessHookResult{
		OK:           true,
		Mode:         mode,
		Harness:      capEntry.ID,
		SettingsPath: writtenPath,
		Action:       HarnessActionInstalled,
		Events:       slices.Clone(capEntry.Events),
		Issues:       []string{},
	}, nil
}

func checkPluginHooks(
	capEntry HarnessHookCapability,
	mode string,
	target resolvedHarnessTarget,
) (*HarnessHookResult, error) {
	want, err := canonicalTSPluginSource(capEntry.ID)
	if err != nil {
		return nil, err
	}

	fileLabel := capEntry.DisplayName + " hook plugin"
	fullPath := target.expectedPath()

	info, lerr := os.Lstat(fullPath)
	if lerr != nil {
		if errors.Is(lerr, os.ErrNotExist) {
			return &HarnessHookResult{
				OK:           false,
				Mode:         mode,
				Harness:      capEntry.ID,
				SettingsPath: fullPath,
				Action:       HarnessActionMissing,
				Events:       []string{},
				Issues:       []string{fmt.Sprintf("%s not found: %s", fileLabel, prescreens.RedactSecretsInText(fullPath))},
			}, nil
		}
		return nil, wrapHooksError(
			lerr,
			"unable to inspect %s %q: %s",
			fileLabel,
			prescreens.RedactSecretsInText(fullPath),
			prescreens.RedactSecretsInText(lerr.Error()),
		)
	}
	if fsutil.IsInfoSymlinkOrJunction(info) || !info.Mode().IsRegular() {
		return nil, newHooksError(
			"%s %q is a symlink or non-regular file",
			fileLabel,
			prescreens.RedactSecretsInText(fullPath),
		)
	}

	content, rerr := fsutil.ReadRegularUTF8Bounded(fullPath, MaxHookSettingsBytes)
	if rerr != nil {
		return nil, wrapHooksError(
			rerr,
			"unable to read %s %q: %s",
			fileLabel,
			prescreens.RedactSecretsInText(fullPath),
			prescreens.RedactSecretsInText(rerr.Error()),
		)
	}
	if !hasExactLine(content, tsPluginManagedHookSentinel) {
		return &HarnessHookResult{
			OK:           false,
			Mode:         mode,
			Harness:      capEntry.ID,
			SettingsPath: fullPath,
			Action:       HarnessActionDrifted,
			Events:       []string{},
			Issues: []string{
				fmt.Sprintf("%s is missing managed sentinel (%s): %s", fileLabel, tsPluginManagedHookSentinel, prescreens.RedactSecretsInText(fullPath)),
			},
		}, nil
	}
	if content != want {
		return &HarnessHookResult{
			OK:           false,
			Mode:         mode,
			Harness:      capEntry.ID,
			SettingsPath: fullPath,
			Action:       HarnessActionDrifted,
			Events:       []string{},
			Issues: []string{
				fmt.Sprintf("%s content drifted from canonical Maldrek plugin: %s", fileLabel, prescreens.RedactSecretsInText(fullPath)),
			},
		}, nil
	}
	return &HarnessHookResult{
		OK:           true,
		Mode:         mode,
		Harness:      capEntry.ID,
		SettingsPath: fullPath,
		Action:       HarnessActionUpToDate,
		Events:       slices.Clone(capEntry.Events),
		Issues:       []string{},
	}, nil
}

func pluginTargetHasMaldrekGuard(target resolvedHarnessTarget) bool {
	fullPath := target.expectedPath()
	info, lerr := os.Lstat(fullPath)
	if lerr != nil || fsutil.IsInfoSymlinkOrJunction(info) || !info.Mode().IsRegular() {
		return false
	}
	content, rerr := fsutil.ReadRegularUTF8Bounded(fullPath, MaxHookSettingsBytes)
	if rerr != nil {
		return false
	}
	return hasExactLine(content, tsPluginManagedHookSentinel) && strings.Contains(content, `"hooks", "guard"`)
}
