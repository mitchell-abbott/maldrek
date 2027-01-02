package hooks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"go.yaml.in/yaml/v4"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/fsutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/gitutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/harnesses"
	"github.com/mitchell-abbott/maldrek/v3/internal/markers"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
	"github.com/mitchell-abbott/maldrek/v3/internal/skills"
	"github.com/mitchell-abbott/maldrek/v3/internal/templates"
)

const (
	// LegacyManagedHookMarker identifies pre-v3 StewardKit-managed Git hook shims.
	LegacyManagedHookMarker = "# stewardkit-managed-hook:"

	legacyHookCmdPrefix            = "stewardkit hooks "
	legacyClineManagedHookSentinel = "# stewardkit:managed-hook"
	legacyAntigravityHookName      = "stewardkit-guard"
	legacyKiroUserHooksRel         = ".kiro/hooks/stewardkit.json"
	legacyCopilotRepoHooksRel      = ".github/hooks/stewardkit.json"
	legacyClaudeMarketplaceToken   = "stewardkit@stewardkit"
	legacyHealedSentinelRel        = "legacy-healed.json"
	maxLegacySentinelBytes         = 64 * 1024
)

type legacyFileFingerprint struct {
	Size    int64 `json:"size"`
	MtimeNs int64 `json:"mtime_ns"`
}

type legacyHealedSentinel struct {
	Files map[string]legacyFileFingerprint `json:"files"`
}

var legacyBundledSkillNames = []string{
	"steward-init",
	"steward-orchestrate",
	"steward-sweep",
	"steward-intent-bar",
	"steward-simplify",
}

var legacyGlobalRuleFiles = []string{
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
	if home, err := config.ResolveOptionalHomeDirWithEnv(opts.HomeDir, opts.Env, opts.Platform); err == nil && strings.TrimSpace(home) != "" {
		return home
	}
	if strings.TrimSpace(opts.HomeDir) != "" {
		return opts.HomeDir
	}
	if opts.Env != nil {
		if h := config.LookupEnvHome(opts.Env, opts.Platform); h != "" {
			return h
		}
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

func resolveHermesUserConfigPath(home string, opts LegacyHealOptions, defaultRel string) string {
	hhOpts := HarnessHookOptions{
		HomeDir:  opts.HomeDir,
		Env:      opts.Env,
		Platform: opts.Platform,
	}
	if hermesHome := resolveHermesHomeOverride(hhOpts, home); hermesHome != "" {
		return filepath.Join(hermesHome, "config.yaml")
	}
	if strings.TrimSpace(defaultRel) != "" {
		return filepath.Join(home, filepath.FromSlash(defaultRel))
	}
	return filepath.Join(home, ".hermes", "config.yaml")
}

type skillBaseDirEntry struct {
	dir     string
	harness string
}

func collectGlobalSkillBaseDirs(resolveOpts config.ResolveOptions) []skillBaseDirEntry {
	seen := make(map[string]bool)
	var out []skillBaseDirEntry
	addBase := func(raw, harnessID string) {
		cleaned := strings.TrimSpace(raw)
		if cleaned == "" {
			return
		}
		cleaned = filepath.Clean(cleaned)
		if seen[cleaned] {
			return
		}
		seen[cleaned] = true
		out = append(out, skillBaseDirEntry{dir: cleaned, harness: harnessID})
	}
	for _, spec := range harnesses.AllSpecs() {
		paths, err := harnesses.ResolveSpecPaths(spec, resolveOpts)
		if err != nil {
			continue
		}
		addBase(paths.GlobalDir, spec.ID)
		addBase(paths.GlobalAltDir, spec.ID)
		for _, specDir := range paths.SpecialistSkillDirs {
			addBase(specDir, spec.ID)
		}
	}
	return out
}

type globalRuleTarget struct {
	harnessID  string
	legacyPath string
	targetPath string
	renamed    bool
}

func collectGlobalRuleTargets(home string, resolveOpts config.ResolveOptions) []globalRuleTarget {
	seen := make(map[string]bool)
	var out []globalRuleTarget
	for _, spec := range harnesses.AllSpecs() {
		paths, err := harnesses.ResolveSpecPaths(spec, resolveOpts)
		if err != nil || strings.TrimSpace(paths.GlobalRulesPath) == "" {
			continue
		}
		targetPath := filepath.Clean(paths.GlobalRulesPath)
		switch spec.ID {
		case "kiro":
			legacyPath := filepath.Join(home, filepath.FromSlash(".kiro/steering/stewardkit.md"))
			key := legacyPath + "->" + targetPath
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, globalRuleTarget{harnessID: spec.ID, legacyPath: legacyPath, targetPath: targetPath, renamed: true})
		default:
			if seen[targetPath] {
				continue
			}
			seen[targetPath] = true
			out = append(out, globalRuleTarget{harnessID: spec.ID, legacyPath: targetPath, targetPath: targetPath, renamed: false})
		}
	}
	return out
}

func resolveLegacyTailoredCachePaths(resolveOpts config.ResolveOptions) (parentDir, tailoredDir string) {
	cacheBase, err := skills.ResolveTailorCacheBase(skills.TailorStoreOptions{
		HomeDir:  resolveOpts.HomeDir,
		Env:      resolveOpts.Env,
		Platform: resolveOpts.Platform,
	})
	if err != nil || strings.TrimSpace(cacheBase) == "" {
		return "", ""
	}
	parent := filepath.Join(filepath.Clean(cacheBase), config.LegacyDirName)
	return parent, filepath.Join(parent, "tailored")
}

func resolveLegacySentinelPath(resolveOpts config.ResolveOptions) (stateRoot, sentinelPath string) {
	root, err := config.ExternalStateRoot(resolveOpts)
	if err != nil || strings.TrimSpace(root) == "" {
		return "", ""
	}
	return root, filepath.Join(root, legacyHealedSentinelRel)
}

func loadLegacyHealedSentinel(resolveOpts config.ResolveOptions) map[string]legacyFileFingerprint {
	_, sentinelPath := resolveLegacySentinelPath(resolveOpts)
	if sentinelPath == "" {
		return nil
	}
	raw, err := fsutil.ReadRegularUTF8Bounded(sentinelPath, maxLegacySentinelBytes)
	if err != nil {
		return nil
	}
	var s legacyHealedSentinel
	if err := json.Unmarshal([]byte(raw), &s); err != nil || len(s.Files) == 0 {
		return nil
	}
	return s.Files
}

func matchesSentinelFingerprint(path string, sentinel map[string]legacyFileFingerprint) bool {
	if len(sentinel) == 0 {
		return false
	}
	fp, ok := sentinel[path]
	if !ok {
		return false
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || fsutil.IsInfoSymlinkOrJunction(info) {
		return false
	}
	return info.Size() == fp.Size && info.ModTime().UnixNano() == fp.MtimeNs
}

func resolveLegacyUserHookPath(home string, opts LegacyHealOptions, capEntry HarnessHookCapability) string {
	switch capEntry.ID {
	case "hermes":
		return resolveHermesUserConfigPath(home, opts, capEntry.UserPathRel)
	case "devin":
		if paths, err := harnesses.ResolvePaths("devin", config.ResolveOptions{
			HomeDir:  opts.HomeDir,
			Env:      opts.Env,
			Platform: opts.Platform,
		}); err == nil && strings.TrimSpace(paths.GlobalDir) != "" {
			return filepath.Join(filepath.Dir(filepath.Clean(paths.GlobalDir)), "hooks.v1.json")
		}
	}
	return filepath.Join(home, filepath.FromSlash(capEntry.UserPathRel))
}

func collectProbedLegacyFiles(home string, opts LegacyHealOptions) []string {
	resolveOpts := config.ResolveOptions{
		HomeDir:  opts.HomeDir,
		Env:      opts.Env,
		Platform: opts.Platform,
	}
	var files []string
	seen := make(map[string]bool)
	add := func(p string) {
		p = filepath.Clean(p)
		if !seen[p] {
			seen[p] = true
			files = append(files, p)
		}
	}
	for _, rt := range collectGlobalRuleTargets(home, resolveOpts) {
		add(rt.legacyPath)
	}
	for _, rel := range legacyGlobalRuleFiles {
		add(filepath.Join(home, filepath.FromSlash(rel)))
	}
	for _, capEntry := range HarnessHookRegistry() {
		if capEntry.Status != HarnessHookSupported || capEntry.UserPathRel == "" || capEntry.ConfigKind == "plugin" {
			continue
		}
		p := resolveLegacyUserHookPath(home, opts, capEntry)
		if capEntry.ID == "cline" {
			for _, ev := range canonicalClineEvents {
				add(filepath.Join(p, ev))
			}
			continue
		}
		add(p)
	}
	return files
}

func recordLegacyHealedSentinel(resolveOpts config.ResolveOptions, home string, opts LegacyHealOptions, report *LegacyHealReport) {
	if opts.DryRun || len(report.Warnings) > 0 || home == "" {
		return
	}
	stateRoot, sentinelPath := resolveLegacySentinelPath(resolveOpts)
	if sentinelPath == "" {
		return
	}
	if !report.Triggered && !pathExistsNoFollow(stateRoot) {
		return
	}
	files := make(map[string]legacyFileFingerprint)
	for _, p := range collectProbedLegacyFiles(home, opts) {
		info, err := os.Lstat(p)
		if err != nil || !info.Mode().IsRegular() || fsutil.IsInfoSymlinkOrJunction(info) {
			continue
		}
		files[p] = legacyFileFingerprint{
			Size:    info.Size(),
			MtimeNs: info.ModTime().UnixNano(),
		}
	}
	encoded, err := prescreens.MarshalJSONNoEscape(legacyHealedSentinel{Files: files})
	if err != nil {
		return
	}
	_ = fsutil.WriteFileAtomic(sentinelPath, encoded, 0o600)
}

func isLegacyAntigravityPluginArtifact(legacyDir string) bool {
	info, err := os.Lstat(legacyDir)
	if err != nil {
		return false
	}
	if fsutil.IsInfoSymlinkOrJunction(info) {
		if _, statErr := os.Stat(legacyDir); errors.Is(statErr, os.ErrNotExist) {
			return true
		}
		return pluginJSONHasNameFollowingRoot(legacyDir, config.LegacyDirName) ||
			pluginJSONHasNameFollowingRoot(legacyDir, "maldrek")
	}
	return info.IsDir() && pluginJSONHasName(legacyDir, config.LegacyDirName)
}

// HasLegacyUserArtifacts performs a fast (<1ms) stat-first check for legacy
// pre-v3 StewardKit user-level artifacts (config, state dir, Antigravity plugin
// dir, legacy skills, rules, or user-level hook files).
func HasLegacyUserArtifacts(opts LegacyHealOptions) bool {
	resolveOpts := config.ResolveOptions{
		HomeDir:  opts.HomeDir,
		Env:      opts.Env,
		Platform: opts.Platform,
	}
	legacyCfg, lErr := config.LegacyUserConfigPath(resolveOpts)
	targetCfg, tErr := config.UserConfigPath(resolveOpts)
	if lErr == nil && pathExistsNoFollow(legacyCfg) && (tErr != nil || !pathExistsNoFollow(targetCfg)) {
		return true
	}
	legacyState, lsErr := config.LegacyExternalStateRoot(resolveOpts)
	targetState, tsErr := config.ExternalStateRoot(resolveOpts)
	if lsErr == nil && pathExistsNoFollow(legacyState) && (tsErr != nil || !pathExistsNoFollow(targetState)) {
		return true
	}

	if parentDir, legacyTailored := resolveLegacyTailoredCachePaths(resolveOpts); parentDir != "" && legacyTailored != "" {
		if pInfo, pErr := os.Lstat(parentDir); pErr == nil && pInfo.IsDir() && !fsutil.IsInfoSymlinkOrJunction(pInfo) {
			if info, err := os.Lstat(legacyTailored); err == nil && info.IsDir() && !fsutil.IsInfoSymlinkOrJunction(info) {
				return true
			}
		}
	}

	home := resolveLegacyHomeDir(opts)
	if home == "" {
		return false
	}
	if isLegacyAntigravityPluginArtifact(filepath.Join(home, ".gemini", "config", "plugins", config.LegacyDirName)) {
		return true
	}
	if pathExistsNoFollow(filepath.Join(home, filepath.FromSlash(legacyKiroUserHooksRel))) {
		return true
	}
	for _, base := range collectGlobalSkillBaseDirs(resolveOpts) {
		for _, skillName := range legacyBundledSkillNames {
			if pathExistsNoFollow(filepath.Join(base.dir, skillName)) {
				return true
			}
		}
	}

	sentinel := loadLegacyHealedSentinel(resolveOpts)

	for _, rt := range collectGlobalRuleTargets(home, resolveOpts) {
		rulePath := rt.legacyPath
		info, err := os.Lstat(rulePath)
		if err != nil || !info.Mode().IsRegular() || fsutil.IsInfoSymlinkOrJunction(info) {
			continue
		}
		if matchesSentinelFingerprint(rulePath, sentinel) {
			continue
		}
		raw, err := fsutil.ReadRegularUTF8Bounded(rulePath, MaxHookSettingsBytes)
		if err != nil {
			continue
		}
		if markers.HasLegacyMarkers(raw) {
			return true
		}
	}

	for _, capEntry := range HarnessHookRegistry() {
		if capEntry.Status != HarnessHookSupported || capEntry.UserPathRel == "" || capEntry.ConfigKind == "plugin" {
			continue
		}
		p := resolveLegacyUserHookPath(home, opts, capEntry)
		if capEntry.ID == "cline" {
			for _, ev := range canonicalClineEvents {
				scriptPath := filepath.Join(p, ev)
				info, err := os.Lstat(scriptPath)
				if err != nil || !info.Mode().IsRegular() || fsutil.IsInfoSymlinkOrJunction(info) {
					continue
				}
				if matchesSentinelFingerprint(scriptPath, sentinel) {
					continue
				}
				raw, err := fsutil.ReadRegularUTF8Bounded(scriptPath, maxLegacySentinelBytes)
				if err != nil {
					continue
				}
				if hasExactLine(raw, legacyClineManagedHookSentinel) {
					return true
				}
			}
			continue
		}
		info, err := os.Lstat(p)
		if err != nil || !info.Mode().IsRegular() || fsutil.IsInfoSymlinkOrJunction(info) {
			continue
		}
		if matchesSentinelFingerprint(p, sentinel) {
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
		// 2. Rewrite user-level hooks across declarative (JSON/YAML/script) hook harnesses.
		healLegacyUserHooks(home, opts, report)

		// 3. Migrate Antigravity ~/.gemini/config/plugins/stewardkit/ -> maldrek/.
		healLegacyAntigravityPluginDir(home, opts.DryRun, report)

		// 4. Remove ONLY the exact 5 legacy bundled skill dirs across all 17 canonical harnesses.
		healLegacyBundledSkills(resolveOpts, opts.DryRun, report)

		// 5. Upgrade all 13 global rule targets (12 in-place + Kiro opt-in preserving).
		healLegacyGlobalRulesWithOpts(home, resolveOpts, opts.DryRun, report)

		// 6. Prune stale <cacheBase>/stewardkit/tailored (+ empty parent).
		healLegacyTailoredCache(resolveOpts, opts.DryRun, report)
	}

	// 7. Rewrite untracked .git/hooks/{pre-commit,pre-push,commit-msg} if RepoRoot provided.
	if strings.TrimSpace(opts.RepoRoot) != "" {
		healLegacyRepoGitHooksWithCheck(ctx, opts.RepoRoot, false, opts, report)
	}

	// 8. Record stat-fingerprint sentinel so subsequent invocations stay <1ms.
	recordLegacyHealedSentinel(resolveOpts, home, opts, report)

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
			targetExists := pathExistsNoFollow(targetKiro)
			if targetExists {
				if isPurelyManagedJSONHooks(raw) {
					report.Triggered = true
					if !opts.DryRun {
						if err := os.Remove(legacyKiro); err != nil && !errors.Is(err, os.ErrNotExist) {
							report.Warnings = append(report.Warnings, fmt.Sprintf("unable to remove legacy Kiro hooks %s: %s", prescreens.RedactSecretsInText(legacyKiro), prescreens.RedactSecretsInText(err.Error())))
							goto afterLegacyKiro
						}
					}
					report.Actions = append(report.Actions, LegacyHealAction{
						Category: "user_hook",
						Harness:  "kiro",
						Source:   legacyKiro,
						Target:   targetKiro,
						Action:   healActionName("removed_duplicate", opts.DryRun),
					})
				} else {
					report.Warnings = append(report.Warnings, fmt.Sprintf("both %s and %s exist and legacy Kiro hooks file has custom hooks; preserved for manual review", prescreens.RedactSecretsInText(legacyKiro), prescreens.RedactSecretsInText(targetKiro)))
				}
			} else {
				updated, changed, jerr := rewriteJSONLegacyHooks(raw, "kiro")
				if jerr != nil {
					report.Warnings = append(report.Warnings, fmt.Sprintf("unable to parse legacy Kiro hooks %s: %s", prescreens.RedactSecretsInText(legacyKiro), prescreens.RedactSecretsInText(jerr.Error())))
				} else if changed {
					report.Triggered = true
					if !opts.DryRun {
						if err := os.MkdirAll(filepath.Dir(targetKiro), 0o700); err != nil {
							report.Warnings = append(report.Warnings, fmt.Sprintf("unable to create Kiro hooks dir: %s", prescreens.RedactSecretsInText(err.Error())))
							goto afterLegacyKiro
						}
						if err := fsutil.WriteFileAtomic(targetKiro, updated, info.Mode().Perm()); err != nil {
							report.Warnings = append(report.Warnings, fmt.Sprintf("unable to write Kiro hooks %s: %s", prescreens.RedactSecretsInText(targetKiro), prescreens.RedactSecretsInText(err.Error())))
							goto afterLegacyKiro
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
	}
afterLegacyKiro:

	for _, capEntry := range HarnessHookRegistry() {
		if capEntry.Status != HarnessHookSupported || capEntry.UserPathRel == "" || capEntry.ConfigKind == "plugin" {
			continue
		}
		targetPath := resolveLegacyUserHookPath(home, opts, capEntry)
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

func isPurelyManagedJSONHooks(raw string) bool {
	var parsed any
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return false
	}
	foundManaged := false
	foundCustom := false
	var walk func(v any)
	walk = func(v any) {
		switch node := v.(type) {
		case map[string]any:
			for k, val := range node {
				lk := strings.ToLower(k)
				if lk == "cmd" || lk == "command" || lk == "bash" || lk == "powershell" || lk == "entry" {
					if s, ok := val.(string); ok {
						if strings.Contains(s, legacyHookCmdPrefix) || strings.Contains(s, maldrekHookCmdPrefix) {
							foundManaged = true
						} else if strings.TrimSpace(s) != "" {
							foundCustom = true
						}
						continue
					}
				}
				walk(val)
			}
		case []any:
			for _, elem := range node {
				walk(elem)
			}
		}
	}
	walk(parsed)
	return foundManaged && !foundCustom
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

func pluginJSONHasNameFollowingRoot(dir, wantName string) bool {
	pj := filepath.Join(dir, "plugin.json")
	info, err := os.Stat(pj)
	if err != nil || !info.Mode().IsRegular() {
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

func healLegacyAntigravityPluginDir(home string, dryRun bool, report *LegacyHealReport) {
	pluginsRoot := filepath.Join(home, ".gemini", "config", "plugins")
	legacyDir := filepath.Join(pluginsRoot, config.LegacyDirName)
	targetDir := filepath.Join(pluginsRoot, "maldrek")

	info, err := os.Lstat(legacyDir)
	if err != nil {
		return
	}
	if fsutil.IsInfoSymlinkOrJunction(info) {
		_, statErr := os.Stat(legacyDir)
		isBroken := errors.Is(statErr, os.ErrNotExist)
		if !isBroken && !pluginJSONHasNameFollowingRoot(legacyDir, config.LegacyDirName) &&
			!pluginJSONHasNameFollowingRoot(legacyDir, "maldrek") {
			report.Warnings = append(report.Warnings, fmt.Sprintf("refusing to unlink symlinked legacy plugin path %s pointing to non-stewardkit target", prescreens.RedactSecretsInText(legacyDir)))
			return
		}
		report.Triggered = true
		if !dryRun {
			if err := os.Remove(legacyDir); err != nil && !errors.Is(err, os.ErrNotExist) {
				report.Warnings = append(report.Warnings, fmt.Sprintf("unable to unlink legacy Antigravity plugin symlink %s: %s", prescreens.RedactSecretsInText(legacyDir), prescreens.RedactSecretsInText(err.Error())))
				return
			}
		}
		report.Actions = append(report.Actions, LegacyHealAction{
			Category: "antigravity_plugin",
			Harness:  "antigravity",
			Source:   legacyDir,
			Target:   targetDir,
			Action:   healActionName("unlinked", dryRun),
			Detail:   "unlinked legacy symlink",
		})
		return
	}
	if !info.IsDir() {
		report.Warnings = append(report.Warnings, fmt.Sprintf("refusing to migrate non-directory legacy plugin path %s", prescreens.RedactSecretsInText(legacyDir)))
		return
	}
	if !pluginJSONHasName(legacyDir, config.LegacyDirName) {
		return
	}

	targetExists := pathExistsNoFollow(targetDir)
	report.Triggered = true
	if targetExists {
		if !dryRun {
			if err := fsutil.RemoveDirNoFollow(legacyDir); err != nil {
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
	for _, base := range collectGlobalSkillBaseDirs(resolveOpts) {
		for _, skillName := range legacyBundledSkillNames {
			skillDir := filepath.Join(base.dir, skillName)
			info, lerr := os.Lstat(skillDir)
			if lerr != nil {
				continue
			}
			if fsutil.IsInfoSymlinkOrJunction(info) {
				report.Triggered = true
				if !dryRun {
					if err := os.Remove(skillDir); err != nil && !errors.Is(err, os.ErrNotExist) {
						report.Warnings = append(report.Warnings, fmt.Sprintf("unable to unlink legacy skill symlink %s: %s", prescreens.RedactSecretsInText(skillDir), prescreens.RedactSecretsInText(err.Error())))
						continue
					}
				}
				report.Actions = append(report.Actions, LegacyHealAction{
					Category: "legacy_skill",
					Harness:  base.harness,
					Source:   skillDir,
					Action:   healActionName("removed", dryRun),
					Detail:   "unlinked legacy symlink",
				})
				continue
			}
			if !info.IsDir() {
				continue
			}
			report.Triggered = true
			if !dryRun {
				if err := fsutil.RemoveDirNoFollow(skillDir); err != nil {
					report.Warnings = append(report.Warnings, fmt.Sprintf("unable to remove legacy skill dir %s: %s", prescreens.RedactSecretsInText(skillDir), prescreens.RedactSecretsInText(err.Error())))
					continue
				}
			}
			report.Actions = append(report.Actions, LegacyHealAction{
				Category: "legacy_skill",
				Harness:  base.harness,
				Source:   skillDir,
				Action:   healActionName("removed", dryRun),
			})
		}
	}
}

func healLegacyGlobalRules(home string, dryRun bool, report *LegacyHealReport) {
	healLegacyGlobalRulesWithOpts(home, config.ResolveOptions{HomeDir: home}, dryRun, report)
}

func healLegacyGlobalRulesWithOpts(home string, resolveOpts config.ResolveOptions, dryRun bool, report *LegacyHealReport) {
	stdCfg := defaultGlobalConfig()
	blockBody := templates.RenderRulesBlock(stdCfg)
	for _, rt := range collectGlobalRuleTargets(home, resolveOpts) {
		rulePath := rt.legacyPath
		info, err := os.Lstat(rulePath)
		if err != nil || !info.Mode().IsRegular() || fsutil.IsInfoSymlinkOrJunction(info) {
			continue
		}
		raw, rerr := fsutil.ReadRegularUTF8Bounded(rulePath, MaxHookSettingsBytes)
		if rerr != nil {
			report.Warnings = append(report.Warnings, fmt.Sprintf("unable to read legacy global rule %s: %s", prescreens.RedactSecretsInText(rulePath), prescreens.RedactSecretsInText(rerr.Error())))
			continue
		}
		legStarts, legEnds := markers.ScanLegacyMarkers(raw)
		if len(legStarts) == 0 && len(legEnds) == 0 {
			continue
		}
		if !rt.renamed {
			input, merr := markers.PrepareLegacyMarkersForUpsert(raw, rulePath)
			if merr != nil {
				report.Warnings = append(report.Warnings, fmt.Sprintf("malformed legacy markers in global rule %s: %s", prescreens.RedactSecretsInText(rulePath), prescreens.RedactSecretsInText(merr.Error())))
				continue
			}
			updated, uerr := markers.UpsertManagedBlock(input, blockBody, rulePath)
			if uerr != nil {
				report.Warnings = append(report.Warnings, fmt.Sprintf("malformed legacy markers in global rule %s: %s", prescreens.RedactSecretsInText(rulePath), prescreens.RedactSecretsInText(uerr.Error())))
				continue
			}
			if updated == raw {
				continue
			}
			report.Triggered = true
			if !dryRun {
				if err := fsutil.WriteFileAtomic(rulePath, []byte(updated), info.Mode().Perm()); err != nil {
					report.Warnings = append(report.Warnings, fmt.Sprintf("unable to upgrade legacy global rule %s: %s", prescreens.RedactSecretsInText(rulePath), prescreens.RedactSecretsInText(err.Error())))
					continue
				}
			}
			report.Actions = append(report.Actions, LegacyHealAction{
				Category: "legacy_rule",
				Harness:  rt.harnessID,
				Source:   rulePath,
				Target:   rulePath,
				Action:   healActionName("upgraded", dryRun),
			})
			continue
		}

		// Renamed global rule targets (Kiro): FIRST upsert v3 managed block
		// into targetPath (preserving --with-global-rules opt-in and any existing
		// user prose), THEN strip the legacy block from legacyPath.
		cleaned, removed, merr := markers.RemoveLegacyManagedBlock(raw, rulePath)
		if merr != nil {
			report.Warnings = append(report.Warnings, fmt.Sprintf("malformed legacy markers in global rule %s: %s", prescreens.RedactSecretsInText(rulePath), prescreens.RedactSecretsInText(merr.Error())))
			continue
		}
		if !removed {
			continue
		}
		targetPath := rt.targetPath
		existingTarget := ""
		targetPerm := os.FileMode(0o644)
		if tInfo, tErr := os.Lstat(targetPath); tErr == nil {
			if fsutil.IsInfoSymlinkOrJunction(tInfo) || !tInfo.Mode().IsRegular() {
				report.Warnings = append(report.Warnings, fmt.Sprintf("refusing symlink or non-regular target global rule %s", prescreens.RedactSecretsInText(targetPath)))
				continue
			}
			targetPerm = tInfo.Mode().Perm()
			tRaw, trErr := fsutil.ReadRegularUTF8Bounded(targetPath, MaxHookSettingsBytes)
			if trErr != nil {
				report.Warnings = append(report.Warnings, fmt.Sprintf("unable to read target global rule %s: %s", prescreens.RedactSecretsInText(targetPath), prescreens.RedactSecretsInText(trErr.Error())))
				continue
			}
			targetInput, tmErr := markers.PrepareLegacyMarkersForUpsert(tRaw, targetPath)
			if tmErr != nil {
				report.Warnings = append(report.Warnings, fmt.Sprintf("malformed legacy markers in target global rule %s: %s", prescreens.RedactSecretsInText(targetPath), prescreens.RedactSecretsInText(tmErr.Error())))
				continue
			}
			existingTarget = targetInput
		}
		updatedTarget, uerr := markers.UpsertManagedBlock(existingTarget, blockBody, targetPath)
		if uerr != nil {
			report.Warnings = append(report.Warnings, fmt.Sprintf("unable to upsert target global rule %s: %s", prescreens.RedactSecretsInText(targetPath), prescreens.RedactSecretsInText(uerr.Error())))
			continue
		}
		report.Triggered = true
		if !dryRun {
			if err := os.MkdirAll(filepath.Dir(targetPath), 0o700); err != nil {
				report.Warnings = append(report.Warnings, fmt.Sprintf("unable to create dir for global rule %s: %s", prescreens.RedactSecretsInText(targetPath), prescreens.RedactSecretsInText(err.Error())))
				continue
			}
			if err := fsutil.WriteFileAtomic(targetPath, []byte(updatedTarget), targetPerm); err != nil {
				report.Warnings = append(report.Warnings, fmt.Sprintf("unable to write target global rule %s: %s", prescreens.RedactSecretsInText(targetPath), prescreens.RedactSecretsInText(err.Error())))
				continue
			}
		}
		if strings.TrimSpace(cleaned) == "" {
			if !dryRun {
				if err := os.Remove(rulePath); err != nil && !errors.Is(err, os.ErrNotExist) {
					report.Warnings = append(report.Warnings, fmt.Sprintf("unable to remove legacy global rule %s: %s", prescreens.RedactSecretsInText(rulePath), prescreens.RedactSecretsInText(err.Error())))
					continue
				}
			}
		} else {
			if !dryRun {
				if err := fsutil.WriteFileAtomic(rulePath, []byte(cleaned), info.Mode().Perm()); err != nil {
					report.Warnings = append(report.Warnings, fmt.Sprintf("unable to update legacy global rule %s: %s", prescreens.RedactSecretsInText(rulePath), prescreens.RedactSecretsInText(err.Error())))
					continue
				}
			}
		}
		report.Actions = append(report.Actions, LegacyHealAction{
			Category: "legacy_rule",
			Harness:  rt.harnessID,
			Source:   rulePath,
			Target:   targetPath,
			Action:   healActionName("migrated", dryRun),
		})
	}
}

func healLegacyTailoredCache(resolveOpts config.ResolveOptions, dryRun bool, report *LegacyHealReport) {
	parentDir, tailoredDir := resolveLegacyTailoredCachePaths(resolveOpts)
	if parentDir == "" || tailoredDir == "" {
		return
	}
	pInfo, pErr := os.Lstat(parentDir)
	if pErr != nil {
		return
	}
	if fsutil.IsInfoSymlinkOrJunction(pInfo) {
		report.Warnings = append(report.Warnings, fmt.Sprintf("refusing to remove legacy tailored cache under symlinked parent %s", prescreens.RedactSecretsInText(parentDir)))
		return
	}
	if !pInfo.IsDir() {
		return
	}
	info, err := os.Lstat(tailoredDir)
	if err != nil {
		return
	}
	if fsutil.IsInfoSymlinkOrJunction(info) {
		report.Warnings = append(report.Warnings, fmt.Sprintf("refusing to remove symlinked legacy tailored cache %s", prescreens.RedactSecretsInText(tailoredDir)))
		return
	}
	if !info.IsDir() {
		return
	}
	report.Triggered = true
	if !dryRun {
		if err := fsutil.RemoveDirNoFollow(tailoredDir); err != nil {
			report.Warnings = append(report.Warnings, fmt.Sprintf("unable to remove legacy tailored cache %s: %s", prescreens.RedactSecretsInText(tailoredDir), prescreens.RedactSecretsInText(err.Error())))
			return
		}
		if pInfo, pErr := os.Lstat(parentDir); pErr == nil && pInfo.IsDir() && !fsutil.IsInfoSymlinkOrJunction(pInfo) {
			if entries, rErr := os.ReadDir(parentDir); rErr == nil && len(entries) == 0 {
				_ = os.Remove(parentDir)
			}
		}
	}
	report.Actions = append(report.Actions, LegacyHealAction{
		Category: "legacy_cache",
		Source:   tailoredDir,
		Action:   healActionName("removed", dryRun),
	})
}

func resolveGitHooksDirPureFS(repoRoot string) string {
	dirs := gitutil.ResolveGitControlDirsPureFS(repoRoot)
	if dirs.GitCommonDir != "" {
		return filepath.Join(dirs.GitCommonDir, "hooks")
	}
	if dirs.GitDir != "" {
		return filepath.Join(dirs.GitDir, "hooks")
	}
	return ""
}

func resolveGitHooksDirWithFallback(ctx context.Context, repoRoot string, env map[string]string, platform string) string {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, resolved, err := resolveGitHooksDir(ctx, repoRoot, env, platform); err == nil && strings.TrimSpace(resolved) != "" {
		return resolved
	}
	return resolveGitHooksDirPureFS(repoRoot)
}

func listLegacyGitHooksInDir(hooksDir string) []string {
	names := []string{}
	for _, hookName := range ManagedGitHooks {
		fullPath := filepath.Join(hooksDir, hookName)
		info, statErr := os.Lstat(fullPath)
		if statErr != nil || !info.Mode().IsRegular() || fsutil.IsInfoSymlinkOrJunction(info) {
			continue
		}
		raw, readErr := fsutil.ReadRegularUTF8Bounded(fullPath, maxHookFileBytes)
		if readErr == nil && strings.Contains(raw, LegacyManagedHookMarker) {
			names = append(names, hookName)
		}
	}
	slices.Sort(names)
	return names
}

// HasLegacyGitHooks performs a pure-FS (zero subprocess) check for legacy
// StewardKit-managed hooks (.git/hooks/{pre-commit,pre-push,commit-msg}) in
// repoRoot, supporting standard repos, linked worktrees, and submodules via
// gitutil.ResolveGitControlDirsPureFS.
func HasLegacyGitHooks(repoRoot string) bool {
	if strings.TrimSpace(repoRoot) == "" {
		return false
	}
	hooksDir := resolveGitHooksDirPureFS(repoRoot)
	if hooksDir == "" {
		return false
	}
	return len(listLegacyGitHooksInDir(hooksDir)) > 0
}

// HasLegacyGitHooksWithContext inspects untracked git hook shims honoring
// core.hooksPath (via resolveGitHooksDir with fallback to resolveGitHooksDirPureFS)
// and returns the legacy hook names and whether any were found. Strictly read-only.
func HasLegacyGitHooksWithContext(ctx context.Context, repoRoot string) ([]string, bool) {
	if strings.TrimSpace(repoRoot) == "" {
		return []string{}, false
	}
	hooksDir := resolveGitHooksDirWithFallback(ctx, repoRoot, nil, "")
	if hooksDir == "" {
		return []string{}, false
	}
	names := listLegacyGitHooksInDir(hooksDir)
	return names, len(names) > 0
}

// HealLegacyGitHooks rewrites only untracked legacy .git/hooks/{pre-commit,pre-push,commit-msg}
// shims containing LegacyManagedHookMarker inside repoRoot without touching $HOME.
// It returns non-nil slices of actions and warnings.
func HealLegacyGitHooks(ctx context.Context, repoRoot string, dryRun bool) ([]LegacyHealAction, []string) {
	return HealLegacyGitHooksWithOptions(ctx, repoRoot, false, dryRun)
}

// HealLegacyGitHooksWithOptions extends HealLegacyGitHooks with check-only mode
// and honors git core.hooksPath (falling back to pure-FS resolution).
func HealLegacyGitHooksWithOptions(ctx context.Context, repoRoot string, check, dryRun bool) ([]LegacyHealAction, []string) {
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
	healLegacyRepoGitHooksWithCheck(ctx, repoRoot, check, LegacyHealOptions{RepoRoot: repoRoot, DryRun: dryRun}, report)
	return report.Actions, report.Warnings
}

func healLegacyRepoGitHooks(ctx context.Context, repoRoot string, opts LegacyHealOptions, report *LegacyHealReport) {
	healLegacyRepoGitHooksWithCheck(ctx, repoRoot, false, opts, report)
}

func healLegacyRepoGitHooksWithCheck(ctx context.Context, repoRoot string, check bool, opts LegacyHealOptions, report *LegacyHealReport) {
	if cfg, err := config.Load(ctx, repoRoot, config.LoadOptions{
		SkipGitContext: true,
		HomeDir:        opts.HomeDir,
		Env:            opts.Env,
		Platform:       opts.Platform,
	}); err == nil && cfg != nil && cfg.Mode == config.ModeExcluded {
		return
	}
	hooksDir := resolveGitHooksDirWithFallback(ctx, repoRoot, opts.Env, opts.Platform)
	if hooksDir == "" {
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
		action := healActionName("rewritten", opts.DryRun)
		if check {
			action = "drift"
		} else if !opts.DryRun {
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
			Action:   action,
		})
	}
}

// HasLegacyClaudeMarketplacePlugin performs a bounded read-only inspection of
// ~/.claude/settings.json and ~/.claude/plugins/installed_plugins.json for
// "stewardkit@stewardkit". Returns (true, filePath) when detected.
func HasLegacyClaudeMarketplacePlugin(opts LegacyHealOptions) (bool, string) {
	home := resolveLegacyHomeDir(opts)
	if home == "" {
		return false, ""
	}
	candidates := []string{
		filepath.Join(home, ".claude", "settings.json"),
		filepath.Join(home, ".claude", "plugins", "installed_plugins.json"),
	}
	for _, p := range candidates {
		info, err := os.Lstat(p)
		if err != nil || !info.Mode().IsRegular() || fsutil.IsInfoSymlinkOrJunction(info) {
			continue
		}
		raw, rerr := fsutil.ReadRegularUTF8Bounded(p, MaxHookSettingsBytes)
		if rerr != nil {
			continue
		}
		if strings.Contains(raw, legacyClaudeMarketplaceToken) {
			return true, p
		}
	}
	return false, ""
}

// InspectLegacyRepoHarnessHooks returns sorted repo-relative paths of existing
// repo-level harness hook files (across declarative RepoPathRel targets + legacy
// .github/hooks/stewardkit.json and .kiro/hooks/stewardkit.json) containing
// legacy StewardKit hook tokens. Strictly read-only.
func InspectLegacyRepoHarnessHooks(repoRoot string) []string {
	if strings.TrimSpace(repoRoot) == "" {
		return []string{}
	}
	resolvedRoot, err := resolveHookRepoRoot(repoRoot, nil, "")
	if err != nil {
		return []string{}
	}
	seen := make(map[string]bool)
	out := []string{}
	add := func(rel string) {
		norm := filepath.ToSlash(rel)
		if !seen[norm] {
			seen[norm] = true
			out = append(out, norm)
		}
	}

	for _, rel := range []string{legacyCopilotRepoHooksRel, legacyKiroUserHooksRel} {
		fullPath := filepath.Join(resolvedRoot, filepath.FromSlash(rel))
		info, lerr := os.Lstat(fullPath)
		if lerr != nil || !info.Mode().IsRegular() || fsutil.IsInfoSymlinkOrJunction(info) {
			continue
		}
		raw, rerr := fsutil.ReadRegularUTF8Bounded(fullPath, MaxHookSettingsBytes)
		if rerr == nil && strings.Contains(raw, legacyHookCmdPrefix) {
			add(rel)
		}
	}

	for _, capEntry := range HarnessHookRegistry() {
		if capEntry.Status != HarnessHookSupported || capEntry.RepoPathRel == "" {
			continue
		}
		targetPath := filepath.Join(resolvedRoot, filepath.FromSlash(capEntry.RepoPathRel))
		switch capEntry.ConfigKind {
		case "json":
			info, lerr := os.Lstat(targetPath)
			if lerr != nil || !info.Mode().IsRegular() || fsutil.IsInfoSymlinkOrJunction(info) {
				continue
			}
			raw, rerr := fsutil.ReadRegularUTF8Bounded(targetPath, MaxHookSettingsBytes)
			if rerr != nil {
				continue
			}
			hasLegacy := strings.Contains(raw, legacyHookCmdPrefix) ||
				(capEntry.ID == "antigravity" && strings.Contains(raw, legacyAntigravityHookName))
			if hasLegacy {
				add(capEntry.RepoPathRel)
			}
		case "yaml":
			info, lerr := os.Lstat(targetPath)
			if lerr != nil || !info.Mode().IsRegular() || fsutil.IsInfoSymlinkOrJunction(info) {
				continue
			}
			raw, rerr := fsutil.ReadRegularUTF8Bounded(targetPath, MaxHookSettingsBytes)
			if rerr == nil && strings.Contains(raw, legacyHookCmdPrefix) {
				add(capEntry.RepoPathRel)
			}
		case "script":
			for _, ev := range canonicalClineEvents {
				scriptRel := filepath.ToSlash(filepath.Join(filepath.FromSlash(capEntry.RepoPathRel), ev))
				scriptPath := filepath.Join(targetPath, ev)
				info, lerr := os.Lstat(scriptPath)
				if lerr != nil || !info.Mode().IsRegular() || fsutil.IsInfoSymlinkOrJunction(info) {
					continue
				}
				raw, rerr := fsutil.ReadRegularUTF8Bounded(scriptPath, MaxHookSettingsBytes)
				if rerr == nil && (hasExactLine(raw, legacyClineManagedHookSentinel) || strings.Contains(raw, legacyHookCmdPrefix)) {
					add(scriptRel)
				}
			}
		}
	}
	slices.Sort(out)
	return out
}

// MigrateAndRefreshRepoHarnessHooks inspects all 15 supported repo-level
// harness hook paths from HarnessHookRegistry(). For existing files/dirs that
// contain legacy StewardKit hooks or Maldrek-managed hooks, it rewrites legacy
// tokens first (avoiding duplicate entries) and upgrades drifted events/matchers
// via InstallHarnessHooks while preserving all custom user hooks & YAML comments.
// Never creates hook files for harnesses not already configured in the repo.
func MigrateAndRefreshRepoHarnessHooks(
	ctx context.Context,
	repoRoot string,
	cfg *config.Config,
	check, dryRun bool,
) ([]LegacyHealAction, []string) {
	if ctx == nil {
		ctx = context.Background()
	}
	actions := []LegacyHealAction{}
	warnings := []string{}
	if strings.TrimSpace(repoRoot) == "" {
		return actions, warnings
	}
	if cfg != nil && cfg.Mode == config.ModeExcluded {
		return actions, warnings
	}
	resolvedRoot, err := resolveHookRepoRoot(repoRoot, nil, "")
	if err != nil {
		warnings = append(warnings, fmt.Sprintf("unable to resolve repo root for harness hook migration: %s", prescreens.RedactSecretsInText(err.Error())))
		return actions, warnings
	}

	// 1. Handle renamed legacy repo hook files (.github/hooks/stewardkit.json -> maldrek.json,
	//    .kiro/hooks/stewardkit.json -> maldrek.json).
	renamedLegacy := []struct {
		harnessID string
		legacyRel string
		targetRel string
	}{
		{harnessID: "copilot", legacyRel: legacyCopilotRepoHooksRel, targetRel: ".github/hooks/maldrek.json"},
		{harnessID: "kiro", legacyRel: legacyKiroUserHooksRel, targetRel: ".kiro/hooks/maldrek.json"},
	}
	for _, item := range renamedLegacy {
		legacyPath := filepath.Join(resolvedRoot, filepath.FromSlash(item.legacyRel))
		targetPath := filepath.Join(resolvedRoot, filepath.FromSlash(item.targetRel))
		info, lerr := os.Lstat(legacyPath)
		if lerr != nil || !info.Mode().IsRegular() || fsutil.IsInfoSymlinkOrJunction(info) {
			continue
		}
		raw, rerr := fsutil.ReadRegularUTF8Bounded(legacyPath, MaxHookSettingsBytes)
		if rerr != nil {
			warnings = append(warnings, fmt.Sprintf("unable to read legacy %s hooks %s: %s", item.harnessID, item.legacyRel, prescreens.RedactSecretsInText(rerr.Error())))
			continue
		}
		if !strings.Contains(raw, legacyHookCmdPrefix) {
			continue
		}
		targetExists := pathExistsNoFollow(targetPath)
		if targetExists {
			if isPurelyManagedJSONHooks(raw) {
				if check {
					actions = append(actions, LegacyHealAction{
						Category: "repo_hook",
						Harness:  item.harnessID,
						Source:   item.legacyRel,
						Target:   item.targetRel,
						Action:   "drift",
						Detail:   fmt.Sprintf("duplicate purely managed legacy %s (%s already exists)", item.legacyRel, item.targetRel),
					})
					continue
				}
				if dryRun {
					actions = append(actions, LegacyHealAction{
						Category: "repo_hook",
						Harness:  item.harnessID,
						Source:   item.legacyRel,
						Target:   item.targetRel,
						Action:   "would_remove_duplicate",
					})
					continue
				}
				if err := os.Remove(legacyPath); err != nil && !errors.Is(err, os.ErrNotExist) {
					warnings = append(warnings, fmt.Sprintf("unable to remove legacy %s hooks %s: %s", item.harnessID, item.legacyRel, prescreens.RedactSecretsInText(err.Error())))
					continue
				}
				actions = append(actions, LegacyHealAction{
					Category: "repo_hook",
					Harness:  item.harnessID,
					Source:   item.legacyRel,
					Target:   item.targetRel,
					Action:   "removed_duplicate",
					Detail:   fmt.Sprintf("removed purely managed duplicate legacy %s (%s already exists)", item.legacyRel, item.targetRel),
				})
				continue
			}
			if check {
				actions = append(actions, LegacyHealAction{
					Category: "repo_hook",
					Harness:  item.harnessID,
					Source:   item.legacyRel,
					Target:   item.targetRel,
					Action:   "drift",
					Detail:   fmt.Sprintf("both %s and %s exist and legacy file has custom hooks; preserved for manual review", item.legacyRel, item.targetRel),
				})
				continue
			}
			warnMsg := fmt.Sprintf("both %s and %s exist and legacy %s hooks file has custom hooks; preserved for manual review", item.legacyRel, item.targetRel, item.harnessID)
			warnings = append(warnings, warnMsg)
			actions = append(actions, LegacyHealAction{
				Category: "repo_hook",
				Harness:  item.harnessID,
				Source:   item.legacyRel,
				Target:   item.targetRel,
				Action:   "warning",
				Detail:   warnMsg,
			})
			continue
		}
		updated, changed, jerr := rewriteJSONLegacyHooks(raw, item.harnessID)
		if jerr != nil {
			warnings = append(warnings, fmt.Sprintf("unable to parse legacy %s hooks %s: %s", item.harnessID, item.legacyRel, prescreens.RedactSecretsInText(jerr.Error())))
			continue
		}
		if !changed {
			continue
		}
		if check {
			actions = append(actions, LegacyHealAction{
				Category: "repo_hook",
				Harness:  item.harnessID,
				Source:   item.legacyRel,
				Target:   item.targetRel,
				Action:   "drift",
			})
			continue
		}
		if dryRun {
			actions = append(actions, LegacyHealAction{
				Category: "repo_hook",
				Harness:  item.harnessID,
				Source:   item.legacyRel,
				Target:   item.targetRel,
				Action:   "would_migrate",
			})
			continue
		}
		if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
			warnings = append(warnings, fmt.Sprintf("unable to create %s hooks dir: %s", item.harnessID, prescreens.RedactSecretsInText(err.Error())))
			continue
		}
		if err := fsutil.WriteFileAtomic(targetPath, updated, info.Mode().Perm()); err != nil {
			warnings = append(warnings, fmt.Sprintf("unable to write %s hooks %s: %s", item.harnessID, item.targetRel, prescreens.RedactSecretsInText(err.Error())))
			continue
		}
		if err := os.Remove(legacyPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			warnings = append(warnings, fmt.Sprintf("unable to remove legacy %s hooks %s: %s", item.harnessID, item.legacyRel, prescreens.RedactSecretsInText(err.Error())))
			continue
		}
		actions = append(actions, LegacyHealAction{
			Category: "repo_hook",
			Harness:  item.harnessID,
			Source:   item.legacyRel,
			Target:   item.targetRel,
			Action:   "migrated",
		})
	}

	// 2. Iterate all 15 supported repo-level harness hook targets.
	for _, capEntry := range HarnessHookRegistry() {
		if capEntry.Status != HarnessHookSupported || capEntry.RepoPathRel == "" {
			continue
		}
		targetPath := filepath.Join(resolvedRoot, filepath.FromSlash(capEntry.RepoPathRel))
		switch capEntry.ConfigKind {
		case "json":
			a, w := migrateAndRefreshStructuredRepoHook(ctx, resolvedRoot, cfg, capEntry, targetPath, check, dryRun, "hooks", func(raw string) ([]byte, bool, error) {
				return rewriteJSONLegacyHooks(raw, capEntry.ID)
			})
			actions = append(actions, a...)
			warnings = append(warnings, w...)

		case "yaml":
			a, w := migrateAndRefreshStructuredRepoHook(ctx, resolvedRoot, cfg, capEntry, targetPath, check, dryRun, "config", func(raw string) ([]byte, bool, error) {
				return rewriteHermesYAMLLegacyHooks(raw, targetPath)
			})
			actions = append(actions, a...)
			warnings = append(warnings, w...)

		case "script":
			anyLegacy := false
			anyMaldrek := false
			for _, ev := range canonicalClineEvents {
				scriptPath := filepath.Join(targetPath, ev)
				info, lerr := os.Lstat(scriptPath)
				if lerr != nil || !info.Mode().IsRegular() || fsutil.IsInfoSymlinkOrJunction(info) {
					continue
				}
				raw, rerr := fsutil.ReadRegularUTF8Bounded(scriptPath, MaxHookSettingsBytes)
				if rerr != nil {
					warnings = append(warnings, fmt.Sprintf("unable to read Cline repo hook %s/%s: %s", capEntry.RepoPathRel, ev, prescreens.RedactSecretsInText(rerr.Error())))
					continue
				}
				hasLegacy := hasExactLine(raw, legacyClineManagedHookSentinel) || strings.Contains(raw, legacyHookCmdPrefix)
				hasMaldrek := hasExactLine(raw, clineManagedHookSentinel) || strings.Contains(raw, maldrekHookCmdPrefix)
				if hasLegacy {
					anyLegacy = true
					scriptRel := filepath.ToSlash(filepath.Join(filepath.FromSlash(capEntry.RepoPathRel), ev))
					if check {
						actions = append(actions, LegacyHealAction{
							Category: "repo_hook",
							Harness:  capEntry.ID,
							Source:   scriptRel,
							Target:   scriptRel,
							Action:   "drift",
						})
						continue
					}
					if dryRun {
						actions = append(actions, LegacyHealAction{
							Category: "repo_hook",
							Harness:  capEntry.ID,
							Source:   scriptRel,
							Target:   scriptRel,
							Action:   "would_rewrite",
						})
						continue
					}
					updated := strings.ReplaceAll(raw, legacyClineManagedHookSentinel, clineManagedHookSentinel)
					updated = strings.ReplaceAll(updated, "exec "+legacyHookCmdPrefix, "exec "+maldrekHookCmdPrefix)
					if updated != raw {
						if err := fsutil.WriteFileAtomic(scriptPath, []byte(updated), info.Mode().Perm()); err != nil {
							warnings = append(warnings, fmt.Sprintf("unable to write Cline repo hook %s: %s", scriptRel, prescreens.RedactSecretsInText(err.Error())))
							continue
						}
						actions = append(actions, LegacyHealAction{
							Category: "repo_hook",
							Harness:  capEntry.ID,
							Source:   scriptRel,
							Target:   scriptRel,
							Action:   "rewritten",
						})
					}
				}
				if hasMaldrek {
					anyMaldrek = true
				}
			}
			if !anyLegacy && anyMaldrek {
				a, w := refreshRepoHarnessHook(ctx, resolvedRoot, cfg, capEntry, targetPath, check, dryRun, false, "hooks")
				actions = append(actions, a...)
				warnings = append(warnings, w...)
			} else if anyLegacy && !check && !dryRun {
				if _, ierr := InstallHarnessHooks(ctx, resolvedRoot, HarnessHookOptions{
					Harness:      capEntry.ID,
					Config:       cfg,
					SettingsPath: targetPath,
				}); ierr != nil {
					warnings = append(warnings, fmt.Sprintf("unable to refresh Cline repo hooks %s: %s", capEntry.RepoPathRel, prescreens.RedactSecretsInText(ierr.Error())))
				}
			}

		case "plugin":
			info, lerr := os.Lstat(targetPath)
			if lerr != nil || !info.Mode().IsRegular() || fsutil.IsInfoSymlinkOrJunction(info) {
				continue
			}
			raw, rerr := fsutil.ReadRegularUTF8Bounded(targetPath, MaxHookSettingsBytes)
			if rerr != nil {
				warnings = append(warnings, fmt.Sprintf("unable to read %s repo plugin %s: %s", capEntry.ID, capEntry.RepoPathRel, prescreens.RedactSecretsInText(rerr.Error())))
				continue
			}
			if !hasExactLine(raw, tsPluginManagedHookSentinel) {
				continue
			}
			a, w := refreshRepoHarnessHook(ctx, resolvedRoot, cfg, capEntry, targetPath, check, dryRun, false, "plugin")
			actions = append(actions, a...)
			warnings = append(warnings, w...)
		}
	}

	return actions, warnings
}

func migrateAndRefreshStructuredRepoHook(
	ctx context.Context,
	resolvedRoot string,
	cfg *config.Config,
	capEntry HarnessHookCapability,
	targetPath string,
	check, dryRun bool,
	kindLabel string,
	rewriteFn func(string) ([]byte, bool, error),
) ([]LegacyHealAction, []string) {
	info, lerr := os.Lstat(targetPath)
	if lerr != nil || !info.Mode().IsRegular() || fsutil.IsInfoSymlinkOrJunction(info) {
		return nil, nil
	}
	raw, rerr := fsutil.ReadRegularUTF8Bounded(targetPath, MaxHookSettingsBytes)
	if rerr != nil {
		return nil, []string{fmt.Sprintf("unable to read %s repo %s %s: %s", capEntry.ID, kindLabel, capEntry.RepoPathRel, prescreens.RedactSecretsInText(rerr.Error()))}
	}
	hasLegacy := strings.Contains(raw, legacyHookCmdPrefix) ||
		(capEntry.ID == "antigravity" && strings.Contains(raw, legacyAntigravityHookName))
	hasMaldrek := strings.Contains(raw, maldrekHookCmdPrefix) ||
		(capEntry.ID == "antigravity" && strings.Contains(raw, antigravityMaldrekHookName))
	if !hasLegacy && !hasMaldrek {
		return nil, nil
	}
	if hasLegacy && (check || dryRun) {
		action := "would_rewrite"
		if check {
			action = "drift"
		}
		return []LegacyHealAction{{
			Category: "repo_hook",
			Harness:  capEntry.ID,
			Source:   capEntry.RepoPathRel,
			Target:   capEntry.RepoPathRel,
			Action:   action,
		}}, nil
	}
	rewrote := false
	if hasLegacy {
		updated, changed, err := rewriteFn(raw)
		if err != nil {
			return nil, []string{fmt.Sprintf("unable to parse %s repo %s %s: %s", capEntry.ID, kindLabel, capEntry.RepoPathRel, prescreens.RedactSecretsInText(err.Error()))}
		}
		if changed {
			if err := fsutil.WriteFileAtomic(targetPath, updated, info.Mode().Perm()); err != nil {
				return nil, []string{fmt.Sprintf("unable to write %s repo %s %s: %s", capEntry.ID, kindLabel, capEntry.RepoPathRel, prescreens.RedactSecretsInText(err.Error()))}
			}
			rewrote = true
		}
	}
	return refreshRepoHarnessHook(ctx, resolvedRoot, cfg, capEntry, targetPath, check, dryRun, rewrote, kindLabel)
}

func refreshRepoHarnessHook(
	ctx context.Context,
	resolvedRoot string,
	cfg *config.Config,
	capEntry HarnessHookCapability,
	targetPath string,
	check, dryRun, rewrote bool,
	kindLabel string,
) ([]LegacyHealAction, []string) {
	opts := HarnessHookOptions{
		Harness:      capEntry.ID,
		Config:       cfg,
		SettingsPath: targetPath,
	}
	if check || dryRun {
		chk, cerr := CheckHarnessHooks(ctx, resolvedRoot, opts)
		if cerr == nil && chk != nil && chk.Action == HarnessActionDrifted {
			action := "would_refresh"
			if check {
				action = "drift"
			}
			return []LegacyHealAction{{
				Category: "repo_hook",
				Harness:  capEntry.ID,
				Source:   capEntry.RepoPathRel,
				Target:   capEntry.RepoPathRel,
				Action:   action,
			}}, nil
		}
		return nil, nil
	}
	inst, ierr := InstallHarnessHooks(ctx, resolvedRoot, opts)
	if ierr != nil {
		label := capEntry.ID
		if capEntry.ID == "cline" {
			label = "Cline"
		}
		return nil, []string{fmt.Sprintf("unable to refresh %s repo %s %s: %s", label, kindLabel, capEntry.RepoPathRel, prescreens.RedactSecretsInText(ierr.Error()))}
	}
	if rewrote {
		return []LegacyHealAction{{
			Category: "repo_hook",
			Harness:  capEntry.ID,
			Source:   capEntry.RepoPathRel,
			Target:   capEntry.RepoPathRel,
			Action:   "rewritten",
		}}, nil
	}
	if inst != nil && inst.Action == HarnessActionInstalled {
		return []LegacyHealAction{{
			Category: "repo_hook",
			Harness:  capEntry.ID,
			Source:   capEntry.RepoPathRel,
			Target:   capEntry.RepoPathRel,
			Action:   "refreshed",
		}}, nil
	}
	return nil, nil
}
