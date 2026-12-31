package installer

import (
	"bytes"
	"regexp"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v4"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/fsutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/scaffoldci"
)

// PreCommitConfigRel is the repository-root pre-commit configuration filename.
const PreCommitConfigRel = ".pre-commit-config.yaml"

var (
	legacyPreCommitHookIDs = map[string]string{
		"stewardkit-sync-check":     "maldrek-sync-check",
		"stewardkit-check-tests":    "maldrek-check-tests",
		"stewardkit-check-bar":      "maldrek-check-bar",
		"stewardkit-doctor":         "maldrek-doctor",
		"stewardkit-pre-push-guard": "maldrek-pre-push-guard",
	}

	preCommitRepoURLRE = regexp.MustCompile(`(?i)^((?:(?:https?://|ssh://git@)github\.com/|git@github\.com:)mitchell-abbott/)(stewardkit|maldrek)(\.git)?(/)?$`)
	preCommitSemverRE  = regexp.MustCompile(`^v?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)
)

// HasLegacyPreCommitConfig inspects .pre-commit-config.yaml read-only using
// go.yaml.in/yaml/v4 and reports whether any remote or local stewardkit hook
// entry requires migration to maldrek. Returns false when absent, symlinked,
// unreadable, or invalid YAML.
func HasLegacyPreCommitConfig(repoRoot string) bool {
	root, err := resolveRepoRoot(repoRoot)
	if err != nil {
		return false
	}
	_, exists, err := checkRegularNoSymlink(root, PreCommitConfigRel)
	if err != nil || !exists {
		return false
	}
	raw, err := fsutil.ReadRegularUTF8InRoot(root, PreCommitConfigRel, MaxManagedFileBytes)
	if err != nil {
		return false
	}
	_, changed, err := rewritePreCommitYAML(raw)
	if err != nil {
		return false
	}
	return changed
}

func migrateLegacyPreCommitConfig(root string, check, dryRun bool) (*LegacyRepoMigrationAction, error) {
	_, exists, err := checkRegularNoSymlink(root, PreCommitConfigRel)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, nil
	}
	raw, err := fsutil.ReadRegularUTF8InRoot(root, PreCommitConfigRel, MaxManagedFileBytes)
	if err != nil {
		return nil, &config.ConfigError{Msg: err.Error(), Err: err}
	}
	updated, changed, parseErr := rewritePreCommitYAML(raw)
	if parseErr != nil {
		return &LegacyRepoMigrationAction{
			Source: PreCommitConfigRel,
			Target: PreCommitConfigRel,
			Action: "warning",
			Detail: "invalid YAML in .pre-commit-config.yaml; skipped automatic migration",
		}, nil
	}
	if !changed {
		return nil, nil
	}
	if !check && !dryRun {
		if err := fsutil.WriteFileAtomicInRoot(root, PreCommitConfigRel, []byte(updated), 0); err != nil {
			return nil, &config.ConfigError{Msg: err.Error(), Err: err}
		}
	}
	return &LegacyRepoMigrationAction{
		Source: PreCommitConfigRel,
		Target: PreCommitConfigRel,
		Action: plannedAction(check, dryRun, "updated"),
		Detail: "migrated legacy stewardkit entries in .pre-commit-config.yaml to maldrek",
	}, nil
}

func rewritePreCommitYAML(raw string) (string, bool, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(raw), &doc); err != nil {
		return "", false, err
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return "", false, &config.ConfigError{Msg: "root YAML node is not a mapping"}
	}

	rootMap := doc.Content[0]
	reposNode := findYAMLMappingValue(rootMap, "repos")
	if reposNode == nil || reposNode.Kind != yaml.SequenceNode {
		return raw, false, nil
	}

	currentTag := ""
	if tag, err := scaffoldci.ValidatePinVersion("current"); err == nil && preCommitMajorVersion(tag) >= 3 {
		currentTag = tag
	}

	changed := false
	for _, repoItem := range reposNode.Content {
		if repoItem.Kind != yaml.MappingNode {
			continue
		}
		repoScalar := findYAMLMappingValue(repoItem, "repo")
		if repoScalar == nil || repoScalar.Kind != yaml.ScalarNode {
			continue
		}
		repoVal := strings.TrimSpace(repoScalar.Value)

		if m := preCommitRepoURLRE.FindStringSubmatch(repoVal); len(m) == 5 {
			if strings.EqualFold(m[2], "stewardkit") {
				repoScalar.Value = m[1] + "maldrek" + m[3] + m[4]
				changed = true
			}
			if revScalar := findYAMLMappingValue(repoItem, "rev"); revScalar != nil && revScalar.Kind == yaml.ScalarNode && currentTag != "" {
				revVal := strings.TrimSpace(revScalar.Value)
				if major := preCommitMajorVersion(revVal); major >= 0 && major < 3 {
					revScalar.Value = currentTag
					changed = true
				}
			}
			if hooksSeq := findYAMLMappingValue(repoItem, "hooks"); hooksSeq != nil && hooksSeq.Kind == yaml.SequenceNode {
				for _, hookItem := range hooksSeq.Content {
					if hookItem.Kind != yaml.MappingNode {
						continue
					}
					if idScalar := findYAMLMappingValue(hookItem, "id"); idScalar != nil && idScalar.Kind == yaml.ScalarNode {
						if newID, ok := legacyPreCommitHookIDs[idScalar.Value]; ok {
							idScalar.Value = newID
							changed = true
						}
					}
				}
			}
			continue
		}

		if strings.EqualFold(repoVal, "local") {
			hooksSeq := findYAMLMappingValue(repoItem, "hooks")
			if hooksSeq == nil || hooksSeq.Kind != yaml.SequenceNode {
				continue
			}
			for _, hookItem := range hooksSeq.Content {
				if hookItem.Kind != yaml.MappingNode {
					continue
				}
				idScalar := findYAMLMappingValue(hookItem, "id")
				entryScalar := findYAMLMappingValue(hookItem, "entry")
				nameScalar := findYAMLMappingValue(hookItem, "name")

				idMatched := false
				if idScalar != nil && idScalar.Kind == yaml.ScalarNode {
					_, idMatched = legacyPreCommitHookIDs[idScalar.Value]
				}
				entryMatched := false
				if entryScalar != nil && entryScalar.Kind == yaml.ScalarNode {
					trimmedEntry := strings.TrimLeft(entryScalar.Value, " \t")
					entryMatched = trimmedEntry == "stewardkit" || strings.HasPrefix(trimmedEntry, "stewardkit ")
				}
				if !idMatched && !entryMatched {
					continue
				}

				if idMatched {
					idScalar.Value = legacyPreCommitHookIDs[idScalar.Value]
					changed = true
				}
				if entryMatched {
					leading := entryScalar.Value[:len(entryScalar.Value)-len(strings.TrimLeft(entryScalar.Value, " \t"))]
					trimmedEntry := strings.TrimLeft(entryScalar.Value, " \t")
					if trimmedEntry == "stewardkit" {
						entryScalar.Value = leading + "maldrek"
					} else {
						entryScalar.Value = leading + "maldrek " + strings.TrimPrefix(trimmedEntry, "stewardkit ")
					}
					changed = true
				}
				if nameScalar != nil && nameScalar.Kind == yaml.ScalarNode {
					if updatedName, ok := rewriteLocalHookName(nameScalar.Value); ok {
						nameScalar.Value = updatedName
						changed = true
					}
				}
			}
		}
	}

	if !changed {
		return raw, false, nil
	}

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(detectYAMLIndent(raw))
	if err := enc.Encode(&doc); err != nil {
		return "", false, err
	}
	if err := enc.Close(); err != nil {
		return "", false, err
	}
	out := buf.String()
	if strings.Contains(raw, "\r\n") {
		out = strings.ReplaceAll(strings.ReplaceAll(out, "\r\n", "\n"), "\n", "\r\n")
	}

	var verify yaml.Node
	if err := yaml.Unmarshal([]byte(out), &verify); err != nil {
		return "", false, err
	}
	return out, true, nil
}

func findYAMLMappingValue(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func preCommitMajorVersion(rev string) int {
	m := preCommitSemverRE.FindStringSubmatch(rev)
	if len(m) != 4 {
		return -1
	}
	major, err := strconv.Atoi(m[1])
	if err != nil {
		return -1
	}
	return major
}

func rewriteLocalHookName(name string) (string, bool) {
	switch {
	case name == "stewardkit":
		return "maldrek", true
	case name == "StewardKit":
		return "Maldrek", true
	case strings.HasPrefix(name, "stewardkit "):
		return "maldrek " + strings.TrimPrefix(name, "stewardkit "), true
	case strings.HasPrefix(name, "StewardKit "):
		return "Maldrek " + strings.TrimPrefix(name, "StewardKit "), true
	default:
		return name, false
	}
}

func detectYAMLIndent(raw string) int {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	for _, line := range strings.Split(normalized, "\n") {
		trimmed := strings.TrimLeft(line, " ")
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "-") {
			continue
		}
		spaces := len(line) - len(trimmed)
		if spaces >= 2 && spaces <= 8 {
			return spaces
		}
	}
	return 2
}
