package hygiene

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/testutil"
)

func newUpdateTestEnv(t *testing.T) (home string, env map[string]string, now time.Time) {
	t.Helper()
	home = t.TempDir()
	env = map[string]string{
		"HOME":           home,
		"XDG_STATE_HOME": filepath.Join(home, ".local", "state"),
		"XDG_CACHE_HOME": filepath.Join(home, ".cache"),
	}
	now = time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	return home, env, now
}

func newDefaultUpdateConfig(mode string, updateCheck bool, ttlHours int) *config.Config {
	cfg := &config.Config{
		Mode:    mode,
		Hygiene: config.DefaultHygieneConfig(),
	}
	cfg.Hygiene.UpdateCheck = updateCheck
	cfg.Hygiene.UpdateCheckTTLHours = ttlHours
	return cfg
}

func TestCheckUpdateHTTPOutcomes(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name          string
		currentVer    string
		payload       githubLatestRelease
		wantAvailable bool
		wantLatest    string
		wantURL       string
	}{
		{
			name:       "newer stable release",
			currentVer: "2.0.0",
			payload: githubLatestRelease{
				TagName: "v2.1.0",
				HTMLURL: "https://github.com/mitchell-abbott/maldrek/releases/tag/v2.1.0",
			},
			wantAvailable: true,
			wantLatest:    "2.1.0",
			wantURL:       "https://github.com/mitchell-abbott/maldrek/releases/tag/v2.1.0",
		},
		{
			name:       "equal stable release",
			currentVer: "2.0.0",
			payload: githubLatestRelease{
				TagName: "v2.0.0",
				HTMLURL: "https://github.com/mitchell-abbott/maldrek/releases/tag/v2.0.0",
			},
			wantAvailable: false,
			wantLatest:    "2.0.0",
			wantURL:       "https://github.com/mitchell-abbott/maldrek/releases/tag/v2.0.0",
		},
		{
			name:       "older stable release",
			currentVer: "2.5.0",
			payload: githubLatestRelease{
				TagName: "v2.1.0",
				HTMLURL: "https://github.com/mitchell-abbott/maldrek/releases/tag/v2.1.0",
			},
			wantAvailable: false,
			wantLatest:    "2.1.0",
			wantURL:       "https://github.com/mitchell-abbott/maldrek/releases/tag/v2.1.0",
		},
		{
			name:       "unsafe html_url falls back to canonical tag URL",
			currentVer: "2.0.0",
			payload: githubLatestRelease{
				TagName: "v2.2.0",
				HTMLURL: "http://evil.example/maldrek",
			},
			wantAvailable: true,
			wantLatest:    "2.2.0",
			wantURL:       "https://github.com/mitchell-abbott/maldrek/releases/tag/v2.2.0",
		},
		{
			name:       "html_url with whitespace falls back to canonical tag URL",
			currentVer: "2.0.0",
			payload: githubLatestRelease{
				TagName: "v2.2.1",
				HTMLURL: "https://github.com/foo bar",
			},
			wantAvailable: true,
			wantLatest:    "2.2.1",
			wantURL:       "https://github.com/mitchell-abbott/maldrek/releases/tag/v2.2.1",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			home, env, now := newUpdateTestEnv(t)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Accept") != "application/vnd.github+json" {
					t.Errorf("unexpected Accept header: %q", r.Header.Get("Accept"))
				}
				if !strings.HasPrefix(r.Header.Get("User-Agent"), "maldrek/") {
					t.Errorf("unexpected User-Agent header: %q", r.Header.Get("User-Agent"))
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(tc.payload)
			}))
			defer srv.Close()

			res := CheckUpdate(context.Background(), UpdateCheckOptions{
				Config:         newDefaultUpdateConfig(config.ModeProject, true, 24),
				CurrentVersion: tc.currentVer,
				HomeDir:        home,
				Env:            env,
				Now:            func() time.Time { return now },
				Endpoint:       srv.URL,
				ExecutablePath: func() (string, error) { return "/usr/local/bin/maldrek", nil },
				EvalSymlinks:   func(p string) (string, error) { return p, nil },
			})
			if !res.Checked || res.FromCache || res.Skipped {
				t.Fatalf("unexpected flags: %+v", res)
			}
			if res.UpdateAvailable != tc.wantAvailable {
				t.Errorf("UpdateAvailable = %v, want %v", res.UpdateAvailable, tc.wantAvailable)
			}
			if res.LatestVersion != tc.wantLatest {
				t.Errorf("LatestVersion = %q, want %q", res.LatestVersion, tc.wantLatest)
			}
			if res.ReleaseURL != tc.wantURL {
				t.Errorf("ReleaseURL = %q, want %q", res.ReleaseURL, tc.wantURL)
			}
			if tc.wantAvailable && (res.InstallMethod == "" || res.UpgradeCommand == "") {
				t.Errorf("expected install method & upgrade command when update available: %+v", res)
			}
		})
	}
}

func TestCheckUpdateBackoffPreservesPriorCache(t *testing.T) {
	t.Parallel()

	errorCases := []struct {
		name    string
		handler func(w http.ResponseWriter, r *http.Request)
	}{
		{"http 404", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) }},
		{"http 403", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) }},
		{"http 429", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTooManyRequests) }},
		{"http 500", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) }},
		{"oversize body", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(strings.Repeat("a", int(MaxUpdateResponseBytes)+10)))
		}},
		{"malformed json", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("{not json"))
		}},
		{"draft release", func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(githubLatestRelease{TagName: "v3.0.0", Draft: true})
		}},
		{"prerelease flag", func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(githubLatestRelease{TagName: "v3.0.0", Prerelease: true})
		}},
		{"prerelease semver tag", func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(githubLatestRelease{TagName: "v3.0.0-rc.1"})
		}},
		{"invalid tag_name", func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(githubLatestRelease{TagName: "latest"})
		}},
	}

	for _, tc := range errorCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			home, env, now := newUpdateTestEnv(t)
			cachePath, err := UpdateCheckCachePath(config.ResolveOptions{HomeDir: home, Env: env})
			if err != nil {
				t.Fatalf("UpdateCheckCachePath: %v", err)
			}
			// Seed an expired cache record with a valid prior stable release.
			prior := UpdateCacheRecord{
				CheckedAt:     now.Add(-48 * time.Hour).Format(time.RFC3339),
				LatestVersion: "2.3.0",
				ReleaseURL:    "https://github.com/mitchell-abbott/maldrek/releases/tag/v2.3.0",
			}
			raw, _ := json.Marshal(prior)
			mustWriteFile(t, cachePath, raw, time.Time{})

			srv := httptest.NewServer(http.HandlerFunc(tc.handler))
			defer srv.Close()

			res := CheckUpdate(context.Background(), UpdateCheckOptions{
				Config:         newDefaultUpdateConfig(config.ModeProject, true, 24),
				CurrentVersion: "2.0.0",
				HomeDir:        home,
				Env:            env,
				Now:            func() time.Time { return now },
				Endpoint:       srv.URL,
				ExecutablePath: func() (string, error) { return "/usr/local/bin/maldrek", nil },
				EvalSymlinks:   func(p string) (string, error) { return p, nil },
			})
			if !res.Checked {
				t.Errorf("expected Checked=true")
			}
			if !res.UpdateAvailable || res.LatestVersion != "2.3.0" {
				t.Errorf("expected preserved prior version 2.3.0, got %+v", res)
			}

			// Verify backoff timestamp was persisted.
			saved, ok := readUpdateCache(cachePath)
			if !ok {
				t.Fatalf("expected cache file to remain readable")
			}
			if saved.CheckedAt != now.Format(time.RFC3339) {
				t.Errorf("CheckedAt = %q, want %q", saved.CheckedAt, now.Format(time.RFC3339))
			}
			if saved.LatestVersion != "2.3.0" {
				t.Errorf("saved LatestVersion = %q, want 2.3.0", saved.LatestVersion)
			}
		})
	}
}

func TestCheckUpdateTimeoutBackoff(t *testing.T) {
	t.Parallel()
	home, env, now := newUpdateTestEnv(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(500 * time.Millisecond):
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()

	client := &http.Client{Timeout: 50 * time.Millisecond}
	res := CheckUpdate(context.Background(), UpdateCheckOptions{
		Config:         newDefaultUpdateConfig(config.ModeProject, true, 24),
		CurrentVersion: "2.0.0",
		HomeDir:        home,
		Env:            env,
		Now:            func() time.Time { return now },
		Endpoint:       srv.URL,
		HTTPClient:     client,
	})
	if !res.Checked || res.UpdateAvailable {
		t.Fatalf("unexpected timeout result: %+v", res)
	}
	cachePath, _ := UpdateCheckCachePath(config.ResolveOptions{HomeDir: home, Env: env})
	saved, ok := readUpdateCache(cachePath)
	if !ok || saved.CheckedAt != now.Format(time.RFC3339) {
		t.Fatalf("expected backoff timestamp persisted, got ok=%v rec=%+v", ok, saved)
	}
}

func TestCheckUpdateTTLCacheHitExpiryClockSkewAndUpgrade(t *testing.T) {
	t.Parallel()
	home, env, baseNow := newUpdateTestEnv(t)
	curTime := baseNow
	var hits atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_ = json.NewEncoder(w).Encode(githubLatestRelease{
			TagName: "v2.4.0",
			HTMLURL: "https://github.com/mitchell-abbott/maldrek/releases/tag/v2.4.0",
		})
	}))
	defer srv.Close()

	opts := UpdateCheckOptions{
		Config:         newDefaultUpdateConfig(config.ModeProject, true, 24),
		CurrentVersion: "2.0.0",
		HomeDir:        home,
		Env:            env,
		Now:            func() time.Time { return curTime },
		Endpoint:       srv.URL,
		ExecutablePath: func() (string, error) { return "/usr/local/bin/maldrek", nil },
		EvalSymlinks:   func(p string) (string, error) { return p, nil },
	}

	// 1. Cold cache -> HTTP hit.
	res1 := CheckUpdate(context.Background(), opts)
	if !res1.Checked || res1.FromCache || !res1.UpdateAvailable || hits.Load() != 1 {
		t.Fatalf("cold cache: hits=%d res=%+v", hits.Load(), res1)
	}

	// 2. Fresh cache -> 0 HTTP hits.
	curTime = baseNow.Add(12 * time.Hour)
	res2 := CheckUpdate(context.Background(), opts)
	if res2.Checked || !res2.FromCache || !res2.UpdateAvailable || hits.Load() != 1 {
		t.Fatalf("fresh cache: hits=%d res=%+v", hits.Load(), res2)
	}

	// 3. Upgrade clears UpdateAvailable immediately from cache.
	upgradedOpts := opts
	upgradedOpts.CurrentVersion = "2.4.0"
	res3 := CheckUpdate(context.Background(), upgradedOpts)
	if res3.Checked || !res3.FromCache || res3.UpdateAvailable || hits.Load() != 1 {
		t.Fatalf("upgraded cache: hits=%d res=%+v", hits.Load(), res3)
	}

	// 4. Clock skew (now before checked_at) -> refetch.
	curTime = baseNow.Add(-1 * time.Hour)
	res4 := CheckUpdate(context.Background(), opts)
	if !res4.Checked || res4.FromCache || hits.Load() != 2 {
		t.Fatalf("clock skew: hits=%d res=%+v", hits.Load(), res4)
	}

	// 5. Expired cache (age >= ttl) -> refetch.
	curTime = curTime.Add(24 * time.Hour)
	res5 := CheckUpdate(context.Background(), opts)
	if !res5.Checked || res5.FromCache || hits.Load() != 3 {
		t.Fatalf("expired cache: hits=%d res=%+v", hits.Load(), res5)
	}
}

func TestCheckUpdateAndInspectSkipConditions(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		cfg        *config.Config
		envExtra   map[string]string
		currentVer string
		wantReason string
	}{
		{
			name:       "excluded mode",
			cfg:        newDefaultUpdateConfig(config.ModeExcluded, true, 24),
			currentVer: "2.0.0",
			wantReason: "excluded",
		},
		{
			name:       "config disabled",
			cfg:        newDefaultUpdateConfig(config.ModeProject, false, 24),
			currentVer: "2.0.0",
			wantReason: "config_disabled",
		},
		{
			name:       "ttl disabled",
			cfg:        newDefaultUpdateConfig(config.ModeProject, true, 0),
			currentVer: "2.0.0",
			wantReason: "ttl_disabled",
		},
		{
			name:       "env disabled MALDREK_NO_UPDATE_CHECK",
			cfg:        newDefaultUpdateConfig(config.ModeProject, true, 24),
			envExtra:   map[string]string{EnvNoUpdateCheck: " YES "},
			currentVer: "2.0.0",
			wantReason: "env_disabled",
		},
		{
			name:       "ci environment",
			cfg:        newDefaultUpdateConfig(config.ModeProject, true, 24),
			envExtra:   map[string]string{"CI": "true"},
			currentVer: "2.0.0",
			wantReason: "ci_environment",
		},
		{
			name:       "non-semver dev build",
			cfg:        newDefaultUpdateConfig(config.ModeProject, true, 24),
			currentVer: "dev",
			wantReason: "non_semver_build",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			home, env, now := newUpdateTestEnv(t)
			for k, v := range tc.envExtra {
				env[k] = v
			}
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				hits.Add(1)
				w.WriteHeader(http.StatusOK)
			}))
			defer srv.Close()

			opts := UpdateCheckOptions{
				Config:         tc.cfg,
				CurrentVersion: tc.currentVer,
				HomeDir:        home,
				Env:            env,
				Now:            func() time.Time { return now },
				Endpoint:       srv.URL,
			}

			gotCheck := CheckUpdate(context.Background(), opts)
			if !gotCheck.Skipped || gotCheck.SkipReason != tc.wantReason || gotCheck.Checked || hits.Load() != 0 {
				t.Errorf("CheckUpdate = %+v (hits=%d), want SkipReason=%q", gotCheck, hits.Load(), tc.wantReason)
			}

			gotInspect := InspectCachedUpdate(opts)
			if !gotInspect.Skipped || gotInspect.SkipReason != tc.wantReason {
				t.Errorf("InspectCachedUpdate = %+v, want SkipReason=%q", gotInspect, tc.wantReason)
			}

			// Verify zero disk I/O occurred.
			cachePath, _ := UpdateCheckCachePath(config.ResolveOptions{HomeDir: home, Env: env})
			assertExists(t, cachePath, false)
		})
	}
}

func TestInspectCachedUpdateStrictlyReadOnly(t *testing.T) {
	t.Parallel()
	home, env, now := newUpdateTestEnv(t)
	opts := UpdateCheckOptions{
		Config:         newDefaultUpdateConfig(config.ModeProject, true, 24),
		CurrentVersion: "2.0.0",
		HomeDir:        home,
		Env:            env,
		Now:            func() time.Time { return now },
		Endpoint:       "http://127.0.0.1:1/should-not-be-called",
		ExecutablePath: func() (string, error) { return "/opt/homebrew/bin/maldrek", nil },
		EvalSymlinks:   func(p string) (string, error) { return p, nil },
	}

	// Missing cache -> no update, no file created.
	cachePath, _ := UpdateCheckCachePath(config.ResolveOptions{HomeDir: home, Env: env})
	miss := InspectCachedUpdate(opts)
	if miss.UpdateAvailable || miss.FromCache || miss.Checked {
		t.Fatalf("expected clean miss, got %+v", miss)
	}
	assertExists(t, cachePath, false)

	// Populate cache with newer release.
	rec := UpdateCacheRecord{
		CheckedAt:     now.Add(-48 * time.Hour).Format(time.RFC3339),
		LatestVersion: "2.9.0",
		ReleaseURL:    "https://github.com/mitchell-abbott/maldrek/releases/tag/v2.9.0",
	}
	raw, _ := json.Marshal(rec)
	mustWriteFile(t, cachePath, raw, time.Time{})

	hit := InspectCachedUpdate(opts)
	if !hit.FromCache || !hit.UpdateAvailable || hit.LatestVersion != "2.9.0" || hit.InstallMethod != InstallMethodHomebrew {
		t.Fatalf("unexpected cached hit: %+v", hit)
	}
}

func TestDetectInstallMethodMatrix(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		exe        string
		resolved   string
		platform   string
		home       string
		env        map[string]string
		wantMethod string
	}{
		{
			name:       "homebrew opt",
			exe:        "/opt/homebrew/bin/maldrek",
			resolved:   "/opt/homebrew/Cellar/maldrek/2.0.0/bin/maldrek",
			platform:   "darwin",
			home:       "/Users/dev",
			env:        map[string]string{},
			wantMethod: InstallMethodHomebrew,
		},
		{
			name:       "homebrew symlinked cellar",
			exe:        "/usr/local/bin/maldrek",
			resolved:   "/usr/local/Cellar/maldrek/2.0.0/bin/maldrek",
			platform:   "darwin",
			home:       "/Users/dev",
			env:        map[string]string{},
			wantMethod: InstallMethodHomebrew,
		},
		{
			name:       "homebrew prefix /usr/local/Homebrew",
			exe:        "/usr/local/Homebrew/bin/maldrek",
			resolved:   "/usr/local/Homebrew/bin/maldrek",
			platform:   "darwin",
			home:       "/Users/dev",
			env:        map[string]string{},
			wantMethod: InstallMethodHomebrew,
		},
		{
			name:       "linuxbrew",
			exe:        "/home/linuxbrew/.linuxbrew/bin/maldrek",
			resolved:   "/home/linuxbrew/.linuxbrew/bin/maldrek",
			platform:   "linux",
			home:       "/home/dev",
			env:        map[string]string{},
			wantMethod: InstallMethodHomebrew,
		},
		{
			name:       "GOPATH bin",
			exe:        "/custom/gopath/bin/maldrek",
			resolved:   "/custom/gopath/bin/maldrek",
			platform:   "linux",
			home:       "/home/dev",
			env:        map[string]string{"GOPATH": "/other:/custom/gopath"},
			wantMethod: InstallMethodGo,
		},
		{
			name:       "home go bin",
			exe:        "/home/dev/go/bin/maldrek",
			resolved:   "/home/dev/go/bin/maldrek",
			platform:   "linux",
			home:       "/home/dev",
			env:        map[string]string{},
			wantMethod: InstallMethodGo,
		},
		{
			name:       "windows semicolon GOPATH bin",
			exe:        `C:\custom\gopath\bin\maldrek.exe`,
			resolved:   `C:\custom\gopath\bin\maldrek.exe`,
			platform:   "windows",
			home:       `C:\Users\dev`,
			env:        map[string]string{"GOPATH": `C:\other;C:\custom\gopath`},
			wantMethod: InstallMethodGo,
		},
		{
			name:       "windows USERPROFILE go bin",
			exe:        `C:\Users\dev\go\bin\maldrek.exe`,
			resolved:   `C:\Users\dev\go\bin\maldrek.exe`,
			platform:   "windows",
			home:       "",
			env:        map[string]string{"USERPROFILE": `C:\Users\dev`},
			wantMethod: InstallMethodGo,
		},
		{
			name:       "windows default",
			exe:        `C:\Program Files\maldrek\maldrek.exe`,
			resolved:   `C:\Program Files\maldrek\maldrek.exe`,
			platform:   "windows",
			home:       `C:\Users\dev`,
			env:        map[string]string{},
			wantMethod: InstallMethodWindows,
		},
		{
			name:       "unix default",
			exe:        "/usr/local/bin/maldrek",
			resolved:   "/usr/local/bin/maldrek",
			platform:   "linux",
			home:       "/home/dev",
			env:        map[string]string{},
			wantMethod: InstallMethodUnix,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			method, cmd := DetectInstallMethod(UpdateCheckOptions{
				Platform:       tc.platform,
				HomeDir:        tc.home,
				Env:            tc.env,
				ExecutablePath: func() (string, error) { return tc.exe, nil },
				EvalSymlinks:   func(string) (string, error) { return tc.resolved, nil },
			})
			if method != tc.wantMethod {
				t.Errorf("method = %q, want %q", method, tc.wantMethod)
			}
			if cmd == "" {
				t.Errorf("expected non-empty upgrade command")
			}
		})
	}
}

func TestUpdateCheckResultJSONRedactionAndNoEscape(t *testing.T) {
	t.Parallel()
	fakeToken := "ghp" + "_123456789012345678901234567890123456"
	res := UpdateCheckResult{
		Checked:        true,
		SkipReason:     "err <foo> & " + fakeToken,
		LatestVersion:  "2.1.0",
		ReleaseURL:     "https://github.com/mitchell-abbott/maldrek/releases/tag/v2.1.0?a=1&b=2",
		UpgradeCommand: "echo <ok> && true",
	}
	raw, err := res.MarshalJSON()
	if err != nil {
		t.Fatalf("MarshalJSON: %v", err)
	}
	s := string(raw)
	if strings.Contains(s, fakeToken) {
		t.Errorf("expected secret to be redacted in JSON: %s", s)
	}
	if strings.Contains(s, `\u003c`) || strings.Contains(s, `\u003e`) || strings.Contains(s, `\u0026`) {
		t.Errorf("expected SetEscapeHTML(false), got escaped HTML entities: %s", s)
	}
}

func TestCleanAndDiskUsageLeaveUpdateCacheUntouched(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	home := t.TempDir()
	testutil.CloneGitRepo(t, repo, "main")

	env := map[string]string{
		"HOME":            home,
		"XDG_STATE_HOME":  filepath.Join(home, ".local", "state"),
		"XDG_CACHE_HOME":  filepath.Join(home, ".cache"),
		"XDG_CONFIG_HOME": filepath.Join(home, ".config"),
	}
	cachePath, err := UpdateCheckCachePath(config.ResolveOptions{HomeDir: home, Env: env})
	if err != nil {
		t.Fatalf("UpdateCheckCachePath: %v", err)
	}
	mustWriteFile(t, cachePath, []byte(`{"checked_at":"2026-12-30T12:00:00Z","latest_version":"2.5.0"}`), time.Time{})

	cfg, err := config.Load(context.Background(), repo, config.LoadOptions{HomeDir: home, Env: env})
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	opts := CleanOptions{
		HomeDir: home,
		Config:  cfg,
		Env:     env,
		State:   true,
		Cache:   true,
		Temps:   true,
	}

	report, err := InspectStateDiskUsage(context.Background(), repo, opts)
	if err != nil {
		t.Fatalf("InspectStateDiskUsage: %v", err)
	}
	if report.TotalBytes != 0 {
		t.Errorf("expected update-check.json to be excluded from InspectStateDiskUsage, got %d bytes", report.TotalBytes)
	}

	if _, err := Clean(context.Background(), repo, opts); err != nil {
		t.Fatalf("Clean: %v", err)
	}
	assertExists(t, cachePath, true)
}

func TestSanitizeReleaseURLHardening(t *testing.T) {
	t.Parallel()
	const latest = "2.5.0"
	canonical := defaultReleaseURLPrefix + latest

	cases := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "valid canonical tag URL",
			raw:  "https://github.com/mitchell-abbott/maldrek/releases/tag/v2.5.0",
			want: "https://github.com/mitchell-abbott/maldrek/releases/tag/v2.5.0",
		},
		{
			name: "C1 control sequence rejected",
			raw:  "https://github.com/mitchell-abbott/maldrek/releases/tag/v2.5.0\u009b31m",
			want: canonical,
		},
		{
			name: "BiDi override rejected",
			raw:  "https://github.com/mitchell-abbott/maldrek/releases/tag/v2.5.0\u202e",
			want: canonical,
		},
		{
			name: "markdown link injection rejected",
			raw:  "https://github.com/mitchell-abbott/maldrek/releases/tag/v2.5.0)[click](https://evil.example)",
			want: canonical,
		},
		{
			name: "HTML delimiter rejected",
			raw:  "https://github.com/mitchell-abbott/maldrek/releases/tag/v2.5.0<script>",
			want: canonical,
		},
		{
			name: "quote and backslash delimiters rejected",
			raw:  `https://github.com/mitchell-abbott/maldrek/releases/tag/v2.5.0"\'`,
			want: canonical,
		},
		{
			name: "userinfo rejected",
			raw:  "https://user:pass@github.com/mitchell-abbott/maldrek/releases/tag/v2.5.0",
			want: canonical,
		},
		{
			name: "explicit port rejected",
			raw:  "https://github.com:443/mitchell-abbott/maldrek/releases/tag/v2.5.0",
			want: canonical,
		},
		{
			name: "non-github host rejected",
			raw:  "https://evil.example/mitchell-abbott/maldrek/releases/tag/v2.5.0",
			want: canonical,
		},
		{
			name: "wrong repo path rejected",
			raw:  "https://github.com/other/repo/releases/tag/v2.5.0",
			want: canonical,
		},
		{
			name: "dot-dot path traversal rejected",
			raw:  "https://github.com/mitchell-abbott/maldrek/../other/releases/tag/v2.5.0",
			want: canonical,
		},
		{
			name: "oversize URL rejected",
			raw:  "https://github.com/mitchell-abbott/maldrek/releases/tag/" + strings.Repeat("a", maxReleaseURLBytes),
			want: canonical,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := sanitizeReleaseURL(tc.raw, latest); got != tc.want {
				t.Errorf("sanitizeReleaseURL(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

func TestUpdateCheckRedirectPolicy(t *testing.T) {
	t.Parallel()
	mustURL := func(t *testing.T, raw string) *url.URL {
		t.Helper()
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatalf("url.Parse(%q): %v", raw, err)
		}
		return u
	}

	cases := []struct {
		name    string
		next    string
		via     []string
		wantErr bool
	}{
		{
			name:    "allow same-host api.github.com repo rename redirect",
			next:    "https://api.github.com/repositories/12345/releases/latest",
			via:     []string{"https://api.github.com/repos/mitchell-abbott/maldrek/releases/latest"},
			wantErr: false,
		},
		{
			name:    "refuse cross-origin redirect off api.github.com",
			next:    "https://evil.example/releases/latest",
			via:     []string{"https://api.github.com/repos/mitchell-abbott/maldrek/releases/latest"},
			wantErr: true,
		},
		{
			name:    "refuse explicit port on api.github.com",
			next:    "https://api.github.com:443/repositories/12345/releases/latest",
			via:     []string{"https://api.github.com/repos/mitchell-abbott/maldrek/releases/latest"},
			wantErr: true,
		},
		{
			name:    "refuse https to http downgrade",
			next:    "http://api.github.com/repositories/12345/releases/latest",
			via:     []string{"https://api.github.com/repos/mitchell-abbott/maldrek/releases/latest"},
			wantErr: true,
		},
		{
			name:    "cap redirects at 5 hops",
			next:    "https://api.github.com/repositories/12345/releases/latest",
			via:     make([]string, maxUpdateRedirects),
			wantErr: true,
		},
		{
			name:    "allow local http loopback redirect",
			next:    "http://127.0.0.1:8080/step2",
			via:     []string{"http://127.0.0.1:8080/step1"},
			wantErr: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := &http.Request{URL: mustURL(t, tc.next)}
			via := make([]*http.Request, 0, len(tc.via))
			for _, raw := range tc.via {
				if raw == "" {
					raw = "https://api.github.com/repos/mitchell-abbott/maldrek/releases/latest"
				}
				via = append(via, &http.Request{URL: mustURL(t, raw)})
			}
			err := updateCheckRedirect(req, via)
			if (err != nil) != tc.wantErr {
				t.Errorf("updateCheckRedirect err=%v, wantErr=%v", err, tc.wantErr)
			}
		})
	}

	t.Run("httptest redirect loop fails open into backoff", func(t *testing.T) {
		t.Parallel()
		home, env, now := newUpdateTestEnv(t)
		cachePath, err := UpdateCheckCachePath(config.ResolveOptions{HomeDir: home, Env: env})
		if err != nil {
			t.Fatalf("UpdateCheckCachePath: %v", err)
		}
		prior := UpdateCacheRecord{
			CheckedAt:     now.Add(-48 * time.Hour).Format(time.RFC3339),
			LatestVersion: "2.3.0",
			ReleaseURL:    "https://github.com/mitchell-abbott/maldrek/releases/tag/v2.3.0",
		}
		raw, _ := json.Marshal(prior)
		mustWriteFile(t, cachePath, raw, time.Time{})

		var hops atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := hops.Add(1)
			http.Redirect(w, r, fmt.Sprintf("/hop/%d", n), http.StatusFound)
		}))
		defer srv.Close()

		res := CheckUpdate(context.Background(), UpdateCheckOptions{
			Config:         newDefaultUpdateConfig(config.ModeProject, true, 24),
			CurrentVersion: "2.0.0",
			HomeDir:        home,
			Env:            env,
			Now:            func() time.Time { return now },
			Endpoint:       srv.URL,
			ExecutablePath: func() (string, error) { return "/usr/local/bin/maldrek", nil },
			EvalSymlinks:   func(p string) (string, error) { return p, nil },
		})
		if !res.Checked || !res.UpdateAvailable || res.LatestVersion != "2.3.0" {
			t.Fatalf("expected fail-open backoff preserving 2.3.0, got %+v", res)
		}
		saved, ok := readUpdateCache(cachePath)
		if !ok || saved.CheckedAt != now.Format(time.RFC3339) || saved.LatestVersion != "2.3.0" {
			t.Fatalf("expected backoff cache persisted, got ok=%v rec=%+v", ok, saved)
		}
	})
}
