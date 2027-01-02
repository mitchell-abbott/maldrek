package config

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/mitchell-abbott/maldrek/v3/internal/fsutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/gitutil"
)

var sanitizeRepoNameRE = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

// ResolveOptions controls home directory, environment, and platform resolution
// for user config paths, external state directories, and path exclusions.
type ResolveOptions struct {
	HomeDir  string
	Env      map[string]string
	Platform string
}

// LookupEnvHome resolves a user home directory from an explicit env map for
// platform (defaulting to runtime.GOOS when empty): trimmed USERPROFILE on
// Windows, then HOME, then HOMEDRIVE+HOMEPATH on Windows.
// Returns "" when env is nil or no home variable is set.
func LookupEnvHome(env map[string]string, platform string) string {
	if len(env) == 0 {
		return ""
	}
	plat := strings.TrimSpace(platform)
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
		drive := strings.TrimSpace(env["HOMEDRIVE"])
		pathPart := strings.TrimSpace(env["HOMEPATH"])
		if drive != "" && pathPart != "" {
			return drive + pathPart
		}
	}
	return ""
}

// ExpandUserWithEnv expands a leading "~" or "~/" / "~\" against env when env != nil
// (preferring USERPROFILE on Windows, then HOME, then HOMEDRIVE+HOMEPATH on Windows),
// falling back to os.UserHomeDir() only when env == nil.
func ExpandUserWithEnv(p string, env map[string]string, platform string) (string, error) {
	if p == "" {
		return "", nil
	}
	if p != "~" && !strings.HasPrefix(p, "~/") && !strings.HasPrefix(p, `~\`) {
		return p, nil
	}
	plat := platform
	if plat == "" {
		plat = runtime.GOOS
	}
	var home string
	if env != nil {
		home = LookupEnvHome(env, plat)
		if home == "" {
			return "", errors.New("unable to expand '~' from explicit environment (HOME/USERPROFILE not set)")
		}
	} else {
		var err error
		home, err = os.UserHomeDir()
		if err != nil {
			return "", err
		}
	}
	if p == "~" {
		return home, nil
	}
	rest := strings.TrimLeft(p[2:], `/\`)
	if rest == "" {
		return home, nil
	}
	return filepath.Join(home, filepath.FromSlash(strings.ReplaceAll(rest, `\`, "/"))), nil
}

// ExpandUser expands a leading "~" or "~/" / "~\" against the current user's home directory.
func ExpandUser(p string) (string, error) {
	return ExpandUserWithEnv(p, nil, "")
}

// ResolveOptionalHomeDirWithEnv expands a leading "~" using ExpandUserWithEnv and
// resolves an optional home directory override via fsutil.ResolveExistingPrefix.
// Returns "", nil when homeDir is empty.
func ResolveOptionalHomeDirWithEnv(homeDir string, env map[string]string, platform string) (string, error) {
	if homeDir == "" {
		return "", nil
	}
	expanded, err := ExpandUserWithEnv(homeDir, env, platform)
	if err != nil {
		return "", wrapConfigError(err, "unable to resolve home directory %s: %v", homeDir, err)
	}
	resolved, err := fsutil.ResolveExistingPrefix(expanded)
	if err != nil {
		return "", wrapConfigError(err, "unable to resolve home directory %s: %v", homeDir, err)
	}
	return resolved, nil
}

// ResolveOptionalHomeDir expands a leading "~" and resolves an optional home
// directory override. When homeDir is empty it returns "", nil.
func ResolveOptionalHomeDir(homeDir string) (string, error) {
	return ResolveOptionalHomeDirWithEnv(homeDir, nil, "")
}

// IsValidExcludePath reports whether entry is "~", "~/...", "~\\...", or an
// absolute POSIX or Windows path.
func IsValidExcludePath(entry string) bool {
	if entry == "" || strings.ContainsRune(entry, 0) {
		return false
	}
	if entry == "~" || strings.HasPrefix(entry, "~/") || strings.HasPrefix(entry, `~\`) {
		return true
	}
	return isAbsEnvPathForOS(entry, "windows") || isAbsEnvPathForOS(entry, "linux")
}

func isContainedInHomeWithEnv(raw, homeResolved string, env map[string]string, plat string) bool {
	expanded, err := ExpandUserWithEnv(raw, env, plat)
	if err != nil {
		return false
	}
	resolved, err := fsutil.ResolveExistingPrefix(expanded)
	if err != nil {
		return false
	}
	return fsutil.IsWithinRoot(homeResolved, resolved)
}

func isContainedInHome(raw, homeResolved string) bool {
	return isContainedInHomeWithEnv(raw, homeResolved, nil, "")
}

func equalResolvedPath(a, b, plat string) bool {
	ca := filepath.Clean(a)
	cb := filepath.Clean(b)
	if fsutil.IsWindowsPlatform(plat) {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

func resolveHomeEnv(opts ResolveOptions) (plat string, homePath string, customHome bool, lookupEnv func(string) string, err error) {
	plat = opts.Platform
	if plat == "" {
		plat = runtime.GOOS
	}

	var rawRealHome string
	if opts.Env == nil {
		rawRealHome, err = os.UserHomeDir()
		if err != nil && opts.HomeDir == "" {
			return "", "", false, nil, wrapConfigError(err, "unable to determine user home directory: %v", err)
		}
	} else {
		rawRealHome = LookupEnvHome(opts.Env, plat)
		if rawRealHome == "" && opts.HomeDir == "" {
			rawRealHome, err = os.UserHomeDir()
			if err != nil {
				return "", "", false, nil, wrapConfigError(err, "unable to determine user home directory: %v", err)
			}
		}
	}
	var realHome string
	if rawRealHome != "" {
		realHome, err = fsutil.ResolveExistingPrefix(rawRealHome)
		if err != nil {
			if opts.HomeDir == "" {
				return "", "", false, nil, wrapConfigError(err, "unable to resolve user home directory %s: %v", rawRealHome, err)
			}
			realHome = filepath.Clean(rawRealHome)
		}
	}

	if opts.HomeDir != "" {
		expanded, expErr := ExpandUserWithEnv(opts.HomeDir, opts.Env, plat)
		if expErr != nil {
			return "", "", false, nil, wrapConfigError(expErr, "unable to expand home directory %s: %v", opts.HomeDir, expErr)
		}
		homePath, err = fsutil.ResolveExistingPrefix(expanded)
		if err != nil {
			return "", "", false, nil, wrapConfigError(err, "unable to resolve home directory %s: %v", opts.HomeDir, err)
		}
		if opts.Env == nil {
			customHome = realHome == "" || !equalResolvedPath(homePath, realHome, plat)
		} else {
			customHome = realHome != "" && !equalResolvedPath(homePath, realHome, plat)
		}
	} else {
		homePath = realHome
		customHome = false
	}

	if opts.Env != nil {
		lookupEnv = func(k string) string { return opts.Env[k] }
	} else {
		lookupEnv = os.Getenv
	}
	return plat, homePath, customHome, lookupEnv, nil
}

func isAbsEnvPathForOS(raw, plat string) bool {
	if raw == "" || strings.ContainsRune(raw, 0) {
		return false
	}
	if fsutil.IsWindowsPlatform(plat) {
		// Drive-qualified absolute (C:\... or C:/...) or UNC share (\\server\share...)
		if len(raw) >= 3 && ((raw[0] >= 'a' && raw[0] <= 'z') || (raw[0] >= 'A' && raw[0] <= 'Z')) && raw[1] == ':' && (raw[2] == '\\' || raw[2] == '/') {
			return true
		}
		if strings.HasPrefix(raw, `\\`) {
			rest := strings.TrimPrefix(raw, `\\`)
			server, share, ok := strings.Cut(rest, `\`)
			return ok && server != "" && share != "" && !strings.HasPrefix(share, `\`)
		}
		return false
	}
	return strings.HasPrefix(raw, "/")
}

func resolvePlatformBaseDir(opts ResolveOptions, winEnvVar string, winFallback []string, posixEnvVar string, posixFallback []string) (string, bool, error) {
	plat, homePath, customHome, lookupEnv, err := resolveHomeEnv(opts)
	if err != nil {
		return "", false, err
	}
	var raw string
	var useEnv bool
	var fallback []string
	if fsutil.IsWindowsPlatform(plat) {
		raw = strings.TrimSpace(lookupEnv(winEnvVar))
		useEnv = isAbsEnvPathForOS(raw, plat)
		fallback = winFallback
	} else {
		raw = strings.TrimSpace(lookupEnv(posixEnvVar))
		useEnv = isAbsEnvPathForOS(raw, plat) || (runtime.GOOS == "windows" && isAbsEnvPathForOS(raw, "windows"))
		fallback = posixFallback
	}
	if useEnv && customHome && !isContainedInHomeWithEnv(raw, homePath, opts.Env, plat) {
		useEnv = false
	}
	if useEnv {
		return raw, true, nil
	}
	parts := make([]string, 0, 1+len(fallback))
	parts = append(parts, homePath)
	parts = append(parts, fallback...)
	return filepath.Join(parts...), false, nil
}

// UserConfigPath resolves the cross-OS path to the user-level maldrek config.toml.
//
//   - Windows: %APPDATA%/maldrek/config.toml when APPDATA is set and truly absolute,
//     else <home>/AppData/Roaming/maldrek/config.toml.
//   - POSIX: $XDG_CONFIG_HOME/maldrek/config.toml when XDG_CONFIG_HOME is set and
//     absolute, else <home>/.config/maldrek/config.toml.
//   - When a custom HomeDir is passed with ambient env (opts.Env == nil), env vars
//     pointing outside HomeDir are ignored so sandboxed --home calls stay isolated.
func UserConfigPath(opts ResolveOptions) (string, error) {
	base, fromEnv, err := resolvePlatformBaseDir(
		opts,
		"APPDATA", []string{"AppData", "Roaming"},
		"XDG_CONFIG_HOME", []string{".config"},
	)
	if err != nil {
		return "", err
	}
	if fromEnv {
		return filepath.Join(base, "maldrek", UserConfigFilename), nil
	}
	return filepath.Join(base, "maldrek", UserConfigFilename), nil
}

// ExternalStateBase returns the trusted state-base directory above
// maldrek/repos/<slug> for Global Mode. Never creates directories on read.
func ExternalStateBase(opts ResolveOptions) (string, error) {
	base, _, err := resolvePlatformBaseDir(
		opts,
		"LOCALAPPDATA", []string{"AppData", "Local"},
		"XDG_STATE_HOME", []string{".local", "state"},
	)
	if err != nil {
		return "", err
	}
	return base, nil
}

// ExternalStateDir computes the deterministic external state directory for a repo
// in Global Mode (and external per-branch stores such as specs/workflow/receipts).
// Linked worktrees and `/swarm share` workers canonicalize via commondir to
// <main-repo-root>/<repoSubpath> so shared state unifies across worktrees while
// main repos, submodules (no commondir), and monorepo sub-projects stay isolated
// and byte-identical to existing hashes. Never creates directories on read.
func ExternalStateDir(repoRoot string, opts ResolveOptions) (string, error) {
	stateBase, err := ExternalStateBase(opts)
	if err != nil {
		return "", err
	}
	expanded, err := ExpandUserWithEnv(repoRoot, opts.Env, opts.Platform)
	if err != nil {
		return "", wrapConfigError(err, "unable to resolve repository root %s: %v", repoRoot, err)
	}
	resolvedRepo, err := fsutil.ResolveExistingPrefix(expanded)
	if err != nil {
		return "", wrapConfigError(err, "unable to resolve repository root %s: %v", repoRoot, err)
	}
	plat := opts.Platform
	if plat == "" {
		plat = runtime.GOOS
	}
	canonicalRepo := canonicalExternalStateRepoPath(resolvedRepo, plat)
	sum := sha256.Sum256([]byte(filepath.ToSlash(canonicalRepo)))
	digest := hex.EncodeToString(sum[:])[:12]

	base := filepath.Base(canonicalRepo)
	if base == string(os.PathSeparator) || base == "." {
		base = ""
	}
	sanitized := strings.Trim(sanitizeRepoNameRE.ReplaceAllString(base, "-"), "-")
	if sanitized == "" {
		sanitized = "repo"
	}
	return filepath.Join(stateBase, "maldrek", "repos", sanitized+"-"+digest), nil
}

func canonicalExternalStateRepoPath(resolvedRepo, platform string) string {
	ctrl := gitutil.ResolveGitControlDirsPureFS(resolvedRepo)
	if ctrl.GitCommonDir == "" || ctrl.GitRoot == "" {
		return resolvedRepo
	}
	rel, err := filepath.Rel(ctrl.GitRoot, resolvedRepo)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return resolvedRepo
	}
	caseInsensitive := fsutil.IsWindowsPlatform(platform) || strings.EqualFold(strings.TrimSpace(platform), "darwin")
	canonicalBase := ctrl.GitCommonDir
	baseName := filepath.Base(ctrl.GitCommonDir)
	if baseName == ".git" || (caseInsensitive && strings.EqualFold(baseName, ".git")) {
		canonicalBase = filepath.Dir(ctrl.GitCommonDir)
	}
	if rel == "." {
		return canonicalBase
	}
	return filepath.Join(canonicalBase, rel)
}

func expandExcludeEntryWithEnv(entry, homeDir string, env map[string]string, platform string) (string, bool) {
	if entry == "" || strings.ContainsRune(entry, 0) {
		return "", false
	}
	resolveBase := func() (string, bool) {
		if homeDir != "" {
			exp, err := ExpandUserWithEnv(homeDir, env, platform)
			if err != nil {
				return "", false
			}
			return exp, true
		}
		if env != nil {
			if h := LookupEnvHome(env, platform); h != "" {
				return h, true
			}
			return "", false
		}
		h, err := os.UserHomeDir()
		if err != nil {
			return "", false
		}
		return h, true
	}
	if entry == "~" {
		return resolveBase()
	}
	if strings.HasPrefix(entry, "~/") || strings.HasPrefix(entry, `~\`) {
		base, ok := resolveBase()
		if !ok {
			return "", false
		}
		rest := strings.TrimLeft(entry[2:], `/\`)
		if rest == "" {
			return base, true
		}
		return filepath.Join(base, filepath.FromSlash(strings.ReplaceAll(rest, `\`, "/"))), true
	}
	if isAbsEnvPathForOS(entry, "windows") || isAbsEnvPathForOS(entry, "linux") {
		return entry, true
	}
	return "", false
}

func isPathExcludedWithEnv(target string, excludePaths []string, homeDir string, env map[string]string, platform string) bool {
	if len(excludePaths) == 0 {
		return false
	}
	var expandedTarget string
	if target == "~" || strings.HasPrefix(target, "~/") || strings.HasPrefix(target, `~\`) {
		var ok bool
		expandedTarget, ok = expandExcludeEntryWithEnv(target, homeDir, env, platform)
		if !ok {
			return false
		}
	} else {
		var err error
		expandedTarget, err = ExpandUserWithEnv(target, env, platform)
		if err != nil {
			return false
		}
	}
	targetResolved, err := fsutil.ResolveExistingPrefix(expandedTarget)
	if err != nil {
		return false
	}
	for _, raw := range excludePaths {
		entry := strings.TrimSpace(raw)
		expandedExcl, ok := expandExcludeEntryWithEnv(entry, homeDir, env, platform)
		if !ok {
			continue
		}
		exclResolved, err := fsutil.ResolveExistingPrefix(expandedExcl)
		if err != nil {
			continue
		}
		if fsutil.IsWithinRoot(exclResolved, targetResolved) {
			return true
		}
	}
	return false
}

// IsPathExcluded reports whether resolved target falls under any expanded entry in excludePaths.
func IsPathExcluded(target string, excludePaths []string, homeDir string) bool {
	return isPathExcludedWithEnv(target, excludePaths, homeDir, nil, "")
}

// FindRepoRootWithEnv walks upward from start (expanding leading "~" via
// ExpandUserWithEnv) to locate the nearest .maldrek.toml (or legacy
// .stewardkit.toml when .maldrek.toml is absent), stopping at a .git
// boundary or filesystem root.
//
// If start does not exist, returns the resolved path immediately without walking
// upward so typo paths fail closed.
func FindRepoRootWithEnv(start string, env map[string]string, platform string) (string, error) {
	raw, err := ExpandUserWithEnv(start, env, platform)
	if err != nil {
		return "", wrapConfigError(err, "unable to resolve repository path %s: %v", start, err)
	}
	abs, err := filepath.Abs(raw)
	if err != nil {
		return "", wrapConfigError(err, "unable to resolve repository path %s: %v", start, err)
	}
	info, err := os.Stat(abs)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fsutil.ResolveExistingPrefix(abs)
		}
		return "", wrapConfigError(err, "unable to inspect path %s: %v", start, err)
	}
	startDir := abs
	if !info.IsDir() {
		startDir = filepath.Dir(abs)
	}
	startDir, err = fsutil.ResolveExistingPrefix(startDir)
	if err != nil {
		return "", wrapConfigError(err, "unable to resolve repository path %s: %v", start, err)
	}

	cur := startDir
	for {
		cfgCandidate := filepath.Join(cur, ConfigFilename)
		if _, err := os.Lstat(cfgCandidate); err == nil {
			return cur, nil
		}
		legacyCandidate := filepath.Join(cur, LegacyConfigFilename)
		if _, err := os.Lstat(legacyCandidate); err == nil {
			return cur, nil
		}

		gitMarker := filepath.Join(cur, ".git")
		if _, err := os.Lstat(gitMarker); err == nil {
			return startDir, nil
		}

		parent := filepath.Dir(cur)
		if parent == cur {
			return startDir, nil
		}
		cur = parent
	}
}

// FindRepoRoot delegates to FindRepoRootWithEnv(start, nil, "").
func FindRepoRoot(start string) (string, error) {
	return FindRepoRootWithEnv(start, nil, "")
}

func isExplicitTOMLPath(p string) bool {
	base := filepath.Base(p)
	if base == ConfigFilename || base == LocalConfigFilename || base == LegacyConfigFilename || base == LegacyLocalConfigFilename {
		return true
	}
	if strings.EqualFold(filepath.Ext(p), ".toml") {
		linfo, lerr := os.Lstat(p)
		if lerr != nil {
			return true
		}
		if linfo.Mode()&os.ModeSymlink != 0 {
			return true
		}
		if !linfo.IsDir() {
			return true
		}
	}
	return false
}

// ConfigPathFor resolves a repo directory or explicit file path to the .maldrek.toml file.
func ConfigPathFor(pathOrRepo string) string {
	expanded, err := ExpandUser(pathOrRepo)
	if err != nil {
		expanded = pathOrRepo
	}
	if isExplicitTOMLPath(expanded) {
		return expanded
	}
	return filepath.Join(expanded, ConfigFilename)
}

// LocalConfigPathFor resolves a repo directory or explicit config path to its sibling .maldrek.local.toml.
func LocalConfigPathFor(pathOrRepo string) string {
	expanded, err := ExpandUser(pathOrRepo)
	if err != nil {
		expanded = pathOrRepo
	}
	if filepath.Base(expanded) == LocalConfigFilename || filepath.Base(expanded) == LegacyLocalConfigFilename {
		return expanded
	}
	if isExplicitTOMLPath(expanded) {
		return filepath.Join(filepath.Dir(expanded), LocalConfigFilename)
	}
	return filepath.Join(expanded, LocalConfigFilename)
}

// DetectGitContext checks whether repoRoot is inside a git work tree and infers its default branch.
func DetectGitContext(ctx context.Context, repoRoot string) (bool, string) {
	if ctx != nil && ctx.Err() != nil {
		return false, "main"
	}
	expanded, err := ExpandUser(repoRoot)
	if err != nil {
		return false, "main"
	}
	resolved, err := fsutil.ResolveExistingPrefix(expanded)
	if err != nil {
		return false, "main"
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return false, "main"
	}
	if !gitutil.HasGitDirEnvOverride() &&
		gitutil.FindGitRootPureFS(resolved) == "" {
		return false, "main"
	}
	branch, err := gitutil.InferDefaultBranch(ctx, resolved)
	if err != nil {
		return false, "main"
	}
	return true, branch
}
