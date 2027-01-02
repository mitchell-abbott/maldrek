package testutil

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"

	"github.com/mitchell-abbott/maldrek/v3/internal/fsutil"
)

const (
	gitTemplateTimeout     = 30 * time.Second
	gitTemplateWaitDelay   = 2 * time.Second
	maxTemplateFileBytes   = int64(16 * 1024 * 1024)
	maxGitExeCacheEntries  = 64
	defaultGitBranch       = "main"
	gitConfigTemplateBlock = `
[user]
	name = Test User
	email = test@example.com
[commit]
	gpgsign = false
[core]
	autocrlf = false
	fsmonitor = false
[gc]
	auto = 0
`
)

type gitExeCacheKey struct {
	pathEnv    string
	pathextEnv string
}

var (
	gitExeMu    sync.RWMutex
	gitExeCache = make(map[gitExeCacheKey]string)
)

type gitTemplateEntry struct {
	relPath string
	isDir   bool
	mode    os.FileMode
	data    []byte
}

type gitTemplateSlot struct {
	mu      sync.Mutex
	entries []gitTemplateEntry
}

var (
	gitTemplateMu    sync.Mutex
	gitTemplateSlots = make(map[string]*gitTemplateSlot)
)

var strippedGitEnvExact = map[string]struct{}{
	"GIT_DIR":                          {},
	"GIT_WORK_TREE":                    {},
	"GIT_INDEX_FILE":                   {},
	"GIT_OBJECT_DIRECTORY":             {},
	"GIT_ALTERNATE_OBJECT_DIRECTORIES": {},
	"GIT_COMMON_DIR":                   {},
	"GIT_NAMESPACE":                    {},
	"GIT_PREFIX":                       {},
	"GIT_CEILING_DIRECTORIES":          {},
	"GIT_DISCOVERY_ACROSS_FILESYSTEM":  {},
	"GIT_CONFIG_GLOBAL":                {},
	"GIT_CONFIG_SYSTEM":                {},
	"GIT_CONFIG_NOSYSTEM":              {},
	"GIT_CONFIG_COUNT":                 {},
	"GIT_CONFIG_PARAMETERS":            {},
	"GIT_TEMPLATE_DIR":                 {},
	"GIT_EDITOR":                       {},
	"GIT_SEQUENCE_EDITOR":              {},
	"GIT_PAGER":                        {},
	"GIT_SSH":                          {},
	"GIT_SSH_COMMAND":                  {},
	"GIT_ASKPASS":                      {},
	"GIT_TERMINAL_PROMPT":              {},
	"GIT_AUTHOR_NAME":                  {},
	"GIT_AUTHOR_EMAIL":                 {},
	"GIT_AUTHOR_DATE":                  {},
	"GIT_COMMITTER_NAME":               {},
	"GIT_COMMITTER_EMAIL":              {},
	"GIT_COMMITTER_DATE":               {},
}

func resolveGitExe() (string, error) {
	key := gitExeCacheKey{
		pathEnv:    os.Getenv("PATH"),
		pathextEnv: os.Getenv("PATHEXT"),
	}
	gitExeMu.RLock()
	cached, ok := gitExeCache[key]
	gitExeMu.RUnlock()
	if ok && cached != "" {
		return cached, nil
	}

	exe, err := exec.LookPath("git")
	if err != nil {
		return "", err
	}
	if exe == "" {
		return "", errors.New("resolved empty git executable path")
	}

	gitExeMu.Lock()
	if len(gitExeCache) >= maxGitExeCacheEntries {
		clear(gitExeCache)
	}
	gitExeCache[key] = exe
	gitExeMu.Unlock()
	return exe, nil
}

func isStrippedGitEnvKey(key string) bool {
	upper := strings.ToUpper(key)
	if _, ok := strippedGitEnvExact[upper]; ok {
		return true
	}
	return strings.HasPrefix(upper, "GIT_CONFIG_KEY_") || strings.HasPrefix(upper, "GIT_CONFIG_VALUE_")
}

func cleanGitEnv(extraEnv ...string) []string {
	base := os.Environ()
	out := make([]string, 0, len(base)+len(extraEnv)+2)
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if isStrippedGitEnvKey(k) {
			continue
		}
		out = append(out, kv)
	}
	out = append(out, "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
	out = append(out, extraEnv...)
	return out
}

func runGitExec(ctx context.Context, dir, stdin string, extraEnv []string, args ...string) (string, string, error) {
	gitExe, err := resolveGitExe()
	if err != nil {
		return "", "", fmt.Errorf("locate git executable: %w", err)
	}

	runCtx, cancel := context.WithTimeout(ctx, gitTemplateTimeout)
	defer cancel()

	fullArgs := make([]string, 0, len(args)+4)
	fullArgs = append(fullArgs, "-c", "core.fsmonitor=false", "-c", "core.autocrlf=false")
	fullArgs = append(fullArgs, args...)

	cmd := exec.CommandContext(runCtx, gitExe, fullArgs...)
	cmd.Dir = dir
	cmd.Env = cleanGitEnv(extraEnv...)
	cmd.WaitDelay = gitTemplateWaitDelay
	fsutil.ConfigureProcessGroup(cmd)

	var stdoutBuf, stderrBuf bytes.Buffer
	cmd.Stdout = &stdoutBuf
	cmd.Stderr = &stderrBuf
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}

	if err := cmd.Start(); err != nil {
		return stdoutBuf.String(), stderrBuf.String(), err
	}
	pt, _ := fsutil.AttachProcessTree(cmd)
	if pt != nil {
		defer pt.Close()
		stopKill := context.AfterFunc(runCtx, pt.Kill)
		defer stopKill()
	}

	waitErr := cmd.Wait()
	return stdoutBuf.String(), stderrBuf.String(), waitErr
}

// RunGit executes git in dir with sanitized environment, core.fsmonitor=false,
// core.autocrlf=false, 30s timeout, and process-tree teardown. Calls t.Fatalf on
// error and returns strings.TrimSpace(stdout).
func RunGit(t testing.TB, dir string, args ...string) string {
	t.Helper()
	stdout, stderr, err := runGitExec(context.Background(), dir, "", nil, args...)
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\nstdout:\n%s\nstderr:\n%s", args, dir, err, stdout, stderr)
	}
	return strings.TrimSpace(stdout)
}

// RunGitWithEnv behaves like RunGit and appends extraEnv (KEY=VALUE) after
// sanitized defaults so caller overrides take precedence.
func RunGitWithEnv(t testing.TB, dir string, extraEnv []string, args ...string) string {
	t.Helper()
	stdout, stderr, err := runGitExec(context.Background(), dir, "", extraEnv, args...)
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\nstdout:\n%s\nstderr:\n%s", args, dir, err, stdout, stderr)
	}
	return strings.TrimSpace(stdout)
}

// RunGitWithStdin behaves like RunGit and pipes stdin to the git subprocess.
func RunGitWithStdin(t testing.TB, dir, stdin string, args ...string) string {
	t.Helper()
	stdout, stderr, err := runGitExec(context.Background(), dir, stdin, nil, args...)
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\nstdout:\n%s\nstderr:\n%s", args, dir, err, stdout, stderr)
	}
	return strings.TrimSpace(stdout)
}

// CloneGitRepo materializes a clean, empty initialized git repository on
// unborn defaultBranch (defaulting to "main") into dst from an in-memory
// process-wide snapshot. Zero symlinks, zero sample hooks, deterministic
// .git/config (user.name, user.email, commit.gpgsign=false,
// core.autocrlf=false, core.fsmonitor=false, gc.auto=0).
func CloneGitRepo(t testing.TB, dst, defaultBranch string) {
	t.Helper()
	CloneSeededGitRepo(t, dst, "", defaultBranch, nil)
}

// CloneSeededGitRepo builds a git repository template once per unique
// (defaultBranch, cacheKey) pair inside a temporary directory, runs seedFn(t, repo)
// if non-nil, snapshots every directory and regular file into an immutable
// in-memory slice, removes the temporary directory immediately via
// fsutil.RemoveDirNoFollow, and materializes a fresh copy into dst.
// Calls t.Fatalf if seedFn != nil and cacheKey == "".
func CloneSeededGitRepo(t testing.TB, dst, cacheKey, defaultBranch string, seedFn func(t testing.TB, repo string)) {
	t.Helper()
	if defaultBranch == "" {
		defaultBranch = defaultGitBranch
	}
	if seedFn != nil && cacheKey == "" {
		t.Fatalf("CloneSeededGitRepo requires non-empty cacheKey when seedFn is provided")
	}

	slotKey := defaultBranch + "\x00" + cacheKey
	gitTemplateMu.Lock()
	slot, ok := gitTemplateSlots[slotKey]
	if !ok {
		slot = &gitTemplateSlot{}
		gitTemplateSlots[slotKey] = slot
	}
	gitTemplateMu.Unlock()

	entries := getOrBuildGitTemplate(t, slot, cacheKey, defaultBranch, seedFn)
	if err := materializeTemplate(dst, entries); err != nil {
		t.Fatalf("materialize git template %q into %s: %v", cacheKey, dst, err)
	}
}

func getOrBuildGitTemplate(t testing.TB, slot *gitTemplateSlot, cacheKey, defaultBranch string, seedFn func(t testing.TB, repo string)) []gitTemplateEntry {
	t.Helper()
	slot.mu.Lock()
	defer slot.mu.Unlock()
	if slot.entries != nil {
		return slot.entries
	}
	entries, err := buildGitTemplate(t, defaultBranch, seedFn)
	if err != nil {
		t.Fatalf("build git template %q (branch %q): %v", cacheKey, defaultBranch, err)
	}
	slot.entries = entries
	return entries
}

func buildGitTemplate(t testing.TB, defaultBranch string, seedFn func(t testing.TB, repo string)) ([]gitTemplateEntry, error) {
	t.Helper()
	tmpDir, err := os.MkdirTemp("", "maldrek-git-tpl-*")
	if err != nil {
		return nil, fmt.Errorf("create temp template dir: %w", err)
	}
	defer cleanupTempTemplateDir(tmpDir)

	stdout, stderr, err := runGitExec(context.Background(), tmpDir, "", nil, "init", "--template=", "-b", defaultBranch)
	if err != nil {
		t.Fatalf("git init -b %s in template dir failed: %v\nstdout:\n%s\nstderr:\n%s", defaultBranch, err, stdout, stderr)
	}

	if err := prepareTemplateGitDir(tmpDir); err != nil {
		return nil, err
	}

	if seedFn != nil {
		seedFn(t, tmpDir)
	}

	return snapshotTemplateDir(tmpDir)
}

func prepareTemplateGitDir(repoDir string) error {
	gitDir := filepath.Join(repoDir, ".git")
	root, err := os.OpenRoot(gitDir)
	if err != nil {
		return fmt.Errorf("open template .git root: %w", err)
	}
	defer root.Close()

	cfgBytes, err := readRootFileBounded(root, "config", maxTemplateFileBytes)
	if err != nil {
		return fmt.Errorf("read template .git/config: %w", err)
	}
	updatedCfg := append(cfgBytes, []byte(gitConfigTemplateBlock)...)
	if err := writeRootFile(root, "config", updatedCfg, 0o644); err != nil {
		return fmt.Errorf("write template .git/config: %w", err)
	}

	hooksDir := filepath.Join(gitDir, "hooks")
	hookEntries, err := os.ReadDir(hooksDir)
	if err == nil {
		for _, entry := range hookEntries {
			if strings.HasSuffix(entry.Name(), ".sample") {
				_ = root.Remove(path.Join("hooks", entry.Name()))
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read template .git/hooks: %w", err)
	}

	return nil
}

func snapshotTemplateDir(rootDir string) ([]gitTemplateEntry, error) {
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return nil, fmt.Errorf("open snapshot root: %w", err)
	}
	defer root.Close()

	var entries []gitTemplateEntry
	err = filepath.WalkDir(rootDir, func(fullPath string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if fullPath == rootDir {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("symlink not allowed in git template snapshot: %s", fullPath)
		}
		rel, err := filepath.Rel(rootDir, fullPath)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)
		if d.IsDir() {
			entries = append(entries, gitTemplateEntry{
				relPath: relSlash,
				isDir:   true,
				mode:    0o755,
			})
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("non-regular file not allowed in git template snapshot: %s", relSlash)
		}
		data, err := readRootFileBounded(root, relSlash, maxTemplateFileBytes)
		if err != nil {
			return fmt.Errorf("snapshot read %s: %w", relSlash, err)
		}
		// Normalize to writable (>= 0o644) while preserving executable bits so
		// Windows t.TempDir() cleanup never fails on read-only .git/objects files.
		mode := info.Mode().Perm() | 0o644
		entries = append(entries, gitTemplateEntry{
			relPath: relSlash,
			isDir:   false,
			mode:    mode,
			data:    data,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}

	sort.Slice(entries, func(i, j int) bool {
		if entries[i].isDir != entries[j].isDir {
			return entries[i].isDir
		}
		return entries[i].relPath < entries[j].relPath
	})
	return entries, nil
}

func materializeTemplate(dst string, entries []gitTemplateEntry) error {
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return fmt.Errorf("create destination dir: %w", err)
	}
	root, err := os.OpenRoot(dst)
	if err != nil {
		return fmt.Errorf("open destination root: %w", err)
	}
	defer root.Close()

	for _, entry := range entries {
		if err := materializeTemplateEntry(root, entry); err != nil {
			return err
		}
	}
	return nil
}

func materializeTemplateEntry(root *os.Root, entry gitTemplateEntry) error {
	if entry.isDir {
		return mkdirAllInRoot(root, entry.relPath, entry.mode)
	}
	dir := path.Dir(entry.relPath)
	if dir != "." {
		if err := mkdirAllInRoot(root, dir, 0o755); err != nil {
			return err
		}
	}
	return writeRootFile(root, entry.relPath, entry.data, entry.mode)
}

func mkdirAllInRoot(root *os.Root, relSlash string, perm os.FileMode) error {
	cleaned := path.Clean(relSlash)
	if cleaned == "." || cleaned == "" {
		return nil
	}
	parts := strings.Split(cleaned, "/")
	cur := ""
	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		if cur == "" {
			cur = part
		} else {
			cur = cur + "/" + part
		}
		if err := root.Mkdir(cur, perm); err != nil && !errors.Is(err, os.ErrExist) {
			return fmt.Errorf("mkdir %s: %w", cur, err)
		}
	}
	return nil
}

func readRootFileBounded(root *os.Root, relSlash string, maxBytes int64) ([]byte, error) {
	f, err := root.Open(relSlash)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("file %s exceeds max size %d bytes", relSlash, maxBytes)
	}
	return data, nil
}

func writeRootFile(root *os.Root, relSlash string, data []byte, perm os.FileMode) error {
	f, err := root.OpenFile(relSlash, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	_, writeErr := f.Write(data)
	closeErr := f.Close()
	if writeErr != nil {
		return writeErr
	}
	return closeErr
}

func cleanupTempTemplateDir(tmpDir string) {
	if runtime.GOOS == "windows" {
		_ = filepath.WalkDir(tmpDir, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				_ = os.Chmod(p, 0o700)
			} else if d.Type().IsRegular() {
				_ = os.Chmod(p, 0o600)
			}
			return nil
		})
	}
	_ = fsutil.RemoveDirNoFollow(tmpDir)
}

func validatePureFSBranchName(branch string) error {
	if branch == "" {
		return errors.New("branch name must not be empty")
	}
	if strings.HasPrefix(branch, "-") || strings.HasPrefix(branch, "/") || strings.HasSuffix(branch, "/") {
		return errors.New("invalid branch name prefix or suffix")
	}
	if strings.Contains(branch, "..") || strings.Contains(branch, "\\") || strings.HasSuffix(branch, ".lock") {
		return errors.New("invalid branch name sequence")
	}
	for _, r := range branch {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return errors.New("invalid whitespace or control character in branch name")
		}
	}
	return nil
}

func isHexCommitOID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func lookupPackedRef(gitRoot *os.Root, refName string) (string, bool, error) {
	data, err := readRootFileBounded(gitRoot, "packed-refs", maxTemplateFileBytes)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", false, nil
		}
		return "", false, err
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "^") {
			continue
		}
		oid, name, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		if strings.TrimSpace(name) == refName && isHexCommitOID(oid) {
			return oid, true, nil
		}
	}
	return "", false, nil
}

func resolveTestGitDirsPureFS(t testing.TB, repoDir string) (gitDir, commonDir string) {
	t.Helper()
	dotGit := filepath.Join(repoDir, ".git")
	info, err := os.Stat(dotGit)
	if err != nil {
		t.Fatalf("resolveTestGitDirsPureFS stat %s: %v", dotGit, err)
	}
	if info.IsDir() {
		return dotGit, dotGit
	}
	if !info.Mode().IsRegular() {
		t.Fatalf("resolveTestGitDirsPureFS: unsupported .git mode %v in %s", info.Mode(), repoDir)
	}

	repoRoot, err := os.OpenRoot(repoDir)
	if err != nil {
		t.Fatalf("resolveTestGitDirsPureFS open repo root %s: %v", repoDir, err)
	}
	rawGitFile, readErr := readRootFileBounded(repoRoot, ".git", maxTemplateFileBytes)
	_ = repoRoot.Close()
	if readErr != nil {
		t.Fatalf("resolveTestGitDirsPureFS read .git file in %s: %v", repoDir, readErr)
	}
	line, _, _ := strings.Cut(string(rawGitFile), "\n")
	line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
	if len(line) < 7 || !strings.EqualFold(line[:7], "gitdir:") {
		t.Fatalf("resolveTestGitDirsPureFS: invalid .git pointer %q in %s", line, repoDir)
	}
	target := strings.TrimSpace(line[7:])
	if target == "" {
		t.Fatalf("resolveTestGitDirsPureFS: empty gitdir target in %s", repoDir)
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(repoDir, target)
	}
	gitDir = filepath.Clean(target)
	commonDir = gitDir

	gitRoot, err := os.OpenRoot(gitDir)
	if err != nil {
		t.Fatalf("resolveTestGitDirsPureFS open gitDir %s: %v", gitDir, err)
	}
	rawCommon, cErr := readRootFileBounded(gitRoot, "commondir", maxTemplateFileBytes)
	_ = gitRoot.Close()
	if cErr == nil {
		cLine, _, _ := strings.Cut(string(rawCommon), "\n")
		cTarget := strings.TrimSpace(strings.TrimSuffix(cLine, "\r"))
		if cTarget != "" {
			if !filepath.IsAbs(cTarget) {
				cTarget = filepath.Join(gitDir, cTarget)
			}
			commonDir = filepath.Clean(cTarget)
		}
	} else if !errors.Is(cErr, os.ErrNotExist) {
		t.Fatalf("resolveTestGitDirsPureFS read commondir in %s: %v", gitDir, cErr)
	}
	return gitDir, commonDir
}

func validatePureFSRefName(refName string) error {
	if refName == "" {
		return errors.New("ref name must not be empty")
	}
	if strings.HasPrefix(refName, "-") || strings.HasPrefix(refName, "/") || strings.HasSuffix(refName, "/") {
		return errors.New("invalid ref name prefix or suffix")
	}
	if strings.Contains(refName, "..") || strings.Contains(refName, "\\") {
		return errors.New("invalid ref name sequence")
	}
	for _, r := range refName {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return errors.New("invalid whitespace or control character in ref name")
		}
	}
	return nil
}

// HeadOIDPureFS resolves HEAD to its full hex commit OID using pure
// filesystem inspection (zero git subprocess spawns). Supports loose refs,
// packed refs, detached HEAD, and linked worktrees.
func HeadOIDPureFS(t testing.TB, repoDir string) string {
	t.Helper()
	gitDir, commonDir := resolveTestGitDirsPureFS(t, repoDir)

	gitRoot, err := os.OpenRoot(gitDir)
	if err != nil {
		t.Fatalf("HeadOIDPureFS open git root %s: %v", gitDir, err)
	}
	defer gitRoot.Close()

	commonRoot := gitRoot
	if commonDir != gitDir {
		commonRoot, err = os.OpenRoot(commonDir)
		if err != nil {
			t.Fatalf("HeadOIDPureFS open common git root %s: %v", commonDir, err)
		}
		defer commonRoot.Close()
	}

	if _, err := commonRoot.Stat("reftable"); err == nil {
		t.Fatalf("HeadOIDPureFS: reftable backend is not supported")
	}

	headBytes, err := readRootFileBounded(gitRoot, "HEAD", maxTemplateFileBytes)
	if err != nil {
		t.Fatalf("HeadOIDPureFS read HEAD: %v", err)
	}
	headLine, _, _ := strings.Cut(string(headBytes), "\n")
	head := strings.TrimSpace(strings.TrimSuffix(headLine, "\r"))

	if isHexCommitOID(head) {
		return head
	}
	if len(head) >= 4 && strings.EqualFold(head[:4], "ref:") {
		refName := strings.TrimSpace(head[4:])
		if err := validatePureFSRefName(refName); err != nil {
			t.Fatalf("HeadOIDPureFS invalid ref %q: %v", refName, err)
		}
		if gitRoot != commonRoot {
			if refBytes, rErr := readRootFileBounded(gitRoot, refName, maxTemplateFileBytes); rErr == nil {
				cand := strings.TrimSpace(string(refBytes))
				if isHexCommitOID(cand) {
					return cand
				}
			} else if !errors.Is(rErr, os.ErrNotExist) {
				t.Fatalf("HeadOIDPureFS read worktree ref %s: %v", refName, rErr)
			}
		}
		if refBytes, rErr := readRootFileBounded(commonRoot, refName, maxTemplateFileBytes); rErr == nil {
			cand := strings.TrimSpace(string(refBytes))
			if isHexCommitOID(cand) {
				return cand
			}
			t.Fatalf("HeadOIDPureFS malformed ref %s: %q", refName, cand)
		} else if !errors.Is(rErr, os.ErrNotExist) {
			t.Fatalf("HeadOIDPureFS read ref %s: %v", refName, rErr)
		}
		packedOID, found, pErr := lookupPackedRef(commonRoot, refName)
		if pErr != nil {
			t.Fatalf("HeadOIDPureFS read packed-refs: %v", pErr)
		}
		if found {
			return packedOID
		}
		t.Fatalf("HeadOIDPureFS: unborn or missing ref %q", refName)
	}
	t.Fatalf("HeadOIDPureFS: unsupported HEAD format %q", head)
	return ""
}

// SetBranchPureFS switches repoDir to branch using pure filesystem updates to
// HEAD and refs/heads/<branch> (zero git subprocess spawns). Works for unborn
// repos, loose refs, packed-refs, detached HEAD, and linked worktrees.
func SetBranchPureFS(t testing.TB, repoDir, branch string) {
	t.Helper()
	if err := validatePureFSBranchName(branch); err != nil {
		t.Fatalf("SetBranchPureFS: %v", err)
	}

	gitDir, commonDir := resolveTestGitDirsPureFS(t, repoDir)
	gitRoot, err := os.OpenRoot(gitDir)
	if err != nil {
		t.Fatalf("SetBranchPureFS open git root %s: %v", gitDir, err)
	}
	defer gitRoot.Close()

	commonRoot := gitRoot
	if commonDir != gitDir {
		commonRoot, err = os.OpenRoot(commonDir)
		if err != nil {
			t.Fatalf("SetBranchPureFS open common git root %s: %v", commonDir, err)
		}
		defer commonRoot.Close()
	}

	if _, err := commonRoot.Stat("reftable"); err == nil {
		t.Fatalf("SetBranchPureFS: reftable backend is not supported")
	}

	headBytes, err := readRootFileBounded(gitRoot, "HEAD", maxTemplateFileBytes)
	if err != nil {
		t.Fatalf("SetBranchPureFS read HEAD: %v", err)
	}
	head := strings.TrimSpace(string(headBytes))
	targetRef := "refs/heads/" + branch

	if strings.HasPrefix(head, "ref: refs/heads/") {
		curBranch := strings.TrimPrefix(head, "ref: refs/heads/")
		if curBranch == branch {
			return
		}
		curRef := "refs/heads/" + curBranch
		oid := ""
		if curBytes, err := readRootFileBounded(commonRoot, curRef, maxTemplateFileBytes); err == nil {
			cand := strings.TrimSpace(string(curBytes))
			if isHexCommitOID(cand) {
				oid = cand
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("SetBranchPureFS read %s: %v", curRef, err)
		}
		if oid == "" {
			packedOID, found, err := lookupPackedRef(commonRoot, curRef)
			if err != nil {
				t.Fatalf("SetBranchPureFS read packed-refs: %v", err)
			}
			if found {
				oid = packedOID
			}
		}
		if oid != "" {
			if err := mkdirAllInRoot(commonRoot, path.Dir(targetRef), 0o755); err != nil {
				t.Fatalf("SetBranchPureFS mkdir %s: %v", path.Dir(targetRef), err)
			}
			if err := writeRootFile(commonRoot, targetRef, []byte(oid+"\n"), 0o644); err != nil {
				t.Fatalf("SetBranchPureFS write %s: %v", targetRef, err)
			}
		}
		if err := writeRootFile(gitRoot, "HEAD", []byte("ref: "+targetRef+"\n"), 0o644); err != nil {
			t.Fatalf("SetBranchPureFS write HEAD: %v", err)
		}
		return
	}

	if isHexCommitOID(head) {
		if err := mkdirAllInRoot(commonRoot, path.Dir(targetRef), 0o755); err != nil {
			t.Fatalf("SetBranchPureFS mkdir %s: %v", path.Dir(targetRef), err)
		}
		if err := writeRootFile(commonRoot, targetRef, []byte(head+"\n"), 0o644); err != nil {
			t.Fatalf("SetBranchPureFS write %s: %v", targetRef, err)
		}
		if err := writeRootFile(gitRoot, "HEAD", []byte("ref: "+targetRef+"\n"), 0o644); err != nil {
			t.Fatalf("SetBranchPureFS write HEAD: %v", err)
		}
		return
	}

	t.Fatalf("SetBranchPureFS: unsupported HEAD format %q", head)
}

// WriteMinimalGitDirPureFS writes a minimal pure-FS .git directory
// (.git/HEAD, .git/config, .git/refs/heads, .git/objects) on branch (default
// "main") with zero git subprocess spawns for pure-FS detection tests.
func WriteMinimalGitDirPureFS(t testing.TB, repoDir, branch string) {
	t.Helper()
	if branch == "" {
		branch = defaultGitBranch
	}
	if err := validatePureFSBranchName(branch); err != nil {
		t.Fatalf("WriteMinimalGitDirPureFS: %v", err)
	}
	gitDir := filepath.Join(repoDir, ".git")
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		t.Fatalf("WriteMinimalGitDirPureFS mkdir .git: %v", err)
	}
	gitRoot, err := os.OpenRoot(gitDir)
	if err != nil {
		t.Fatalf("WriteMinimalGitDirPureFS open .git root: %v", err)
	}
	defer gitRoot.Close()

	if err := mkdirAllInRoot(gitRoot, "refs/heads", 0o755); err != nil {
		t.Fatalf("WriteMinimalGitDirPureFS mkdir refs/heads: %v", err)
	}
	if err := mkdirAllInRoot(gitRoot, "objects", 0o755); err != nil {
		t.Fatalf("WriteMinimalGitDirPureFS mkdir objects: %v", err)
	}
	if err := writeRootFile(gitRoot, "HEAD", []byte("ref: refs/heads/"+branch+"\n"), 0o644); err != nil {
		t.Fatalf("WriteMinimalGitDirPureFS write HEAD: %v", err)
	}
	cfg := "[core]\n\trepositoryformatversion = 0\n\tfilemode = true\n\tbare = false\n" + gitConfigTemplateBlock
	if err := writeRootFile(gitRoot, "config", []byte(cfg), 0o644); err != nil {
		t.Fatalf("WriteMinimalGitDirPureFS write config: %v", err)
	}
}

// CommitFile writes content to relPath under repoDir (creating parent dirs),
// stages it via RunGit(t, repoDir, "add", "--", relPath), and commits with msg.
func CommitFile(t testing.TB, repoDir, relPath, content, msg string) {
	t.Helper()
	relSlash := filepath.ToSlash(filepath.Clean(relPath))
	if relSlash == "." || strings.HasPrefix(relSlash, "/") || strings.HasPrefix(relSlash, "../") {
		t.Fatalf("CommitFile: invalid relPath %q", relPath)
	}
	root, err := os.OpenRoot(repoDir)
	if err != nil {
		t.Fatalf("CommitFile open repo root: %v", err)
	}
	dir := path.Dir(relSlash)
	if dir != "." {
		if err := mkdirAllInRoot(root, dir, 0o755); err != nil {
			_ = root.Close()
			t.Fatalf("CommitFile mkdir %s: %v", dir, err)
		}
	}
	if err := writeRootFile(root, relSlash, []byte(content), 0o644); err != nil {
		_ = root.Close()
		t.Fatalf("CommitFile write %s: %v", relSlash, err)
	}
	if err := root.Close(); err != nil {
		t.Fatalf("CommitFile close repo root: %v", err)
	}
	RunGit(t, repoDir, "add", "--", relSlash)
	RunGit(t, repoDir, "commit", "-m", msg)
}

// CopyRepoDir recursively copies a seeded repository directory tree from src
// into dst using pure Go os.OpenRoot containment (zero git subprocess spawns).
// Rejects symlinks and non-regular files, normalizes file modes to mode|0o644
// so Windows t.TempDir() cleanup never fails on read-only git object files,
// and calls t.Fatalf on error.
func CopyRepoDir(t testing.TB, src, dst string) {
	t.Helper()
	entries, err := snapshotTemplateDir(src)
	if err != nil {
		t.Fatalf("CopyRepoDir snapshot %s: %v", src, err)
	}
	if err := materializeTemplate(dst, entries); err != nil {
		t.Fatalf("CopyRepoDir materialize %s -> %s: %v", src, dst, err)
	}
}

// ComputeGitBlobOIDSHA1 computes the canonical 40-char lowercase hex SHA-1 git
// blob OID for data in pure Go ("blob <len>\x00<data>").
func ComputeGitBlobOIDSHA1(data []byte) string {
	h := sha1.New()
	_, _ = fmt.Fprintf(h, "blob %d\x00", len(data))
	_, _ = h.Write(data)
	return hex.EncodeToString(h.Sum(nil))
}
