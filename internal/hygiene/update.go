package hygiene

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/fsutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
	"github.com/mitchell-abbott/maldrek/v3/internal/version"
)

const (
	// DefaultUpdateCheckEndpoint is the GitHub Releases API endpoint queried
	// for the latest stable Maldrek release.
	DefaultUpdateCheckEndpoint = "https://api.github.com/repos/mitchell-abbott/maldrek/releases/latest"
	// DefaultUpdateCheckTimeout bounds a single non-blocking update check HTTP request.
	DefaultUpdateCheckTimeout = 1500 * time.Millisecond
	// MaxUpdateResponseBytes caps the HTTP response body read from the releases endpoint.
	MaxUpdateResponseBytes int64 = 64 << 10 // 64 KiB
	// MaxUpdateCacheBytes caps reads of the on-disk update-check cache file.
	MaxUpdateCacheBytes int64 = 16 << 10 // 16 KiB
	// EnvNoUpdateCheck disables update checks when set to a truthy value.
	EnvNoUpdateCheck = "MALDREK_NO_UPDATE_CHECK"
	// UpdateCheckCacheFilename is stored directly under <ExternalStateBase>/maldrek/.
	UpdateCheckCacheFilename = "update-check.json"

	// InstallMethodHomebrew indicates a Homebrew-managed installation.
	InstallMethodHomebrew = "homebrew"
	// InstallMethodGo indicates a `go install`-managed binary.
	InstallMethodGo = "go"
	// InstallMethodWindows indicates a Windows standalone installation.
	InstallMethodWindows = "windows"
	// InstallMethodUnix indicates a POSIX standalone installation.
	InstallMethodUnix = "unix"

	defaultReleaseURLPrefix = "https://github.com/mitchell-abbott/maldrek/releases/tag/v"
	maxReleaseURLBytes      = 512
	maxUpdateRedirects      = 5
)

var homebrewPrefixes = []string{
	"/opt/homebrew/",
	"/usr/local/Cellar/",
	"/usr/local/Homebrew/",
	"/home/linuxbrew/.linuxbrew/",
}

// UpdateCacheRecord is the JSON document persisted at update-check.json.
type UpdateCacheRecord struct {
	CheckedAt     string `json:"checked_at"`
	LatestVersion string `json:"latest_version,omitempty"`
	ReleaseURL    string `json:"release_url,omitempty"`
}

// UpdateCheckOptions configures CheckUpdate, InspectCachedUpdate, and DetectInstallMethod.
type UpdateCheckOptions struct {
	Config         *config.Config
	CurrentVersion string
	HomeDir        string
	Env            map[string]string
	Platform       string
	Now            func() time.Time
	Endpoint       string
	HTTPClient     *http.Client
	ExecutablePath func() (string, error)
	EvalSymlinks   func(string) (string, error)
}

// UpdateCheckResult summarizes the outcome of a cached or live update check.
type UpdateCheckResult struct {
	Checked         bool   `json:"checked"`
	FromCache       bool   `json:"from_cache"`
	Skipped         bool   `json:"skipped"`
	SkipReason      string `json:"skip_reason,omitempty"`
	UpdateAvailable bool   `json:"update_available"`
	CurrentVersion  string `json:"current_version,omitempty"`
	LatestVersion   string `json:"latest_version,omitempty"`
	ReleaseURL      string `json:"release_url,omitempty"`
	InstallMethod   string `json:"install_method,omitempty"`
	UpgradeCommand  string `json:"upgrade_command,omitempty"`
}

// RedactedCopy returns a copy of UpdateCheckResult with defense-in-depth secret
// redaction applied to every string field.
func (r *UpdateCheckResult) RedactedCopy() UpdateCheckResult {
	if r == nil {
		return UpdateCheckResult{}
	}
	return UpdateCheckResult{
		Checked:         r.Checked,
		FromCache:       r.FromCache,
		Skipped:         r.Skipped,
		SkipReason:      prescreens.RedactSecretsInText(r.SkipReason),
		UpdateAvailable: r.UpdateAvailable,
		CurrentVersion:  prescreens.RedactSecretsInText(r.CurrentVersion),
		LatestVersion:   prescreens.RedactSecretsInText(r.LatestVersion),
		ReleaseURL:      prescreens.RedactSecretsInText(r.ReleaseURL),
		InstallMethod:   prescreens.RedactSecretsInText(r.InstallMethod),
		UpgradeCommand:  prescreens.RedactSecretsInText(r.UpgradeCommand),
	}
}

// MarshalJSON serializes UpdateCheckResult with SetEscapeHTML(false) and secret redaction.
func (r UpdateCheckResult) MarshalJSON() ([]byte, error) {
	type updateCheckResultAlias UpdateCheckResult
	return prescreens.MarshalJSONNoEscape(updateCheckResultAlias(r.RedactedCopy()))
}

// UpdateCheckCachePath resolves <ExternalStateBase>/maldrek/update-check.json.
func UpdateCheckCachePath(opts config.ResolveOptions) (string, error) {
	base, err := config.ExternalStateBase(opts)
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "maldrek", UpdateCheckCacheFilename), nil
}

func updateLookupEnv(opts UpdateCheckOptions) func(string) string {
	if opts.Env != nil {
		return func(k string) string { return opts.Env[k] }
	}
	return os.Getenv
}

func isTruthyEnv(val string) bool {
	switch strings.ToLower(strings.TrimSpace(val)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func resolveUpdateNow(opts UpdateCheckOptions) time.Time {
	if opts.Now != nil {
		return opts.Now().UTC()
	}
	return time.Now().UTC()
}

func resolveUpdatePlatform(opts UpdateCheckOptions) string {
	if p := strings.TrimSpace(opts.Platform); p != "" {
		return p
	}
	return runtime.GOOS
}

func resolveCurrentVersion(opts UpdateCheckOptions) string {
	if opts.CurrentVersion != "" {
		return opts.CurrentVersion
	}
	return version.Version
}

func resolveUpdateTTL(opts UpdateCheckOptions) time.Duration {
	if opts.Config == nil {
		return time.Duration(config.DefaultHygieneUpdateCheckTTLHours) * time.Hour
	}
	return time.Duration(opts.Config.Hygiene.UpdateCheckTTLHours) * time.Hour
}

func checkUpdateSkipReason(opts UpdateCheckOptions) (currentVer string, curSemVer version.SemVer, skipReason string) {
	if opts.Config != nil && opts.Config.Mode == config.ModeExcluded {
		return "", version.SemVer{}, "excluded"
	}
	if opts.Config != nil && !opts.Config.Hygiene.UpdateCheck {
		return "", version.SemVer{}, "config_disabled"
	}
	if opts.Config != nil && opts.Config.Hygiene.UpdateCheckTTLHours <= 0 {
		return "", version.SemVer{}, "ttl_disabled"
	}
	getenv := updateLookupEnv(opts)
	if isTruthyEnv(getenv(EnvNoUpdateCheck)) {
		return "", version.SemVer{}, "env_disabled"
	}
	if isTruthyEnv(getenv("CI")) {
		return "", version.SemVer{}, "ci_environment"
	}
	rawCur := resolveCurrentVersion(opts)
	parsed, ok := version.ParseSemVer(rawCur)
	if !ok {
		return rawCur, version.SemVer{}, "non_semver_build"
	}
	return rawCur, parsed, ""
}

func normalizeInstallPath(p string) string {
	s := strings.TrimSpace(p)
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, `\`, "/")
	return path.Clean(s)
}

func hasDirPrefix(candidate, dirPrefix string, caseInsensitive bool) bool {
	if candidate == "" || dirPrefix == "" {
		return false
	}
	pfx := strings.TrimRight(dirPrefix, "/") + "/"
	if caseInsensitive {
		return strings.HasPrefix(strings.ToLower(candidate), strings.ToLower(pfx))
	}
	return strings.HasPrefix(candidate, pfx)
}

// DetectInstallMethod inspects the running executable path (and its symlink
// target) without invoking any subprocesses and returns the install method
// identifier and corresponding upgrade command.
func DetectInstallMethod(opts UpdateCheckOptions) (method string, upgradeCmd string) {
	plat := resolveUpdatePlatform(opts)
	isWin := fsutil.IsWindowsPlatform(plat)

	execFn := opts.ExecutablePath
	if execFn == nil {
		execFn = os.Executable
	}
	evalFn := opts.EvalSymlinks
	if evalFn == nil {
		evalFn = filepath.EvalSymlinks
	}

	var candidates []string
	if exe, err := execFn(); err == nil && strings.TrimSpace(exe) != "" {
		if norm := normalizeInstallPath(exe); norm != "" {
			candidates = append(candidates, norm)
		}
		if resolved, rerr := evalFn(exe); rerr == nil && strings.TrimSpace(resolved) != "" {
			if norm := normalizeInstallPath(resolved); norm != "" {
				candidates = append(candidates, norm)
			}
		}
	}

	// 1. Homebrew
	for _, cand := range candidates {
		for _, pfx := range homebrewPrefixes {
			if strings.HasPrefix(cand, pfx) {
				return InstallMethodHomebrew, "brew upgrade maldrek"
			}
		}
	}

	// 2. go install (GOPATH/bin or ~/go/bin)
	getenv := updateLookupEnv(opts)
	var goBinDirs []string
	if gopath := strings.TrimSpace(getenv("GOPATH")); gopath != "" {
		sep := ":"
		if isWin {
			sep = ";"
		}
		for _, entry := range strings.Split(gopath, sep) {
			if norm := normalizeInstallPath(entry); norm != "" && norm != "." {
				goBinDirs = append(goBinDirs, path.Join(norm, "bin"))
			}
		}
	}
	home := strings.TrimSpace(opts.HomeDir)
	if home == "" && isWin {
		home = strings.TrimSpace(getenv("USERPROFILE"))
	}
	if home == "" {
		home = strings.TrimSpace(getenv("HOME"))
	}
	if home == "" && opts.Env == nil {
		if h, err := os.UserHomeDir(); err == nil {
			home = strings.TrimSpace(h)
		}
	}
	if normHome := normalizeInstallPath(home); normHome != "" && normHome != "." {
		goBinDirs = append(goBinDirs, path.Join(normHome, "go", "bin"))
	}

	for _, cand := range candidates {
		for _, binDir := range goBinDirs {
			if hasDirPrefix(cand, binDir, isWin) {
				return InstallMethodGo, "go install github.com/mitchell-abbott/maldrek/v3/cmd/maldrek@latest"
			}
		}
	}

	// 3. Windows
	if isWin {
		return InstallMethodWindows, "irm https://raw.githubusercontent.com/mitchell-abbott/maldrek/main/install.ps1 | iex"
	}

	// 4. Default Unix
	return InstallMethodUnix, "curl -fsSL https://raw.githubusercontent.com/mitchell-abbott/maldrek/main/install.sh | sh"
}

func sanitizeReleaseURL(rawURL, latestVer string) string {
	trimmed := strings.TrimSpace(rawURL)
	if len(trimmed) == 0 || len(trimmed) > maxReleaseURLBytes {
		return defaultReleaseURLPrefix + latestVer
	}
	for i := 0; i < len(trimmed); i++ {
		b := trimmed[i]
		if b <= 0x20 || b >= 0x7f {
			return defaultReleaseURLPrefix + latestVer
		}
		switch b {
		case '(', ')', '[', ']', '<', '>', '`', '"', '\'', '\\':
			return defaultReleaseURLPrefix + latestVer
		}
	}
	u, err := url.Parse(trimmed)
	if err != nil ||
		u.Scheme != "https" ||
		u.User != nil ||
		u.Port() != "" ||
		!strings.EqualFold(u.Hostname(), "github.com") ||
		!strings.HasPrefix(u.Path, "/mitchell-abbott/maldrek/") ||
		strings.Contains(u.Path, "..") {
		return defaultReleaseURLPrefix + latestVer
	}
	return trimmed
}

func readUpdateCache(cachePath string) (UpdateCacheRecord, bool) {
	data, err := fsutil.ReadBytesBounded(cachePath, MaxUpdateCacheBytes)
	if err != nil {
		return UpdateCacheRecord{}, false
	}
	var rec UpdateCacheRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		return UpdateCacheRecord{}, false
	}
	return rec, true
}

func writeUpdateCache(cachePath string, rec UpdateCacheRecord) {
	if cachePath == "" {
		return
	}
	data, err := prescreens.MarshalJSONNoEscape(rec)
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(cachePath), 0o700); err != nil {
		return
	}
	_ = fsutil.WriteFileAtomic(cachePath, data, 0o600)
}

func applyComparison(res *UpdateCheckResult, curSemVer, latSemVer version.SemVer, releaseURL string, opts UpdateCheckOptions) {
	res.CurrentVersion = curSemVer.String()
	res.LatestVersion = latSemVer.String()
	res.ReleaseURL = sanitizeReleaseURL(releaseURL, latSemVer.String())
	if !latSemVer.IsPrerelease() && version.CompareSemVer(latSemVer, curSemVer) > 0 {
		res.UpdateAvailable = true
		res.InstallMethod, res.UpgradeCommand = DetectInstallMethod(opts)
	}
}

func populateComparison(res *UpdateCheckResult, curSemVer version.SemVer, latestRaw, releaseURL string, opts UpdateCheckOptions) {
	res.CurrentVersion = curSemVer.String()
	if strings.TrimSpace(latestRaw) == "" {
		return
	}
	latSemVer, ok := version.ParseSemVer(latestRaw)
	if !ok {
		return
	}
	applyComparison(res, curSemVer, latSemVer, releaseURL, opts)
}

func updateCheckRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= maxUpdateRedirects {
		return errors.New("stopped after 5 redirects")
	}
	if len(via) == 0 || via[0] == nil || via[0].URL == nil || req == nil || req.URL == nil {
		return nil
	}
	orig := via[0].URL
	if strings.EqualFold(orig.Scheme, "https") && !strings.EqualFold(req.URL.Scheme, "https") {
		return errors.New("refused redirect from https to non-https")
	}
	if strings.EqualFold(orig.Hostname(), "api.github.com") {
		if !strings.EqualFold(req.URL.Hostname(), "api.github.com") || req.URL.Port() != "" {
			return errors.New("refused cross-origin redirect off api.github.com")
		}
	}
	return nil
}

type githubLatestRelease struct {
	TagName    string `json:"tag_name"`
	HTMLURL    string `json:"html_url"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
}

func fetchLatestStableRelease(ctx context.Context, endpoint, currentVer string, client *http.Client) (latest version.SemVer, releaseURL string, ok bool) {
	if ctx == nil {
		ctx = context.Background()
	}
	reqCtx, cancel := context.WithTimeout(ctx, DefaultUpdateCheckTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return version.SemVer{}, "", false
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "maldrek/"+currentVer)

	httpClient := client
	if httpClient == nil {
		httpClient = &http.Client{
			Timeout:       DefaultUpdateCheckTimeout,
			CheckRedirect: updateCheckRedirect,
		}
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return version.SemVer{}, "", false
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return version.SemVer{}, "", false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxUpdateResponseBytes+1))
	if err != nil || int64(len(body)) > MaxUpdateResponseBytes {
		return version.SemVer{}, "", false
	}

	var payload githubLatestRelease
	if err := json.Unmarshal(body, &payload); err != nil {
		return version.SemVer{}, "", false
	}
	if payload.Draft || payload.Prerelease {
		return version.SemVer{}, "", false
	}
	parsed, valid := version.ParseSemVer(payload.TagName)
	if !valid || parsed.IsPrerelease() {
		return version.SemVer{}, "", false
	}
	return parsed, sanitizeReleaseURL(payload.HTMLURL, parsed.String()), true
}

// CheckUpdate checks the local TTL cache and, when stale or missing, performs a
// single bounded HTTP GET to the GitHub Releases API (defaulting to
// DefaultUpdateCheckEndpoint). All failures fail open and persist a backoff
// timestamp while preserving any prior valid cached release.
func CheckUpdate(ctx context.Context, opts UpdateCheckOptions) UpdateCheckResult {
	currentVer, curSemVer, skipReason := checkUpdateSkipReason(opts)
	if skipReason != "" {
		return UpdateCheckResult{
			Skipped:        true,
			SkipReason:     skipReason,
			CurrentVersion: currentVer,
		}
	}

	resolveOpts := config.ResolveOptions{
		HomeDir:  opts.HomeDir,
		Env:      opts.Env,
		Platform: opts.Platform,
	}
	cachePath, cacheErr := UpdateCheckCachePath(resolveOpts)

	now := resolveUpdateNow(opts)
	ttl := resolveUpdateTTL(opts)

	var prev UpdateCacheRecord
	hasPrev := false
	if cacheErr == nil {
		if rec, ok := readUpdateCache(cachePath); ok {
			prev = rec
			hasPrev = true
			if checkedAt, perr := time.Parse(time.RFC3339, strings.TrimSpace(rec.CheckedAt)); perr == nil {
				age := now.Sub(checkedAt)
				if age >= 0 && age < ttl {
					res := UpdateCheckResult{
						Checked:   false,
						FromCache: true,
					}
					populateComparison(&res, curSemVer, rec.LatestVersion, rec.ReleaseURL, opts)
					return res
				}
			}
		}
	}

	endpoint := strings.TrimSpace(opts.Endpoint)
	if endpoint == "" {
		endpoint = DefaultUpdateCheckEndpoint
	}

	latest, releaseURL, fetchOK := fetchLatestStableRelease(ctx, endpoint, curSemVer.String(), opts.HTTPClient)
	res := UpdateCheckResult{
		Checked:   true,
		FromCache: false,
	}

	if fetchOK {
		if cacheErr == nil {
			writeUpdateCache(cachePath, UpdateCacheRecord{
				CheckedAt:     now.UTC().Format(time.RFC3339),
				LatestVersion: latest.String(),
				ReleaseURL:    releaseURL,
			})
		}
		applyComparison(&res, curSemVer, latest, releaseURL, opts)
		return res
	}

	// Transient error / non-200 / invalid payload: record backoff timestamp while
	// preserving any prior valid stable release.
	var preservedSemVer version.SemVer
	var preservedVer, preservedURL string
	hasPreserved := false
	if hasPrev && prev.LatestVersion != "" {
		if p, ok := version.ParseSemVer(prev.LatestVersion); ok && !p.IsPrerelease() {
			preservedSemVer = p
			preservedVer = p.String()
			preservedURL = sanitizeReleaseURL(prev.ReleaseURL, preservedVer)
			hasPreserved = true
		}
	}
	if cacheErr == nil {
		writeUpdateCache(cachePath, UpdateCacheRecord{
			CheckedAt:     now.UTC().Format(time.RFC3339),
			LatestVersion: preservedVer,
			ReleaseURL:    preservedURL,
		})
	}
	if hasPreserved {
		applyComparison(&res, curSemVer, preservedSemVer, preservedURL, opts)
	} else {
		res.CurrentVersion = curSemVer.String()
	}
	return res
}

// InspectCachedUpdate inspects update-check.json strictly read-only: it never
// performs network I/O and never writes to disk.
func InspectCachedUpdate(opts UpdateCheckOptions) UpdateCheckResult {
	currentVer, curSemVer, skipReason := checkUpdateSkipReason(opts)
	if skipReason != "" {
		return UpdateCheckResult{
			Skipped:        true,
			SkipReason:     skipReason,
			CurrentVersion: currentVer,
		}
	}

	res := UpdateCheckResult{
		CurrentVersion: curSemVer.String(),
	}
	resolveOpts := config.ResolveOptions{
		HomeDir:  opts.HomeDir,
		Env:      opts.Env,
		Platform: opts.Platform,
	}
	cachePath, err := UpdateCheckCachePath(resolveOpts)
	if err != nil {
		return res
	}
	rec, ok := readUpdateCache(cachePath)
	if !ok || strings.TrimSpace(rec.LatestVersion) == "" {
		return res
	}
	latSemVer, valid := version.ParseSemVer(rec.LatestVersion)
	if !valid || latSemVer.IsPrerelease() || version.CompareSemVer(latSemVer, curSemVer) <= 0 {
		return res
	}
	res.FromCache = true
	applyComparison(&res, curSemVer, latSemVer, rec.ReleaseURL, opts)
	return res
}
