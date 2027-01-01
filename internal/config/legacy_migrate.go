package config

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/pelletier/go-toml/v2"
	"github.com/pelletier/go-toml/v2/unstable"

	"github.com/mitchell-abbott/maldrek/v3/internal/fsutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
)

const (
	// LegacyConfigFilename is the pre-v3 shared per-repository configuration filename.
	LegacyConfigFilename = ".stewardkit.toml"
	// LegacyLocalConfigFilename is the pre-v3 gitignored per-developer local override filename.
	LegacyLocalConfigFilename = ".stewardkit.local.toml"
	// LegacySpecialistsRepoDir is the pre-v3 default repo-stored specialists directory.
	LegacySpecialistsRepoDir = ".stewardkit/specialists"
	// LegacyDirName is the pre-v3 config/state directory segment.
	LegacyDirName = "stewardkit"
	// LegacyTOMLRootKey is the pre-v3 TOML root table name.
	LegacyTOMLRootKey = "stewardkit"
	// LegacyRemovedRatchetKey is the deprecated bar key removed in v3.
	LegacyRemovedRatchetKey = "ratchet_no_growth_globs"

	maxLegacyStateCopyBytes int64 = 64 * 1024 * 1024
	maxLegacyStateCopyFiles       = 2048
)

// LegacyMigrationReport summarizes a one-time legacy user config/state migration.
type LegacyMigrationReport struct {
	UserConfigMigrated bool     `json:"user_config_migrated"`
	UserConfigSource   string   `json:"user_config_source,omitempty"`
	UserConfigTarget   string   `json:"user_config_target,omitempty"`
	StateDirMigrated   bool     `json:"state_dir_migrated"`
	StateDirSource     string   `json:"state_dir_source,omitempty"`
	StateDirTarget     string   `json:"state_dir_target,omitempty"`
	Warnings           []string `json:"warnings"`
}

// MarshalJSON serializes LegacyMigrationReport with SetEscapeHTML(false), a
// guaranteed non-nil Warnings slice, and defense-in-depth secret redaction.
func (r LegacyMigrationReport) MarshalJSON() ([]byte, error) {
	type legacyMigrationReportAlias LegacyMigrationReport
	warnings := prescreens.RedactStringSlice(r.Warnings)
	if warnings == nil {
		warnings = []string{}
	}
	return prescreens.MarshalJSONNoEscape(legacyMigrationReportAlias{
		UserConfigMigrated: r.UserConfigMigrated,
		UserConfigSource:   prescreens.RedactSecretsInText(r.UserConfigSource),
		UserConfigTarget:   prescreens.RedactSecretsInText(r.UserConfigTarget),
		StateDirMigrated:   r.StateDirMigrated,
		StateDirSource:     prescreens.RedactSecretsInText(r.StateDirSource),
		StateDirTarget:     prescreens.RedactSecretsInText(r.StateDirTarget),
		Warnings:           warnings,
	})
}

// LegacyUserConfigPath resolves the pre-v3 user-level stewardkit config.toml path.
func LegacyUserConfigPath(opts ResolveOptions) (string, error) {
	base, _, err := resolvePlatformBaseDir(
		opts,
		"APPDATA", []string{"AppData", "Roaming"},
		"XDG_CONFIG_HOME", []string{".config"},
	)
	if err != nil {
		return "", err
	}
	return filepath.Join(base, LegacyDirName, UserConfigFilename), nil
}

// LegacyExternalStateRoot resolves the pre-v3 external state root directory (<stateBase>/stewardkit).
func LegacyExternalStateRoot(opts ResolveOptions) (string, error) {
	base, _, err := resolvePlatformBaseDir(
		opts,
		"LOCALAPPDATA", []string{"AppData", "Local"},
		"XDG_STATE_HOME", []string{".local", "state"},
	)
	if err != nil {
		return "", err
	}
	return filepath.Join(base, LegacyDirName), nil
}

// ExternalStateRoot resolves the current external state root directory (<stateBase>/maldrek).
func ExternalStateRoot(opts ResolveOptions) (string, error) {
	base, err := ExternalStateBase(opts)
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "maldrek"), nil
}

// LookupEnv resolves maldrekKey from env (or os.Getenv when env is nil), preferring
// a non-empty MALDREK_* value and falling back to the corresponding STEWARDKIT_* key.
func LookupEnv(maldrekKey string, env map[string]string) (val string, ok bool) {
	get := func(k string) (string, bool) {
		if env != nil {
			v, exists := env[k]
			return v, exists
		}
		return os.LookupEnv(k)
	}
	if v, exists := get(maldrekKey); exists && v != "" {
		return v, true
	}
	if suffix, hasPrefix := strings.CutPrefix(maldrekKey, "MALDREK_"); hasPrefix {
		legacyKey := "STEWARDKIT_" + suffix
		if v, exists := get(legacyKey); exists && v != "" {
			return v, true
		}
	}
	return "", false
}

// GetEnv resolves maldrekKey from the process environment, preferring non-empty
// MALDREK_* over the corresponding STEWARDKIT_* fallback.
func GetEnv(maldrekKey string) string {
	val, _ := LookupEnv(maldrekKey, nil)
	return val
}

type textEdit struct {
	start int
	end   int
	repl  string
}

func applyTextEdits(src string, edits []textEdit) string {
	if len(edits) == 0 {
		return src
	}
	slices.SortFunc(edits, func(a, b textEdit) int {
		if a.start != b.start {
			return a.start - b.start
		}
		return a.end - b.end
	})
	var b strings.Builder
	b.Grow(len(src))
	cursor := 0
	for _, e := range edits {
		if e.start < cursor || e.end < e.start || e.end > len(src) {
			continue
		}
		b.WriteString(src[cursor:e.start])
		b.WriteString(e.repl)
		cursor = e.end
	}
	b.WriteString(src[cursor:])
	return b.String()
}

// RewriteLegacyTOMLOptions controls optional default-value rewrites alongside
// header/root-key renaming and removed-key stripping.
type RewriteLegacyTOMLOptions struct {
	RewriteRepoDir      bool
	RewriteBlockedGlobs bool
}

// RewriteLegacyTOMLHeaders rewrites legacy [stewardkit] / [stewardkit.*] table
// headers and root-level stewardkit.* dotted keys to maldrek, strips removed
// ratchet_no_growth_globs assignments, and optionally rewrites repo_dir /
// blocked_staged_globs legacy defaults. Validates output via toml.Unmarshal.
func RewriteLegacyTOMLHeaders(raw string, rewriteRepoDefaults bool) (rewritten string, changed bool, err error) {
	return RewriteLegacyTOMLHeadersWithOptions(raw, RewriteLegacyTOMLOptions{
		RewriteRepoDir:      rewriteRepoDefaults,
		RewriteBlockedGlobs: rewriteRepoDefaults,
	})
}

type tomlKeySpan struct {
	path          []string
	firstKey      *unstable.Node
	firstKeyStart int
	lastKeyStart  int
	lastKeyEnd    int
}

func collectTOMLKeySpan(expr *unstable.Node, dst []string) tomlKeySpan {
	dst = dst[:0]
	span := tomlKeySpan{
		path:          dst,
		firstKeyStart: -1,
		lastKeyStart:  -1,
		lastKeyEnd:    -1,
	}
	it := expr.Key()
	for it.Next() {
		k := it.Node()
		if span.firstKey == nil {
			span.firstKey = k
			span.firstKeyStart = int(k.Raw.Offset)
		}
		span.path = append(span.path, string(k.Data))
		span.lastKeyStart = int(k.Raw.Offset)
		span.lastKeyEnd = int(k.Raw.Offset + k.Raw.Length)
	}
	return span
}

func tomlExprBounds(expr *unstable.Node, span tomlKeySpan) (start, end int) {
	start = int(expr.Raw.Offset)
	if span.firstKey != nil && span.firstKeyStart < start {
		start = span.firstKeyStart
	}
	end = int(expr.Raw.Offset + expr.Raw.Length)
	if end < span.lastKeyEnd {
		end = span.lastKeyEnd
	}
	return start, end
}

// RewriteLegacyTOMLHeadersWithOptions rewrites [stewardkit*] headers and
// stewardkit.* dotted keys to maldrek, strips removed ratchet_no_growth_globs
// (both standalone key-value lines and entries inside inline bar = { ... } tables),
// and selectively rewrites specialists.repo_dir and git.blocked_staged_globs.
// Validates result via toml.Unmarshal before returning.
func RewriteLegacyTOMLHeadersWithOptions(raw string, opts RewriteLegacyTOMLOptions) (rewritten string, changed bool, err error) {
	bom, body := SplitUTF8BOM(raw)
	if strings.TrimSpace(body) == "" {
		return raw, false, nil
	}

	var p unstable.Parser
	p.Reset([]byte(body))

	var section []string
	var edits []textEdit

	for p.NextExpression() {
		expr := p.Expression()
		switch expr.Kind {
		case unstable.Table, unstable.ArrayTable:
			span := collectTOMLKeySpan(expr, section)
			section = span.path
			if span.firstKey != nil && string(span.firstKey.Data) == LegacyTOMLRootKey {
				start := span.firstKeyStart
				end := start + int(span.firstKey.Raw.Length)
				if start >= 0 && end <= len(body) {
					edits = append(edits, textEdit{start: start, end: end, repl: "maldrek"})
				}
			}

		case unstable.KeyValue:
			span := collectTOMLKeySpan(expr, nil)
			fullPath := make([]string, 0, len(section)+len(span.path))
			fullPath = append(fullPath, section...)
			fullPath = append(fullPath, span.path...)

			if isRemovedRatchetPath(fullPath) {
				kvStart, kvEnd := tomlExprBounds(expr, span)
				lineStart := lineStartOf(body, kvStart)
				lineEnd := skipTOMLLine(body, kvEnd)
				edits = append(edits, textEdit{start: lineStart, end: lineEnd, repl: ""})
				continue
			}

			if len(section) == 0 && span.firstKey != nil && string(span.firstKey.Data) == LegacyTOMLRootKey {
				start := span.firstKeyStart
				end := start + int(span.firstKey.Raw.Length)
				if start >= 0 && end <= len(body) {
					edits = append(edits, textEdit{start: start, end: end, repl: "maldrek"})
				}
			}

			val := expr.Value()
			if isBarTablePath(fullPath) && val.Kind == unstable.InlineTable {
				valStart, valEnd := tomlKeyValueValSpan(body, expr, span.lastKeyEnd)
				if valStart >= 0 && valEnd >= valStart {
					if repl, removed := rewriteInlineBarTable(body, val); removed {
						edits = append(edits, textEdit{start: valStart, end: valEnd, repl: repl})
					}
				}
				continue
			}

			if opts.RewriteRepoDir && isSpecialistsRepoDirPath(fullPath) {
				if val.Kind == unstable.String && string(val.Data) == LegacySpecialistsRepoDir {
					valStart, valEnd := tomlKeyValueValSpan(body, expr, span.lastKeyEnd)
					if valStart >= 0 && valEnd >= valStart {
						edits = append(edits, textEdit{start: valStart, end: valEnd, repl: tomlStr(DefaultSpecialistsRepoDir)})
					}
				}
			} else if opts.RewriteBlockedGlobs && isBlockedStagedGlobsPath(fullPath) {
				if val.Kind == unstable.Array {
					valStart, valEnd := tomlKeyValueValSpan(body, expr, span.lastKeyEnd)
					if valStart >= 0 && valEnd >= valStart {
						if repl, updated := rewriteBlockedStagedGlobsArray(body, val, valStart, valEnd); updated {
							edits = append(edits, textEdit{start: valStart, end: valEnd, repl: repl})
						}
					}
				}
			}
		}
	}

	if err := p.Error(); err != nil {
		return "", false, wrapConfigError(err, "invalid TOML while rewriting legacy headers: %v", err)
	}

	if len(edits) == 0 {
		return raw, false, nil
	}

	outBody := applyTextEdits(body, edits)
	var check map[string]any
	if err := toml.Unmarshal([]byte(outBody), &check); err != nil {
		return "", false, wrapConfigError(err, "rewritten legacy TOML failed validation: %v", err)
	}
	out := bom + outBody
	return out, out != raw, nil
}

func isRootMatch(seg string) bool {
	return seg == LegacyTOMLRootKey || seg == "maldrek"
}

func hasLegacyTOMLRoot(raw string) bool {
	_, body := SplitUTF8BOM(raw)
	var p unstable.Parser
	p.Reset([]byte(body))
	hasSection := false
	for p.NextExpression() {
		expr := p.Expression()
		switch expr.Kind {
		case unstable.Table, unstable.ArrayTable:
			hasSection = true
			it := expr.Key()
			if it.Next() && string(it.Node().Data) == LegacyTOMLRootKey {
				return true
			}
		case unstable.KeyValue:
			if !hasSection {
				it := expr.Key()
				if it.Next() && string(it.Node().Data) == LegacyTOMLRootKey {
					return true
				}
			}
		}
	}
	return false
}

func isBarTablePath(fullPath []string) bool {
	return len(fullPath) == 2 && isRootMatch(fullPath[0]) && fullPath[1] == "bar"
}

func isRemovedRatchetPath(fullPath []string) bool {
	return len(fullPath) == 3 && isRootMatch(fullPath[0]) && fullPath[1] == "bar" && fullPath[2] == LegacyRemovedRatchetKey
}

func rewriteInlineBarTable(raw string, tableNode *unstable.Node) (string, bool) {
	it := tableNode.Children()
	var kept []string
	removed := false
	for it.Next() {
		child := it.Node()
		if child.Kind != unstable.KeyValue {
			continue
		}
		span := collectTOMLKeySpan(child, nil)
		if len(span.path) == 1 && span.path[0] == LegacyRemovedRatchetKey {
			removed = true
			continue
		}
		start, end := tomlExprBounds(child, span)
		val := child.Value()
		if val != nil && int(val.Raw.Offset+val.Raw.Length) > end {
			end = int(val.Raw.Offset + val.Raw.Length)
		}
		if start >= 0 && end <= len(raw) && end >= start {
			kept = append(kept, strings.TrimSpace(raw[start:end]))
		}
	}
	if !removed {
		return "", false
	}
	if len(kept) == 0 {
		return "{}", true
	}
	return "{ " + strings.Join(kept, ", ") + " }", true
}

func rewriteBlockedStagedGlobsArray(raw string, arrNode *unstable.Node, valStart, valEnd int) (string, bool) {
	arrText := raw[valStart:valEnd]
	var decoded struct {
		X []string `toml:"x"`
	}
	if err := toml.Unmarshal([]byte("x = "+arrText), &decoded); err != nil {
		return arrText, false
	}
	hasOld := slices.Contains(decoded.X, LegacyLocalConfigFilename)
	if !hasOld {
		return arrText, false
	}
	hasNew := slices.Contains(decoded.X, LocalConfigFilename)

	it := arrNode.Children()
	var edits []textEdit
	for it.Next() {
		elem := it.Node()
		if elem.Kind != unstable.String || string(elem.Data) != LegacyLocalConfigFilename {
			continue
		}
		elemStart := int(elem.Raw.Offset)
		elemEnd := elemStart + int(elem.Raw.Length)
		if elemStart < valStart || elemEnd > valEnd {
			continue
		}
		if !hasNew {
			edits = append(edits, textEdit{start: elemStart, end: elemEnd, repl: tomlStr(LocalConfigFilename)})
			continue
		}
		// Deduplicate: remove this element and its adjacent comma.
		remStart := elemStart
		remEnd := elemEnd
		fwd := remEnd
		for fwd < valEnd && (raw[fwd] == ' ' || raw[fwd] == '\t' || raw[fwd] == '\r' || raw[fwd] == '\n') {
			fwd++
		}
		if fwd < valEnd && raw[fwd] == ',' {
			fwd++
			for fwd < valEnd && (raw[fwd] == ' ' || raw[fwd] == '\t') {
				fwd++
			}
			remEnd = fwd
		} else {
			bwd := remStart
			for bwd > valStart && (raw[bwd-1] == ' ' || raw[bwd-1] == '\t' || raw[bwd-1] == '\r' || raw[bwd-1] == '\n') {
				bwd--
			}
			if bwd > valStart && raw[bwd-1] == ',' {
				remStart = bwd - 1
			}
		}
		edits = append(edits, textEdit{start: remStart, end: remEnd, repl: ""})
	}
	if len(edits) == 0 {
		return arrText, false
	}
	// Apply edits relative to valStart on arrText.
	relEdits := make([]textEdit, len(edits))
	for i, e := range edits {
		relEdits[i] = textEdit{start: e.start - valStart, end: e.end - valStart, repl: e.repl}
	}
	out := applyTextEdits(arrText, relEdits)
	return out, out != arrText
}

func isSpecialistsRepoDirPath(fullPath []string) bool {
	return len(fullPath) == 3 && isRootMatch(fullPath[0]) && fullPath[1] == "specialists" && fullPath[2] == "repo_dir"
}

func isBlockedStagedGlobsPath(fullPath []string) bool {
	return len(fullPath) == 3 && isRootMatch(fullPath[0]) && fullPath[1] == "git" && fullPath[2] == "blocked_staged_globs"
}

// MigrateLegacyUserState migrates legacy ~/.config/stewardkit/config.toml to
// ~/.config/maldrek/config.toml and <stateBase>/stewardkit to <stateBase>/maldrek.
// It never clobbers existing maldrek targets, never creates directories when no
// legacy source exists, rejects symlinks, and honors dryRun/HomeDir/Env/Platform.
func MigrateLegacyUserState(opts ResolveOptions, dryRun bool) (LegacyMigrationReport, error) {
	var report LegacyMigrationReport

	if err := migrateLegacyUserConfig(opts, dryRun, &report); err != nil {
		return report, err
	}
	if err := migrateLegacyStateDir(opts, dryRun, &report); err != nil {
		return report, err
	}
	return report, nil
}

func migrateLegacyUserConfig(opts ResolveOptions, dryRun bool, report *LegacyMigrationReport) error {
	legacyPath, err := LegacyUserConfigPath(opts)
	if err != nil {
		return err
	}
	targetPath, err := UserConfigPath(opts)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(targetPath); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return wrapConfigError(err, "unable to inspect user config target %s: %v", targetPath, err)
	}

	legacyInfo, err := os.Lstat(legacyPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return wrapConfigError(err, "unable to inspect legacy user config %s: %v", legacyPath, err)
	}
	isLink, err := fsutil.IsSymlinkOrJunction(legacyPath)
	if err != nil {
		return wrapConfigError(err, "unable to inspect legacy user config %s: %v", legacyPath, err)
	}
	if isLink {
		return newConfigError("refusing to migrate symlinked legacy user config: %s", legacyPath)
	}
	if !legacyInfo.Mode().IsRegular() {
		return newConfigError("legacy user config is not a regular file: %s", legacyPath)
	}

	raw, err := fsutil.ReadRegularUTF8Bounded(legacyPath, MaxConfigBytes)
	if err != nil {
		return wrapConfigError(err, "unable to read legacy user config %s: %v", legacyPath, err)
	}
	rewritten, _, err := RewriteLegacyTOMLHeadersWithOptions(raw, RewriteLegacyTOMLOptions{
		RewriteRepoDir:      false,
		RewriteBlockedGlobs: true,
	})
	if err != nil {
		return err
	}
	if _, err := parseUserConfigTOML(rewritten, legacyPath); err != nil {
		return err
	}

	if !dryRun {
		if err := os.MkdirAll(filepath.Dir(targetPath), 0o700); err != nil {
			return wrapConfigError(err, "unable to create user config directory %s: %v", filepath.Dir(targetPath), err)
		}
		if err := fsutil.WriteFileAtomic(targetPath, []byte(rewritten), 0o600); err != nil {
			return wrapConfigError(err, "unable to write migrated user config %s: %v", targetPath, err)
		}
	}

	report.UserConfigMigrated = true
	report.UserConfigSource = legacyPath
	report.UserConfigTarget = targetPath
	return nil
}

func migrateLegacyStateDir(opts ResolveOptions, dryRun bool, report *LegacyMigrationReport) error {
	legacyRoot, err := LegacyExternalStateRoot(opts)
	if err != nil {
		return err
	}
	targetRoot, err := ExternalStateRoot(opts)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(targetRoot); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return wrapConfigError(err, "unable to inspect external state target %s: %v", targetRoot, err)
	}

	legacyInfo, err := os.Lstat(legacyRoot)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return wrapConfigError(err, "unable to inspect legacy external state %s: %v", legacyRoot, err)
	}
	isLink, err := fsutil.IsSymlinkOrJunction(legacyRoot)
	if err != nil {
		return wrapConfigError(err, "unable to inspect legacy external state %s: %v", legacyRoot, err)
	}
	if isLink {
		return newConfigError("refusing to migrate symlinked legacy external state directory: %s", legacyRoot)
	}
	if !legacyInfo.IsDir() {
		return newConfigError("legacy external state path is not a directory: %s", legacyRoot)
	}

	if !dryRun {
		if err := os.Rename(legacyRoot, targetRoot); err != nil {
			if !errors.Is(err, syscall.EXDEV) {
				return wrapConfigError(err, "unable to migrate external state %s -> %s: %v", legacyRoot, targetRoot, err)
			}
			targetParent := filepath.Dir(targetRoot)
			if mkErr := os.MkdirAll(targetParent, 0o700); mkErr != nil {
				return wrapConfigError(mkErr, "unable to create external state parent %s: %v", targetParent, mkErr)
			}
			stageDir, stageErr := os.MkdirTemp(targetParent, ".maldrek-state-stage-*")
			if stageErr != nil {
				return wrapConfigError(stageErr, "unable to create external state staging directory in %s: %v", targetParent, stageErr)
			}
			skipped, copyErr := copyDirBounded(legacyRoot, stageDir, maxLegacyStateCopyBytes, maxLegacyStateCopyFiles)
			if copyErr != nil {
				_ = fsutil.RemoveDirNoFollow(stageDir)
				return copyErr
			}
			if renErr := os.Rename(stageDir, targetRoot); renErr != nil {
				_ = fsutil.RemoveDirNoFollow(stageDir)
				return wrapConfigError(renErr, "unable to finalize migrated external state %s -> %s: %v", stageDir, targetRoot, renErr)
			}
			if skipped > 0 {
				report.Warnings = append(report.Warnings, fmt.Sprintf("skipped %d symlink(s) while copying legacy state directory %s", skipped, legacyRoot))
			}
			if remErr := fsutil.RemoveDirNoFollow(legacyRoot); remErr != nil {
				report.Warnings = append(report.Warnings, fmt.Sprintf("copied legacy state to %s but failed to remove %s: %v", targetRoot, legacyRoot, remErr))
			}
		}
	}

	report.StateDirMigrated = true
	report.StateDirSource = legacyRoot
	report.StateDirTarget = targetRoot
	return nil
}

func copyDirBounded(srcDir, dstDir string, maxBytes int64, maxFiles int) (skippedSymlinks int, err error) {
	var totalBytes int64
	var totalFiles int

	err = filepath.WalkDir(srcDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if fsutil.IsDirEntrySymlinkOrJunction(d) {
			skippedSymlinks++
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, relErr := filepath.Rel(srcDir, path)
		if relErr != nil {
			return relErr
		}
		target := filepath.Join(dstDir, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		totalFiles++
		if totalFiles > maxFiles {
			return newConfigError("legacy state migration exceeded max file count (%d)", maxFiles)
		}
		info, statErr := d.Info()
		if statErr != nil {
			return statErr
		}
		totalBytes += info.Size()
		if totalBytes > maxBytes {
			return newConfigError("legacy state migration exceeded max byte cap (%d bytes)", maxBytes)
		}
		return copyRegularFile(path, target, info.Mode().Perm())
	})
	if err != nil {
		_ = fsutil.RemoveDirNoFollow(dstDir)
		return skippedSymlinks, err
	}
	return skippedSymlinks, nil
}

func copyRegularFile(src, dst string, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}
