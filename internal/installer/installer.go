// Package installer implements Maldrek's repository initialization (`init`),
// managed instruction synchronization (`sync`), live drift checking, `.gitignore` /
// `.gitattributes` helpers, and global multi-harness installation (`install-global`).
package installer

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/fsutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/harnesses"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
)

const (
	// MaxManagedFileBytes bounds reads of managed rule, .gitignore, .gitattributes,
	// and kit manifest files to prevent unbounded memory consumption (4 MiB).
	MaxManagedFileBytes int64 = 4 << 20
)

// ManagedSkillNames lists the canonical bundled Maldrek workflow skills.
var ManagedSkillNames = []string{
	"maldrek-init",
	"maldrek-orchestrate",
	"maldrek-sweep",
	"maldrek-intent-bar",
	"maldrek-simplify",
	"maldrek-audit",
}

var (
	antigravityPluginAssets = []string{"plugin.json", ".claude-plugin", "rules", "skills", "assets", "hooks.json", "hooks"}
	antigravityPluginFiles  = []string{"plugin.json", ".claude-plugin/plugin.json", "rules/AGENTS.md", "assets/logo.svg", "hooks.json", "hooks/hooks.json"}
	antigravityPluginDirs   = []string{"skills"}
	kitRootRequiredFiles    = []string{"plugin.json", ".claude-plugin/plugin.json", "rules/AGENTS.md"}

	copyIgnoreNames = map[string]bool{
		".git":          true,
		".venv":         true,
		"__pycache__":   true,
		".pytest_cache": true,
		".mypy_cache":   true,
		".ruff_cache":   true,
		".DS_Store":     true,
	}
)

// InstallAction records one filesystem action taken (or planned under dry-run)
// by InstallGlobal.
type InstallAction struct {
	Harness string `json:"harness"`
	Action  string `json:"action"` // "symlink", "copy", "update", "unchanged", "remove", "removed", "updated", "skip"
	Target  string `json:"path"`
	Source  string `json:"-"`
	Detail  string `json:"detail"`
}

// MarshalJSON serializes InstallAction with SetEscapeHTML(false) and mandatory
// defense-in-depth secret redaction across Harness, Action, Target, and Detail.
func (a InstallAction) MarshalJSON() ([]byte, error) {
	type installActionAlias InstallAction
	out := installActionAlias(a)
	out.Harness = prescreens.RedactSecretsInText(out.Harness)
	out.Action = prescreens.RedactSecretsInText(out.Action)
	out.Target = prescreens.RedactSecretsInText(out.Target)
	out.Detail = prescreens.RedactSecretsInText(out.Detail)
	return prescreens.MarshalJSONNoEscape(out)
}

// SyncAction records one filesystem action taken (or planned under dry-run)
// by UninstallRepo.
type SyncAction struct {
	RelPath  string `json:"path"`
	Action   string `json:"action"` // "removed", "updated", "skip"
	ByteSize int    `json:"byte_size"`
}

// MarshalJSON serializes SyncAction with SetEscapeHTML(false) and mandatory
// defense-in-depth secret redaction across RelPath and Action.
func (a SyncAction) MarshalJSON() ([]byte, error) {
	type syncActionAlias SyncAction
	out := syncActionAlias(a)
	out.RelPath = prescreens.RedactSecretsInText(out.RelPath)
	out.Action = prescreens.RedactSecretsInText(out.Action)
	return prescreens.MarshalJSONNoEscape(out)
}

// FileSyncResult records the sync status for a single managed repository file.
type FileSyncResult struct {
	RelPath   string `json:"path"`
	Status    string `json:"action"` // "created", "updated", "unchanged", "drift", "error"
	BytesSize int    `json:"byte_size"`
	MaxBytes  int    `json:"-"`
}

// MarshalJSON serializes FileSyncResult with SetEscapeHTML(false) and mandatory
// defense-in-depth secret redaction across RelPath and Status.
func (r FileSyncResult) MarshalJSON() ([]byte, error) {
	type fileSyncResultAlias FileSyncResult
	out := fileSyncResultAlias(r)
	out.RelPath = prescreens.RedactSecretsInText(out.RelPath)
	out.Status = prescreens.RedactSecretsInText(out.Status)
	return prescreens.MarshalJSONNoEscape(out)
}

// SyncReport aggregates results from SyncRepo or InitRepo.
type SyncReport struct {
	RepoRoot                string
	Results                 []FileSyncResult
	Errors                  []string
	Scaffolded              []string
	GitignoreStatus         *string
	GitattributesStatus     *string
	HarnessesBackfill       *string
	HarnessesBackfillDetail string
	ConfigBackfill          *string
	ConfigBackfillDetail    string
	ConfigBackfillChanges   []string
	CanonicalRules          *CanonicalRulesResult
	LegacyMigrations        []LegacyRepoMigrationAction `json:"legacy_migrations,omitempty"`
}

// MarshalJSON serializes SyncReport with SetEscapeHTML(false), non-nil slices,
// and mandatory defense-in-depth secret redaction across string fields.
func (r SyncReport) MarshalJSON() ([]byte, error) {
	type syncReportAlias SyncReport
	out := syncReportAlias(r)
	out.RepoRoot = prescreens.RedactSecretsInText(out.RepoRoot)
	out.HarnessesBackfillDetail = prescreens.RedactSecretsInText(out.HarnessesBackfillDetail)
	out.ConfigBackfillDetail = prescreens.RedactSecretsInText(out.ConfigBackfillDetail)
	if out.Results == nil {
		out.Results = []FileSyncResult{}
	}
	if out.Errors == nil {
		out.Errors = []string{}
	} else {
		redacted := make([]string, len(out.Errors))
		for i, s := range out.Errors {
			redacted[i] = prescreens.RedactSecretsInText(s)
		}
		out.Errors = redacted
	}
	if out.Scaffolded == nil {
		out.Scaffolded = []string{}
	} else {
		redacted := make([]string, len(out.Scaffolded))
		for i, s := range out.Scaffolded {
			redacted[i] = prescreens.RedactSecretsInText(s)
		}
		out.Scaffolded = redacted
	}
	if out.ConfigBackfillChanges == nil {
		out.ConfigBackfillChanges = []string{}
	} else {
		redacted := make([]string, len(out.ConfigBackfillChanges))
		for i, s := range out.ConfigBackfillChanges {
			redacted[i] = prescreens.RedactSecretsInText(s)
		}
		out.ConfigBackfillChanges = redacted
	}
	if out.GitignoreStatus != nil {
		s := prescreens.RedactSecretsInText(*out.GitignoreStatus)
		out.GitignoreStatus = &s
	}
	if out.GitattributesStatus != nil {
		s := prescreens.RedactSecretsInText(*out.GitattributesStatus)
		out.GitattributesStatus = &s
	}
	if out.HarnessesBackfill != nil {
		s := prescreens.RedactSecretsInText(*out.HarnessesBackfill)
		out.HarnessesBackfill = &s
	}
	if out.ConfigBackfill != nil {
		s := prescreens.RedactSecretsInText(*out.ConfigBackfill)
		out.ConfigBackfill = &s
	}
	return prescreens.MarshalJSONNoEscape(out)
}

// HasDrift reports whether any managed file is drifted or errored, any legacy
// migration drift was detected, or any sync error occurred.
func (r *SyncReport) HasDrift() bool {
	if r == nil {
		return false
	}
	if len(r.Errors) > 0 {
		return true
	}
	for _, res := range r.Results {
		if res.Status == "drift" || res.Status == "error" {
			return true
		}
	}
	for _, m := range r.LegacyMigrations {
		if m.Action == "drift" {
			return true
		}
	}
	return false
}

// OK reports whether the sync or init operation succeeded with zero drift or errors
// (and, when StrictCanonical is enabled, zero canonical-rules duplication failures).
func (r *SyncReport) OK() bool {
	if r == nil {
		return true
	}
	if r.HasDrift() {
		return false
	}
	return r.CanonicalRules == nil || r.CanonicalRules.OK
}

// NormalizeHarnesses validates and deduplicates a harness list, expanding nil or
// `"all"` to config.ValidHarnesses while preserving caller order for explicit subsets.
func NormalizeHarnesses(raw []string) ([]string, error) {
	if raw == nil {
		return slices.Clone(config.ValidHarnesses), nil
	}
	type pair struct {
		raw  string
		norm string
	}
	cleaned := make([]pair, 0, len(raw))
	for _, item := range raw {
		norm := strings.ToLower(strings.TrimSpace(item))
		if norm == "" {
			continue
		}
		cleaned = append(cleaned, pair{raw: item, norm: norm})
	}
	if len(cleaned) == 0 {
		return nil, fmt.Errorf("at least one harness must be specified")
	}

	hasAll := false
	allAreAll := true
	for _, p := range cleaned {
		if p.norm == config.HarnessesAll {
			hasAll = true
		} else {
			allAreAll = false
		}
	}
	if hasAll {
		if allAreAll {
			return slices.Clone(config.ValidHarnesses), nil
		}
		return nil, fmt.Errorf(
			"harnesses cannot mix 'all' with explicit harness names; " +
				"use 'all' or a list of specific harnesses",
		)
	}

	out := make([]string, 0, len(cleaned))
	seen := make(map[string]bool, len(cleaned))
	for _, p := range cleaned {
		canonical, err := config.ValidateCLIHarnessID(p.raw)
		if err != nil {
			return nil, err
		}
		if !seen[canonical] {
			seen[canonical] = true
			out = append(out, canonical)
		}
	}
	return out, nil
}

// IsKitRoot reports whether candidate is a valid on-disk maldrek root containing
// plugin.json (with name == "maldrek"), .claude-plugin/plugin.json,
// rules/AGENTS.md, and a skills/ directory without escaping symlinks.
func IsKitRoot(candidate string) bool {
	if candidate == "" {
		return false
	}
	info, err := os.Stat(candidate)
	if err != nil || !info.IsDir() {
		return false
	}
	for _, relFile := range kitRootRequiredFiles {
		p, err := fsutil.EnsureContained(candidate, relFile)
		if err != nil {
			return false
		}
		fi, err := os.Lstat(p)
		if err != nil || !fi.Mode().IsRegular() {
			return false
		}
	}
	skillsPath, err := fsutil.EnsureContained(candidate, "skills")
	if err != nil {
		return false
	}
	si, err := os.Lstat(skillsPath)
	if err != nil || !si.IsDir() {
		return false
	}

	raw, err := fsutil.ReadRegularUTF8InRoot(candidate, "plugin.json", MaxManagedFileBytes)
	if err != nil {
		return false
	}
	var manifest map[string]any
	if err := json.Unmarshal([]byte(raw), &manifest); err != nil {
		return false
	}
	name, ok := manifest["name"].(string)
	return ok && name == harnesses.KitPluginName
}

// FindKitRoot locates an on-disk maldrek root directory using search order:
//  1. Explicit MALDREK_ROOT env var (falling back to STEWARDKIT_ROOT if unset)
//  2. Explicit start directory and its ancestors
//  3. Current executable directory and its ancestors
func FindKitRoot(start string, lookupEnv func(string) string) (string, error) {
	callerLookup := lookupEnv
	if lookupEnv == nil {
		lookupEnv = os.Getenv
	}
	var envMap map[string]string
	if callerLookup != nil {
		envMap = map[string]string{
			"HOME":        callerLookup("HOME"),
			"USERPROFILE": callerLookup("USERPROFILE"),
			"HOMEDRIVE":   callerLookup("HOMEDRIVE"),
			"HOMEPATH":    callerLookup("HOMEPATH"),
		}
	}
	candidates := make([]string, 0, 8)
	addCandidate := func(raw string, withParents bool) error {
		if raw == "" {
			return nil
		}
		expanded, err := config.ExpandUserWithEnv(raw, envMap, "")
		if err != nil {
			return err
		}
		resolved, err := fsutil.ResolveExistingPrefix(expanded)
		if err != nil {
			return err
		}
		candidates = append(candidates, resolved)
		if withParents {
			cur := resolved
			for {
				parent := filepath.Dir(cur)
				if parent == cur {
					break
				}
				candidates = append(candidates, parent)
				cur = parent
			}
		}
		return nil
	}

	if envRoot := strings.TrimSpace(lookupEnv("MALDREK_ROOT")); envRoot != "" {
		if err := addCandidate(envRoot, false); err != nil {
			return "", err
		}
	} else if legacyRoot := strings.TrimSpace(lookupEnv("STEWARDKIT_ROOT")); legacyRoot != "" {
		if err := addCandidate(legacyRoot, false); err != nil {
			return "", err
		}
	}
	if start != "" {
		if err := addCandidate(start, true); err != nil {
			return "", err
		}
	}
	if exe, err := os.Executable(); err == nil && exe != "" {
		if resolvedExe, rerr := filepath.EvalSymlinks(exe); rerr == nil {
			_ = addCandidate(filepath.Dir(resolvedExe), true)
		} else {
			_ = addCandidate(filepath.Dir(exe), true)
		}
	}

	seen := make(map[string]bool, len(candidates))
	for _, cand := range candidates {
		if seen[cand] {
			continue
		}
		seen[cand] = true
		if IsKitRoot(cand) {
			return cand, nil
		}
	}
	return "", fmt.Errorf(
		"%w: could not locate maldrek root (expected plugin.json, "+
			".claude-plugin/plugin.json, rules/AGENTS.md, and skills/ directory). "+
			"Pass --kit-root or set MALDREK_ROOT",
		fs.ErrNotExist,
	)
}

func resolveRepoRootWithEnv(raw string, env map[string]string, platform string) (string, error) {
	expanded, err := config.ExpandUserWithEnv(raw, env, platform)
	if err != nil {
		return "", &config.ConfigError{
			Msg: fmt.Sprintf("unable to resolve repository root %s: %s", prescreens.RedactSecretsInText(raw), prescreens.RedactSecretsInText(err.Error())),
			Err: err,
		}
	}
	resolved, err := fsutil.ResolveExistingPrefix(expanded)
	if err != nil {
		return "", &config.ConfigError{
			Msg: fmt.Sprintf("unable to resolve repository root %s: %s", prescreens.RedactSecretsInText(raw), prescreens.RedactSecretsInText(err.Error())),
			Err: err,
		}
	}
	return resolved, nil
}

func resolveRepoRoot(raw string) (string, error) {
	return resolveRepoRootWithEnv(raw, nil, "")
}

func dirExists(p string) (bool, error) {
	info, err := os.Stat(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, &config.ConfigError{Msg: prescreens.RedactSecretsInText(err.Error()), Err: err}
	}
	if !info.IsDir() {
		return false, &config.ConfigError{Msg: fmt.Sprintf("path is not a directory: %s", prescreens.RedactSecretsInText(p))}
	}
	return true, nil
}

// FormatIntWithCommas formats an integer with ASCII comma thousands separators.
func FormatIntWithCommas(n int) string {
	neg := n < 0
	if neg {
		n = -n
	}
	s := strconv.Itoa(n)
	if len(s) <= 3 {
		if neg {
			return "-" + s
		}
		return s
	}
	var b strings.Builder
	if neg {
		b.WriteByte('-')
	}
	rem := len(s) % 3
	if rem > 0 {
		b.WriteString(s[:rem])
		if len(s) > rem {
			b.WriteByte(',')
		}
	}
	for i := rem; i < len(s); i += 3 {
		if i > rem {
			b.WriteByte(',')
		}
		b.WriteString(s[i : i+3])
	}
	return b.String()
}

func shouldIgnoreCopyName(name string) bool {
	if copyIgnoreNames[name] {
		return true
	}
	return strings.HasSuffix(name, ".pyc") || strings.HasSuffix(name, ".pyo")
}

func strPtr(s string) *string {
	return &s
}
