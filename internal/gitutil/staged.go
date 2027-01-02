package gitutil

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/mitchell-abbott/maldrek/v3/internal/fsutil"
)

const (
	windowsGitCmdBudgetBytes = 15 * 1024
	unixGitCmdBudgetBytes    = 128 * 1024
	maxGitConfigReadBytes    = 256 * 1024
)

var gitConfigEnvOverrides = []string{
	"GIT_DIR",
	"GIT_WORK_TREE",
	"GIT_COMMON_DIR",
	"GIT_CEILING_DIRECTORIES",
	"GIT_CONFIG",
	"GIT_CONFIG_GLOBAL",
	"GIT_CONFIG_SYSTEM",
	"GIT_CONFIG_PARAMETERS",
	"GIT_CONFIG_COUNT",
	"GIT_CONFIG_NOSYSTEM",
}

func hasGitConfigEnvOverride() bool {
	for _, key := range gitConfigEnvOverrides {
		if os.Getenv(key) != "" {
			return true
		}
	}
	return false
}

func hasUnescapedTrailingBackslash(s string) bool {
	count := 0
	for i := len(s) - 1; i >= 0 && s[i] == '\\'; i-- {
		count++
	}
	return count%2 == 1
}

func stripGitConfigComment(s string) string {
	if idx := strings.IndexAny(s, "#;"); idx >= 0 {
		return s[:idx]
	}
	return s
}

// parseCoreIgnorecasePureFS performs a flat single-pass line scan of a git
// config file to extract [core] ignorecase without invoking git. It returns
// definitive=false when encountering line continuations, [include]/[includeIf]/
// [extensions] sections, malformed headers, quoted/escaped values, or
// unrecognized boolean literals so callers fall back to git config.
func parseCoreIgnorecasePureFS(content string) (val bool, definitive bool) {
	inCore := false
	for _, rawLine := range strings.Split(content, "\n") {
		line := strings.TrimSuffix(rawLine, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || trimmed[0] == '#' || trimmed[0] == ';' {
			continue
		}
		if hasUnescapedTrailingBackslash(trimmed) {
			return false, false
		}
		if trimmed[0] == '[' {
			lower := strings.ToLower(trimmed)
			closeIdx := strings.IndexByte(trimmed, ']')
			if closeIdx < 0 {
				return false, false
			}
			after := strings.TrimSpace(trimmed[closeIdx+1:])
			if after != "" && after[0] != '#' && after[0] != ';' {
				return false, false
			}
			sec := strings.ToLower(strings.TrimSpace(trimmed[1:closeIdx]))
			if strings.HasPrefix(lower, "[include]") ||
				strings.HasPrefix(lower, "[include ") ||
				strings.HasPrefix(lower, "[includeif") ||
				strings.HasPrefix(lower, "[extensions]") ||
				sec == "include" ||
				strings.HasPrefix(sec, "include ") ||
				strings.HasPrefix(sec, "include\t") ||
				strings.HasPrefix(sec, "includeif") ||
				sec == "extensions" {
				return false, false
			}
			inCore = sec == "core"
			continue
		}
		if !inCore {
			continue
		}
		key, rawVal, hasEq := strings.Cut(trimmed, "=")
		if !hasEq {
			bareKey := strings.ToLower(strings.TrimSpace(stripGitConfigComment(trimmed)))
			if bareKey == "ignorecase" {
				val = true
				definitive = true
			}
			continue
		}
		if strings.ToLower(strings.TrimSpace(key)) != "ignorecase" {
			continue
		}
		if strings.ContainsAny(rawVal, "\"\\") {
			return false, false
		}
		switch strings.ToLower(strings.TrimSpace(stripGitConfigComment(rawVal))) {
		case "true", "yes", "on", "1":
			val = true
			definitive = true
		case "false", "no", "off", "0":
			val = false
			definitive = true
		default:
			return false, false
		}
	}
	return val, definitive
}

// IsGitIgnorecase reports whether git's core.ignorecase is enabled in
// gitToplevel, using a bounded pure-FS config scan when safe and falling back
// to `git config --bool --get core.ignorecase` (and runtime.GOOS == "windows"
// when unset or unreadable).
func IsGitIgnorecase(ctx context.Context, gitToplevel string) bool {
	if !hasGitConfigEnvOverride() {
		ctrl := ResolveGitControlDirsPureFS(gitToplevel)
		cfgDir := ctrl.GitCommonDir
		if cfgDir == "" {
			cfgDir = ctrl.GitDir
		}
		hasWorktreeCfg := false
		if ctrl.GitCommonDir != "" && ctrl.GitDir != "" {
			if _, err := os.Lstat(filepath.Join(ctrl.GitDir, "config.worktree")); err == nil {
				hasWorktreeCfg = true
			}
		}
		if cfgDir != "" && !hasWorktreeCfg {
			if content, err := fsutil.ReadRegularUTF8Bounded(filepath.Join(cfgDir, "config"), maxGitConfigReadBytes); err == nil {
				if val, definitive := parseCoreIgnorecasePureFS(content); definitive {
					return val
				}
			}
		}
	}

	res, err := RunGit(ctx, gitToplevel, "config", "--bool", "--get", "core.ignorecase")
	if err != nil {
		return runtime.GOOS == "windows"
	}
	switch strings.ToLower(strings.TrimSpace(res.Stdout)) {
	case "true":
		return true
	case "false":
		return false
	default:
		return runtime.GOOS == "windows"
	}
}

func formatLiteralPathspec(gitPath string, caseInsensitive bool) string {
	if caseInsensitive {
		return ":(icase,literal)" + gitPath
	}
	return ":(literal)" + gitPath
}

// FormatSubpathScope returns "." for empty or "." repo subpaths, and otherwise
// wraps repoSubpath in a literal Git pathspec (with icase magic when
// caseInsensitive is true).
func FormatSubpathScope(repoSubpath string, caseInsensitive bool) string {
	if repoSubpath == "" || repoSubpath == "." {
		return "."
	}
	return formatLiteralPathspec(repoSubpath, caseInsensitive)
}

// ToRepoRel converts a git-toplevel-relative POSIX path to a repo-relative
// POSIX path under repoSubpath. When caseInsensitive is true, repoSubpath
// prefix matching uses Unicode case-folding (strings.EqualFold) on full
// slash-delimited path segments (UTF-8 byte-length safe).
func ToRepoRel(gitPath, repoSubpath string, caseInsensitive bool) (string, bool) {
	norm := strings.TrimLeft(gitPath, "/")
	for strings.HasPrefix(norm, "./") {
		norm = strings.TrimLeft(norm[2:], "/")
	}
	if repoSubpath == "" {
		return norm, true
	}
	sub := strings.Trim(strings.ReplaceAll(repoSubpath, `\`, "/"), "/")
	for strings.HasPrefix(sub, "./") {
		sub = strings.TrimLeft(sub[2:], "/")
	}
	if sub == "" || sub == "." {
		return norm, true
	}
	if !caseInsensitive {
		prefix := sub + "/"
		if strings.HasPrefix(norm, prefix) {
			return norm[len(prefix):], true
		}
		if norm == sub {
			return ".", true
		}
		return norm, false
	}

	slashIdx := -1
	searchFrom := 0
	for rem := strings.Count(sub, "/") + 1; rem > 0; rem-- {
		rel := strings.IndexByte(norm[searchFrom:], '/')
		if rel < 0 {
			slashIdx = -1
			break
		}
		slashIdx = searchFrom + rel
		searchFrom = slashIdx + 1
	}
	if slashIdx >= 0 {
		if strings.EqualFold(norm[:slashIdx], sub) {
			return norm[slashIdx+1:], true
		}
		return norm, false
	}
	if strings.EqualFold(norm, sub) {
		return ".", true
	}
	return norm, false
}

// GitCmdBudgetBytes returns the safe per-invocation command-line byte budget
// for git subprocesses on the current OS.
func GitCmdBudgetBytes() int {
	if runtime.GOOS == "windows" {
		return windowsGitCmdBudgetBytes
	}
	return unixGitCmdBudgetBytes
}

func estimateCmdBytes(dir string, args []string) int {
	total := 16 + len(dir)
	for _, a := range args {
		total += len(a) + 4
	}
	return total
}

// AppendBoundedExcludePathspecs appends as many `:(exclude,literal)<p>`
// pathspecs from exemptGit as fit within budgetBytes; any omitted exempt paths
// remain safely post-filtered by callers.
func AppendBoundedExcludePathspecs(dir string, baseArgs, exemptGit []string, budgetBytes int) []string {
	args := make([]string, len(baseArgs), len(baseArgs)+len(exemptGit))
	copy(args, baseArgs)
	used := estimateCmdBytes(dir, baseArgs)
	for _, p := range exemptGit {
		spec := ":(exclude,literal)" + p
		cost := len(spec) + 4
		if used+cost > budgetBytes {
			break
		}
		args = append(args, spec)
		used += cost
	}
	return args
}

// ChunkLiteralPathspecs splits literal pathspecs into batches whose estimated
// command-line length fits within budgetBytes (always emitting at least one
// pathspec per batch so progress is guaranteed). When caseInsensitive is true,
// uses `:(icase,literal)` so Git matches paths case-insensitively under
// core.ignorecase = true.
func ChunkLiteralPathspecs(dir string, baseArgs, gitPaths []string, caseInsensitive bool, budgetBytes int) [][]string {
	if len(gitPaths) == 0 {
		return nil
	}
	baseUsed := estimateCmdBytes(dir, baseArgs)
	var batches [][]string
	var cur []string
	used := baseUsed
	for _, p := range gitPaths {
		spec := formatLiteralPathspec(p, caseInsensitive)
		cost := len(spec) + 4
		if len(cur) > 0 && used+cost > budgetBytes {
			batches = append(batches, cur)
			cur = nil
			used = baseUsed
		}
		cur = append(cur, spec)
		used += cost
	}
	if len(cur) > 0 {
		batches = append(batches, cur)
	}
	return batches
}

// DiffChunkAccumulator appends unified-diff chunks in O(total bytes) amortized
// time while avoiding an extra copy for single-chunk diffs. Non-empty chunks
// are separated by '\n' whenever the preceding chunk did not end with '\n'.
type DiffChunkAccumulator struct {
	first      string
	buf        strings.Builder
	usingBuf   bool
	endsWithNL bool
}

// Append appends chunk to the accumulator, inserting a '\n' separator if a
// previous non-empty chunk did not end with '\n'.
func (a *DiffChunkAccumulator) Append(chunk string) {
	if chunk == "" {
		return
	}
	if !a.usingBuf {
		if a.first == "" {
			a.first = chunk
			a.endsWithNL = chunk[len(chunk)-1] == '\n'
			return
		}
		a.buf.Grow(len(a.first) + len(chunk) + 1)
		a.buf.WriteString(a.first)
		a.first = ""
		a.usingBuf = true
	}
	if !a.endsWithNL {
		a.buf.WriteByte('\n')
	}
	a.buf.WriteString(chunk)
	a.endsWithNL = chunk[len(chunk)-1] == '\n'
}

// String returns the concatenated diff output.
func (a *DiffChunkAccumulator) String() string {
	if a.usingBuf {
		return a.buf.String()
	}
	return a.first
}
