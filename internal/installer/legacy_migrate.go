package installer

import (
	"context"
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

	// 1. .stewardkit.toml -> .maldrek.toml
	cfgAction, cfg, rewrittenTOML, err := migrateLegacyProjectConfig(root, check, dryRun)
	if err != nil {
		return actions, nil, "", err
	}
	if cfgAction != nil {
		actions = append(actions, *cfgAction)
		migratedCfg = cfg
		migratedTOML = rewrittenTOML
	}

	// 2. .stewardkit/specialists/<domain>/SKILL.md -> .maldrek/specialists/<domain>/SKILL.md
	specActions, err := migrateLegacyRepoSpecialists(root, check, dryRun)
	if err != nil {
		return actions, migratedCfg, migratedTOML, err
	}
	actions = append(actions, specActions...)

	// 3. .gitignore: append .maldrek.local.toml if .stewardkit.local.toml is present without it.
	giAction, err := migrateLegacyGitignore(root, check, dryRun)
	if err != nil {
		return actions, migratedCfg, migratedTOML, err
	}
	if giAction != nil {
		actions = append(actions, *giAction)
	}

	// 4. Legacy renamed instructions/rules/hooks artifacts + rule marker swaps.
	artActions, err := migrateLegacyArtifacts(root, check, dryRun)
	if err != nil {
		return actions, migratedCfg, migratedTOML, err
	}
	actions = append(actions, artActions...)

	cfgForMarkers := existingCfg
	if migratedCfg != nil {
		cfgForMarkers = migratedCfg
	} else if cfgForMarkers == nil {
		if loaded, lerr := config.Load(ctx, root, config.LoadOptions{DisableLocal: true, DisableUser: true}); lerr == nil {
			cfgForMarkers = loaded
		}
	}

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
	_, targetExists, err := checkRegularNoSymlink(root, config.ConfigFilename)
	if err != nil {
		return nil, nil, "", err
	}
	if targetExists {
		return nil, nil, "", nil
	}

	legacyAbs, legacyExists, err := checkRegularNoSymlink(root, config.LegacyConfigFilename)
	if err != nil {
		return nil, nil, "", err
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
	targetAbs, err := fsutil.EnsureContained(root, config.ConfigFilename)
	if err != nil {
		return nil, nil, "", &config.ConfigError{Msg: err.Error(), Err: err}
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

func migrateLegacyRepoSpecialists(root string, check, dryRun bool) ([]LegacyRepoMigrationAction, error) {
	legacyDirAbs, err := fsutil.EnsureContained(root, config.LegacySpecialistsRepoDir)
	if err != nil {
		return nil, &config.ConfigError{Msg: err.Error(), Err: err}
	}
	info, lerr := os.Lstat(legacyDirAbs)
	if lerr != nil {
		if errors.Is(lerr, os.ErrNotExist) {
			return nil, nil
		}
		return nil, &config.ConfigError{Msg: lerr.Error(), Err: lerr}
	}
	isLink, serr := fsutil.IsSymlinkOrJunction(legacyDirAbs)
	if serr != nil {
		return nil, &config.ConfigError{Msg: serr.Error(), Err: serr}
	}
	if isLink {
		return nil, &config.ConfigError{Msg: fmt.Sprintf("refusing to migrate symlinked directory: %s", config.LegacySpecialistsRepoDir)}
	}
	if !info.IsDir() {
		return nil, nil
	}

	entries, err := os.ReadDir(legacyDirAbs)
	if err != nil {
		return nil, &config.ConfigError{Msg: err.Error(), Err: err}
	}
	slices.SortFunc(entries, func(a, b os.DirEntry) int {
		return strings.Compare(a.Name(), b.Name())
	})

	var actions []LegacyRepoMigrationAction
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
		if dstExists {
			continue
		}
		srcAbs, srcExists, err := checkRegularNoSymlink(root, srcRel)
		if err != nil {
			return actions, err
		}
		if !srcExists {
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
// fence line of a leading YAML frontmatter block, or -1 if none exists.
func frontmatterSplit(raw string) int {
	var firstEnd int
	if strings.HasPrefix(raw, "---\r\n") {
		firstEnd = 5
	} else if strings.HasPrefix(raw, "---\n") {
		firstEnd = 4
	} else {
		return -1
	}
	rest := raw[firstEnd:]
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
			return firstEnd + next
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

func migrateLegacyArtifacts(root string, check, dryRun bool) ([]LegacyRepoMigrationAction, error) {
	var actions []LegacyRepoMigrationAction
	for _, spec := range legacyRenamedArtifacts {
		_, dstExists, err := checkRegularNoSymlink(root, spec.target)
		if err != nil {
			return actions, err
		}
		if dstExists {
			continue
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
		out := raw
		if spec.rewriteHooks {
			out = strings.ReplaceAll(out, "stewardkit hooks ", "maldrek hooks ")
		} else {
			out, _ = markers.SwapLegacyMarkers(out)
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
		if markers.HasMarkers(raw) || !markers.HasLegacyMarkers(raw) {
			continue
		}
		updated, changed := markers.SwapLegacyMarkers(raw)
		if !changed || updated == raw {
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
			Detail: "swapped legacy stewardkit block markers to maldrek markers",
		})
	}
	return actions, nil
}
