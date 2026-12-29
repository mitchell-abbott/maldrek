package hooks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"go.yaml.in/yaml/v4"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/fsutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/harnesses"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
)

const (
	// LegacyManagedHookMarker identifies pre-v3 StewardKit-managed Git hook shims.
	LegacyManagedHookMarker = "# stewardkit-managed-hook:"

	legacyHookCmdPrefix            = "stewardkit hooks "
	legacyClineManagedHookSentinel = "# stewardkit:managed-hook"
	legacyAntigravityHookName      = "stewardkit-guard"
	legacyKiroUserHooksRel         = ".kiro/hooks/stewardkit.json"
	legacyRulesStartMarker         = "<!-- stewardkit:start -->"
	legacyRulesEndMarker           = "<!-- stewardkit:end -->"
)

var legacyBundledSkillNames = []string{
	"steward-init",
	"steward-orchestrate",
	"steward-sweep",
	"steward-intent-bar",
	"steward-simplify",
}

var legacyGlobalRuleFiles = []string{
	".roo/rules/stewardkit.md",
	".kiro/steering/stewardkit.md",
}

// LegacyHealOptions configures automatic self-healing of pre-v3 StewardKit
// user-level installations into Maldrek layout.
type LegacyHealOptions struct {
	HomeDir  string
	RepoRoot string
	DryRun   bool
	Env      map[string]string
	Platform string
}

// LegacyHealAction records a single action performed (or planned under DryRun)
// by HealLegacyUserInstallation.
type LegacyHealAction struct {
	Category string `json:"category"`
	Harness  string `json:"harness,omitempty"`
	Source   string `json:"source,omitempty"`
	Target   string `json:"target,omitempty"`
	Action   string `json:"action"`
	Detail   string `json:"detail,omitempty"`
}

// RedactedCopy returns a copy of LegacyHealAction with defense-in-depth secret redaction.
func (a *LegacyHealAction) RedactedCopy() LegacyHealAction {
	if a == nil {
		return LegacyHealAction{}
	}
	return LegacyHealAction{
		Category: prescreens.RedactSecretsInText(a.Category),
		Harness:  prescreens.RedactSecretsInText(a.Harness),
		Source:   prescreens.RedactSecretsInText(a.Source),
		Target:   prescreens.RedactSecretsInText(a.Target),
		Action:   prescreens.RedactSecretsInText(a.Action),
		Detail:   prescreens.RedactSecretsInText(a.Detail),
	}
}

// LegacyHealReport summarizes a legacy user-installation self-heal pass.
type LegacyHealReport struct {
	Triggered bool               `json:"triggered"`
	Actions   []LegacyHealAction `json:"actions"`
	Warnings  []string           `json:"warnings"`
}

// RedactedCopy returns a deep, non-mutating copy of LegacyHealReport with
// guaranteed non-nil slices and defense-in-depth secret redaction.
func (r *LegacyHealReport) RedactedCopy() LegacyHealReport {
	if r == nil {
		return LegacyHealReport{
			Actions:  []LegacyHealAction{},
			Warnings: []string{},
		}
	}
	actions := make([]LegacyHealAction, len(r.Actions))
	for i := range r.Actions {
		actions[i] = r.Actions[i].RedactedCopy()
	}
	return LegacyHealReport{
		Triggered: r.Triggered,
		Actions:   actions,
		Warnings:  prescreens.RedactStringSlice(r.Warnings),
	}
}

// MarshalJSON serializes LegacyHealReport with SetEscapeHTML(false), non-nil
// arrays, and defense-in-depth secret redaction.
func (r LegacyHealReport) MarshalJSON() ([]byte, error) {
	type legacyHealReportAlias LegacyHealReport
	return prescreens.MarshalJSONNoEscape(legacyHealReportAlias(r.RedactedCopy()))
}

// IsLegacyInvocation reports whether argv0 refers to the legacy "stewardkit"
// binary name (case-insensitive basename, stripping directory prefix and .exe).
func IsLegacyInvocation(argv0 string) bool {
	trimmed := strings.TrimSpace(argv0)
	if trimmed == "" {
		return false
	}
	base := filepath.Base(strings.ReplaceAll(trimmed, "\\", "/"))
	lower := strings.ToLower(base)
	lower = strings.TrimSuffix(lower, ".exe")
	return lower == "stewardkit"
}

func resolveLegacyHomeDir(opts LegacyHealOptions) string {
	if home, err := config.ResolveOptionalHomeDir(opts.HomeDir); err == nil && strings.TrimSpace(home) != "" {
		return home
	}
	if strings.TrimSpace(opts.HomeDir) != "" {
		return opts.HomeDir
	}
	if home, err := os.UserHomeDir(); err == nil {
		return home
	}
	return ""
}

func pathExistsNoFollow(p string) bool {
	if strings.TrimSpace(p) == "" {
		return false
	}
	_, err := os.Lstat(p)
	return err == nil
}

// HasLegacyUserArtifacts performs a fast (<1ms) stat-only check for legacy
// pre-v3 StewardKit user-level artifacts (config, state dir, Antigravity plugin
// dir, or user-level hook files).
func HasLegacyUserArtifacts(opts LegacyHealOptions) bool {
	resolveOpts := config.ResolveOptions{
		HomeDir:  opts.HomeDir,
		Env:      opts.Env,
		Platform: opts.Platform,
	}
	if p, err := config.LegacyUserConfigPath(resolveOpts); err == nil && pathExistsNoFollow(p) {
		return true
	}
	if p, err := config.LegacyExternalStateRoot(resolveOpts); err == nil && pathExistsNoFollow(p) {
		return true
	}

	home := resolveLegacyHomeDir(opts)
	if home == "" {
		return false
	}
	if pathExistsNoFollow(filepath.Join(home, ".gemini", "config", "plugins", config.LegacyDirName)) {
		return true
	}
	if pathExistsNoFollow(filepath.Join(home, filepath.FromSlash(legacyKiroUserHooksRel))) {
		return true
	}
	for _, rel := range legacyGlobalRuleFiles {
		if pathExistsNoFollow(filepath.Join(home, filepath.FromSlash(rel))) {
			return true
		}
	}
	for _, capEntry := range HarnessHookRegistry() {
		if capEntry.Status != HarnessHookSupported || capEntry.UserPathRel == "" {
			continue
		}
		p := filepath.Join(home, filepath.FromSlash(capEntry.UserPathRel))
		if !pathExistsNoFollow(p) {
			continue
		}
		// Avoid scanning large files on fast-path: only check if file exists
		// for dedicated legacy paths; for shared settings files do a quick check.
		if capEntry.ID == "cline" {
			if pathExistsNoFollow(filepath.Join(p, "PreToolUse")) || pathExistsNoFollow(filepath.Join(p, "PostToolUse")) {
				return true
			}
			continue
		}
		raw, err := fsutil.ReadRegularUTF8Bounded(p, MaxHookSettingsBytes)
		if err != nil {
			continue
		}
		if strings.Contains(raw, legacyHookCmdPrefix) || strings.Contains(raw, legacyAntigravityHookName) {
			return true
		}
	}
	return false
}

// HealLegacyUserInstallation migrates pre-v3 StewardKit user-level config,
// state, hooks, Antigravity plugin dir, bundled skills, legacy global rules,
// and (when opts.RepoRoot != "") untracked legacy .git/hooks shims into the
// Maldrek layout without clobbering existing Maldrek files or user hooks.
func HealLegacyUserInstallation(ctx context.Context, opts LegacyHealOptions) (*LegacyHealReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	report := &LegacyHealReport{
		Actions:  []LegacyHealAction{},
		Warnings: []string{},
	}

	resolveOpts := config.ResolveOptions{
		HomeDir:  opts.HomeDir,
		Env:      opts.Env,
		Platform: opts.Platform,
	}

	// 1. Migrate legacy user config and external state directory.
	mig, err := config.MigrateLegacyUserState(resolveOpts, opts.DryRun)
	if err != nil {
		report.Warnings = append(report.Warnings, fmt.Sprintf("legacy user state migration warning: %s", prescreens.RedactSecretsInText(err.Error())))
	} else {
		if mig.UserConfigMigrated {
			report.Triggered = true
			report.Actions = append(report.Actions, LegacyHealAction{
				Category: "user_config",
				Source:   mig.UserConfigSource,
				Target:   mig.UserConfigTarget,
				Action:   healActionName("migrated", opts.DryRun),
			})
		}
		if mig.StateDirMigrated {
			report.Triggered = true
			report.Actions = append(report.Actions, LegacyHealAction{
				Category: "state_dir",
				Source:   mig.StateDirSource,
				Target:   mig.StateDirTarget,
				Action:   healActionName("migrated", opts.DryRun),
			})
		}
		report.Warnings = append(report.Warnings, mig.Warnings...)
	}

	home := resolveLegacyHomeDir(opts)
	if home != "" {
		// 2. Rewrite user-level hooks across all 13 shell-hook harnesses.
		healLegacyUserHooks(home, opts, report)

		// 3. Migrate Antigravity ~/.gemini/config/plugins/stewardkit/ -> maldrek/.
		healLegacyAntigravityPluginDir(home, opts.DryRun, report)

		// 4. Remove ONLY the exact 5 legacy bundled skill dirs across all 19 harnesses.
		healLegacyBundledSkills(resolveOpts, opts.DryRun, report)

		// 5. Clean legacy global rules (.roo/rules/stewardkit.md, .kiro/steering/stewardkit.md).
		healLegacyGlobalRules(home, opts.DryRun, report)
	}

	// 6. Rewrite untracked .git/hooks/{pre-commit,pre-push,commit-msg} if RepoRoot provided.
	if strings.TrimSpace(opts.RepoRoot) != "" {
		healLegacyRepoGitHooks(ctx, opts.RepoRoot, opts.DryRun, report)
	}

	return report, nil
}

func healActionName(done string, dryRun bool) string {
	if dryRun {
		return "would_" + done
	}
	return done
}

func healLegacyUserHooks(home string, opts LegacyHealOptions, report *LegacyHealReport) {
	// Handle legacy .kiro/hooks/stewardkit.json -> .kiro/hooks/maldrek.json first.
	legacyKiro := filepath.Join(home, filepath.FromSlash(legacyKiroUserHooksRel))
	if info, err := os.Lstat(legacyKiro); err == nil && info.Mode().IsRegular() && !fsutil.IsInfoSymlinkOrJunction(info) {
		raw, rerr := fsutil.ReadRegularUTF8Bounded(legacyKiro, MaxHookSettingsBytes)
		if rerr != nil {
			report.Warnings = append(report.Warnings, fmt.Sprintf("unable to read legacy Kiro hooks %s: %s", prescreens.RedactSecretsInText(legacyKiro), prescreens.RedactSecretsInText(rerr.Error())))
		} else if strings.Contains(raw, legacyHookCmdPrefix) {
			targetKiro := filepath.Join(home, filepath.FromSlash(".kiro/hooks/maldrek.json"))
			updated, changed, jerr := rewriteJSONLegacyHooks(raw, "kiro")
			if jerr != nil {
				report.Warnings = append(report.Warnings, fmt.Sprintf("unable to parse legacy Kiro hooks %s: %s", prescreens.RedactSecretsInText(legacyKiro), prescreens.RedactSecretsInText(jerr.Error())))
			} else if changed {
				report.Triggered = true
				if !opts.DryRun {
					targetExists := pathExistsNoFollow(targetKiro)
					if !targetExists {
						if err := os.MkdirAll(filepath.Dir(targetKiro), 0o700); err != nil {
							report.Warnings = append(report.Warnings, fmt.Sprintf("unable to create Kiro hooks dir: %s", prescreens.RedactSecretsInText(err.Error())))
							goto afterLegacyKiro
						}
						if err := fsutil.WriteFileAtomic(targetKiro, updated, info.Mode().Perm()); err != nil {
							report.Warnings = append(report.Warnings, fmt.Sprintf("unable to write Kiro hooks %s: %s", prescreens.RedactSecretsInText(targetKiro), prescreens.RedactSecretsInText(err.Error())))
							goto afterLegacyKiro
						}
					}
					if err := os.Remove(legacyKiro); err != nil && !errors.Is(err, os.ErrNotExist) {
						report.Warnings = append(report.Warnings, fmt.Sprintf("unable to remove legacy Kiro hooks %s: %s", prescreens.RedactSecretsInText(legacyKiro), prescreens.RedactSecretsInText(err.Error())))
					}
				}
				report.Actions = append(report.Actions, LegacyHealAction{
					Category: "user_hook",
					Harness:  "kiro",
					Source:   legacyKiro,
					Target:   targetKiro,
					Action:   healActionName("migrated", opts.DryRun),
				})
			}
		}
	}
afterLegacyKiro:

	for _, capEntry := range HarnessHookRegistry() {
		if capEntry.Status != HarnessHookSupported || capEntry.UserPathRel == "" {
			continue
		}
		targetPath := filepath.Join(home, filepath.FromSlash(capEntry.UserPathRel))
		switch capEntry.ConfigKind {
		case "json":
			info, err := os.Lstat(targetPath)
			if err != nil || !info.Mode().IsRegular() || fsutil.IsInfoSymlinkOrJunction(info) {
				continue
			}
			raw, rerr := fsutil.ReadRegularUTF8Bounded(targetPath, MaxHookSettingsBytes)
			if rerr != nil {
				report.Warnings = append(report.Warnings, fmt.Sprintf("unable to read %s hooks %s: %s", capEntry.ID, prescreens.RedactSecretsInText(targetPath), prescreens.RedactSecretsInText(rerr.Error())))
				continue
			}
			if !strings.Contains(raw, legacyHookCmdPrefix) && !strings.Contains(raw, legacyAntigravityHookName) {
				continue
			}
			updated, changed, jerr := rewriteJSONLegacyHooks(raw, capEntry.ID)
			if jerr != nil {
				report.Warnings = append(report.Warnings, fmt.Sprintf("unable to parse %s hooks %s: %s", capEntry.ID, prescreens.RedactSecretsInText(targetPath), prescreens.RedactSecretsInText(jerr.Error())))
				continue
			}
			if !changed {
				continue
			}
			report.Triggered = true
			if !opts.DryRun {
				if err := fsutil.WriteFileAtomic(targetPath, updated, info.Mode().Perm()); err != nil {
					report.Warnings = append(report.Warnings, fmt.Sprintf("unable to write %s hooks %s: %s", capEntry.ID, prescreens.RedactSecretsInText(targetPath), prescreens.RedactSecretsInText(err.Error())))
					continue
				}
			}
			report.Actions = append(report.Actions, LegacyHealAction{
				Category: "user_hook",
				Harness:  capEntry.ID,
				Source:   targetPath,
				Target:   targetPath,
				Action:   healActionName("rewritten", opts.DryRun),
			})

		case "yaml":
			info, err := os.Lstat(targetPath)
			if err != nil || !info.Mode().IsRegular() || fsutil.IsInfoSymlinkOrJunction(info) {
				continue
			}
			raw, rerr := fsutil.ReadRegularUTF8Bounded(targetPath, MaxHookSettingsBytes)
			if rerr != nil {
				report.Warnings = append(report.Warnings, fmt.Sprintf("unable to read %s config %s: %s", capEntry.ID, prescreens.RedactSecretsInText(targetPath), prescreens.RedactSecretsInText(rerr.Error())))
				continue
			}
			if !strings.Contains(raw, legacyHookCmdPrefix) {
				continue
			}
			updated, changed, yerr := rewriteHermesYAMLLegacyHooks(raw, targetPath)
			if yerr != nil {
				report.Warnings = append(report.Warnings, fmt.Sprintf("unable to parse %s config %s: %s", capEntry.ID, prescreens.RedactSecretsInText(targetPath), prescreens.RedactSecretsInText(yerr.Error())))
				continue
			}
			if !changed {
				continue
			}
			report.Triggered = true
			if !opts.DryRun {
				if err := fsutil.WriteFileAtomic(targetPath, updated, info.Mode().Perm()); err != nil {
					report.Warnings = append(report.Warnings, fmt.Sprintf("unable to write %s config %s: %s", capEntry.ID, prescreens.RedactSecretsInText(targetPath), prescreens.RedactSecretsInText(err.Error())))
					continue
				}
			}
			report.Actions = append(report.Actions, LegacyHealAction{
				Category: "user_hook",
				Harness:  capEntry.ID,
				Source:   targetPath,
				Target:   targetPath,
				Action:   healActionName("rewritten", opts.DryRun),
			})

		case "script":
			for _, ev := range canonicalClineEvents {
				scriptPath := filepath.Join(targetPath, ev)
				info, err := os.Lstat(scriptPath)
				if err != nil || !info.Mode().IsRegular() || fsutil.IsInfoSymlinkOrJunction(info) {
					continue
				}
				raw, rerr := fsutil.ReadRegularUTF8Bounded(scriptPath, MaxHookSettingsBytes)
				if rerr != nil {
					report.Warnings = append(report.Warnings, fmt.Sprintf("unable to read Cline hook %s: %s", prescreens.RedactSecretsInText(scriptPath), prescreens.RedactSecretsInText(rerr.Error())))
					continue
				}
				if !hasExactLine(raw, legacyClineManagedHookSentinel) {
					continue
				}
				updated := strings.ReplaceAll(raw, legacyClineManagedHookSentinel, clineManagedHookSentinel)
				updated = strings.ReplaceAll(updated, "exec "+legacyHookCmdPrefix, "exec "+maldrekHookCmdPrefix)
				if updated == raw {
					continue
				}
				report.Triggered = true
				if !opts.DryRun {
					if err := fsutil.WriteFileAtomic(scriptPath, []byte(updated), info.Mode().Perm()); err != nil {
						report.Warnings = append(report.Warnings, fmt.Sprintf("unable to write Cline hook %s: %s", prescreens.RedactSecretsInText(scriptPath), prescreens.RedactSecretsInText(err.Error())))
						continue
					}
				}
				report.Actions = append(report.Actions, LegacyHealAction{
					Category: "user_hook",
					Harness:  capEntry.ID,
					Source:   scriptPath,
					Target:   scriptPath,
					Action:   healActionName("rewritten", opts.DryRun),
				})
			}
		}
	}
}

func rewriteLegacyCommandString(cmd string) (string, bool) {
	trimmed := strings.TrimSpace(cmd)
	if !strings.HasPrefix(trimmed, legacyHookCmdPrefix) {
		return cmd, false
	}
	suffix := strings.TrimPrefix(trimmed, legacyHookCmdPrefix)
	return maldrekHookCmdPrefix + suffix, true
}

func rewriteJSONLegacyHooks(raw string, harnessID string) ([]byte, bool, error) {
	var doc map[string]any
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return nil, false, err
	}
	changed := false

	if harnessID == "antigravity" {
		if legacyEntry, ok := doc[legacyAntigravityHookName]; ok {
			rewroteGroup := rewriteHookEventMapLegacy(legacyEntry)
			if rewroteGroup || legacyEntry != nil {
				if _, exists := doc[antigravityMaldrekHookName]; !exists {
					doc[antigravityMaldrekHookName] = legacyEntry
				}
				delete(doc, legacyAntigravityHookName)
				changed = true
			}
		}
		if curEntry, ok := doc[antigravityMaldrekHookName]; ok {
			if rewriteHookEventMapLegacy(curEntry) {
				changed = true
			}
		}
	} else if hooksMap, ok := doc["hooks"].(map[string]any); ok {
		if rewriteHookEventMapLegacy(hooksMap) {
			changed = true
		}
	}

	if !changed {
		return nil, false, nil
	}
	encoded, err := marshalPrettyJSONNoEscape(doc)
	if err != nil {
		return nil, false, err
	}
	return encoded, true, nil
}

func rewriteHookEventMapLegacy(raw any) bool {
	eventMap, ok := raw.(map[string]any)
	if !ok {
		return false
	}
	changed := false
	for _, evVal := range eventMap {
		list, ok := evVal.([]any)
		if !ok {
			continue
		}
		for _, rawEntry := range list {
			entryMap, ok := rawEntry.(map[string]any)
			if !ok {
				continue
			}
			// Grouped hooks: entry.hooks[].command
			if hooksSlice, ok := entryMap["hooks"].([]any); ok {
				for _, rawHook := range hooksSlice {
					hookMap, ok := rawHook.(map[string]any)
					if !ok {
						continue
					}
					if cmdStr, ok := hookMap["command"].(string); ok {
						if next, did := rewriteLegacyCommandString(cmdStr); did {
							hookMap["command"] = next
							changed = true
						}
					}
				}
			}
			// Flat hooks: command / bash / powershell
			for _, field := range []string{"command", "bash", "powershell"} {
				if cmdStr, ok := entryMap[field].(string); ok {
					if next, did := rewriteLegacyCommandString(cmdStr); did {
						entryMap[field] = next
						changed = true
					}
				}
			}
		}
	}
	return changed
}

func rewriteHermesYAMLLegacyHooks(raw, fullPath string) ([]byte, bool, error) {
	doc, root, err := parseHermesYAMLDoc(raw, fullPath)
	if err != nil || root == nil {
		return nil, false, err
	}
	hooksNode, _ := findYAMLMapValue(root, "hooks")
	if hooksNode == nil || hooksNode.Kind != yaml.MappingNode {
		return nil, false, nil
	}
	changed := false
	for i := 0; i+1 < len(hooksNode.Content); i += 2 {
		evNode := hooksNode.Content[i+1]
		if evNode == nil || evNode.Kind != yaml.SequenceNode {
			continue
		}
		for _, item := range evNode.Content {
			if item == nil {
				continue
			}
			if item.Kind == yaml.MappingNode {
				for _, key := range []string{"command", "cmd", "run"} {
					valNode, _ := findYAMLMapValue(item, key)
					if valNode != nil && valNode.Kind == yaml.ScalarNode {
						if next, did := rewriteLegacyCommandString(valNode.Value); did {
							valNode.Value = next
							changed = true
						}
					}
				}
			} else if item.Kind == yaml.ScalarNode {
				if next, did := rewriteLegacyCommandString(item.Value); did {
					item.Value = next
					changed = true
				}
			}
		}
	}
	if !changed {
		return nil, false, nil
	}
	encoded, err := encodeYAMLNode(doc)
	if err != nil {
		return nil, false, err
	}
	return encoded, true, nil
}

func pluginJSONHasName(dir, wantName string) bool {
	pj := filepath.Join(dir, "plugin.json")
	info, err := os.Lstat(pj)
	if err != nil || !info.Mode().IsRegular() || fsutil.IsInfoSymlinkOrJunction(info) {
		return false
	}
	raw, err := fsutil.ReadRegularUTF8Bounded(pj, MaxHookSettingsBytes)
	if err != nil {
		return false
	}
	var m struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(m.Name), wantName)
}

func removeDirNoFollow(root string) error {
	info, err := os.Lstat(root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if fsutil.IsInfoSymlinkOrJunction(info) || !info.IsDir() {
		return fmt.Errorf("refusing to remove non-directory or symlink path %s", root)
	}
	var dirs []string
	walkErr := filepath.WalkDir(root, func(p string, d os.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		linfo, lerr := os.Lstat(p)
		if lerr != nil {
			return lerr
		}
		if fsutil.IsInfoSymlinkOrJunction(linfo) {
			if p == root {
				return fmt.Errorf("refusing to remove symlink root %s", root)
			}
			return os.Remove(p)
		}
		if d.IsDir() {
			dirs = append(dirs, p)
			return nil
		}
		return os.Remove(p)
	})
	if walkErr != nil {
		return walkErr
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		if err := os.Remove(dirs[i]); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func healLegacyAntigravityPluginDir(home string, dryRun bool, report *LegacyHealReport) {
	pluginsRoot := filepath.Join(home, ".gemini", "config", "plugins")
	legacyDir := filepath.Join(pluginsRoot, config.LegacyDirName)
	targetDir := filepath.Join(pluginsRoot, "maldrek")

	info, err := os.Lstat(legacyDir)
	if err != nil {
		return
	}
	if fsutil.IsInfoSymlinkOrJunction(info) || !info.IsDir() {
		report.Warnings = append(report.Warnings, fmt.Sprintf("refusing to migrate non-directory/symlinked legacy plugin path %s", prescreens.RedactSecretsInText(legacyDir)))
		return
	}
	if !pluginJSONHasName(legacyDir, config.LegacyDirName) {
		return
	}

	targetExists := pathExistsNoFollow(targetDir)
	report.Triggered = true
	if targetExists {
		if !dryRun {
			if err := removeDirNoFollow(legacyDir); err != nil {
				report.Warnings = append(report.Warnings, fmt.Sprintf("unable to remove legacy Antigravity plugin dir %s: %s", prescreens.RedactSecretsInText(legacyDir), prescreens.RedactSecretsInText(err.Error())))
				return
			}
		}
		report.Actions = append(report.Actions, LegacyHealAction{
			Category: "antigravity_plugin",
			Harness:  "antigravity",
			Source:   legacyDir,
			Target:   targetDir,
			Action:   healActionName("removed_duplicate", dryRun),
		})
		return
	}

	if !dryRun {
		if err := os.Rename(legacyDir, targetDir); err != nil {
			if !errors.Is(err, syscall.EXDEV) {
				report.Warnings = append(report.Warnings, fmt.Sprintf("unable to migrate Antigravity plugin dir %s -> %s: %s", prescreens.RedactSecretsInText(legacyDir), prescreens.RedactSecretsInText(targetDir), prescreens.RedactSecretsInText(err.Error())))
				return
			}
			report.Warnings = append(report.Warnings, fmt.Sprintf("cross-device rename unsupported for Antigravity plugin dir %s -> %s; reinstall via 'maldrek install-global'", prescreens.RedactSecretsInText(legacyDir), prescreens.RedactSecretsInText(targetDir)))
			return
		}
	}
	report.Actions = append(report.Actions, LegacyHealAction{
		Category: "antigravity_plugin",
		Harness:  "antigravity",
		Source:   legacyDir,
		Target:   targetDir,
		Action:   healActionName("migrated", dryRun),
	})
}

func healLegacyBundledSkills(resolveOpts config.ResolveOptions, dryRun bool, report *LegacyHealReport) {
	seen := make(map[string]bool)
	for _, spec := range harnesses.AllSpecs() {
		paths, err := harnesses.ResolveSpecPaths(spec, resolveOpts)
		if err != nil {
			continue
		}
		dirs := []string{}
		if strings.TrimSpace(paths.GlobalDir) != "" {
			dirs = append(dirs, paths.GlobalDir)
		}
		if strings.TrimSpace(paths.GlobalAltDir) != "" {
			dirs = append(dirs, paths.GlobalAltDir)
		}
		for _, base := range dirs {
			for _, skillName := range legacyBundledSkillNames {
				skillDir := filepath.Clean(filepath.Join(base, skillName))
				if seen[skillDir] {
					continue
				}
				seen[skillDir] = true
				info, lerr := os.Lstat(skillDir)
				if lerr != nil || !info.IsDir() || fsutil.IsInfoSymlinkOrJunction(info) {
					continue
				}
				report.Triggered = true
				if !dryRun {
					if err := removeDirNoFollow(skillDir); err != nil {
						report.Warnings = append(report.Warnings, fmt.Sprintf("unable to remove legacy skill dir %s: %s", prescreens.RedactSecretsInText(skillDir), prescreens.RedactSecretsInText(err.Error())))
						continue
					}
				}
				report.Actions = append(report.Actions, LegacyHealAction{
					Category: "legacy_skill",
					Harness:  spec.ID,
					Source:   skillDir,
					Action:   healActionName("removed", dryRun),
				})
			}
		}
	}
}

func stripLegacyMarkerBlock(raw string) (string, bool) {
	startIdx := strings.Index(raw, legacyRulesStartMarker)
	if startIdx < 0 {
		return raw, false
	}
	endIdx := strings.Index(raw[startIdx:], legacyRulesEndMarker)
	if endIdx < 0 {
		return raw, false
	}
	afterEnd := startIdx + endIdx + len(legacyRulesEndMarker)
	for afterEnd < len(raw) && (raw[afterEnd] == '\r' || raw[afterEnd] == '\n') {
		afterEnd++
	}
	before := raw[:startIdx]
	after := raw[afterEnd:]
	return strings.TrimSpace(before + after), true
}

func healLegacyGlobalRules(home string, dryRun bool, report *LegacyHealReport) {
	for _, rel := range legacyGlobalRuleFiles {
		rulePath := filepath.Join(home, filepath.FromSlash(rel))
		info, err := os.Lstat(rulePath)
		if err != nil || !info.Mode().IsRegular() || fsutil.IsInfoSymlinkOrJunction(info) {
			continue
		}
		raw, rerr := fsutil.ReadRegularUTF8Bounded(rulePath, MaxHookSettingsBytes)
		if rerr != nil {
			report.Warnings = append(report.Warnings, fmt.Sprintf("unable to read legacy global rule %s: %s", prescreens.RedactSecretsInText(rulePath), prescreens.RedactSecretsInText(rerr.Error())))
			continue
		}
		cleaned, found := stripLegacyMarkerBlock(raw)
		if !found {
			continue
		}
		report.Triggered = true
		if cleaned == "" {
			if !dryRun {
				if err := os.Remove(rulePath); err != nil && !errors.Is(err, os.ErrNotExist) {
					report.Warnings = append(report.Warnings, fmt.Sprintf("unable to remove legacy global rule %s: %s", prescreens.RedactSecretsInText(rulePath), prescreens.RedactSecretsInText(err.Error())))
					continue
				}
			}
			report.Actions = append(report.Actions, LegacyHealAction{
				Category: "legacy_rule",
				Source:   rulePath,
				Action:   healActionName("removed", dryRun),
			})
		} else {
			out := cleaned + "\n"
			if !dryRun {
				if err := fsutil.WriteFileAtomic(rulePath, []byte(out), info.Mode().Perm()); err != nil {
					report.Warnings = append(report.Warnings, fmt.Sprintf("unable to update legacy global rule %s: %s", prescreens.RedactSecretsInText(rulePath), prescreens.RedactSecretsInText(err.Error())))
					continue
				}
			}
			report.Actions = append(report.Actions, LegacyHealAction{
				Category: "legacy_rule",
				Source:   rulePath,
				Target:   rulePath,
				Action:   healActionName("stripped_markers", dryRun),
			})
		}
	}
}

// HealLegacyGitHooks rewrites only untracked legacy .git/hooks/{pre-commit,pre-push,commit-msg}
// shims containing LegacyManagedHookMarker inside repoRoot without touching $HOME.
// It returns non-nil slices of actions and warnings.
func HealLegacyGitHooks(ctx context.Context, repoRoot string, dryRun bool) ([]LegacyHealAction, []string) {
	if ctx == nil {
		ctx = context.Background()
	}
	report := &LegacyHealReport{
		Actions:  []LegacyHealAction{},
		Warnings: []string{},
	}
	if strings.TrimSpace(repoRoot) == "" {
		return report.Actions, report.Warnings
	}
	healLegacyRepoGitHooks(ctx, repoRoot, dryRun, report)
	return report.Actions, report.Warnings
}

func healLegacyRepoGitHooks(ctx context.Context, repoRoot string, dryRun bool, report *LegacyHealReport) {
	_, hooksDir, err := resolveGitHooksDir(ctx, repoRoot)
	if err != nil {
		return
	}
	for _, hookName := range ManagedGitHooks {
		fullPath := filepath.Join(hooksDir, hookName)
		info, statErr := os.Lstat(fullPath)
		if statErr != nil || !info.Mode().IsRegular() || fsutil.IsInfoSymlinkOrJunction(info) {
			continue
		}
		raw, readErr := fsutil.ReadRegularUTF8Bounded(fullPath, maxHookFileBytes)
		if readErr != nil || !strings.Contains(raw, LegacyManagedHookMarker) {
			continue
		}
		report.Triggered = true
		if !dryRun {
			script := renderManagedHookScript(hookName)
			if werr := fsutil.WriteFileAtomic(fullPath, []byte(script), info.Mode().Perm()); werr != nil {
				report.Warnings = append(report.Warnings, fmt.Sprintf("unable to rewrite legacy git hook %s: %s", prescreens.RedactSecretsInText(fullPath), prescreens.RedactSecretsInText(werr.Error())))
				continue
			}
		}
		report.Actions = append(report.Actions, LegacyHealAction{
			Category: "git_hook",
			Source:   fullPath,
			Target:   fullPath,
			Action:   healActionName("rewritten", dryRun),
		})
	}
}
