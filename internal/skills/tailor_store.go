package skills

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"go.yaml.in/yaml/v4"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/fsutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/harnesses"
	"github.com/mitchell-abbott/maldrek/v3/internal/installer"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
)

const (
	tailoredCacheDirPerm  os.FileMode = 0o700
	tailoredCacheFilePerm os.FileMode = 0o600
	tailoredRepoDirPerm   os.FileMode = 0o755
	tailoredRepoFilePerm  os.FileMode = 0o644

	maxStoreDirEntries = 512
)

var (
	domainSlugRE      = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	strictFMKeyRE     = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
	strictFMNameValRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

	windowsReservedDomainSlugs = map[string]bool{
		"con": true, "prn": true, "aux": true, "nul": true,
		"com0": true, "com1": true, "com2": true, "com3": true, "com4": true,
		"com5": true, "com6": true, "com7": true, "com8": true, "com9": true,
		"lpt0": true, "lpt1": true, "lpt2": true, "lpt3": true, "lpt4": true,
		"lpt5": true, "lpt6": true, "lpt7": true, "lpt8": true, "lpt9": true,
	}

	managedSkillNameSet = func() map[string]bool {
		m := make(map[string]bool, len(installer.ManagedSkillNames))
		for _, n := range installer.ManagedSkillNames {
			m[strings.ToLower(strings.TrimSpace(n))] = true
		}
		return m
	}()
)

func isReservedManagedSkillName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return false
	}
	return (strings.HasPrefix(lower, "maldrek-") && !strings.HasPrefix(lower, "maldrek-tailored-")) || strings.HasPrefix(lower, "steward-") || managedSkillNameSet[lower]
}

// TailoredFreshness classifies the cache/store freshness state of a tailored skill.
type TailoredFreshness string

const (
	FreshnessFresh            TailoredFreshness = "fresh"
	FreshnessStaleVersion     TailoredFreshness = "stale_version"
	FreshnessStaleFingerprint TailoredFreshness = "stale_fingerprint"
	FreshnessStaleTTL         TailoredFreshness = "stale_ttl"
	FreshnessInvalid          TailoredFreshness = "invalid"
)

// TailoredStorageKind identifies where a tailored skill is stored.
type TailoredStorageKind string

const (
	TailoredStorageCache TailoredStorageKind = "cache"
	TailoredStorageRepo  TailoredStorageKind = "repo"
)

// TailoredSkillMeta captures the structured YAML frontmatter metadata of a tailored SKILL.md.
type TailoredSkillMeta struct {
	Name                 string `json:"name"`
	Description          string `json:"description"`
	Tailored             bool   `json:"tailored"`
	Domain               string `json:"domain"`
	RecommendedModelTier string `json:"recommended_model_tier,omitempty"`
	RecommendedEffort    string `json:"recommended_effort,omitempty"`
	MaldrekVersion       string `json:"maldrek_version"`
	StackManifestHash    string `json:"stack_manifest_hash"`
	RulesHash            string `json:"rules_hash"`
	GeneratedAt          string `json:"generated_at"`
	PromotedFrom         string `json:"promoted_from,omitempty"`
	PromotedAt           string `json:"promoted_at,omitempty"`
}

// RedactedCopy returns a copy of TailoredSkillMeta with defense-in-depth secret
// redaction applied to all string metadata fields.
func (m TailoredSkillMeta) RedactedCopy() TailoredSkillMeta {
	return TailoredSkillMeta{
		Name:                 prescreens.RedactSecretsInText(m.Name),
		Description:          prescreens.RedactSecretsInText(m.Description),
		Tailored:             m.Tailored,
		Domain:               prescreens.RedactSecretsInText(m.Domain),
		RecommendedModelTier: prescreens.RedactSecretsInText(m.RecommendedModelTier),
		RecommendedEffort:    prescreens.RedactSecretsInText(m.RecommendedEffort),
		MaldrekVersion:       prescreens.RedactSecretsInText(m.MaldrekVersion),
		StackManifestHash:    prescreens.RedactSecretsInText(m.StackManifestHash),
		RulesHash:            prescreens.RedactSecretsInText(m.RulesHash),
		GeneratedAt:          prescreens.RedactSecretsInText(m.GeneratedAt),
		PromotedFrom:         prescreens.RedactSecretsInText(m.PromotedFrom),
		PromotedAt:           prescreens.RedactSecretsInText(m.PromotedAt),
	}
}

// MarshalJSON serializes TailoredSkillMeta with SetEscapeHTML(false) and
// defense-in-depth secret redaction.
func (m TailoredSkillMeta) MarshalJSON() ([]byte, error) {
	type tailoredSkillMetaAlias TailoredSkillMeta
	return prescreens.MarshalJSONNoEscape(tailoredSkillMetaAlias(m.RedactedCopy()))
}

// TailoredSkillRecord represents a single inspected tailored skill and its freshness evaluation.
type TailoredSkillRecord struct {
	Domain    string              `json:"domain"`
	Path      string              `json:"path"`
	Storage   TailoredStorageKind `json:"storage"`
	Meta      TailoredSkillMeta   `json:"meta"`
	Freshness TailoredFreshness   `json:"freshness"`
	Reason    string              `json:"reason,omitempty"`
	Content   string              `json:"-"`
}

// RedactedCopy returns a copy of TailoredSkillRecord with defense-in-depth
// secret redaction applied across all serialized string fields.
func (r TailoredSkillRecord) RedactedCopy() TailoredSkillRecord {
	return TailoredSkillRecord{
		Domain:    prescreens.RedactSecretsInText(r.Domain),
		Path:      prescreens.RedactSecretsInText(r.Path),
		Storage:   TailoredStorageKind(prescreens.RedactSecretsInText(string(r.Storage))),
		Meta:      r.Meta.RedactedCopy(),
		Freshness: TailoredFreshness(prescreens.RedactSecretsInText(string(r.Freshness))),
		Reason:    prescreens.RedactSecretsInText(r.Reason),
	}
}

// MarshalJSON serializes TailoredSkillRecord with SetEscapeHTML(false) and
// defense-in-depth secret redaction.
func (r TailoredSkillRecord) MarshalJSON() ([]byte, error) {
	type tailoredSkillRecordAlias TailoredSkillRecord
	return prescreens.MarshalJSONNoEscape(tailoredSkillRecordAlias(r.RedactedCopy()))
}

// TailorStoreOptions configures cache/repo tailored skill store resolution and operations.
type TailorStoreOptions struct {
	RepoRoot         string
	Config           *config.Config
	CacheDirOverride string
	// StorageOverride optionally selects "cache" or "repo". In Global Mode,
	// storage always resolves to "cache" and requesting "repo" fails closed.
	StorageOverride string
	// HomeDir, Env, and Platform optionally override host environment resolution
	// when CacheDirOverride is empty, keeping callers passing HomeDir hermetic.
	HomeDir  string
	Env      map[string]string
	Platform string
	// Now overrides time.Now for deterministic TTL tests.
	Now func() time.Time
	// DryRun reports planned cache removals and freed bytes without deleting files.
	DryRun bool
}

// TailoredSkillValidationRecord captures a root-confined, Gate A-E validated
// tailored specialist skill loaded from either repo or cache storage.
type TailoredSkillValidationRecord struct {
	Domain    string              `json:"domain"`
	Path      string              `json:"path"`
	Storage   TailoredStorageKind `json:"storage"`
	Meta      TailoredSkillMeta   `json:"meta"`
	Valid     bool                `json:"valid"`
	Freshness TailoredFreshness   `json:"freshness"`
	Reason    string              `json:"reason,omitempty"`
	Errors    []ValidationIssue   `json:"errors"`
	Warnings  []ValidationIssue   `json:"warnings"`
}

// RedactedCopy returns a deep copy of TailoredSkillValidationRecord with
// guaranteed non-nil slices and defense-in-depth secret redaction.
func (r TailoredSkillValidationRecord) RedactedCopy() TailoredSkillValidationRecord {
	return TailoredSkillValidationRecord{
		Domain:    prescreens.RedactSecretsInText(r.Domain),
		Path:      prescreens.RedactSecretsInText(r.Path),
		Storage:   TailoredStorageKind(prescreens.RedactSecretsInText(string(r.Storage))),
		Meta:      r.Meta.RedactedCopy(),
		Valid:     r.Valid,
		Freshness: TailoredFreshness(prescreens.RedactSecretsInText(string(r.Freshness))),
		Reason:    prescreens.RedactSecretsInText(r.Reason),
		Errors:    redactValidationIssues(r.Errors),
		Warnings:  redactValidationIssues(r.Warnings),
	}
}

// MarshalJSON serializes TailoredSkillValidationRecord with SetEscapeHTML(false),
// guaranteed non-nil slices (`[]`, never `null`), and defense-in-depth secret
// redaction.
func (r TailoredSkillValidationRecord) MarshalJSON() ([]byte, error) {
	type tailoredSkillValidationRecordAlias TailoredSkillValidationRecord
	return prescreens.MarshalJSONNoEscape(tailoredSkillValidationRecordAlias(r.RedactedCopy()))
}

// TailorCacheCleanResult reports outcomes of PruneTailoredCache and ClearTailoredCache.
type TailorCacheCleanResult struct {
	CacheDir       string   `json:"cache_dir"`
	RemovedDomains []string `json:"removed_domains"`
	RemovedPaths   []string `json:"removed_paths,omitempty"`
	KeptDomains    []string `json:"kept_domains"`
	Skipped        []string `json:"skipped,omitempty"`
	FreedBytes     int64    `json:"freed_bytes,omitempty"`
}

// RedactedCopy returns a deep copy of TailorCacheCleanResult with guaranteed
// non-nil RemovedDomains/KeptDomains slices and defense-in-depth secret redaction.
func (r *TailorCacheCleanResult) RedactedCopy() TailorCacheCleanResult {
	if r == nil {
		return TailorCacheCleanResult{
			RemovedDomains: []string{},
			KeptDomains:    []string{},
		}
	}
	return TailorCacheCleanResult{
		CacheDir:       prescreens.RedactSecretsInText(r.CacheDir),
		RemovedDomains: prescreens.RedactStringSlice(r.RemovedDomains),
		RemovedPaths:   redactOptionalStringSlice(r.RemovedPaths),
		KeptDomains:    prescreens.RedactStringSlice(r.KeptDomains),
		Skipped:        redactOptionalStringSlice(r.Skipped),
		FreedBytes:     r.FreedBytes,
	}
}

// MarshalJSON serializes TailorCacheCleanResult with SetEscapeHTML(false),
// guaranteed non-nil slices (`[]`, never `null`), and defense-in-depth secret
// redaction.
func (r TailorCacheCleanResult) MarshalJSON() ([]byte, error) {
	type tailorCacheCleanResultAlias TailorCacheCleanResult
	return prescreens.MarshalJSONNoEscape(tailorCacheCleanResultAlias(r.RedactedCopy()))
}

// PromoteTailoredOptions configures PromoteTailoredSkill.
type PromoteTailoredOptions struct {
	Store      TailorStoreOptions
	Domain     string
	SourcePath string   // optional explicit SKILL.md path; when set, validates and derives domain from frontmatter
	Target     string   // "global" or "repo"
	Harnesses  []string // for Target == "global"; defaults to cfg.Harnesses or detected global harnesses
	HomeDir    string
	Env        map[string]string
	Platform   string
	Force      bool
	DryRun     bool
}

// PromoteAction records a single destination action taken (or planned under DryRun).
type PromoteAction struct {
	Harness    string `json:"harness,omitempty"`
	TargetPath string `json:"target_path"`
	Status     string `json:"status"` // "promoted", "would_promote", "overwritten", "would_overwrite"
}

// RedactedCopy returns a copy of PromoteAction with defense-in-depth secret
// redaction applied.
func (a PromoteAction) RedactedCopy() PromoteAction {
	return PromoteAction{
		Harness:    prescreens.RedactSecretsInText(a.Harness),
		TargetPath: prescreens.RedactSecretsInText(a.TargetPath),
		Status:     prescreens.RedactSecretsInText(a.Status),
	}
}

// MarshalJSON serializes PromoteAction with SetEscapeHTML(false) and
// defense-in-depth secret redaction.
func (a PromoteAction) MarshalJSON() ([]byte, error) {
	type promoteActionAlias PromoteAction
	return prescreens.MarshalJSONNoEscape(promoteActionAlias(a.RedactedCopy()))
}

// PromoteTailoredResult summarizes PromoteTailoredSkill results.
type PromoteTailoredResult struct {
	Domain       string          `json:"domain"`
	SourcePath   string          `json:"source_path"`
	PromotedFrom string          `json:"promoted_from"`
	Target       string          `json:"target"`
	DryRun       bool            `json:"dry_run"`
	PromotedAt   string          `json:"promoted_at"`
	Actions      []PromoteAction `json:"actions"`
}

// RedactedCopy returns a deep copy of PromoteTailoredResult with a guaranteed
// non-nil Actions slice and defense-in-depth secret redaction.
func (r *PromoteTailoredResult) RedactedCopy() PromoteTailoredResult {
	if r == nil {
		return PromoteTailoredResult{
			Actions: []PromoteAction{},
		}
	}
	actions := make([]PromoteAction, len(r.Actions))
	for i, a := range r.Actions {
		actions[i] = a.RedactedCopy()
	}
	return PromoteTailoredResult{
		Domain:       prescreens.RedactSecretsInText(r.Domain),
		SourcePath:   prescreens.RedactSecretsInText(r.SourcePath),
		PromotedFrom: prescreens.RedactSecretsInText(r.PromotedFrom),
		Target:       prescreens.RedactSecretsInText(r.Target),
		DryRun:       r.DryRun,
		PromotedAt:   prescreens.RedactSecretsInText(r.PromotedAt),
		Actions:      actions,
	}
}

// MarshalJSON serializes PromoteTailoredResult with SetEscapeHTML(false),
// guaranteed non-nil Actions (`[]`, never `null`), and defense-in-depth secret
// redaction.
func (r PromoteTailoredResult) MarshalJSON() ([]byte, error) {
	type promoteTailoredResultAlias PromoteTailoredResult
	return prescreens.MarshalJSONNoEscape(promoteTailoredResultAlias(r.RedactedCopy()))
}

// ValidateDomainSlug validates and trims a specialist domain slug.
// Requires lowercase `^[a-z0-9][a-z0-9-]{0,63}$` and rejects traversal,
// separators, uppercase, whitespace, control chars, Windows DOS device names,
// and reserved Maldrek/StewardKit managed skill names (`maldrek-*`, `steward-*`).
func ValidateDomainSlug(domain string) (string, error) {
	trimmed := strings.TrimSpace(domain)
	if !domainSlugRE.MatchString(trimmed) {
		return "", newSkillsError(
			"invalid domain slug %q: must match ^[a-z0-9][a-z0-9-]{0,63}$ (lowercase alphanumeric and hyphens only)",
			prescreens.RedactSecretsInText(domain),
		)
	}
	if windowsReservedDomainSlugs[trimmed] {
		return "", newSkillsError("invalid domain slug %q: reserved Windows device name", prescreens.RedactSecretsInText(domain))
	}
	if isReservedManagedSkillName(trimmed) {
		return "", newSkillsError("invalid domain slug %q: reserved Maldrek managed skill name", prescreens.RedactSecretsInText(domain))
	}
	return trimmed, nil
}

func validateDirPathNoSymlinkLeaf(rawPath, label string) (string, error) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" || strings.ContainsRune(trimmed, 0) {
		return "", newSkillsError("invalid %s %q: empty or contains NUL", label, prescreens.RedactSecretsInText(rawPath))
	}
	resolved, err := fsutil.ResolveExistingPrefix(filepath.Clean(trimmed))
	if err != nil {
		return "", wrapSkillsError(err, "invalid %s %q: %s", label, prescreens.RedactSecretsInText(rawPath), prescreens.RedactSecretsInText(err.Error()))
	}
	return resolved, nil
}

func openVerifiedSegmentsInRoot(baseDir string, segments []string) (*os.Root, string, error) {
	resolvedBase, err := fsutil.ResolveExistingPrefix(baseDir)
	if err != nil {
		return nil, "", wrapSkillsError(err, "%s", prescreens.RedactSecretsInText(err.Error()))
	}
	cur := resolvedBase
	for _, seg := range segments {
		if seg == "" || seg == "." || seg == ".." || strings.ContainsAny(seg, `/\`) {
			return nil, "", wrapSkillsError(fsutil.ErrInvalidPath, "invalid path segment %q", prescreens.RedactSecretsInText(seg))
		}
		cur = filepath.Join(cur, seg)
	}
	rootHandle, oerr := os.OpenRoot(cur)
	if oerr != nil {
		if errors.Is(oerr, os.ErrNotExist) {
			return nil, "", oerr
		}
		return nil, "", wrapSkillsError(oerr, "%s", prescreens.RedactSecretsInText(oerr.Error()))
	}
	return rootHandle, cur, nil
}

func equalResolvedPathForOS(a, b, plat string) bool {
	ca := filepath.Clean(a)
	cb := filepath.Clean(b)
	if fsutil.IsWindowsPlatform(plat) {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

func isContainedInResolvedHomeWithEnv(candidate, resolvedHome string, env map[string]string, plat string) bool {
	if strings.TrimSpace(candidate) == "" || strings.TrimSpace(resolvedHome) == "" {
		return false
	}
	expanded, err := config.ExpandUserWithEnv(candidate, env, plat)
	if err != nil {
		return false
	}
	resolvedCand, err := fsutil.ResolveExistingPrefix(expanded)
	if err != nil {
		resolvedCand = filepath.Clean(expanded)
	}
	return fsutil.IsWithinRoot(resolvedHome, resolvedCand)
}

func isContainedInResolvedHome(candidate, resolvedHome string) bool {
	return isContainedInResolvedHomeWithEnv(candidate, resolvedHome, nil, "")
}

func osNativeCacheSubdir(homeDir, plat string) string {
	if fsutil.IsWindowsPlatform(plat) {
		return filepath.Join(homeDir, "AppData", "Local")
	}
	if strings.EqualFold(strings.TrimSpace(plat), "darwin") {
		return filepath.Join(homeDir, "Library", "Caches")
	}
	return filepath.Join(homeDir, ".cache")
}

func isTrulyAbsoluteEnvPathForOS(raw, plat string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsRune(trimmed, 0) {
		return false
	}
	if !fsutil.IsWindowsPlatform(plat) {
		return strings.HasPrefix(trimmed, "/")
	}
	// Windows: drive-absolute (C:\ or C:/), or UNC (\\server\share or \\?\UNC\server\share).
	if len(trimmed) >= 3 && ((trimmed[0] >= 'A' && trimmed[0] <= 'Z') || (trimmed[0] >= 'a' && trimmed[0] <= 'z')) && trimmed[1] == ':' && (trimmed[2] == '\\' || trimmed[2] == '/') {
		return true
	}
	if strings.HasPrefix(trimmed, `\\?\`) || strings.HasPrefix(trimmed, `\\.\`) {
		rest := trimmed[4:]
		if strings.HasPrefix(strings.ToUpper(rest), `UNC\`) {
			rest = rest[4:]
			return hasValidUNCPair(rest)
		}
		return len(rest) >= 3 && ((rest[0] >= 'A' && rest[0] <= 'Z') || (rest[0] >= 'a' && rest[0] <= 'z')) && rest[1] == ':' && (rest[2] == '\\' || rest[2] == '/')
	}
	if strings.HasPrefix(trimmed, `\\`) {
		return hasValidUNCPair(trimmed[2:])
	}
	return false
}

func hasValidUNCPair(rest string) bool {
	if rest == "" || rest[0] == '\\' || rest[0] == '/' {
		return false
	}
	sep := strings.IndexAny(rest, `\/`)
	if sep <= 0 || sep+1 >= len(rest) {
		return false
	}
	share := rest[sep+1:]
	return share != "" && share[0] != '\\' && share[0] != '/'
}

func isTailorEnvPathAbsForOS(raw, plat string) bool {
	if isTrulyAbsoluteEnvPathForOS(raw, plat) {
		return true
	}
	return !fsutil.IsWindowsPlatform(plat) && runtime.GOOS == "windows" && isTrulyAbsoluteEnvPathForOS(raw, "windows")
}

// resolveTailorCacheBaseForStore is the single canonical resolver for the external
// tailored-specialist cache base directory across all store operations (read, write,
// validate, list, prune, clear). Mirrors internal/config/paths.go isolation rules:
//   - CacheDirOverride wins when non-empty.
//   - When opts.Env != nil, never consults ambient os.Getenv, os.UserCacheDir, or os.UserHomeDir.
//   - When opts.Env == nil and a custom HomeDir != os.UserHomeDir() is provided, ambient
//     XDG_CACHE_HOME/LOCALAPPDATA pointing outside HomeDir are ignored so --home stays hermetic.
//   - Default host resolution matches os.UserCacheDir() (~/Library/Caches on macOS,
//     %LOCALAPPDATA% on Windows, ~/.cache on Linux) while honoring XDG_CACHE_HOME on non-Windows.
func resolveTailorCacheBaseForStore(opts TailorStoreOptions) (string, error) {
	plat := strings.ToLower(strings.TrimSpace(opts.Platform))
	if plat == "" {
		plat = runtime.GOOS
	}
	if rawOverride := strings.TrimSpace(opts.CacheDirOverride); rawOverride != "" {
		return validateCacheBaseDirWithEnv(rawOverride, "cache directory override", opts.Env, plat)
	}

	if opts.Env != nil {
		envHome := config.LookupEnvHome(opts.Env, plat)
		rawOptHome := strings.TrimSpace(opts.HomeDir)
		if strings.ContainsRune(rawOptHome, 0) {
			return "", newSkillsError("invalid home directory: contains NUL byte")
		}
		if strings.HasPrefix(rawOptHome, "~") {
			if rawOptHome == "~" || strings.HasPrefix(rawOptHome, "~/") || strings.HasPrefix(rawOptHome, `~\`) {
				if envHome == "" {
					return "", newSkillsError("unable to expand '~' in home directory %q from explicit environment (HOME/USERPROFILE not set)", prescreens.RedactSecretsInText(rawOptHome))
				}
			} else {
				return "", newSkillsError("unsupported tilde user expansion in home directory %q under explicit environment", prescreens.RedactSecretsInText(rawOptHome))
			}
		}
		if rawOptHome != "" && envHome != "" {
			if expOpt, expErr := config.ExpandUserWithEnv(rawOptHome, opts.Env, plat); expErr == nil {
				resolvedOptHome := filepath.Clean(expOpt)
				if r, rerr := fsutil.ResolveExistingPrefix(expOpt); rerr == nil {
					resolvedOptHome = r
				}
				resolvedEnvHome := filepath.Clean(envHome)
				if r, rerr := fsutil.ResolveExistingPrefix(envHome); rerr == nil {
					resolvedEnvHome = r
				}
				if !equalResolvedPathForOS(resolvedOptHome, resolvedEnvHome, plat) {
					if fsutil.IsWindowsPlatform(plat) {
						if localApp := strings.TrimSpace(opts.Env["LOCALAPPDATA"]); isTrulyAbsoluteEnvPathForOS(localApp, plat) && isContainedInResolvedHomeWithEnv(localApp, resolvedOptHome, opts.Env, plat) {
							return validateCacheBaseDirWithEnv(localApp, "LOCALAPPDATA", opts.Env, plat)
						}
					} else {
						if xdg := strings.TrimSpace(opts.Env["XDG_CACHE_HOME"]); isTailorEnvPathAbsForOS(xdg, plat) && isContainedInResolvedHomeWithEnv(xdg, resolvedOptHome, opts.Env, plat) {
							return validateCacheBaseDirWithEnv(xdg, "XDG_CACHE_HOME", opts.Env, plat)
						}
					}
					return validateCacheBaseDirWithEnv(osNativeCacheSubdir(resolvedOptHome, plat), "home cache directory", opts.Env, plat)
				}
			}
		}

		if fsutil.IsWindowsPlatform(plat) {
			if localApp := strings.TrimSpace(opts.Env["LOCALAPPDATA"]); isTrulyAbsoluteEnvPathForOS(localApp, plat) {
				return validateCacheBaseDirWithEnv(localApp, "LOCALAPPDATA", opts.Env, plat)
			}
		} else {
			if xdg := strings.TrimSpace(opts.Env["XDG_CACHE_HOME"]); isTailorEnvPathAbsForOS(xdg, plat) {
				return validateCacheBaseDirWithEnv(xdg, "XDG_CACHE_HOME", opts.Env, plat)
			}
		}
		homeRaw := rawOptHome
		if homeRaw == "" {
			homeRaw = envHome
		}
		if homeRaw == "" {
			return "", newSkillsError("unable to determine user cache directory from explicit environment")
		}
		if strings.ContainsRune(homeRaw, 0) {
			return "", newSkillsError("invalid home directory: contains NUL byte")
		}
		if strings.HasPrefix(homeRaw, "~") {
			if homeRaw == "~" || strings.HasPrefix(homeRaw, "~/") || strings.HasPrefix(homeRaw, `~\`) {
				if envHome == "" {
					return "", newSkillsError("unable to expand '~' in home directory %q from explicit environment (HOME/USERPROFILE not set)", prescreens.RedactSecretsInText(homeRaw))
				}
				if homeRaw == "~" {
					homeRaw = envHome
				} else {
					homeRaw = filepath.Join(envHome, homeRaw[2:])
				}
			} else {
				return "", newSkillsError("unsupported tilde user expansion in home directory %q under explicit environment", prescreens.RedactSecretsInText(homeRaw))
			}
		}
		return validateCacheBaseDirWithEnv(osNativeCacheSubdir(homeRaw, plat), "home cache directory", opts.Env, plat)
	}

	rawRealHome, realHomeErr := os.UserHomeDir()
	var realHome string
	if realHomeErr == nil && strings.TrimSpace(rawRealHome) != "" {
		if resolved, rerr := fsutil.ResolveExistingPrefix(rawRealHome); rerr == nil {
			realHome = resolved
		} else {
			realHome = filepath.Clean(rawRealHome)
		}
	}

	var (
		homePath   string
		customHome bool
	)
	if rawHome := strings.TrimSpace(opts.HomeDir); rawHome != "" {
		expanded, expErr := config.ExpandUser(rawHome)
		if expErr != nil {
			return "", wrapSkillsError(expErr, "unable to expand home directory %q: %v", prescreens.RedactSecretsInText(rawHome), expErr)
		}
		resolved, rerr := fsutil.ResolveExistingPrefix(expanded)
		if rerr != nil {
			return "", wrapSkillsError(rerr, "unable to resolve home directory %q: %v", prescreens.RedactSecretsInText(rawHome), rerr)
		}
		homePath = resolved
		customHome = realHome == "" || !equalResolvedPathForOS(homePath, realHome, plat)
	} else {
		homePath = realHome
		customHome = false
	}

	if !customHome {
		if fsutil.IsWindowsPlatform(plat) {
			if localApp := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); isTrulyAbsoluteEnvPathForOS(localApp, plat) {
				return validateCacheBaseDir(localApp, "LOCALAPPDATA")
			}
		} else {
			if xdg := strings.TrimSpace(os.Getenv("XDG_CACHE_HOME")); isTailorEnvPathAbsForOS(xdg, plat) {
				return validateCacheBaseDir(xdg, "XDG_CACHE_HOME")
			}
		}
		if plat == runtime.GOOS {
			if userCache, err := os.UserCacheDir(); err == nil && strings.TrimSpace(userCache) != "" {
				return validateCacheBaseDir(userCache, "user cache directory")
			}
		}
		if homePath != "" {
			return validateCacheBaseDir(osNativeCacheSubdir(homePath, plat), "home cache directory")
		}
		return "", newSkillsError("unable to determine user cache directory")
	}

	// Custom HomeDir with ambient env: only honor ambient cache env if contained within homePath.
	if fsutil.IsWindowsPlatform(plat) {
		if localApp := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); isTrulyAbsoluteEnvPathForOS(localApp, plat) && isContainedInResolvedHome(localApp, homePath) {
			return validateCacheBaseDir(localApp, "LOCALAPPDATA")
		}
	} else {
		if xdg := strings.TrimSpace(os.Getenv("XDG_CACHE_HOME")); isTailorEnvPathAbsForOS(xdg, plat) && isContainedInResolvedHome(xdg, homePath) {
			return validateCacheBaseDir(xdg, "XDG_CACHE_HOME")
		}
	}
	return validateCacheBaseDir(osNativeCacheSubdir(homePath, plat), "home cache directory")
}

// ResolveTailorCacheBase resolves the external tailored-specialist cache base
// directory honoring opts.CacheDirOverride, explicit Env, HomeDir isolation,
// and OS-native cache defaults.
func ResolveTailorCacheBase(opts TailorStoreOptions) (string, error) {
	return resolveTailorCacheBaseForStore(opts)
}

// ResolveTailorCacheRoot resolves the base tailored specialist cache directory
// (`<base>/maldrek/tailored`), honoring overrideCacheDir, then XDG_CACHE_HOME,
// then os.UserCacheDir(), with OS-native home cache fallback. Rejects symlinked
// leaves and dangling/cyclic symlink ancestors cleanly.
func ResolveTailorCacheRoot(overrideCacheDir string) (string, error) {
	return resolveTailorCacheRootForStore(TailorStoreOptions{CacheDirOverride: overrideCacheDir})
}

func resolveTailorCacheBaseWithEnv(overrideCacheDir string, lookupEnv func(string) string) (string, error) {
	if lookupEnv == nil {
		lookupEnv = os.Getenv
	}
	if rawOverride := strings.TrimSpace(overrideCacheDir); rawOverride != "" {
		return validateCacheBaseDir(rawOverride, "cache directory override")
	}
	if !fsutil.IsWindowsPlatform(runtime.GOOS) {
		if xdg := strings.TrimSpace(lookupEnv("XDG_CACHE_HOME")); isTrulyAbsoluteEnvPathForOS(xdg, runtime.GOOS) {
			return validateCacheBaseDir(xdg, "XDG_CACHE_HOME")
		}
	} else {
		if localApp := strings.TrimSpace(lookupEnv("LOCALAPPDATA")); isTrulyAbsoluteEnvPathForOS(localApp, runtime.GOOS) {
			return validateCacheBaseDir(localApp, "LOCALAPPDATA")
		}
	}
	if userCache, err := os.UserCacheDir(); err == nil && strings.TrimSpace(userCache) != "" {
		return validateCacheBaseDir(userCache, "user cache directory")
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return "", wrapSkillsError(err, "unable to determine user cache directory")
	}
	return validateCacheBaseDir(osNativeCacheSubdir(home, runtime.GOOS), "fallback home cache directory")
}

func resolveTailorCacheRootWithEnv(overrideCacheDir string, lookupEnv func(string) string) (string, error) {
	base, err := resolveTailorCacheBaseWithEnv(overrideCacheDir, lookupEnv)
	if err != nil {
		return "", err
	}
	return finishTailoredCacheRoot(base)
}

func validateCacheBaseDirWithEnv(raw, label string, env map[string]string, plat string) (string, error) {
	if strings.ContainsRune(raw, 0) {
		return "", newSkillsError("invalid %s: contains NUL byte", label)
	}
	expanded, err := config.ExpandUserWithEnv(raw, env, plat)
	if err != nil {
		return "", wrapSkillsError(err, "unable to expand %s %q: %v", label, prescreens.RedactSecretsInText(raw), err)
	}
	return validateDirPathNoSymlinkLeaf(expanded, label)
}

func validateCacheBaseDir(raw, label string) (string, error) {
	return validateCacheBaseDirWithEnv(raw, label, nil, "")
}

func validateRepoSpecialistsRelDir(rawRepoDir string) (string, error) {
	repoDir := rawRepoDir
	if strings.TrimSpace(repoDir) == "" {
		repoDir = config.DefaultSpecialistsRepoDir
	}
	specCheck := config.DefaultSpecialistsConfig()
	specCheck.RepoDir = repoDir
	if err := specCheck.Validate(); err != nil {
		return "", wrapSkillsError(err, "invalid specialists.repo_dir: %s", prescreens.RedactSecretsInText(err.Error()))
	}
	return specCheck.RepoDir, nil
}

func splitCleanRelSegments(cleanedRelDir string) []string {
	segs := make([]string, 0, 4)
	for _, seg := range strings.Split(cleanedRelDir, "/") {
		if seg != "" && seg != "." {
			segs = append(segs, seg)
		}
	}
	return segs
}

func resolveRepoSpecialistsComponentsWithEnv(repoRoot string, cfg *config.Config, env map[string]string, platform string) (resolvedRepo, cleanedRepoDir, contained string, err error) {
	if cfg != nil && cfg.Mode == config.ModeExcluded {
		return "", "", "", newSkillsError("directory is excluded by user config (projectless.exclude_paths)")
	}
	if cfg == nil || cfg.Mode != config.ModeProject {
		return "", "", "", newSkillsError("repo specialists storage requires Project Mode (.maldrek.toml); Global Mode uses external cache only")
	}
	cleanedRepoDir, err = validateRepoSpecialistsRelDir(cfg.Specialists.RepoDir)
	if err != nil {
		return "", "", "", err
	}

	expandedRepo, err := config.ExpandUserWithEnv(strings.TrimSpace(repoRoot), env, platform)
	if err != nil {
		return "", "", "", wrapSkillsError(err, "unable to expand repository root %q: %v", prescreens.RedactSecretsInText(repoRoot), err)
	}
	resolvedRepo, err = fsutil.ResolveExistingPrefix(expandedRepo)
	if err != nil {
		return "", "", "", wrapSkillsError(err, "unable to resolve repository directory %q: %v", prescreens.RedactSecretsInText(repoRoot), err)
	}
	info, statErr := os.Stat(resolvedRepo)
	if statErr != nil || !info.IsDir() {
		return "", "", "", newSkillsError("repository path is not an accessible directory: %s", repoRoot)
	}

	contained, err = fsutil.EnsureContained(resolvedRepo, cleanedRepoDir)
	if err != nil {
		return "", "", "", wrapSkillsError(err, "specialists.repo_dir containment check failed: %v", err)
	}
	return resolvedRepo, cleanedRepoDir, contained, nil
}

// ResolveRepoSpecialistsDir resolves and validates `<repo>/<specialists.repo_dir>`.
// Fails closed outside Project Mode (Global Mode always uses external cache only;
// Excluded Mode fails closed) and rejects path escapes or symlink/junction segments inside repoRoot.
func ResolveRepoSpecialistsDir(repoRoot string, cfg *config.Config) (string, error) {
	_, _, contained, err := resolveRepoSpecialistsComponentsWithEnv(repoRoot, cfg, nil, "")
	if err != nil {
		return "", err
	}
	return contained, nil
}

func openVerifiedRepoStoreRootWithEnv(repoRoot string, cfg *config.Config, env map[string]string, platform string) (*os.Root, string, error) {
	resolvedRepo, cleanedRepoDir, _, err := resolveRepoSpecialistsComponentsWithEnv(repoRoot, cfg, env, platform)
	if err != nil {
		return nil, "", err
	}
	return openVerifiedSegmentsInRoot(resolvedRepo, splitCleanRelSegments(cleanedRepoDir))
}

func openVerifiedCacheStoreRoot(opts TailorStoreOptions) (*os.Root, string, error) {
	cacheBase, err := resolveTailorCacheBaseForStore(opts)
	if err != nil {
		return nil, "", err
	}
	cacheID, err := repoCacheIDWithEnv(opts.RepoRoot, opts.Env, opts.Platform)
	if err != nil {
		return nil, "", err
	}
	return openVerifiedSegmentsInRoot(cacheBase, []string{"maldrek", "tailored", cacheID})
}

func openVerifiedActiveStoreRoot(opts TailorStoreOptions) (*os.Root, string, TailoredStorageKind, error) {
	kind, err := resolveEffectiveStorage(opts)
	if err != nil {
		return nil, "", "", err
	}
	if kind == TailoredStorageRepo {
		rootHandle, dir, oerr := openVerifiedRepoStoreRootWithEnv(opts.RepoRoot, opts.Config, opts.Env, opts.Platform)
		return rootHandle, dir, TailoredStorageRepo, oerr
	}
	rootHandle, dir, oerr := openVerifiedCacheStoreRoot(opts)
	return rootHandle, dir, TailoredStorageCache, oerr
}

// TailoredStoreHasEntries reports whether the repository's active tailored store
// directory exists and contains at least one entry, without inspecting manifests
// or reading SKILL.md files. Returns (true, err) on symlink/containment errors so
// callers can surface fail-closed diagnostics.
func TailoredStoreHasEntries(opts TailorStoreOptions) (bool, error) {
	rootHandle, _, _, err := openVerifiedActiveStoreRoot(opts)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return true, err
	}
	defer rootHandle.Close()

	dirFile, err := rootHandle.Open(".")
	if err != nil {
		return true, err
	}
	defer dirFile.Close()
	entries, rerr := dirFile.ReadDir(1)
	if rerr != nil && !errors.Is(rerr, io.EOF) {
		return true, rerr
	}
	return len(entries) > 0, nil
}

func resolveEffectiveStorage(opts TailorStoreOptions) (TailoredStorageKind, error) {
	if opts.Config != nil && opts.Config.Mode == config.ModeExcluded {
		return "", newSkillsError("directory is excluded by user config (projectless.exclude_paths)")
	}
	isProject := opts.Config != nil && opts.Config.Mode == config.ModeProject
	requested := strings.ToLower(strings.TrimSpace(opts.StorageOverride))
	if requested == "" {
		if isProject && opts.Config.Specialists.Storage != "" {
			requested = strings.ToLower(strings.TrimSpace(opts.Config.Specialists.Storage))
		} else {
			requested = string(TailoredStorageCache)
		}
	}
	switch TailoredStorageKind(requested) {
	case TailoredStorageCache:
		return TailoredStorageCache, nil
	case TailoredStorageRepo:
		if !isProject {
			return "", newSkillsError("specialists storage 'repo' is forbidden outside Project Mode; Global Mode always uses external 'cache'")
		}
		return TailoredStorageRepo, nil
	default:
		return "", newSkillsError("invalid specialists storage %q: must be 'cache' or 'repo'", prescreens.RedactSecretsInText(requested))
	}
}

func resolveTailorCacheRootForStore(opts TailorStoreOptions) (string, error) {
	base, err := resolveTailorCacheBaseForStore(opts)
	if err != nil {
		return "", err
	}
	return finishTailoredCacheRoot(base)
}

func finishTailoredCacheRoot(base string) (string, error) {
	return filepath.Join(base, "maldrek", "tailored"), nil
}

// ResolveTailoredStoreDir returns the repository's active tailored specialist directory
// (`<cacheRoot>/<repoCacheID>` for cache or `<repo>/<repo_dir>` for Project Mode repo storage)
// without creating any directories on disk.
func ResolveTailoredStoreDir(opts TailorStoreOptions) (string, TailoredStorageKind, error) {
	kind, err := resolveEffectiveStorage(opts)
	if err != nil {
		return "", "", err
	}
	if kind == TailoredStorageRepo {
		_, _, dir, err := resolveRepoSpecialistsComponentsWithEnv(opts.RepoRoot, opts.Config, opts.Env, opts.Platform)
		if err != nil {
			return "", "", err
		}
		return dir, TailoredStorageRepo, nil
	}
	cacheRoot, err := resolveTailorCacheRootForStore(opts)
	if err != nil {
		return "", "", err
	}
	cacheID, err := repoCacheIDWithEnv(opts.RepoRoot, opts.Env, opts.Platform)
	if err != nil {
		return "", "", err
	}
	repoCacheDir := filepath.Join(cacheRoot, cacheID)
	return repoCacheDir, TailoredStorageCache, nil
}

// TailoredSkillPath computes the canonical SKILL.md path for domain in the active store.
func TailoredSkillPath(opts TailorStoreOptions, domain string) (string, TailoredStorageKind, error) {
	slug, err := ValidateDomainSlug(domain)
	if err != nil {
		return "", "", err
	}
	storeDir, kind, err := ResolveTailoredStoreDir(opts)
	if err != nil {
		return "", "", err
	}
	return filepath.Join(storeDir, slug, "SKILL.md"), kind, nil
}

func effectiveTTLDays(cfg *config.Config) int {
	if cfg == nil {
		return config.DefaultSpecialistsTTLDays
	}
	return cfg.Specialists.TTLDays
}

func resolveClock(now func() time.Time) time.Time {
	if now != nil {
		return now().UTC()
	}
	return time.Now().UTC()
}

// ExceedsAgeDays reports whether now is strictly more than maxDays*24h after gen,
// using int64 Unix seconds + nanosecond borrow to avoid time.Duration (~292y) overflow.
func ExceedsAgeDays(now, gen time.Time, maxDays int) bool {
	if maxDays <= 0 || !now.After(gen) {
		return false
	}
	dSec := now.Unix() - gen.Unix()
	dNsec := now.Nanosecond() - gen.Nanosecond()
	if dNsec < 0 {
		dSec--
		dNsec += 1_000_000_000
	}
	days := dSec / 86400
	remSec := dSec % 86400
	if days > int64(maxDays) {
		return true
	}
	return days == int64(maxDays) && (remSec > 0 || dNsec > 0)
}

// inspectStrictTierEffortFrontmatterBody parses the YAML frontmatter block with
// yaml.v4 to enforce Gate A's strict plain-scalar and symmetric pair rules for
// recommended_model_tier / recommended_effort so store loading and skills validate
// never disagree.
func inspectStrictTierEffortFrontmatterBody(fmBody string) (hasTier, hasEffort bool, errMsg string) {
	if strings.TrimSpace(fmBody) == "" {
		return false, false, ""
	}
	dec := yaml.NewDecoder(strings.NewReader(fmBody))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil || doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		return false, false, ""
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return false, false, ""
	}
	for i := 0; i+1 < len(root.Content); i += 2 {
		kn := root.Content[i]
		vn := root.Content[i+1]
		lowerKey := strings.ToLower(kn.Value)
		if lowerKey != "recommended_model_tier" && lowerKey != "recommended_effort" {
			continue
		}
		if lowerKey == "recommended_model_tier" {
			if hasTier {
				return hasTier, hasEffort, fmt.Sprintf("duplicate frontmatter key %q", sanitizeFact(lowerKey))
			}
			hasTier = true
		} else {
			if hasEffort {
				return hasTier, hasEffort, fmt.Sprintf("duplicate frontmatter key %q", sanitizeFact(lowerKey))
			}
			hasEffort = true
		}
		if kn.Value != lowerKey {
			return hasTier, hasEffort, fmt.Sprintf("frontmatter key %q must use canonical lowercase %q", sanitizeFact(kn.Value), sanitizeFact(lowerKey))
		}
		if vn.Kind != yaml.ScalarNode || vn.Anchor != "" || vn.Style&yaml.TaggedStyle != 0 ||
			vn.Line > kn.Line || vn.LineComment != "" ||
			vn.Tag != "!!str" || vn.Style != 0 || vn.Value == "" || strings.ContainsAny(vn.Value, "\r\n") {
			return hasTier, hasEffort, fmt.Sprintf("frontmatter %q must be a canonical lowercase single-line plain scalar (got %q)", sanitizeFact(lowerKey), sanitizeFact(vn.Value))
		}
	}
	if hasTier != hasEffort {
		return hasTier, hasEffort, "frontmatter must specify both 'recommended_model_tier' and 'recommended_effort' together, or omit both"
	}
	return hasTier, hasEffort, ""
}

// evaluateTailoredContent parses tailored YAML frontmatter and evaluates freshness
// against live fingerprint and ttlDays.
func evaluateTailoredContent(
	text string,
	expectedDomain string,
	live TailorFingerprint,
	ttlDays int,
	now func() time.Time,
	cfg *config.Config,
) (TailoredSkillMeta, TailoredFreshness, string) {
	finish := func(m TailoredSkillMeta, freshness TailoredFreshness, reason string) (TailoredSkillMeta, TailoredFreshness, string) {
		return sanitizeTailoredMeta(m), freshness, sanitizeFact(reason)
	}

	_, _, _, fmBody, _, hasFM := splitYAMLFrontmatterBlock(text)
	if !hasFM {
		return finish(TailoredSkillMeta{}, FreshnessInvalid, "missing or malformed YAML frontmatter")
	}
	fm := ParseFrontmatter(text)
	if fm == nil {
		return finish(TailoredSkillMeta{}, FreshnessInvalid, "missing or malformed YAML frontmatter")
	}

	name := strings.TrimSpace(fm["name"])
	desc := strings.TrimSpace(fm["description"])
	tailoredRaw := strings.ToLower(strings.TrimSpace(fm["tailored"]))
	domainRaw := strings.TrimSpace(fm["domain"])
	modelTierRaw := fm["recommended_model_tier"]
	effortRaw := fm["recommended_effort"]
	ver := strings.TrimSpace(fm["maldrek_version"])
	if ver == "" {
		ver = strings.TrimSpace(fm["stewardkit_version"])
	}
	stackHash := strings.TrimSpace(fm["stack_manifest_hash"])
	rulesHash := strings.TrimSpace(fm["rules_hash"])
	genRaw := strings.TrimSpace(fm["generated_at"])
	promotedFrom := strings.TrimSpace(fm["promoted_from"])
	promotedAt := strings.TrimSpace(fm["promoted_at"])

	meta := TailoredSkillMeta{
		Name:                 name,
		Description:          desc,
		Tailored:             tailoredRaw == "true",
		Domain:               domainRaw,
		RecommendedModelTier: modelTierRaw,
		RecommendedEffort:    effortRaw,
		MaldrekVersion:       ver,
		StackManifestHash:    stackHash,
		RulesHash:            rulesHash,
		GeneratedAt:          genRaw,
		PromotedFrom:         promotedFrom,
		PromotedAt:           promotedAt,
	}

	if name == "" {
		return finish(meta, FreshnessInvalid, "missing required frontmatter field 'name'")
	}
	if !meta.Tailored {
		return finish(meta, FreshnessInvalid, "frontmatter 'tailored' must be true")
	}
	slug, slugErr := ValidateDomainSlug(domainRaw)
	if slugErr != nil {
		return finish(meta, FreshnessInvalid, fmt.Sprintf("invalid frontmatter 'domain': %v", slugErr))
	}
	meta.Domain = slug
	if expectedDomain != "" && slug != expectedDomain {
		return finish(meta, FreshnessInvalid, fmt.Sprintf("frontmatter domain %q does not match expected domain %q", prescreens.RedactSecretsInText(slug), prescreens.RedactSecretsInText(expectedDomain)))
	}
	if _, _, strictErr := inspectStrictTierEffortFrontmatterBody(fmBody); strictErr != "" {
		return finish(meta, FreshnessInvalid, strictErr)
	}
	floor := ResolveEffectiveDomainFloor(slug, "", cfg)
	minTier, minEffort := floor.EffectiveMinTier, floor.EffectiveMinEffort
	if modelTierRaw != "" {
		if !config.IsValidModelTier(modelTierRaw) {
			return finish(meta, FreshnessInvalid, fmt.Sprintf("invalid frontmatter 'recommended_model_tier' %q", prescreens.RedactSecretsInText(modelTierRaw)))
		}
		if floor.EnforcementMode == "enforce" && !config.ModelTierMeetsFloor(modelTierRaw, minTier) {
			return finish(meta, FreshnessInvalid, fmt.Sprintf("frontmatter 'recommended_model_tier' %q is below domain %q minimum floor %q", prescreens.RedactSecretsInText(modelTierRaw), prescreens.RedactSecretsInText(slug), prescreens.RedactSecretsInText(minTier)))
		}
	}
	if effortRaw != "" {
		if !config.IsValidEffortLevel(effortRaw) {
			return finish(meta, FreshnessInvalid, fmt.Sprintf("invalid frontmatter 'recommended_effort' %q", prescreens.RedactSecretsInText(effortRaw)))
		}
		if floor.EnforcementMode == "enforce" && !config.EffortMeetsFloor(effortRaw, minEffort) {
			return finish(meta, FreshnessInvalid, fmt.Sprintf("frontmatter 'recommended_effort' %q is below domain %q minimum floor %q", prescreens.RedactSecretsInText(effortRaw), prescreens.RedactSecretsInText(slug), prescreens.RedactSecretsInText(minEffort)))
		}
	}
	if ver == "" {
		return finish(meta, FreshnessInvalid, "missing required frontmatter field 'maldrek_version'")
	}
	if stackHash == "" {
		return finish(meta, FreshnessInvalid, "missing required frontmatter field 'stack_manifest_hash'")
	}
	if rulesHash == "" {
		return finish(meta, FreshnessInvalid, "missing required frontmatter field 'rules_hash'")
	}
	if genRaw == "" {
		return finish(meta, FreshnessInvalid, "missing required frontmatter field 'generated_at'")
	}
	genTime, err := time.Parse(time.RFC3339Nano, genRaw)
	if err != nil {
		return finish(meta, FreshnessInvalid, fmt.Sprintf("invalid RFC3339 'generated_at' timestamp %q", prescreens.RedactSecretsInText(genRaw)))
	}

	if live.MaldrekVersion != "" && meta.MaldrekVersion != live.MaldrekVersion {
		return finish(meta, FreshnessStaleVersion, fmt.Sprintf(
			"maldrek_version mismatch (skill=%s, live=%s)",
			meta.MaldrekVersion,
			live.MaldrekVersion,
		))
	}
	if live.StackManifestHash != "" && meta.StackManifestHash != live.StackManifestHash {
		return finish(meta, FreshnessStaleFingerprint, "stack_manifest_hash changed")
	}
	if live.RulesHash != "" && meta.RulesHash != live.RulesHash {
		return finish(meta, FreshnessStaleFingerprint, "rules_hash changed")
	}
	if ttlDays > 0 && ExceedsAgeDays(resolveClock(now), genTime, ttlDays) {
		return finish(meta, FreshnessStaleTTL, fmt.Sprintf("exceeded ttl_days (%d)", ttlDays))
	}

	return finish(meta, FreshnessFresh, "")
}

// InspectTailoredSkill reads a tailored SKILL.md safely (rejecting symlinks,
// junctions, FIFOs, non-regular files, and files exceeding MaxSkillReadBytes)
// and evaluates its frontmatter metadata and freshness against live.
func InspectTailoredSkill(
	skillPath string,
	expectedDomain string,
	live TailorFingerprint,
	ttlDays int,
	storage TailoredStorageKind,
	now func() time.Time,
) TailoredSkillRecord {
	rec := TailoredSkillRecord{
		Domain:  expectedDomain,
		Path:    skillPath,
		Storage: storage,
	}
	linfo, lerr := os.Lstat(skillPath)
	if lerr != nil {
		rec.Freshness = FreshnessInvalid
		rec.Reason = fmt.Sprintf("unable to inspect file: %v", lerr)
		return rec
	}
	if fsutil.IsInfoSymlinkOrJunction(linfo) {
		rec.Freshness = FreshnessInvalid
		rec.Reason = "refusing symlink or junction SKILL.md"
		return rec
	}
	if !linfo.Mode().IsRegular() {
		rec.Freshness = FreshnessInvalid
		rec.Reason = "refusing non-regular SKILL.md"
		return rec
	}

	text, readErr := fsutil.ReadRegularUTF8Bounded(skillPath, MaxSkillReadBytes)
	if readErr != nil {
		rec.Freshness = FreshnessInvalid
		rec.Reason = fmt.Sprintf("unable to read regular UTF-8 SKILL.md: %v", readErr)
		return rec
	}
	meta, freshness, reason := evaluateTailoredContent(text, expectedDomain, live, ttlDays, now, nil)
	rec.Meta = meta
	if rec.Domain == "" {
		rec.Domain = meta.Domain
	}
	rec.Freshness = freshness
	rec.Reason = reason
	rec.Content = text
	return rec
}

func inspectTailoredSkillInOpenRoot(
	rootHandle *os.Root,
	storeDir string,
	domain string,
	live TailorFingerprint,
	ttlDays int,
	storage TailoredStorageKind,
	now func() time.Time,
	keepContent bool,
	cfg *config.Config,
) (TailoredSkillRecord, bool) {
	skillPath := filepath.Join(storeDir, domain, "SKILL.md")
	rec := TailoredSkillRecord{
		Domain:  domain,
		Path:    skillPath,
		Storage: storage,
	}
	dirInfo, dirErr := rootHandle.Lstat(domain)
	if dirErr != nil {
		if errors.Is(dirErr, os.ErrNotExist) {
			return rec, false
		}
		rec.Freshness = FreshnessInvalid
		rec.Reason = fmt.Sprintf("unable to inspect domain directory: %v", dirErr)
		return rec, true
	}
	if fsutil.IsInfoSymlinkOrJunction(dirInfo) {
		rec.Freshness = FreshnessInvalid
		rec.Reason = "refusing symlink or junction domain directory"
		return rec, true
	}
	if !dirInfo.IsDir() {
		return rec, false
	}

	relSkill := path.Join(domain, "SKILL.md")
	fileInfo, fileErr := rootHandle.Lstat(relSkill)
	if fileErr != nil {
		if errors.Is(fileErr, os.ErrNotExist) {
			return rec, false
		}
		rec.Freshness = FreshnessInvalid
		rec.Reason = fmt.Sprintf("unable to inspect SKILL.md: %v", fileErr)
		return rec, true
	}
	if fsutil.IsInfoSymlinkOrJunction(fileInfo) {
		rec.Freshness = FreshnessInvalid
		rec.Reason = "refusing symlink or junction SKILL.md"
		return rec, true
	}
	if !fileInfo.Mode().IsRegular() {
		rec.Freshness = FreshnessInvalid
		rec.Reason = "refusing non-regular SKILL.md"
		return rec, true
	}

	text, readErr := fsutil.ReadRegularUTF8Bounded(skillPath, MaxSkillReadBytes)
	if readErr != nil {
		rec.Freshness = FreshnessInvalid
		rec.Reason = fmt.Sprintf("unable to read SKILL.md: %v", readErr)
		return rec, true
	}
	meta, freshness, reason := evaluateTailoredContent(text, domain, live, ttlDays, now, cfg)
	rec.Meta = meta
	rec.Freshness = freshness
	rec.Reason = reason
	if keepContent {
		rec.Content = text
	}
	return rec, true
}

// InspectTailoredSkillInStore inspects a single domain's tailored skill in the active store.
// Returns (record, exists, err). Does not create any directories on disk.
func InspectTailoredSkillInStore(
	opts TailorStoreOptions,
	domain string,
	live TailorFingerprint,
) (TailoredSkillRecord, bool, error) {
	slug, err := ValidateDomainSlug(domain)
	if err != nil {
		return TailoredSkillRecord{}, false, err
	}
	rootHandle, storeDir, kind, err := openVerifiedActiveStoreRoot(opts)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return TailoredSkillRecord{}, false, nil
		}
		return TailoredSkillRecord{}, false, wrapSkillsError(err, "unable to open store directory: %v", err)
	}
	defer rootHandle.Close()

	rec, exists := inspectTailoredSkillInOpenRoot(
		rootHandle,
		storeDir,
		slug,
		live,
		effectiveTTLDays(opts.Config),
		kind,
		opts.Now,
		true,
		opts.Config,
	)
	return rec, exists, nil
}

func makeInvalidValidationRecord(domain, skillPath string, storage TailoredStorageKind, code, msg string) *TailoredSkillValidationRecord {
	safeMsg := sanitizeFact(msg)
	return &TailoredSkillValidationRecord{
		Domain:    domain,
		Path:      skillPath,
		Storage:   storage,
		Valid:     false,
		Freshness: FreshnessInvalid,
		Reason:    safeMsg,
		Errors: []ValidationIssue{
			{Code: code, Message: safeMsg},
		},
		Warnings: []ValidationIssue{},
	}
}

func validateTailoredSkillInOpenRoot(
	ctx context.Context,
	rootHandle *os.Root,
	storeDir string,
	domain string,
	kind TailoredStorageKind,
	opts TailorStoreOptions,
	pkt *RepoContextPacket,
) (*TailoredSkillValidationRecord, bool) {
	skillPath := filepath.Join(storeDir, domain, "SKILL.md")
	dirInfo, dirErr := rootHandle.Lstat(domain)
	if dirErr != nil {
		if errors.Is(dirErr, os.ErrNotExist) {
			return nil, false
		}
		return makeInvalidValidationRecord(domain, skillPath, kind, "store_read_error", fmt.Sprintf("unable to inspect domain directory: %v", dirErr)), true
	}
	if fsutil.IsInfoSymlinkOrJunction(dirInfo) {
		return makeInvalidValidationRecord(domain, skillPath, kind, "symlink_rejected", "refusing symlink or junction domain directory"), true
	}
	if !dirInfo.IsDir() {
		return nil, false
	}

	relSkill := path.Join(domain, "SKILL.md")
	fileInfo, fileErr := rootHandle.Lstat(relSkill)
	if fileErr != nil {
		if errors.Is(fileErr, os.ErrNotExist) {
			return nil, false
		}
		return makeInvalidValidationRecord(domain, skillPath, kind, "store_read_error", fmt.Sprintf("unable to inspect SKILL.md: %v", fileErr)), true
	}
	if fsutil.IsInfoSymlinkOrJunction(fileInfo) {
		return makeInvalidValidationRecord(domain, skillPath, kind, "symlink_rejected", "refusing symlink or junction SKILL.md"), true
	}
	if !fileInfo.Mode().IsRegular() {
		return makeInvalidValidationRecord(domain, skillPath, kind, "non_regular_file", "refusing non-regular SKILL.md"), true
	}
	if fileInfo.Size() > MaxSkillReadBytes {
		return makeInvalidValidationRecord(domain, skillPath, kind, "file_too_large", fmt.Sprintf("SKILL.md exceeds maximum size of %d bytes", MaxSkillReadBytes)), true
	}

	text, readErr := fsutil.ReadRegularUTF8Bounded(skillPath, MaxSkillReadBytes)
	if readErr != nil {
		return makeInvalidValidationRecord(domain, skillPath, kind, "store_read_error", fmt.Sprintf("unable to read SKILL.md: %v", readErr)), true
	}

	valRes, valErr := ValidateTailoredSkillContent(ctx, skillPath, text, ValidateTailoredOptions{
		Domain:  domain,
		Config:  opts.Config,
		Context: pkt,
		Now:     opts.Now,
	})
	if valErr != nil {
		return makeInvalidValidationRecord(domain, skillPath, kind, "validation_error", valErr.Error()), true
	}

	rec := &TailoredSkillValidationRecord{
		Domain:    domain,
		Path:      skillPath,
		Storage:   kind,
		Meta:      valRes.Meta,
		Valid:     valRes.OK,
		Freshness: valRes.Freshness,
		Errors:    valRes.Errors,
		Warnings:  valRes.Warnings,
	}
	if !valRes.OK {
		rec.Freshness = FreshnessInvalid
		if len(valRes.Errors) > 0 {
			rec.Reason = valRes.Errors[0].Message
		} else {
			rec.Reason = "tailored skill failed validation"
		}
	} else {
		if rec.Freshness == "" {
			rec.Freshness = FreshnessFresh
		}
		if rec.Freshness != FreshnessFresh {
			for _, w := range valRes.Warnings {
				if w.Code == "stale_tailored_skill" || strings.HasPrefix(w.Code, "stale_") {
					rec.Reason = w.Message
					break
				}
			}
			if rec.Reason == "" {
				rec.Reason = string(rec.Freshness)
			}
		}
	}
	return rec, true
}

func isStoreContainmentOrSymlinkErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, fsutil.ErrSymlinkOrJunction) || errors.Is(err, fsutil.ErrPathEscapesRoot) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "symlink") ||
		strings.Contains(msg, "junction") ||
		strings.Contains(msg, "containment") ||
		strings.Contains(msg, "not a directory")
}

// ValidateTailoredSkillInStore loads a single domain's tailored SKILL.md via
// root-confined os.Root inspection (never following symlinks/junctions) and
// runs full Gate A-E validation against pkt.
// Returns (nil, false, nil) when the store or domain skill does not exist.
// Fails closed with an invalid record (exists=true, Valid=false) if the store
// directory, domain directory, or SKILL.md is a symlink/junction, oversized,
// unreadable, or fails any Gate A-E validation check.
func ValidateTailoredSkillInStore(
	ctx context.Context,
	opts TailorStoreOptions,
	domain string,
	pkt *RepoContextPacket,
) (*TailoredSkillValidationRecord, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	if opts.Config != nil && opts.Config.Mode == config.ModeExcluded {
		return nil, false, newSkillsError("directory is excluded by user config (projectless.exclude_paths)")
	}
	slug, err := ValidateDomainSlug(domain)
	if err != nil {
		return nil, false, err
	}
	kind, err := resolveEffectiveStorage(opts)
	if err != nil {
		return nil, false, err
	}
	rootHandle, storeDir, _, err := openVerifiedActiveStoreRoot(opts)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		if isStoreContainmentOrSymlinkErr(err) {
			return makeInvalidValidationRecord(slug, "", kind, "store_security_violation", err.Error()), true, nil
		}
		return nil, false, err
	}
	defer rootHandle.Close()

	rec, exists := validateTailoredSkillInOpenRoot(ctx, rootHandle, storeDir, slug, kind, opts, pkt)
	return rec, exists, nil
}

// ValidateAllTailoredSkillsInStore validates all tailored skills in the
// repository's active store via os.Root confinement + Gate A-E validation.
// Never creates directories on read and never follows symlinks/junctions.
func ValidateAllTailoredSkillsInStore(
	ctx context.Context,
	opts TailorStoreOptions,
	pkt *RepoContextPacket,
) ([]TailoredSkillValidationRecord, []string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if opts.Config != nil && opts.Config.Mode == config.ModeExcluded {
		return nil, nil, newSkillsError("directory is excluded by user config (projectless.exclude_paths)")
	}
	kind, err := resolveEffectiveStorage(opts)
	if err != nil {
		return nil, nil, err
	}
	rootHandle, storeDir, _, err := openVerifiedActiveStoreRoot(opts)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []TailoredSkillValidationRecord{}, []string{}, nil
		}
		if isStoreContainmentOrSymlinkErr(err) {
			rec := makeInvalidValidationRecord("(store)", "", kind, "store_security_violation", err.Error())
			return []TailoredSkillValidationRecord{*rec}, []string{}, nil
		}
		return nil, nil, err
	}
	defer rootHandle.Close()

	slugs, warnings, err := readStoreDomainSlugsInOpenRoot(rootHandle, storeDir)
	if err != nil {
		return nil, nil, err
	}

	records := make([]TailoredSkillValidationRecord, 0, len(slugs))
	for _, name := range slugs {
		if rec, exists := validateTailoredSkillInOpenRoot(ctx, rootHandle, storeDir, name, kind, opts, pkt); exists && rec != nil {
			records = append(records, *rec)
		}
	}
	sort.Slice(records, func(i, j int) bool {
		return records[i].Domain < records[j].Domain
	})
	return records, warnings, nil
}

func readStoreDomainSlugsInOpenRoot(rootHandle *os.Root, storeDir string) ([]string, []string, error) {
	dirFile, err := rootHandle.Open(".")
	if err != nil {
		return nil, nil, wrapSkillsError(err, "unable to list store directory %s: %v", storeDir, err)
	}
	defer dirFile.Close()

	entries, readErr := dirFile.ReadDir(maxStoreDirEntries + 1)
	if readErr != nil && !errors.Is(readErr, io.EOF) {
		return nil, nil, wrapSkillsError(readErr, "unable to list store directory %s: %v", storeDir, readErr)
	}

	warnings := make([]string, 0)
	if len(entries) > maxStoreDirEntries {
		entries = entries[:maxStoreDirEntries]
		warnings = append(warnings, fmt.Sprintf("store directory %s exceeds %d entries; listing truncated", storeDir, maxStoreDirEntries))
	}

	slugs := make([]string, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		if slug, err := ValidateDomainSlug(name); err != nil || slug != name {
			continue
		}
		slugs = append(slugs, name)
	}
	sort.Strings(slugs)
	return slugs, warnings, nil
}

// ListTailoredSkills lists and evaluates all tailored skills in the repository's active store.
// Never creates directories on read and never follows symlinks/junctions.
func ListTailoredSkills(opts TailorStoreOptions, live TailorFingerprint) ([]TailoredSkillRecord, error) {
	records, _, err := ListTailoredSkillsWithWarnings(opts, live)
	return records, err
}

// ListTailoredSkillsWithWarnings lists and evaluates tailored skills in the active store
// bounded to maxStoreDirEntries, returning any truncation warnings alongside records.
// Does not retain raw file Content on listed records to bound heap memory.
func ListTailoredSkillsWithWarnings(opts TailorStoreOptions, live TailorFingerprint) ([]TailoredSkillRecord, []string, error) {
	rootHandle, storeDir, kind, err := openVerifiedActiveStoreRoot(opts)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []TailoredSkillRecord{}, []string{}, nil
		}
		return nil, nil, wrapSkillsError(err, "unable to open store directory: %v", err)
	}
	defer rootHandle.Close()

	slugs, warnings, err := readStoreDomainSlugsInOpenRoot(rootHandle, storeDir)
	if err != nil {
		return nil, nil, err
	}

	ttlDays := effectiveTTLDays(opts.Config)
	records := make([]TailoredSkillRecord, 0, len(slugs))
	for _, name := range slugs {
		if rec, exists := inspectTailoredSkillInOpenRoot(rootHandle, storeDir, name, live, ttlDays, kind, opts.Now, false, opts.Config); exists {
			records = append(records, rec)
		}
	}

	sort.Slice(records, func(i, j int) bool {
		return records[i].Domain < records[j].Domain
	})
	return records, warnings, nil
}

// WriteTailoredSkill atomically writes a tailored SKILL.md into the active store
// (external cache with 0700/0600 permissions, or Project Mode repo_dir with 0755/0644),
// rejecting symlink/junction ancestors and leaves via os.Root + WriteFileAtomicInRoot.
func WriteTailoredSkill(opts TailorStoreOptions, domain, content string) (string, error) {
	slug, err := ValidateDomainSlug(domain)
	if err != nil {
		return "", err
	}
	kind, err := resolveEffectiveStorage(opts)
	if err != nil {
		return "", err
	}

	if kind == TailoredStorageRepo {
		resolvedRepo, _, repoDirPath, err := resolveRepoSpecialistsComponentsWithEnv(opts.RepoRoot, opts.Config, opts.Env, opts.Platform)
		if err != nil {
			return "", err
		}
		relRepoDir, err := filepath.Rel(resolvedRepo, repoDirPath)
		if err != nil {
			return "", wrapSkillsError(err, "unable to compute relative specialists dir: %v", err)
		}
		relTarget := path.Join(filepath.ToSlash(relRepoDir), slug, "SKILL.md")
		slugDir := filepath.Join(repoDirPath, slug)
		targetFile := filepath.Join(slugDir, "SKILL.md")
		if isLink, lerr := fsutil.IsSymlinkOrJunction(targetFile); lerr != nil {
			return "", wrapSkillsError(lerr, "unable to write repo tailored skill %s: %s", slug, prescreens.RedactSecretsInText(lerr.Error()))
		} else if isLink {
			return "", wrapSkillsError(fsutil.ErrSymlinkOrJunction, "refusing symlink or junction repo tailored skill %s: %s", slug, prescreens.RedactSecretsInText(targetFile))
		}
		if err := fsutil.WriteFileAtomicInRoot(resolvedRepo, relTarget, []byte(content), tailoredRepoFilePerm); err != nil {
			return "", wrapSkillsError(err, "unable to write repo tailored skill %s: %s", slug, prescreens.RedactSecretsInText(err.Error()))
		}
		return targetFile, nil
	}

	// External cache store: enforce 0700 dir chain + 0600 file atomically.
	cacheBase, err := resolveTailorCacheBaseForStore(opts)
	if err != nil {
		return "", err
	}
	cacheID, err := repoCacheIDWithEnv(opts.RepoRoot, opts.Env, opts.Platform)
	if err != nil {
		return "", err
	}
	if _, err := finishTailoredCacheRoot(cacheBase); err != nil {
		return "", err
	}
	repoCacheDir := filepath.Join(cacheBase, "maldrek", "tailored", cacheID)
	slugDir := filepath.Join(repoCacheDir, slug)
	targetFile := filepath.Join(slugDir, "SKILL.md")
	if isLink, lerr := fsutil.IsSymlinkOrJunction(targetFile); lerr != nil {
		return "", wrapSkillsError(lerr, "unable to write cached tailored skill %s: %s", slug, prescreens.RedactSecretsInText(lerr.Error()))
	} else if isLink {
		return "", wrapSkillsError(fsutil.ErrSymlinkOrJunction, "refusing symlink or junction cached tailored skill %s: %s", slug, prescreens.RedactSecretsInText(targetFile))
	}
	if err := os.MkdirAll(slugDir, tailoredCacheDirPerm); err != nil {
		return "", wrapSkillsError(err, "unable to ensure cached domain directory %s: %s", prescreens.RedactSecretsInText(slugDir), prescreens.RedactSecretsInText(err.Error()))
	}
	relTarget := path.Join("maldrek", "tailored", cacheID, slug, "SKILL.md")
	if err := fsutil.WriteFileAtomicInRoot(cacheBase, relTarget, []byte(content), tailoredCacheFilePerm); err != nil {
		return "", wrapSkillsError(err, "unable to write cached tailored skill %s: %s", slug, prescreens.RedactSecretsInText(err.Error()))
	}
	return targetFile, nil
}

// PruneTailoredCache removes stale or invalid cached tailored skills for opts.RepoRoot
// while keeping fresh ones. Never follows symlinks/junctions and never touches repo files.
func PruneTailoredCache(opts TailorStoreOptions, live TailorFingerprint) (*TailorCacheCleanResult, error) {
	return cleanTailoredCache(opts, &live, false)
}

// ClearTailoredCache removes all verified regular cached tailored skills for opts.RepoRoot.
// Never follows symlinks/junctions and never touches repo files.
func ClearTailoredCache(opts TailorStoreOptions) (*TailorCacheCleanResult, error) {
	return cleanTailoredCache(opts, nil, true)
}

func verifyExistingRepoDir(repoRoot string, env map[string]string, platform string) error {
	trimmed := strings.TrimSpace(repoRoot)
	if trimmed == "" || strings.ContainsRune(trimmed, 0) {
		return newSkillsError("repository root must be a non-empty valid path")
	}
	expanded, err := config.ExpandUserWithEnv(trimmed, env, platform)
	if err != nil {
		return wrapSkillsError(err, "unable to expand repository root %q: %v", prescreens.RedactSecretsInText(repoRoot), err)
	}
	resolved, err := fsutil.ResolveExistingPrefix(expanded)
	if err != nil {
		return wrapSkillsError(err, "unable to resolve repository directory %q: %v", prescreens.RedactSecretsInText(repoRoot), err)
	}
	info, statErr := os.Stat(resolved)
	if statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			return newSkillsError("repository directory does not exist: %s", repoRoot)
		}
		return wrapSkillsError(statErr, "unable to inspect repository directory %q: %v", prescreens.RedactSecretsInText(repoRoot), statErr)
	}
	if !info.IsDir() {
		return newSkillsError("repository path is not a directory: %s", resolved)
	}
	return nil
}

func cleanTailoredCache(opts TailorStoreOptions, live *TailorFingerprint, clearAll bool) (*TailorCacheCleanResult, error) {
	if opts.Config != nil && opts.Config.Mode == config.ModeExcluded {
		return nil, newSkillsError("directory is excluded by user config (projectless.exclude_paths)")
	}
	if err := verifyExistingRepoDir(opts.RepoRoot, opts.Env, opts.Platform); err != nil {
		return nil, err
	}
	cacheOpts := opts
	cacheOpts.StorageOverride = string(TailoredStorageCache)
	cacheDir, _, err := ResolveTailoredStoreDir(cacheOpts)
	if err != nil {
		return nil, err
	}
	res := &TailorCacheCleanResult{
		CacheDir:       cacheDir,
		RemovedDomains: []string{},
		KeptDomains:    []string{},
		Skipped:        []string{},
	}

	rootHandle, _, err := openVerifiedCacheStoreRoot(cacheOpts)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return res, nil
		}
		return nil, wrapSkillsError(err, "unable to open cache directory %s: %v", cacheDir, err)
	}
	defer rootHandle.Close()

	dirFile, err := rootHandle.Open(".")
	if err != nil {
		return nil, wrapSkillsError(err, "unable to list cache directory %s: %v", cacheDir, err)
	}
	entries, readErr := dirFile.ReadDir(maxStoreDirEntries + 1)
	_ = dirFile.Close()
	if readErr != nil && !errors.Is(readErr, io.EOF) {
		return nil, wrapSkillsError(readErr, "unable to list cache directory %s: %v", cacheDir, readErr)
	}
	if len(entries) > maxStoreDirEntries {
		entries = entries[:maxStoreDirEntries]
		res.Skipped = append(res.Skipped, fmt.Sprintf("cache directory %s exceeds %d entries; cleanup truncated", cacheDir, maxStoreDirEntries))
	}

	ttlDays := effectiveTTLDays(opts.Config)
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		dinfo, derr := rootHandle.Lstat(name)
		if derr != nil {
			res.Skipped = append(res.Skipped, fmt.Sprintf("%s: %v", name, derr))
			continue
		}
		if fsutil.IsInfoSymlinkOrJunction(dinfo) {
			res.Skipped = append(res.Skipped, fmt.Sprintf("%s: refusing symlink or junction", name))
			continue
		}
		if !dinfo.IsDir() {
			res.Skipped = append(res.Skipped, fmt.Sprintf("%s: not a directory", name))
			continue
		}
		if slug, err := ValidateDomainSlug(name); err != nil || slug != name {
			res.Skipped = append(res.Skipped, fmt.Sprintf("%s: invalid domain directory", name))
			continue
		}

		relSkill := path.Join(name, "SKILL.md")
		domainDir := filepath.Join(cacheDir, name)
		finfo, ferr := rootHandle.Lstat(relSkill)
		if ferr != nil {
			if errors.Is(ferr, os.ErrNotExist) {
				subDir, openErr := rootHandle.Open(name)
				if openErr != nil {
					res.Skipped = append(res.Skipped, fmt.Sprintf("%s: %v", name, openErr))
					continue
				}
				subEntries, subErr := subDir.ReadDir(1)
				_ = subDir.Close()
				if subErr != nil && !errors.Is(subErr, io.EOF) {
					res.Skipped = append(res.Skipped, fmt.Sprintf("%s: %v", name, subErr))
					continue
				}
				if len(subEntries) > 0 {
					res.Skipped = append(res.Skipped, fmt.Sprintf("%s: non-empty directory missing SKILL.md", name))
					continue
				}
				if opts.DryRun {
					res.RemovedDomains = append(res.RemovedDomains, name)
					res.RemovedPaths = append(res.RemovedPaths, domainDir)
				} else if rmErr := rootHandle.Remove(name); rmErr == nil {
					res.RemovedDomains = append(res.RemovedDomains, name)
					res.RemovedPaths = append(res.RemovedPaths, domainDir)
				} else {
					res.Skipped = append(res.Skipped, fmt.Sprintf("%s: remove directory failed: %v", name, rmErr))
				}
				continue
			}
			res.Skipped = append(res.Skipped, fmt.Sprintf("%s: %v", name, ferr))
			continue
		}
		if fsutil.IsInfoSymlinkOrJunction(finfo) {
			res.Skipped = append(res.Skipped, fmt.Sprintf("%s: refusing symlink or junction SKILL.md", name))
			continue
		}
		if !finfo.Mode().IsRegular() {
			res.Skipped = append(res.Skipped, fmt.Sprintf("%s: refusing non-regular SKILL.md", name))
			continue
		}

		if !clearAll && live != nil {
			rec, _ := inspectTailoredSkillInOpenRoot(rootHandle, cacheDir, name, *live, ttlDays, TailoredStorageCache, opts.Now, false, opts.Config)
			if rec.Freshness == FreshnessFresh {
				res.KeptDomains = append(res.KeptDomains, name)
				continue
			}
		}

		freedBytes := finfo.Size()
		if opts.DryRun {
			res.RemovedDomains = append(res.RemovedDomains, name)
			res.RemovedPaths = append(res.RemovedPaths, domainDir)
			res.FreedBytes += freedBytes
			continue
		}
		if rmErr := rootHandle.Remove(relSkill); rmErr != nil {
			res.Skipped = append(res.Skipped, fmt.Sprintf("%s: remove SKILL.md failed: %v", name, rmErr))
			continue
		}
		_ = rootHandle.Remove(name)
		res.RemovedDomains = append(res.RemovedDomains, name)
		res.RemovedPaths = append(res.RemovedPaths, domainDir)
		res.FreedBytes += freedBytes
	}

	sort.Strings(res.RemovedDomains)
	sort.Strings(res.RemovedPaths)
	sort.Strings(res.KeptDomains)
	sort.Strings(res.Skipped)

	// Close root handle before attempting safe parent-rooted removal of empty cacheDir (Windows-safe).
	_ = rootHandle.Close()
	if !opts.DryRun {
		if cacheBase, bErr := resolveTailorCacheBaseForStore(cacheOpts); bErr == nil {
			if parentRoot, _, pErr := openVerifiedSegmentsInRoot(cacheBase, []string{"maldrek", "tailored"}); pErr == nil {
				base := filepath.Base(cacheDir)
				if info, lErr := parentRoot.Lstat(base); lErr == nil && !fsutil.IsInfoSymlinkOrJunction(info) && info.IsDir() {
					_ = parentRoot.Remove(base)
				}
				_ = parentRoot.Close()
			}
		}
	}
	return res, nil
}

// PromoteTailoredSkill promotes a tailored skill to either:
//   - "global": user-level harness skills directories (stamping promoted_from & promoted_at)
//   - "repo":   Project Mode `<repo>/<specialists.repo_dir>/<domain>/SKILL.md` (fails closed in Global Mode)
//
// Refuses to overwrite existing destinations unless Force is true.
// When DryRun is true, performs all validations and returns planned actions with zero mutations.
func PromoteTailoredSkill(opts PromoteTailoredOptions) (*PromoteTailoredResult, error) {
	if opts.Store.Config != nil && opts.Store.Config.Mode == config.ModeExcluded {
		return nil, newSkillsError("directory is excluded by user config (projectless.exclude_paths)")
	}
	effHome := opts.Store.HomeDir
	if effHome == "" {
		effHome = opts.HomeDir
	}
	effEnv := opts.Store.Env
	if effEnv == nil {
		effEnv = opts.Env
	}
	effPlatform := opts.Store.Platform
	if effPlatform == "" {
		effPlatform = opts.Platform
	}
	if strings.TrimSpace(opts.Store.RepoRoot) != "" {
		if err := verifyExistingRepoDir(opts.Store.RepoRoot, effEnv, effPlatform); err != nil {
			return nil, err
		}
		if opts.Store.Config == nil {
			loaded, loadErr := config.Load(context.Background(), opts.Store.RepoRoot, config.LoadOptions{
				HomeDir:  effHome,
				Env:      effEnv,
				Platform: effPlatform,
			})
			if loadErr != nil {
				return nil, loadErr
			}
			opts.Store.Config = loaded
		}
		if opts.Store.Config != nil && opts.Store.Config.Mode == config.ModeExcluded {
			return nil, newSkillsError("directory is excluded by user config (projectless.exclude_paths)")
		}
	}
	target := strings.ToLower(strings.TrimSpace(opts.Target))
	if target != "global" && target != "repo" {
		return nil, newSkillsError("promote target must be 'global' or 'repo' (got %q)", prescreens.RedactSecretsInText(opts.Target))
	}

	if target == "repo" {
		if opts.Store.Config == nil || opts.Store.Config.Mode != config.ModeProject {
			return nil, newSkillsError("cannot promote tailored skill to 'repo' outside Project Mode (.maldrek.toml)")
		}
	}

	var (
		slug         string
		srcPath      string
		srcContent   string
		promotedFrom string
	)

	if strings.TrimSpace(opts.SourcePath) != "" {
		expectedSlug := ""
		if strings.TrimSpace(opts.Domain) != "" {
			var err error
			expectedSlug, err = ValidateDomainSlug(opts.Domain)
			if err != nil {
				return nil, err
			}
		}
		var readErr error
		srcPath, srcContent, readErr = readVerifiedRegularSkillFile(opts.SourcePath, effEnv, effPlatform)
		if readErr != nil {
			return nil, readErr
		}
		valRes, valErr := ValidateTailoredSkillContent(context.Background(), srcPath, srcContent, ValidateTailoredOptions{
			Domain:   expectedSlug,
			Config:   opts.Store.Config,
			HomeDir:  effHome,
			Env:      effEnv,
			Platform: effPlatform,
			Now:      opts.Store.Now,
		})
		if valErr != nil {
			return nil, valErr
		}
		if !valRes.OK {
			return nil, formatPromotionValidationError(srcPath, valRes)
		}
		slug = valRes.Meta.Domain
		promotedFrom = deriveFilePromotedFrom(srcPath, opts.Store.RepoRoot, slug, effEnv, effPlatform)
	} else {
		var err error
		slug, err = ValidateDomainSlug(opts.Domain)
		if err != nil {
			return nil, err
		}

		// Locate source tailored skill safely, propagating hermetic home/env/platform settings.
		srcStoreOpts := opts.Store
		srcStoreOpts.HomeDir = effHome
		srcStoreOpts.Env = effEnv
		srcStoreOpts.Platform = effPlatform
		if target == "repo" {
			srcStoreOpts.StorageOverride = string(TailoredStorageCache)
		}
		srcPath, _, srcContent, promotedFrom, err = loadPromotionSource(srcStoreOpts, slug, target)
		if err != nil {
			return nil, err
		}

		// Mandatory fail-closed validation before promotion (structural, depth, reserved-name, secret, anti-poisoning).
		valRes, valErr := ValidateTailoredSkillContent(context.Background(), srcPath, srcContent, ValidateTailoredOptions{
			Domain:   slug,
			Config:   opts.Store.Config,
			HomeDir:  effHome,
			Env:      effEnv,
			Platform: effPlatform,
			Now:      opts.Store.Now,
		})
		if valErr != nil {
			return nil, valErr
		}
		if !valRes.OK {
			return nil, formatPromotionValidationError(srcPath, valRes)
		}
	}

	nowStr := resolveClock(opts.Store.Now).Format(time.RFC3339)
	stamped, err := stampPromotedFrontmatter(srcContent, promotedFrom, nowStr)
	if err != nil {
		return nil, err
	}

	result := &PromoteTailoredResult{
		Domain:       slug,
		SourcePath:   srcPath,
		PromotedFrom: promotedFrom,
		Target:       target,
		DryRun:       opts.DryRun,
		PromotedAt:   nowStr,
		Actions:      make([]PromoteAction, 0),
	}

	if target == "repo" {
		resolvedRepo, _, repoDirPath, err := resolveRepoSpecialistsComponentsWithEnv(opts.Store.RepoRoot, opts.Store.Config, effEnv, effPlatform)
		if err != nil {
			return nil, err
		}
		relRepoDir, err := filepath.Rel(resolvedRepo, repoDirPath)
		if err != nil {
			return nil, wrapSkillsError(err, "unable to compute relative repo specialists dir: %v", err)
		}
		relRepoSlash := filepath.ToSlash(relRepoDir)

		// Preflight <relRepoDir>, <relRepoDir>/<slug>, and <relRepoDir>/<slug>/SKILL.md
		// inside an os.Root handle in BOTH DryRun and live modes.
		repoRootHandle, err := os.OpenRoot(resolvedRepo)
		if err != nil {
			return nil, wrapSkillsError(err, "unable to open repository root %s: %s", prescreens.RedactSecretsInText(resolvedRepo), prescreens.RedactSecretsInText(err.Error()))
		}
		exists, preErr := preflightRepoPromoteInRoot(repoRootHandle, resolvedRepo, relRepoSlash, slug, opts.Force)
		_ = repoRootHandle.Close()
		if preErr != nil {
			return nil, preErr
		}

		destPath := filepath.Join(repoDirPath, slug, "SKILL.md")
		action := PromoteAction{
			TargetPath: destPath,
			Status:     promoteStatus(exists, opts.DryRun),
		}
		if !opts.DryRun {
			relTarget := path.Join(relRepoSlash, slug, "SKILL.md")
			if err := fsutil.WriteFileAtomicInRoot(resolvedRepo, relTarget, []byte(stamped), tailoredRepoFilePerm); err != nil {
				return nil, wrapSkillsError(err, "unable to write promoted repo skill %s: %v", destPath, err)
			}
		}
		result.Actions = append(result.Actions, action)
		return result, nil
	}

	// Target == "global": resolve harness global specialist skill directories.
	resolveOpts := config.ResolveOptions{
		HomeDir:  effHome,
		Env:      effEnv,
		Platform: effPlatform,
	}
	selectedHarnesses, err := selectPromoteHarnesses(opts, resolveOpts)
	if err != nil {
		return nil, err
	}
	globalTargets, err := harnesses.GlobalTargets(selectedHarnesses, resolveOpts)
	if err != nil {
		return nil, wrapSkillsError(err, "unable to resolve global harness targets: %v", err)
	}

	type globalDest struct {
		harness  string
		skillDir string
		destPath string
		exists   bool
	}
	dests := make([]globalDest, 0, len(globalTargets))
	seenDirs := make(map[string]bool, len(globalTargets))
	for _, gt := range globalTargets {
		if len(gt.Paths.SpecialistSkillDirs) == 0 {
			continue
		}
		sdir := gt.Paths.SpecialistSkillDirs[0]
		resolvedSdir, resErr := validateDirPathNoSymlinkLeaf(sdir, "harness skills directory")
		if resErr != nil {
			return nil, resErr
		}
		key := canonicalPathKey(resolvedSdir)
		if seenDirs[key] {
			continue
		}
		seenDirs[key] = true

		domainDir := filepath.Join(resolvedSdir, slug)
		destPath := filepath.Join(domainDir, "SKILL.md")
		exists, preErr := preflightPromoteDest(destPath, opts.Force)
		if preErr != nil {
			return nil, preErr
		}
		dests = append(dests, globalDest{
			harness:  gt.Spec.ID,
			skillDir: resolvedSdir,
			destPath: destPath,
			exists:   exists,
		})
	}
	if len(dests) == 0 {
		return nil, newSkillsError("no global harness skills directories resolved for promotion")
	}

	// Write (or report dry-run) after all destinations pass preflight.
	for _, d := range dests {
		if !opts.DryRun {
			if err := os.MkdirAll(d.skillDir, tailoredRepoDirPerm); err != nil {
				return nil, wrapSkillsError(err, "unable to create harness skills directory %s: %v", d.skillDir, err)
			}
			if err := fsutil.WriteFileAtomicInRoot(d.skillDir, path.Join(slug, "SKILL.md"), []byte(stamped), tailoredRepoFilePerm); err != nil {
				return nil, wrapSkillsError(err, "unable to write promoted global skill %s: %v", d.destPath, err)
			}
		}
		result.Actions = append(result.Actions, PromoteAction{
			Harness:    d.harness,
			TargetPath: d.destPath,
			Status:     promoteStatus(d.exists, opts.DryRun),
		})
	}
	return result, nil
}

func preflightRepoPromoteInRoot(
	repoRoot *os.Root,
	resolvedRepo string,
	relRepoSlash string,
	slug string,
	force bool,
) (bool, error) {
	// Walk every existing segment of relRepoSlash inside repoRoot first.
	parts := strings.Split(relRepoSlash, "/")
	cur := make([]string, 0, len(parts))
	for _, seg := range parts {
		if seg == "" || seg == "." {
			continue
		}
		cur = append(cur, seg)
		relSeg := strings.Join(cur, "/")
		fullSeg := filepath.Join(resolvedRepo, filepath.FromSlash(relSeg))
		info, lerr := repoRoot.Lstat(relSeg)
		if lerr != nil {
			if errors.Is(lerr, os.ErrNotExist) {
				return false, nil
			}
			return false, wrapSkillsError(lerr, "unable to inspect repo specialists path %s: %v", fullSeg, lerr)
		}
		if fsutil.IsInfoSymlinkOrJunction(info) {
			return false, wrapSkillsError(fsutil.ErrSymlinkOrJunction, "refusing symlink or junction directory in repo store: %s", fullSeg)
		}
		if !info.IsDir() {
			return false, newSkillsError("repo specialists path is not a directory: %s", fullSeg)
		}
	}

	// Inspect <relRepoDir>/<slug> BEFORE touching SKILL.md.
	relDomain := path.Join(relRepoSlash, slug)
	fullDomain := filepath.Join(resolvedRepo, filepath.FromSlash(relDomain))
	domInfo, domErr := repoRoot.Lstat(relDomain)
	if domErr != nil {
		if errors.Is(domErr, os.ErrNotExist) {
			return false, nil
		}
		return false, wrapSkillsError(domErr, "unable to inspect repo specialist domain %s: %v", fullDomain, domErr)
	}
	if fsutil.IsInfoSymlinkOrJunction(domInfo) {
		return false, wrapSkillsError(fsutil.ErrSymlinkOrJunction, "refusing symlink or junction domain directory in repo store: %s", fullDomain)
	}
	if !domInfo.IsDir() {
		return false, newSkillsError("repo specialist domain path is not a directory: %s", fullDomain)
	}

	// Inspect <relRepoDir>/<slug>/SKILL.md inside repoRoot.
	relSkill := path.Join(relDomain, "SKILL.md")
	fullSkill := filepath.Join(resolvedRepo, filepath.FromSlash(relSkill))
	skillInfo, skillErr := repoRoot.Lstat(relSkill)
	if skillErr != nil {
		if errors.Is(skillErr, os.ErrNotExist) {
			return false, nil
		}
		return false, wrapSkillsError(skillErr, "unable to inspect promotion target %s: %v", fullSkill, skillErr)
	}
	if fsutil.IsInfoSymlinkOrJunction(skillInfo) {
		return true, wrapSkillsError(fsutil.ErrSymlinkOrJunction, "refusing to overwrite symlink or junction target: %s", fullSkill)
	}
	if !skillInfo.Mode().IsRegular() {
		return true, wrapSkillsError(fsutil.ErrNotRegularFile, "refusing to overwrite non-regular target: %s", fullSkill)
	}
	if !force {
		return true, newSkillsError("promotion target already exists: %s (pass --force to overwrite)", fullSkill)
	}
	return true, nil
}

func loadPromotionSource(
	storeOpts TailorStoreOptions,
	slug string,
	target string,
) (srcPath string, srcKind TailoredStorageKind, content string, promotedFrom string, err error) {
	tryLoad := func(o TailorStoreOptions) (string, TailoredStorageKind, string, bool, error) {
		rootHandle, storeDir, kind, oerr := openVerifiedActiveStoreRoot(o)
		if oerr != nil {
			if errors.Is(oerr, os.ErrNotExist) {
				return "", kind, "", false, nil
			}
			return "", kind, "", false, wrapSkillsError(oerr, "unable to open store directory: %v", oerr)
		}
		defer rootHandle.Close()

		relSkill := path.Join(slug, "SKILL.md")
		fullPath := filepath.Join(storeDir, slug, "SKILL.md")
		if dinfo, derr := rootHandle.Lstat(slug); derr != nil {
			if errors.Is(derr, os.ErrNotExist) {
				return "", kind, "", false, nil
			}
			return "", kind, "", false, wrapSkillsError(derr, "unable to inspect source domain dir %s: %v", slug, derr)
		} else if fsutil.IsInfoSymlinkOrJunction(dinfo) {
			return "", kind, "", false, wrapSkillsError(fsutil.ErrSymlinkOrJunction, "refusing symlink or junction source domain dir: %s", filepath.Join(storeDir, slug))
		}
		if finfo, ferr := rootHandle.Lstat(relSkill); ferr != nil {
			if errors.Is(ferr, os.ErrNotExist) {
				return "", kind, "", false, nil
			}
			return "", kind, "", false, wrapSkillsError(ferr, "unable to inspect source SKILL.md: %v", ferr)
		} else if fsutil.IsInfoSymlinkOrJunction(finfo) {
			return "", kind, "", false, wrapSkillsError(fsutil.ErrSymlinkOrJunction, "refusing symlink or junction source SKILL.md: %s", fullPath)
		}

		text, readErr := fsutil.ReadRegularUTF8Bounded(fullPath, MaxSkillReadBytes)
		if readErr != nil {
			return "", kind, "", false, wrapSkillsError(readErr, "unable to read source tailored skill %s: %v", fullPath, readErr)
		}
		return fullPath, kind, text, true, nil
	}

	p, kind, text, found, lerr := tryLoad(storeOpts)
	if lerr != nil {
		return "", "", "", "", lerr
	}
	if !found && target == "global" && storeOpts.StorageOverride == "" && kind == TailoredStorageRepo {
		fallback := storeOpts
		fallback.StorageOverride = string(TailoredStorageCache)
		p, kind, text, found, lerr = tryLoad(fallback)
		if lerr != nil {
			return "", "", "", "", lerr
		}
	}
	if !found {
		return "", "", "", "", newSkillsError("tailored skill for domain %q not found in %s store", prescreens.RedactSecretsInText(slug), kind)
	}
	if ParseFrontmatter(text) == nil {
		return "", "", "", "", newSkillsError("source tailored skill %s has missing or malformed YAML frontmatter", p)
	}

	if kind == TailoredStorageCache {
		cacheID, cidErr := repoCacheIDWithEnv(storeOpts.RepoRoot, storeOpts.Env, storeOpts.Platform)
		if cidErr != nil {
			return "", "", "", "", cidErr
		}
		promotedFrom = fmt.Sprintf("cache:%s/%s", cacheID, slug)
	} else {
		repoDir := config.DefaultSpecialistsRepoDir
		if storeOpts.Config != nil && strings.TrimSpace(storeOpts.Config.Specialists.RepoDir) != "" {
			repoDir = storeOpts.Config.Specialists.RepoDir
		}
		promotedFrom = fmt.Sprintf("repo:%s/%s", path.Clean(strings.ReplaceAll(repoDir, `\`, "/")), slug)
	}
	return p, kind, text, promotedFrom, nil
}

func selectPromoteHarnesses(opts PromoteTailoredOptions, resolveOpts config.ResolveOptions) ([]string, error) {
	if opts.Harnesses != nil {
		return normalizeSelectedHarnesses(opts.Harnesses)
	}
	if opts.Store.Config != nil && len(opts.Store.Config.Harnesses) > 0 {
		return normalizeSelectedHarnesses(opts.Store.Config.Harnesses)
	}
	detected, err := harnesses.DetectGlobalHarnesses(resolveOpts)
	if err != nil {
		return nil, wrapSkillsError(err, "unable to detect global harnesses: %v", err)
	}
	if len(detected) == 0 {
		return nil, newSkillsError("no installed global harnesses detected; specify --harness explicitly")
	}
	return detected, nil
}

func preflightPromoteDest(destPath string, force bool) (exists bool, err error) {
	linfo, lerr := os.Lstat(destPath)
	if lerr != nil {
		if errors.Is(lerr, os.ErrNotExist) {
			return false, nil
		}
		return false, wrapSkillsError(lerr, "unable to inspect promotion target %s: %v", destPath, lerr)
	}
	if fsutil.IsInfoSymlinkOrJunction(linfo) {
		return true, wrapSkillsError(fsutil.ErrSymlinkOrJunction, "refusing to overwrite symlink or junction target: %s", destPath)
	}
	if !linfo.Mode().IsRegular() {
		return true, wrapSkillsError(fsutil.ErrNotRegularFile, "refusing to overwrite non-regular target: %s", destPath)
	}
	if !force {
		return true, newSkillsError("promotion target already exists: %s (pass --force to overwrite)", destPath)
	}
	return true, nil
}

func promoteStatus(exists, dryRun bool) string {
	switch {
	case dryRun && exists:
		return "would_overwrite"
	case dryRun:
		return "would_promote"
	case exists:
		return "overwritten"
	default:
		return "promoted"
	}
}

// stampPromotedFrontmatter updates or inserts promoted_from and promoted_at keys
// inside a valid YAML frontmatter block via go.yaml.in/yaml/v4, deduplicating
// repeated or mixed-case keys and preserving existing keys, BOM, line endings,
// and Markdown body verbatim.
func stampPromotedFrontmatter(content, promotedFrom, promotedAt string) (string, error) {
	hasBOM, lineEnding, openDelim, fmBody, restAfterFM, ok := splitYAMLFrontmatterBlock(content)
	if !ok {
		return "", newSkillsError("cannot stamp promoted metadata: missing or unclosed YAML frontmatter")
	}

	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(fmBody), &doc); err != nil {
		return "", wrapSkillsError(err, "cannot stamp promoted metadata: invalid YAML frontmatter: %v", err)
	}
	var mapping *yaml.Node
	switch {
	case doc.Kind == yaml.DocumentNode && len(doc.Content) == 1 && doc.Content[0].Kind == yaml.MappingNode:
		mapping = doc.Content[0]
	case doc.Kind == 0 || len(doc.Content) == 0:
		mapping = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	default:
		return "", newSkillsError("cannot stamp promoted metadata: YAML frontmatter must be a mapping")
	}

	makeScalar := func(val string, quoted bool) *yaml.Node {
		style := yaml.Style(0)
		if quoted {
			style = yaml.DoubleQuotedStyle
		}
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: val, Style: style}
	}

	updated := make([]*yaml.Node, 0, len(mapping.Content)+4)
	replacedFrom := false
	replacedAt := false
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		kNode, vNode := mapping.Content[i], mapping.Content[i+1]
		if kNode.Kind == yaml.ScalarNode && strings.EqualFold(kNode.Value, "promoted_from") {
			if !replacedFrom {
				updated = append(updated, makeScalar("promoted_from", false), makeScalar(promotedFrom, true))
				replacedFrom = true
			}
			continue
		}
		if kNode.Kind == yaml.ScalarNode && strings.EqualFold(kNode.Value, "promoted_at") {
			if !replacedAt {
				updated = append(updated, makeScalar("promoted_at", false), makeScalar(promotedAt, true))
				replacedAt = true
			}
			continue
		}
		updated = append(updated, kNode, vNode)
	}
	if !replacedFrom {
		updated = append(updated, makeScalar("promoted_from", false), makeScalar(promotedFrom, true))
	}
	if !replacedAt {
		updated = append(updated, makeScalar("promoted_at", false), makeScalar(promotedAt, true))
	}
	mapping.Content = updated

	encoded, err := yaml.Dump(mapping, yaml.WithIndent(2), yaml.WithLineWidth(-1))
	if err != nil {
		return "", wrapSkillsError(err, "cannot encode stamped YAML frontmatter: %v", err)
	}

	fmOut := strings.TrimSuffix(string(encoded), "\n")
	out := openDelim + "\n" + fmOut + "\n" + restAfterFM
	if lineEnding == "\r\n" {
		out = strings.ReplaceAll(out, "\n", "\r\n")
	}
	if hasBOM {
		out = "\ufeff" + out
	}
	return out, nil
}

func formatPromotionValidationError(srcPath string, res *TailoredValidationResult) error {
	if res == nil || len(res.Errors) == 0 {
		return newSkillsError("tailored skill %s failed validation before promotion", srcPath)
	}
	limit := len(res.Errors)
	if limit > 3 {
		limit = 3
	}
	parts := make([]string, 0, limit)
	for i := 0; i < limit; i++ {
		e := res.Errors[i]
		parts = append(parts, fmt.Sprintf("[%s] %s", e.Code, e.Message))
	}
	suffix := ""
	if len(res.Errors) > limit {
		suffix = fmt.Sprintf(" (+%d more)", len(res.Errors)-limit)
	}
	return newSkillsError("refusing to promote invalid tailored skill %s: %s%s", srcPath, strings.Join(parts, "; "), suffix)
}

func deriveFilePromotedFrom(resolvedSrcPath, repoRoot, slug string, env map[string]string, platform string) string {
	trimmedRepo := strings.TrimSpace(repoRoot)
	if trimmedRepo != "" {
		if expandedRepo, err := config.ExpandUserWithEnv(trimmedRepo, env, platform); err == nil {
			if resolvedRepo, rerr := fsutil.ResolveExistingPrefix(expandedRepo); rerr == nil {
				if fsutil.IsWithinRoot(resolvedRepo, resolvedSrcPath) {
					if rel, relErr := filepath.Rel(resolvedRepo, resolvedSrcPath); relErr == nil &&
						rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
						return "file:" + filepath.ToSlash(rel)
					}
				}
			}
		}
	}
	return "file:" + slug
}
