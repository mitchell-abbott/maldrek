package installer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/fsutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/harnesses"
	"github.com/mitchell-abbott/maldrek/v3/internal/markers"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
	"github.com/mitchell-abbott/maldrek/v3/internal/scaffoldci"
	"github.com/mitchell-abbott/maldrek/v3/internal/templates"
)

// LegacyRepoMigrationAction records one repository-level v2 -> v3 migration action
// performed (or planned under check/dryRun) by MigrateLegacyRepo.
type LegacyRepoMigrationAction struct {
	Source string `json:"source"`
	Target string `json:"target,omitempty"`
	Action string `json:"action"` // "migrated", "updated", "drift", "would_migrate"
	Detail string `json:"detail"`
}

// MarshalJSON serializes LegacyRepoMigrationAction with SetEscapeHTML(false)
// and mandatory defense-in-depth secret redaction across string fields.
func (a LegacyRepoMigrationAction) MarshalJSON() ([]byte, error) {
	type legacyRepoMigrationActionAlias LegacyRepoMigrationAction
	out := legacyRepoMigrationActionAlias(a)
	out.Source = prescreens.RedactSecretsInText(out.Source)
	out.Target = prescreens.RedactSecretsInText(out.Target)
	out.Action = prescreens.RedactSecretsInText(out.Action)
	out.Detail = prescreens.RedactSecretsInText(out.Detail)
	return prescreens.MarshalJSONNoEscape(out)
}

var legacyRenamedArtifacts = []struct {
	source       string
	target       string
	rewriteHooks bool
}{
	{
		source: ".github/instructions/stewardkit.instructions.md",
		target: ".github/instructions/maldrek.instructions.md",
	},
	{
		source: ".cursor/rules/stewardkit.mdc",
		target: ".cursor/rules/maldrek.mdc",
	},
	{
		source:       ".github/hooks/stewardkit.json",
		target:       ".github/hooks/maldrek.json",
		rewriteHooks: true,
	},
	{
		source:       ".kiro/hooks/stewardkit.json",
		target:       ".kiro/hooks/maldrek.json",
		rewriteHooks: true,
	},
}

// MigrateLegacyRepo upgrades legacy v2 StewardKit repository files to v3 Maldrek
// names and markers in-place, preserving user content, specialist bodies, and
// generated_at frontmatter timestamps byte-for-byte. All paths are checked with
// fsutil.EnsureContained, reject symlinks, and write atomically.
func MigrateLegacyRepo(ctx context.Context, repoRoot string, check, dryRun bool) ([]LegacyRepoMigrationAction, *config.Config, error) {
	actions, cfg, _, err := migrateLegacyRepoInternal(ctx, repoRoot, check, dryRun, nil)
	return actions, cfg, err
}

func migrateLegacyRepoInternal(ctx context.Context, repoRoot string, check, dryRun bool, existingCfg *config.Config) ([]LegacyRepoMigrationAction, *config.Config, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	root, err := resolveRepoRoot(repoRoot)
	if err != nil {
		return nil, nil, "", err
	}
	exists, err := dirExists(root)
	if err != nil {
		return nil, nil, "", err
	}
	if !exists {
		return nil, nil, "", nil
	}

	var actions []LegacyRepoMigrationAction
	var migratedCfg *config.Config
	var migratedTOML string

	// 1. .stewardkit.toml -> .maldrek.toml (or in-place legacy rewrite / coexistence warning)
	cfgAction, cfg, rewrittenTOML, err := migrateLegacyProjectConfig(root, check, dryRun)
	if err != nil {
		return actions, nil, "", err
	}
	if cfgAction != nil {
		actions = append(actions, *cfgAction)
		if cfg != nil {
			migratedCfg = cfg
			migratedTOML = rewrittenTOML
		}
	}

	// 2. .stewardkit.local.toml -> .maldrek.local.toml (header-only, 0o600, no clobber)
	localAction, err := migrateLegacyLocalConfig(root, check, dryRun)
	if err != nil {
		return actions, migratedCfg, migratedTOML, err
	}
	if localAction != nil {
		actions = append(actions, *localAction)
	}

	cfgForMarkers := existingCfg
	if migratedCfg != nil {
		cfgForMarkers = migratedCfg
	} else if cfgForMarkers == nil {
		if loaded, lerr := config.Load(ctx, root, config.LoadOptions{DisableLocal: true, DisableUser: true}); lerr == nil {
			cfgForMarkers = loaded
		}
	}

	// 3. .stewardkit/specialists/<domain>/SKILL.md -> .maldrek/specialists/<domain>/SKILL.md
	//    + in-place frontmatter rewrite across configured cfg.Specialists.RepoDir.
	specActions, err := migrateLegacyRepoSpecialists(root, check, dryRun, cfgForMarkers)
	if err != nil {
		return actions, migratedCfg, migratedTOML, err
	}
	actions = append(actions, specActions...)

	// 4. .gitignore: append .maldrek.local.toml if .stewardkit.local.toml is present without it.
	giAction, err := migrateLegacyGitignore(root, check, dryRun)
	if err != nil {
		return actions, migratedCfg, migratedTOML, err
	}
	if giAction != nil {
		actions = append(actions, *giAction)
	}

	// 5. Tracked CI workflow: .github/workflows/stewardkit-ci.yml -> maldrek-ci.yml
	ciAction, err := migrateLegacyCIWorkflow(root, check, dryRun, cfgForMarkers)
	if err != nil {
		return actions, migratedCfg, migratedTOML, err
	}
	if ciAction != nil {
		actions = append(actions, *ciAction)
	}

	// 6. .pre-commit-config.yaml AST migration (go.yaml.in/yaml/v4)
	pcAction, err := migrateLegacyPreCommitConfig(root, check, dryRun)
	if err != nil {
		return actions, migratedCfg, migratedTOML, err
	}
	if pcAction != nil {
		actions = append(actions, *pcAction)
	}

	// 7. Legacy renamed instructions/rules/hooks artifacts + .cursor/rules/maldrek.mdc refresh.
	artActions, err := migrateLegacyArtifacts(root, check, dryRun, cfgForMarkers)
	if err != nil {
		return actions, migratedCfg, migratedTOML, err
	}
	actions = append(actions, artActions...)

	// 8. Legacy rule marker swaps + managed block re-render.
	markerActions, err := migrateLegacyRuleMarkers(root, check, dryRun, cfgForMarkers)
	if err != nil {
		return actions, migratedCfg, migratedTOML, err
	}
	actions = append(actions, markerActions...)

	return actions, migratedCfg, migratedTOML, nil
}

func plannedAction(check, dryRun bool, mutAction string) string {
	if check {
		return "drift"
	}
	if dryRun {
		return "would_migrate"
	}
	return mutAction
}

func warningOrDrift(check bool) string {
	if check {
		return "drift"
	}
	return "warning"
}

func checkRegularNoSymlink(root, relPath string) (absPath string, exists bool, err error) {
	absPath, err = fsutil.EnsureContained(root, relPath)
	if err != nil {
		return "", false, &config.ConfigError{Msg: err.Error(), Err: err}
	}
	fi, lerr := os.Lstat(absPath)
	if lerr != nil {
		if errors.Is(lerr, os.ErrNotExist) {
			return absPath, false, nil
		}
		return "", false, &config.ConfigError{Msg: lerr.Error(), Err: lerr}
	}
	isLink, serr := fsutil.IsSymlinkOrJunction(absPath)
	if serr != nil {
		return "", false, &config.ConfigError{Msg: serr.Error(), Err: serr}
	}
	if isLink {
		return "", false, &config.ConfigError{Msg: fmt.Sprintf("refusing to migrate symlink: %s", relPath)}
	}
	if !fi.Mode().IsRegular() {
		return "", false, &config.ConfigError{Msg: fmt.Sprintf("legacy migration path is not a regular file: %s", relPath)}
	}
	return absPath, true, nil
}

func migrateLegacyProjectConfig(root string, check, dryRun bool) (*LegacyRepoMigrationAction, *config.Config, string, error) {
	targetAbs, targetExists, err := checkRegularNoSymlink(root, config.ConfigFilename)
	if err != nil {
		return nil, nil, "", err
	}
	legacyAbs, legacyExists, err := checkRegularNoSymlink(root, config.LegacyConfigFilename)
	if err != nil {
		return nil, nil, "", err
	}

	if targetExists {
		if legacyExists {
			return &LegacyRepoMigrationAction{
				Source: config.LegacyConfigFilename,
				Target: config.ConfigFilename,
				Action: warningOrDrift(check),
				Detail: "both .stewardkit.toml and .maldrek.toml exist; kept .maldrek.toml without overwriting — remove .stewardkit.toml once verified",
			}, nil, "", nil
		}
		raw, err := fsutil.ReadRegularUTF8InRoot(root, config.ConfigFilename, config.MaxConfigBytes)
		if err != nil {
			return nil, nil, "", &config.ConfigError{Msg: err.Error(), Err: err}
		}
		rewritten, changed, err := config.RewriteLegacyTOMLHeaders(raw, true)
		if err != nil {
			return nil, nil, "", err
		}
		if !changed {
			return nil, nil, "", nil
		}
		parsedCfg, err := config.ParseProjectConfigTOML(rewritten, targetAbs)
		if err != nil {
			return nil, nil, "", err
		}
		if !check && !dryRun {
			if err := fsutil.WriteFileAtomicInRoot(root, config.ConfigFilename, []byte(rewritten), 0); err != nil {
				return nil, nil, "", &config.ConfigError{Msg: err.Error(), Err: err}
			}
		}
		return &LegacyRepoMigrationAction{
			Source: config.ConfigFilename,
			Target: config.ConfigFilename,
			Action: plannedAction(check, dryRun, "updated"),
			Detail: "rewrote legacy stewardkit TOML headers/values in .maldrek.toml",
		}, parsedCfg, rewritten, nil
	}

	if !legacyExists {
		return nil, nil, "", nil
	}

	raw, err := fsutil.ReadRegularUTF8InRoot(root, config.LegacyConfigFilename, config.MaxConfigBytes)
	if err != nil {
		return nil, nil, "", &config.ConfigError{Msg: err.Error(), Err: err}
	}
	rewritten, _, err := config.RewriteLegacyTOMLHeaders(raw, true)
	if err != nil {
		return nil, nil, "", err
	}
	parsedCfg, err := config.ParseProjectConfigTOML(rewritten, targetAbs)
	if err != nil {
		return nil, nil, "", err
	}

	if !check && !dryRun {
		if err := fsutil.WriteFileAtomicInRoot(root, config.ConfigFilename, []byte(rewritten), 0); err != nil {
			return nil, nil, "", &config.ConfigError{Msg: err.Error(), Err: err}
		}
		if err := os.Remove(legacyAbs); err != nil {
			return nil, nil, "", &config.ConfigError{Msg: err.Error(), Err: err}
		}
	}

	return &LegacyRepoMigrationAction{
		Source: config.LegacyConfigFilename,
		Target: config.ConfigFilename,
		Action: plannedAction(check, dryRun, "migrated"),
		Detail: "migrated legacy .stewardkit.toml to .maldrek.toml",
	}, parsedCfg, rewritten, nil
}

func migrateLegacyLocalConfig(root string, check, dryRun bool) (*LegacyRepoMigrationAction, error) {
	targetAbs, targetExists, err := checkRegularNoSymlink(root, config.LocalConfigFilename)
	if err != nil {
		return nil, err
	}
	legacyAbs, legacyExists, err := checkRegularNoSymlink(root, config.LegacyLocalConfigFilename)
	if err != nil {
		return nil, err
	}

	if targetExists {
		if legacyExists {
			return &LegacyRepoMigrationAction{
				Source: config.LegacyLocalConfigFilename,
				Target: config.LocalConfigFilename,
				Action: warningOrDrift(check),
				Detail: "both .stewardkit.local.toml and .maldrek.local.toml exist; kept .maldrek.local.toml without overwriting — remove .stewardkit.local.toml once verified",
			}, nil
		}
		raw, err := fsutil.ReadRegularUTF8InRoot(root, config.LocalConfigFilename, config.MaxConfigBytes)
		if err != nil {
			return nil, &config.ConfigError{Msg: err.Error(), Err: err}
		}
		rewritten, changed, err := config.RewriteLegacyTOMLHeaders(raw, false)
		if err != nil {
			return nil, err
		}
		if !changed {
			return nil, nil
		}
		if _, err := config.ValidateLocalConfigTOML(rewritten, targetAbs); err != nil {
			return nil, err
		}
		if !check && !dryRun {
			if err := fsutil.WriteFileAtomicInRoot(root, config.LocalConfigFilename, []byte(rewritten), 0o600); err != nil {
				return nil, &config.ConfigError{Msg: err.Error(), Err: err}
			}
		}
		return &LegacyRepoMigrationAction{
			Source: config.LocalConfigFilename,
			Target: config.LocalConfigFilename,
			Action: plannedAction(check, dryRun, "updated"),
			Detail: "rewrote legacy stewardkit TOML headers in .maldrek.local.toml",
		}, nil
	}

	if !legacyExists {
		return nil, nil
	}

	raw, err := fsutil.ReadRegularUTF8InRoot(root, config.LegacyLocalConfigFilename, config.MaxConfigBytes)
	if err != nil {
		return nil, &config.ConfigError{Msg: err.Error(), Err: err}
	}
	rewritten, _, err := config.RewriteLegacyTOMLHeaders(raw, false)
	if err != nil {
		return nil, err
	}
	if _, err := config.ValidateLocalConfigTOML(rewritten, targetAbs); err != nil {
		return nil, err
	}

	if !check && !dryRun {
		if err := fsutil.WriteFileAtomicInRoot(root, config.LocalConfigFilename, []byte(rewritten), 0o600); err != nil {
			return nil, &config.ConfigError{Msg: err.Error(), Err: err}
		}
		if err := os.Remove(legacyAbs); err != nil {
			return nil, &config.ConfigError{Msg: err.Error(), Err: err}
		}
	}

	return &LegacyRepoMigrationAction{
		Source: config.LegacyLocalConfigFilename,
		Target: config.LocalConfigFilename,
		Action: plannedAction(check, dryRun, "migrated"),
		Detail: "migrated legacy .stewardkit.local.toml to .maldrek.local.toml (header-only)",
	}, nil
}

func migrateLegacyRepoSpecialists(root string, check, dryRun bool, cfg *config.Config) ([]LegacyRepoMigrationAction, error) {
	var actions []LegacyRepoMigrationAction

	// First move .stewardkit/specialists/<domain>/SKILL.md -> .maldrek/specialists/<domain>/SKILL.md
	legacyDirAbs, err := fsutil.EnsureContained(root, config.LegacySpecialistsRepoDir)
	if err != nil {
		return nil, &config.ConfigError{Msg: err.Error(), Err: err}
	}
	if info, lerr := os.Lstat(legacyDirAbs); lerr == nil {
		isLink, serr := fsutil.IsSymlinkOrJunction(legacyDirAbs)
		if serr != nil {
			return nil, &config.ConfigError{Msg: serr.Error(), Err: serr}
		}
		if isLink {
			return nil, &config.ConfigError{Msg: fmt.Sprintf("refusing to migrate symlinked directory: %s", config.LegacySpecialistsRepoDir)}
		}
		if info.IsDir() {
			entries, err := os.ReadDir(legacyDirAbs)
			if err != nil {
				return nil, &config.ConfigError{Msg: err.Error(), Err: err}
			}
			slices.SortFunc(entries, func(a, b os.DirEntry) int {
				return strings.Compare(a.Name(), b.Name())
			})
			for _, entry := range entries {
				domain := entry.Name()
				if !entry.IsDir() {
					continue
				}
				domainRel := filepath.ToSlash(filepath.Join(config.LegacySpecialistsRepoDir, domain))
				domainAbs, derr := fsutil.EnsureContained(root, domainRel)
				if derr != nil {
					return actions, &config.ConfigError{Msg: derr.Error(), Err: derr}
				}
				dLink, dserr := fsutil.IsSymlinkOrJunction(domainAbs)
				if dserr != nil {
					return actions, &config.ConfigError{Msg: dserr.Error(), Err: dserr}
				}
				if dLink {
					return actions, &config.ConfigError{Msg: fmt.Sprintf("refusing to migrate symlinked specialist directory: %s", domainRel)}
				}

				srcRel := filepath.ToSlash(filepath.Join(config.LegacySpecialistsRepoDir, domain, "SKILL.md"))
				dstRel := filepath.ToSlash(filepath.Join(config.DefaultSpecialistsRepoDir, domain, "SKILL.md"))

				_, dstExists, err := checkRegularNoSymlink(root, dstRel)
				if err != nil {
					return actions, err
				}
				srcAbs, srcExists, err := checkRegularNoSymlink(root, srcRel)
				if err != nil {
					return actions, err
				}
				if !srcExists {
					continue
				}
				if dstExists {
					actions = append(actions, LegacyRepoMigrationAction{
						Source: srcRel,
						Target: dstRel,
						Action: warningOrDrift(check),
						Detail: fmt.Sprintf("both %s and %s exist; kept target without overwriting", srcRel, dstRel),
					})
					continue
				}

				raw, err := fsutil.ReadRegularUTF8InRoot(root, srcRel, MaxManagedFileBytes)
				if err != nil {
					return actions, &config.ConfigError{Msg: err.Error(), Err: err}
				}
				rewritten := rewriteSpecialistFrontmatter(raw)

				if !check && !dryRun {
					if err := fsutil.WriteFileAtomicInRoot(root, dstRel, []byte(rewritten), 0); err != nil {
						return actions, &config.ConfigError{Msg: err.Error(), Err: err}
					}
					if err := os.Remove(srcAbs); err != nil {
						return actions, &config.ConfigError{Msg: err.Error(), Err: err}
					}
					removeDirIfEmpty(domainAbs)
				}

				actions = append(actions, LegacyRepoMigrationAction{
					Source: srcRel,
					Target: dstRel,
					Action: plannedAction(check, dryRun, "migrated"),
					Detail: "migrated legacy tailored specialist SKILL.md (body and generated_at preserved)",
				})
			}
			if !check && !dryRun {
				removeDirIfEmpty(legacyDirAbs)
				removeDirIfEmpty(filepath.Dir(legacyDirAbs))
			}
		}
	} else if !errors.Is(lerr, os.ErrNotExist) {
		return nil, &config.ConfigError{Msg: lerr.Error(), Err: lerr}
	}

	// Second: scan configured cfg.Specialists.RepoDir (including custom repo_dir or already-moved
	// .maldrek/specialists) and rewrite any remaining stewardkit frontmatter lines in-place.
	scanDirs := []string{config.DefaultSpecialistsRepoDir}
	if cfg != nil {
		if rd := strings.TrimSpace(cfg.Specialists.RepoDir); rd != "" {
			cleanRD := filepath.ToSlash(filepath.Clean(rd))
			if !slices.Contains(scanDirs, cleanRD) {
				scanDirs = append(scanDirs, cleanRD)
			}
		}
	}
	for _, relDir := range scanDirs {
		dirAbs, derr := fsutil.EnsureContained(root, relDir)
		if derr != nil {
			continue
		}
		info, lerr := os.Lstat(dirAbs)
		if lerr != nil || !info.IsDir() {
			continue
		}
		isLink, serr := fsutil.IsSymlinkOrJunction(dirAbs)
		if serr != nil || isLink {
			continue
		}
		entries, rerr := os.ReadDir(dirAbs)
		if rerr != nil {
			continue
		}
		slices.SortFunc(entries, func(a, b os.DirEntry) int {
			return strings.Compare(a.Name(), b.Name())
		})
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			domain := entry.Name()
			skillRel := filepath.ToSlash(filepath.Join(relDir, domain, "SKILL.md"))
			_, exists, err := checkRegularNoSymlink(root, skillRel)
			if err != nil {
				return actions, err
			}
			if !exists {
				continue
			}
			raw, err := fsutil.ReadRegularUTF8InRoot(root, skillRel, MaxManagedFileBytes)
			if err != nil {
				return actions, &config.ConfigError{Msg: err.Error(), Err: err}
			}
			rewritten := rewriteSpecialistFrontmatter(raw)
			if rewritten == raw {
				continue
			}
			if !check && !dryRun {
				if err := fsutil.WriteFileAtomicInRoot(root, skillRel, []byte(rewritten), 0); err != nil {
					return actions, &config.ConfigError{Msg: err.Error(), Err: err}
				}
			}
			actions = append(actions, LegacyRepoMigrationAction{
				Source: skillRel,
				Target: skillRel,
				Action: plannedAction(check, dryRun, "updated"),
				Detail: "rewrote legacy stewardkit frontmatter in tailored specialist SKILL.md (body and generated_at preserved)",
			})
		}
	}

	return actions, nil
}

// rewriteSpecialistFrontmatter rewrites ONLY YAML frontmatter lines
// `name: stewardkit-tailored-<d>` -> `name: maldrek-tailored-<d>` and
// `stewardkit_version:` -> `maldrek_version:`, preserving generated_at and the
// entire Markdown body byte-for-byte.
func rewriteSpecialistFrontmatter(raw string) string {
	loc := frontmatterSplit(raw)
	if loc < 0 {
		return raw
	}
	head := raw[:loc]
	body := raw[loc:]

	eol := "\n"
	if strings.Contains(head, "\r\n") {
		eol = "\r\n"
	}
	lines := strings.Split(head, eol)
	for i, line := range lines {
		if i == 0 || line == "---" {
			continue
		}
		trimmed := strings.TrimLeft(line, " \t")
		indent := line[:len(line)-len(trimmed)]
		if strings.HasPrefix(trimmed, "name:") {
			rest := strings.TrimSpace(strings.TrimPrefix(trimmed, "name:"))
			// Handle bare, single-quoted, or double-quoted values.
			if strings.HasPrefix(rest, "stewardkit-tailored-") {
				lines[i] = indent + "name: maldrek-tailored-" + strings.TrimPrefix(rest, "stewardkit-tailored-")
			} else if strings.HasPrefix(rest, `"stewardkit-tailored-`) {
				lines[i] = indent + `name: "maldrek-tailored-` + strings.TrimPrefix(rest, `"stewardkit-tailored-`)
			} else if strings.HasPrefix(rest, `'stewardkit-tailored-`) {
				lines[i] = indent + `name: 'maldrek-tailored-` + strings.TrimPrefix(rest, `'stewardkit-tailored-`)
			}
		} else if strings.HasPrefix(trimmed, "stewardkit_version:") {
			lines[i] = indent + "maldrek_version:" + strings.TrimPrefix(trimmed, "stewardkit_version:")
		}
	}
	return strings.Join(lines, eol) + body
}

// frontmatterSplit returns the byte index immediately after the closing `---`
// fence line of a leading YAML frontmatter block (tolerating a leading UTF-8
// BOM), or -1 if none exists.
func frontmatterSplit(raw string) int {
	bomLen := 0
	content := raw
	if strings.HasPrefix(content, "\ufeff") {
		bomLen = len("\ufeff")
		content = content[bomLen:]
	}
	var firstEnd int
	if strings.HasPrefix(content, "---\r\n") {
		firstEnd = 5
	} else if strings.HasPrefix(content, "---\n") {
		firstEnd = 4
	} else {
		return -1
	}
	rest := content[firstEnd:]
	offset := 0
	for {
		nl := strings.IndexByte(rest[offset:], '\n')
		var line string
		var next int
		if nl < 0 {
			line = rest[offset:]
			next = len(rest)
		} else {
			line = rest[offset : offset+nl]
			next = offset + nl + 1
		}
		trimmed := strings.TrimRight(line, "\r \t")
		if trimmed == "---" {
			return bomLen + firstEnd + next
		}
		if nl < 0 {
			return -1
		}
		offset = next
	}
}

func removeDirIfEmpty(dir string) {
	entries, err := os.ReadDir(dir)
	if err == nil && len(entries) == 0 {
		_ = os.Remove(dir)
	}
}

func migrateLegacyGitignore(root string, check, dryRun bool) (*LegacyRepoMigrationAction, error) {
	_, giExists, err := checkRegularNoSymlink(root, ".gitignore")
	if err != nil {
		return nil, err
	}
	if !giExists {
		return nil, nil
	}
	existing, err := fsutil.ReadRegularUTF8InRoot(root, ".gitignore", MaxManagedFileBytes)
	if err != nil {
		return nil, &config.ConfigError{Msg: err.Error(), Err: err}
	}
	if !gitignoreHasEntry(existing, config.LegacyLocalConfigFilename) || gitignoreHasEntry(existing, config.LocalConfigFilename) {
		return nil, nil
	}

	if !check && !dryRun {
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
		if err := fsutil.WriteFileAtomicInRoot(root, ".gitignore", []byte(updated), 0); err != nil {
			return nil, &config.ConfigError{Msg: err.Error(), Err: err}
		}
	}

	return &LegacyRepoMigrationAction{
		Source: ".gitignore",
		Target: ".gitignore",
		Action: plannedAction(check, dryRun, "updated"),
		Detail: "appended .maldrek.local.toml alongside legacy .stewardkit.local.toml",
	}, nil
}

func migrateLegacyCIWorkflow(root string, check, dryRun bool, cfg *config.Config) (*LegacyRepoMigrationAction, error) {
	srcAbs, srcExists, err := checkRegularNoSymlink(root, scaffoldci.LegacyCIWorkflowRel)
	if err != nil {
		return nil, err
	}
	if !srcExists {
		return nil, nil
	}
	_, dstExists, err := checkRegularNoSymlink(root, scaffoldci.CIWorkflowRel)
	if err != nil {
		return nil, err
	}
	raw, err := fsutil.ReadRegularUTF8InRoot(root, scaffoldci.LegacyCIWorkflowRel, scaffoldci.MaxWorkflowReadBytes)
	if err != nil {
		return nil, &config.ConfigError{Msg: err.Error(), Err: err}
	}
	info, ok := scaffoldci.InspectLegacyCIWorkflow(raw)
	if !ok {
		return &LegacyRepoMigrationAction{
			Source: scaffoldci.LegacyCIWorkflowRel,
			Target: scaffoldci.CIWorkflowRel,
			Action: "warning",
			Detail: "non-scaffolded or invalid YAML in .github/workflows/stewardkit-ci.yml; skipped automatic migration",
		}, nil
	}
	if dstExists {
		if !check && !dryRun {
			if err := os.Remove(srcAbs); err != nil {
				return nil, &config.ConfigError{Msg: err.Error(), Err: err}
			}
		}
		return &LegacyRepoMigrationAction{
			Source: scaffoldci.LegacyCIWorkflowRel,
			Target: scaffoldci.CIWorkflowRel,
			Action: plannedAction(check, dryRun, "removed_duplicate"),
			Detail: "removed redundant scaffolded .github/workflows/stewardkit-ci.yml (maldrek-ci.yml already exists)",
		}, nil
	}

	renderCfg := cfg
	if renderCfg == nil {
		def, derr := config.DefaultConfigForProfile("standard")
		if derr != nil {
			return nil, derr
		}
		renderCfg = def
	}
	baseBranch := info.BaseBranch
	if baseBranch == "" {
		baseBranch = renderCfg.Git.DefaultBranch
	}
	pinVer := scaffoldci.ResolveMigratedPinVersion(info.LegacyPinVersion)
	rendered, err := scaffoldci.RenderCIWorkflowWithPin(renderCfg, baseBranch, info.WithCheckBar, pinVer)
	if err != nil {
		return nil, err
	}
	if !check && !dryRun {
		if err := fsutil.WriteFileAtomicInRoot(root, scaffoldci.CIWorkflowRel, []byte(rendered), 0); err != nil {
			return nil, &config.ConfigError{Msg: err.Error(), Err: err}
		}
		if err := os.Remove(srcAbs); err != nil {
			return nil, &config.ConfigError{Msg: err.Error(), Err: err}
		}
	}
	return &LegacyRepoMigrationAction{
		Source: scaffoldci.LegacyCIWorkflowRel,
		Target: scaffoldci.CIWorkflowRel,
		Action: plannedAction(check, dryRun, "migrated"),
		Detail: "migrated scaffolded .github/workflows/stewardkit-ci.yml to .github/workflows/maldrek-ci.yml",
	}, nil
}

func isPurelyManagedMarkdownArtifact(raw, rel string) bool {
	stripped := raw
	if markers.HasMarkers(stripped) {
		if out, removed, err := markers.RemoveManagedBlock(stripped, rel); err == nil && removed {
			stripped = out
		} else {
			return false
		}
	}
	if markers.HasLegacyMarkers(stripped) {
		if out, removed, err := markers.RemoveLegacyManagedBlock(stripped, rel); err == nil && removed {
			stripped = out
		} else {
			return false
		}
	}
	return strings.TrimSpace(stripped) == "" || isFrontmatterOnly(stripped)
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
						if strings.Contains(s, "stewardkit hooks ") || strings.Contains(s, "maldrek hooks ") {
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

func migrateLegacyArtifacts(root string, check, dryRun bool, cfg *config.Config) ([]LegacyRepoMigrationAction, error) {
	var actions []LegacyRepoMigrationAction
	renderBlock := ""
	if cfg != nil {
		renderBlock = templates.RenderRulesBlock(cfg)
	}

	for _, spec := range legacyRenamedArtifacts {
		_, dstExists, err := checkRegularNoSymlink(root, spec.target)
		if err != nil {
			return actions, err
		}
		srcAbs, srcExists, err := checkRegularNoSymlink(root, spec.source)
		if err != nil {
			return actions, err
		}
		if !srcExists {
			continue
		}
		raw, err := fsutil.ReadRegularUTF8InRoot(root, spec.source, MaxManagedFileBytes)
		if err != nil {
			return actions, &config.ConfigError{Msg: err.Error(), Err: err}
		}

		if dstExists {
			purelyManaged := false
			if spec.rewriteHooks {
				purelyManaged = isPurelyManagedJSONHooks(raw)
			} else {
				purelyManaged = isPurelyManagedMarkdownArtifact(raw, spec.source)
			}
			if purelyManaged {
				if !check && !dryRun {
					if err := os.Remove(srcAbs); err != nil {
						return actions, &config.ConfigError{Msg: err.Error(), Err: err}
					}
				}
				actions = append(actions, LegacyRepoMigrationAction{
					Source: spec.source,
					Target: spec.target,
					Action: plannedAction(check, dryRun, "removed_duplicate"),
					Detail: fmt.Sprintf("removed purely managed duplicate legacy %s (%s already exists)", spec.source, spec.target),
				})
			} else {
				actions = append(actions, LegacyRepoMigrationAction{
					Source: spec.source,
					Target: spec.target,
					Action: warningOrDrift(check),
					Detail: fmt.Sprintf("both %s and %s exist and legacy file has custom content; preserved for manual review", spec.source, spec.target),
				})
			}
			continue
		}

		out := raw
		if spec.rewriteHooks {
			out = strings.ReplaceAll(out, "stewardkit hooks ", "maldrek hooks ")
		} else {
			if markers.HasMarkers(out) {
				cleaned, _, merr := markers.RemoveLegacyManagedBlock(out, spec.source)
				if merr != nil {
					return actions, merr
				}
				out = cleaned
			} else if markers.HasLegacyMarkers(out) {
				out, _ = markers.SwapLegacyMarkers(out)
			}
			if spec.target == ".cursor/rules/maldrek.mdc" && renderBlock != "" && markers.HasMarkers(out) {
				upserted, uerr := markers.UpsertManagedBlock(out, renderBlock, spec.target)
				if uerr != nil {
					return actions, uerr
				}
				out = upserted
			}
		}

		if !check && !dryRun {
			if err := fsutil.WriteFileAtomicInRoot(root, spec.target, []byte(out), 0); err != nil {
				return actions, &config.ConfigError{Msg: err.Error(), Err: err}
			}
			if err := os.Remove(srcAbs); err != nil {
				return actions, &config.ConfigError{Msg: err.Error(), Err: err}
			}
		}

		actions = append(actions, LegacyRepoMigrationAction{
			Source: spec.source,
			Target: spec.target,
			Action: plannedAction(check, dryRun, "migrated"),
			Detail: fmt.Sprintf("migrated legacy %s to %s", spec.source, spec.target),
		})
	}

	// Refresh already-existing .cursor/rules/maldrek.mdc whenever it contains
	// canonical or legacy managed markers and its block differs from renderBlock.
	const cursorTarget = ".cursor/rules/maldrek.mdc"
	if renderBlock != "" {
		if _, exists, err := checkRegularNoSymlink(root, cursorTarget); err != nil {
			return actions, err
		} else if exists {
			raw, rerr := fsutil.ReadRegularUTF8InRoot(root, cursorTarget, MaxManagedFileBytes)
			if rerr != nil {
				return actions, &config.ConfigError{Msg: rerr.Error(), Err: rerr}
			}
			hasCanonical := markers.HasMarkers(raw)
			legStarts, legEnds := markers.ScanLegacyMarkers(raw)
			hasAnyLegacy := len(legStarts) > 0 || len(legEnds) > 0
			if hasCanonical || hasAnyLegacy {
				prepared := raw
				if hasCanonical && hasAnyLegacy {
					cleaned, _, merr := markers.RemoveLegacyManagedBlock(raw, cursorTarget)
					if merr != nil {
						return actions, merr
					}
					prepared = cleaned
				} else if !hasCanonical && markers.HasLegacyMarkers(raw) {
					prepared, _ = markers.SwapLegacyMarkers(raw)
				}
				upserted, uerr := markers.UpsertManagedBlock(prepared, renderBlock, cursorTarget)
				if uerr != nil {
					return actions, uerr
				}
				if upserted != raw {
					if !check && !dryRun {
						if err := fsutil.WriteFileAtomicInRoot(root, cursorTarget, []byte(upserted), 0); err != nil {
							return actions, &config.ConfigError{Msg: err.Error(), Err: err}
						}
					}
					actions = append(actions, LegacyRepoMigrationAction{
						Source: cursorTarget,
						Target: cursorTarget,
						Action: plannedAction(check, dryRun, "updated"),
						Detail: "refreshed managed block in .cursor/rules/maldrek.mdc",
					})
				}
			}
		}
	}

	return actions, nil
}

func migrateLegacyRuleMarkers(root string, check, dryRun bool, cfg *config.Config) ([]LegacyRepoMigrationAction, error) {
	var actions []LegacyRepoMigrationAction
	seen := make(map[string]bool)
	candidates := slices.Clone(harnesses.AllRepoRuleCandidates())
	if cfg != nil {
		for _, target := range harnesses.RepoManagedTargets(cfg) {
			candidates = append(candidates, target.RelPath)
		}
	}
	renderBlock := ""
	if cfg != nil {
		renderBlock = templates.RenderRulesBlock(cfg)
	}
	for _, rel := range candidates {
		if seen[rel] {
			continue
		}
		seen[rel] = true
		_, exists, err := checkRegularNoSymlink(root, rel)
		if err != nil {
			return actions, err
		}
		if !exists {
			continue
		}
		raw, err := fsutil.ReadRegularUTF8InRoot(root, rel, MaxManagedFileBytes)
		if err != nil {
			return actions, &config.ConfigError{Msg: err.Error(), Err: err}
		}
		legStarts, legEnds := markers.ScanLegacyMarkers(raw)
		if len(legStarts) == 0 && len(legEnds) == 0 {
			continue
		}
		updated := raw
		if markers.HasMarkers(raw) {
			cleaned, _, merr := markers.RemoveLegacyManagedBlock(raw, rel)
			if merr != nil {
				return actions, merr
			}
			updated = cleaned
		} else if markers.HasLegacyMarkers(raw) {
			swapped, changed := markers.SwapLegacyMarkers(raw)
			if !changed || swapped == raw {
				continue
			}
			updated = swapped
		} else {
			continue
		}
		if renderBlock != "" {
			upserted, uerr := markers.UpsertManagedBlock(updated, renderBlock, rel)
			if uerr != nil {
				return actions, uerr
			}
			updated = upserted
		}
		if updated == raw {
			continue
		}
		if !check && !dryRun {
			if err := fsutil.WriteFileAtomicInRoot(root, rel, []byte(updated), 0); err != nil {
				return actions, &config.ConfigError{Msg: err.Error(), Err: err}
			}
		}
		actions = append(actions, LegacyRepoMigrationAction{
			Source: rel,
			Target: rel,
			Action: plannedAction(check, dryRun, "updated"),
			Detail: "swapped legacy stewardkit block markers to maldrek markers and refreshed block",
		})
	}
	return actions, nil
}
