package installer

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/fsutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
)

func gitignoreHasEntry(text, entry string) bool {
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	for _, rawLine := range strings.Split(normalized, "\n") {
		if _, _, ok := matchGitignoreEntryLine(rawLine, entry); ok {
			return true
		}
	}
	return false
}

func matchGitignoreEntryLine(rawLine, entry string) (indent, prefix string, ok bool) {
	trimmedRight := strings.TrimRight(rawLine, " \t")
	trimmed := strings.TrimLeft(trimmedRight, " \t")
	if trimmed == "" || strings.HasPrefix(trimmed, "#") {
		return "", "", false
	}
	indent = trimmedRight[:len(trimmedRight)-len(trimmed)]
	switch trimmed {
	case entry:
		return indent, "", true
	case "/" + entry:
		return indent, "/", true
	case "./" + entry:
		return indent, "./", true
	default:
		return "", "", false
	}
}

func rewriteLegacyStewardKitComment(rawLine string) (string, bool) {
	trimmedLeft := strings.TrimLeft(rawLine, " \t")
	if !strings.HasPrefix(trimmedLeft, "#") {
		return rawLine, false
	}
	updated := strings.ReplaceAll(rawLine, "StewardKit", "Maldrek")
	updated = strings.ReplaceAll(updated, "stewardkit", "maldrek")
	return updated, updated != rawLine
}

func hasLegacyStewardKitCommentLine(text string) bool {
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	for _, rawLine := range strings.Split(normalized, "\n") {
		if _, changed := rewriteLegacyStewardKitComment(rawLine); changed {
			return true
		}
	}
	return false
}

// HasLegacyGitignoreEntries reports whether `<repoRoot>/.gitignore` is a
// regular contained file containing a legacy `.stewardkit.local.toml` entry.
func HasLegacyGitignoreEntries(repoRoot string) bool {
	raw, err := fsutil.ReadRegularUTF8InRoot(repoRoot, ".gitignore", MaxManagedFileBytes)
	if err != nil {
		return false
	}
	return gitignoreHasEntry(raw, config.LegacyLocalConfigFilename)
}

// HasLegacyGitattributesComments reports whether `<repoRoot>/.gitattributes`
// is a regular contained file containing a `# StewardKit` or `# stewardkit`
// comment line.
func HasLegacyGitattributesComments(repoRoot string) bool {
	raw, err := fsutil.ReadRegularUTF8InRoot(repoRoot, ".gitattributes", MaxManagedFileBytes)
	if err != nil {
		return false
	}
	return hasLegacyStewardKitCommentLine(raw)
}

// UpdateGitignoreFile idempotently appends `.maldrek.local.toml` to `<root>/.gitignore`.
// Returns "created", "updated", or "unchanged".
func UpdateGitignoreFile(root string, dryRun bool) (string, error) {
	rootExists, err := dirExists(root)
	if err != nil {
		return "", err
	}

	if rootExists {
		giPath, err := fsutil.EnsureContained(root, ".gitignore")
		if err != nil {
			return "", &config.ConfigError{Msg: err.Error(), Err: err}
		}
		info, lerr := os.Lstat(giPath)
		if lerr == nil {
			if !info.Mode().IsRegular() {
				return "", &config.ConfigError{Msg: fmt.Sprintf(".gitignore must be a regular file: %s", giPath)}
			}
			existing, rerr := fsutil.ReadRegularUTF8InRoot(root, ".gitignore", MaxManagedFileBytes)
			if rerr != nil {
				return "", &config.ConfigError{Msg: rerr.Error(), Err: rerr}
			}
			if gitignoreHasEntry(existing, config.LocalConfigFilename) {
				return "unchanged", nil
			}
			eol := "\n"
			if strings.Contains(existing, "\r\n") {
				eol = "\r\n"
			}
			var updated string
			switch {
			case existing == "":
				updated = config.LocalConfigFilename + eol
			case strings.HasSuffix(existing, "\r\n") || strings.HasSuffix(existing, "\n"):
				updated = existing + config.LocalConfigFilename + eol
			default:
				updated = existing + eol + config.LocalConfigFilename + eol
			}
			if !dryRun {
				if err := fsutil.WriteFileAtomicInRoot(root, ".gitignore", []byte(updated), 0); err != nil {
					return "", &config.ConfigError{Msg: err.Error(), Err: err}
				}
			}
			return "updated", nil
		} else if !errors.Is(lerr, os.ErrNotExist) {
			return "", &config.ConfigError{Msg: lerr.Error(), Err: lerr}
		}
	}

	if !dryRun {
		if err := os.MkdirAll(root, 0o755); err != nil {
			return "", &config.ConfigError{Msg: err.Error(), Err: err}
		}
		if err := fsutil.WriteFileAtomicInRoot(root, ".gitignore", []byte(config.LocalConfigFilename+"\n"), 0); err != nil {
			return "", &config.ConfigError{Msg: err.Error(), Err: err}
		}
	}
	return "created", nil
}

// FormatGitattributesPattern validates a `.gitattributes` path pattern (rejecting
// CR, LF, and NUL) and double-quotes it when it contains whitespace.
func FormatGitattributesPattern(pattern string) (string, error) {
	if strings.ContainsAny(pattern, "\r\n\x00") {
		return "", &config.ConfigError{
			Msg: fmt.Sprintf(".gitattributes pattern must not contain CR, LF, or NUL (got %q)", prescreens.RedactSecretsInText(pattern)),
		}
	}
	if strings.ContainsAny(pattern, " \t") {
		return `"` + pattern + `"`, nil
	}
	return pattern, nil
}

func stripPatternAnchor(p string) string {
	p = strings.TrimPrefix(p, "./")
	return strings.TrimPrefix(p, "/")
}

// GitattributesHasEntry reports whether text already defines a `merge`, `-merge`,
// `!merge`, or `merge=...` attribute rule for pattern.
func GitattributesHasEntry(text, pattern string) bool {
	target := stripPatternAnchor(pattern)
	quoted := `"` + pattern + `"`
	for _, rawLine := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		var linePattern string
		var attrs []string
		if strings.HasPrefix(line, quoted+" ") || strings.HasPrefix(line, quoted+"\t") {
			linePattern = pattern
			attrs = strings.Fields(line[len(quoted):])
		} else {
			fields := strings.Fields(line)
			if len(fields) < 2 {
				continue
			}
			linePattern = fields[0]
			attrs = fields[1:]
		}
		if stripPatternAnchor(linePattern) == target {
			for _, tok := range attrs {
				if tok == "merge" || tok == "-merge" || tok == "!merge" || strings.HasPrefix(tok, "merge=") {
					return true
				}
			}
		}
	}
	return false
}

// UpdateGitattributesFile idempotently adds `<nitsDir>/*.md merge=union` to `<root>/.gitattributes`.
// Returns "created", "updated", "unchanged", or "skipped" (when nitsDir is empty).
func UpdateGitattributesFile(root, nitsDir string, dryRun bool) (string, error) {
	if nitsDir == "" {
		return "skipped", nil
	}
	pattern := nitsDir + "/*.md"
	formatted, err := FormatGitattributesPattern(pattern)
	if err != nil {
		return "", err
	}
	entry := formatted + " merge=union"

	rootExists, err := dirExists(root)
	if err != nil {
		return "", err
	}

	if rootExists {
		gaPath, err := fsutil.EnsureContained(root, ".gitattributes")
		if err != nil {
			return "", &config.ConfigError{Msg: err.Error(), Err: err}
		}
		info, lerr := os.Lstat(gaPath)
		if lerr == nil {
			if !info.Mode().IsRegular() {
				return "", &config.ConfigError{Msg: fmt.Sprintf(".gitattributes must be a regular file: %s", gaPath)}
			}
			existing, rerr := fsutil.ReadRegularUTF8InRoot(root, ".gitattributes", MaxManagedFileBytes)
			if rerr != nil {
				return "", &config.ConfigError{Msg: rerr.Error(), Err: rerr}
			}
			if GitattributesHasEntry(existing, pattern) {
				return "unchanged", nil
			}
			eol := "\n"
			if strings.Contains(existing, "\r\n") {
				eol = "\r\n"
			}
			var updated string
			switch {
			case existing == "":
				updated = entry + eol
			case strings.HasSuffix(existing, "\r\n") || strings.HasSuffix(existing, "\n"):
				updated = existing + entry + eol
			default:
				updated = existing + eol + entry + eol
			}
			if !dryRun {
				if err := fsutil.WriteFileAtomicInRoot(root, ".gitattributes", []byte(updated), 0); err != nil {
					return "", &config.ConfigError{Msg: err.Error(), Err: err}
				}
			}
			return "updated", nil
		} else if !errors.Is(lerr, os.ErrNotExist) {
			return "", &config.ConfigError{Msg: lerr.Error(), Err: lerr}
		}
	}

	if !dryRun {
		if err := os.MkdirAll(root, 0o755); err != nil {
			return "", &config.ConfigError{Msg: err.Error(), Err: err}
		}
		if err := fsutil.WriteFileAtomicInRoot(root, ".gitattributes", []byte(entry+"\n"), 0); err != nil {
			return "", &config.ConfigError{Msg: err.Error(), Err: err}
		}
	}
	return "created", nil
}
