package skills

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"go.yaml.in/yaml/v4"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/fsutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/harnesses"
	"github.com/mitchell-abbott/maldrek/v3/internal/markers"
	"github.com/mitchell-abbott/maldrek/v3/internal/mdutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
	"github.com/mitchell-abbott/maldrek/v3/internal/version"
)

const (
	// maxManifestReadBytes caps every manifest, rule, and intent read inside a repository.
	maxManifestReadBytes int64 = 128 * 1024 // 128 KiB

	// maxInspectedManifests bounds root manifest inspection to O(1) file count.
	maxInspectedManifests = 24

	// maxRootDirScanEntries bounds root ReadDir scanning for wildcard project files.
	maxRootDirScanEntries = 256

	// maxWildcardProjectFiles caps root *.csproj / *.vbproj / *.fsproj / *.uproject / *.rockspec / *.psd1 matches.
	maxWildcardProjectFiles = 8

	// maxExtractedDeps caps extracted dependencies per manifest.
	maxExtractedDeps = 24

	// maxExtractedScripts caps extracted scripts/targets per manifest.
	maxExtractedScripts = 12

	structuralManifestHashVersion = "v2-structural"
)

var (
	fixedStackManifests = []string{
		"go.mod",
		"package.json",
		"pyproject.toml",
		"requirements.txt",
		"Cargo.toml",
		"pom.xml",
		"build.gradle",
		"build.gradle.kts",
		"Gemfile",
		"composer.json",
		"pubspec.yaml",
		"Package.swift",
		"project.godot",
		"mix.exs",
		"gleam.toml",
		"build.zig",
		"build.zig.zon",
		"build.sbt",
		"CMakeLists.txt",
		"Chart.yaml",
		"DESCRIPTION",
		"renv.lock",
		"cpanfile",
		"Makefile.PL",
		"Build.PL",
		".terraform.lock.hcl",
		"versions.tf",
		"Makefile",
		"Dockerfile",
		"docker-compose.yml",
	}

	// All regexes below are linear-time RE2 patterns compiled once at init.
	reqPkgNameRE              = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9._-]{0,127})`)
	gemDeclRE                 = regexp.MustCompile(`^\s*gem\s+["']([^"']{1,128})["']`)
	rubyVerRE                 = regexp.MustCompile(`^\s*ruby\s+["']([^"']{1,64})["']`)
	makefileTargetRE          = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9_.-]{0,63})\s*:`)
	csprojTargetFwRE          = regexp.MustCompile(`<TargetFrameworks?>([^<]{1,128})</TargetFrameworks?>`)
	csprojPkgRefRE            = regexp.MustCompile(`<PackageReference\s+[^>]*Include=["']([^"']{1,128})["']`)
	pomJavaVerRE              = regexp.MustCompile(`<(?:java\.version|maven\.compiler\.(?:release|source|target))>([^<]{1,32})</`)
	pomArtifactRE             = regexp.MustCompile(`<artifactId>([^<]{1,128})</artifactId>`)
	gradleToolchainRE         = regexp.MustCompile(`(?:jvmToolchain\(\s*|sourceCompatibility\s*=\s*|JavaVersion\.VERSION_)["']?([A-Za-z0-9_.]{1,32})["']?(?:[\s,)]|$)`)
	gradleDepRE               = regexp.MustCompile(`(?:implementation|api|testImplementation|runtimeOnly)\s*\(?\s*["']([^"']{1,160})["']`)
	swiftToolsVerRE           = regexp.MustCompile(`//\s*swift-tools-version:\s*([0-9.]+)`)
	swiftPkgDepRE             = regexp.MustCompile(`\.package\([^)]*url:\s*"([^"]{1,200})"`)
	elixirVerRE               = regexp.MustCompile(`elixir:\s*"([^"]{1,64})"`)
	elixirDepRE               = regexp.MustCompile(`\{:([a-z0-9_]{1,64})\s*,`)
	cmakeMinVerRE             = regexp.MustCompile(`(?i)cmake_minimum_required\s*\(\s*VERSION\s+([0-9.]+)`)
	cmakeFindPkgRE            = regexp.MustCompile(`(?i)find_package\s*\(\s*([A-Za-z0-9_+-]{1,64})(?:[\s)]|$)`)
	sbtScalaVerRE             = regexp.MustCompile(`scalaVersion\s*:=\s*"([^"]{1,32})"`)
	godotFeaturesRE           = regexp.MustCompile(`config/features=PackedStringArray\(([^)]+)\)`)
	godotNameRE               = regexp.MustCompile(`config/name="([^"]{1,128})"`)
	zigMinVerRE               = regexp.MustCompile(`minimum_zig_version\s*=\s*"([^"]{1,32})"`)
	rDescVerRE                = regexp.MustCompile(`(?i)\bR\s*\(([^)]{1,32})\)`)
	rDescPkgRE                = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9.]{0,63})(?:[\s(]|$)`)
	cpanRequiresRE            = regexp.MustCompile(`^\s*(?:requires|recommends|suggests)\s+["']([^"']{1,128})["'](?:\s*,\s*["']([^"']{1,32})["'])?`)
	perlBuildDepRE            = regexp.MustCompile(`["']([A-Za-z][A-Za-z0-9_:]{0,127})["']\s*=>\s*["']?([^"',}\n]{1,32})["']?`)
	perlMinVerRE              = regexp.MustCompile(`(?:MIN_PERL_VERSION|perl)\s*=>\s*["']?([0-9._v]{1,32})["']?`)
	rockspecDepRE             = regexp.MustCompile(`^["']([A-Za-z][A-Za-z0-9_.-]{0,63})(?:\s*([<>=~]+\s*[0-9.]+))?["']$`)
	tfReqVerRE                = regexp.MustCompile(`required_version\s*=\s*"([^"]{1,64})"`)
	tfProviderSrcRE           = regexp.MustCompile(`(?:source\s*=\s*"([^"]{1,160})"|provider\s+"([^"]{1,160})")`)
	psd1PSVerRE               = regexp.MustCompile(`(?i)PowerShellVersion\s*=\s*["']([^"']{1,32})["']`)
	dockerfileFromRE          = regexp.MustCompile(`(?i)^\s*FROM\s+(?:--platform=[^\s]+\s+)?([^\s]+)`)
	hardBlockerTagRE          = regexp.MustCompile(`(?i)\(\s*hard\s+blocker\s*\)`)
	hardBlockerInlineStripper = strings.NewReplacer("`", "", "*", "", "_", "")

	// Context-specific secret redaction patterns (linear-time RE2, compiled once).
	authHeaderBearerBasicRE = regexp.MustCompile(`(?i)((?:Proxy-)?Authorization["']?\s*[:=]\s*["']?(?:Bearer|Basic)\s+)([A-Za-z0-9._~+/=-]{8,})`)
	bearerBasicAuthRE       = regexp.MustCompile(`(?i)\b(Bearer|Basic)\s+([A-Za-z0-9._~+/=-]{8,})`)
	plainEnglishWordRE      = regexp.MustCompile(`^(?:[A-Za-z][a-z]+|[A-Z]+)$`)
	naturalTechCompoundRE   = regexp.MustCompile(`^(?:[A-Z][a-z]{1,12}|[a-z]{2,12}|[A-Z]{2,5})(?:[A-Z][a-z]{1,12}|[A-Z]{2,5})$`)
	dottedFileProseRE       = regexp.MustCompile(`^[a-z][a-z0-9-]*\.[a-z]{2,8}$`)
	extraProviderTokenRE    = regexp.MustCompile(`(^|[^A-Za-z0-9])(npm_[A-Za-z0-9]{20,}|glpat-[A-Za-z0-9_-]{20,}|AIza[0-9A-Za-z_-]{35})`)
	inlineSecretAssignRE    = regexp.MustCompile(`(?i)\b([A-Za-z0-9_]{0,40}(?:_?TOKEN|_?SECRET|_?API_?KEY|_?ACCESS_?KEY|_?PRIVATE_?KEY|_?PASSWORD|_?PASSWD|_?AUTH_?KEY))\s*([=:])\s*("[^"\r\n]{4,}"|'[^'\r\n]{4,}'|[^\s"'` + "`" + `;,]{6,})`)
)

// ManifestSupportStatus indicates whether a canonical language defines a
// standard root-level stack manifest inspected by InspectRepoContext.
type ManifestSupportStatus string

const (
	ManifestSupported      ManifestSupportStatus = "supported"
	ManifestNoRootManifest ManifestSupportStatus = "no_root_manifest"
)

// ManifestLanguageCapability declares root-manifest inspection coverage for a
// canonical language in InspectRepoContext.
type ManifestLanguageCapability struct {
	Name      string
	Status    ManifestSupportStatus
	Manifests []string
	Rationale string
}

// ManifestLanguageRegistry declares root-manifest discovery coverage for all 27
// canonical languages in exact testparsers.SupportedLanguageNames() order:
// 23 supported languages + 4 explicit no_root_manifest languages.
var ManifestLanguageRegistry = []ManifestLanguageCapability{
	{Name: "Python", Status: ManifestSupported, Manifests: []string{"pyproject.toml", "requirements.txt"}},
	{Name: "JS/TS/TSX", Status: ManifestSupported, Manifests: []string{"package.json"}},
	{Name: "Go", Status: ManifestSupported, Manifests: []string{"go.mod"}},
	{Name: "Rust", Status: ManifestSupported, Manifests: []string{"Cargo.toml"}},
	{Name: "Java", Status: ManifestSupported, Manifests: []string{"pom.xml", "build.gradle"}},
	{Name: "Kotlin", Status: ManifestSupported, Manifests: []string{"build.gradle.kts", "build.gradle"}},
	{Name: "C#", Status: ManifestSupported, Manifests: []string{"*.csproj"}},
	{Name: "Swift", Status: ManifestSupported, Manifests: []string{"Package.swift"}},
	{Name: "PHP", Status: ManifestSupported, Manifests: []string{"composer.json"}},
	{Name: "Zig", Status: ManifestSupported, Manifests: []string{"build.zig", "build.zig.zon"}},
	{Name: "C/C++", Status: ManifestSupported, Manifests: []string{"CMakeLists.txt", "*.uproject"}},
	{Name: "Dart", Status: ManifestSupported, Manifests: []string{"pubspec.yaml"}},
	{Name: "Gleam", Status: ManifestSupported, Manifests: []string{"gleam.toml"}},
	{Name: "Elixir", Status: ManifestSupported, Manifests: []string{"mix.exs"}},
	{Name: "Scala", Status: ManifestSupported, Manifests: []string{"build.sbt"}},
	{Name: "Ruby", Status: ManifestSupported, Manifests: []string{"Gemfile"}},
	{Name: "Lua", Status: ManifestSupported, Manifests: []string{"*.rockspec"}},
	{Name: "Perl", Status: ManifestSupported, Manifests: []string{"cpanfile", "Makefile.PL", "Build.PL"}},
	{Name: "Bats", Status: ManifestNoRootManifest, Rationale: "Shell/Bats projects have no standardized root package manifest; build scripts typically live in Makefile or CI workflows"},
	{Name: "PowerShell", Status: ManifestSupported, Manifests: []string{"*.psd1"}},
	{Name: "R", Status: ManifestSupported, Manifests: []string{"DESCRIPTION", "renv.lock"}},
	{Name: "VB.NET", Status: ManifestSupported, Manifests: []string{"*.vbproj"}},
	{Name: "SQL", Status: ManifestNoRootManifest, Rationale: "Standalone SQL schemas and migration suites are embedded in application repos without a universal root SQL manifest"},
	{Name: "COBOL", Status: ManifestNoRootManifest, Rationale: "COBOL programs and copybooks have no universal cross-compiler root package manifest"},
	{Name: "Terraform/OpenTofu", Status: ManifestSupported, Manifests: []string{".terraform.lock.hcl", "versions.tf"}},
	{Name: "OPA/Rego", Status: ManifestNoRootManifest, Rationale: "OPA/Rego policy bundles have no mandatory root manifest filename (optional .manifest is bundle-relative)"},
	{Name: "Helm", Status: ManifestSupported, Manifests: []string{"Chart.yaml"}},
}

var canonicalStackLockfiles = []string{
	"go.sum",
	"package-lock.json",
	"pnpm-lock.yaml",
	"yarn.lock",
	"Cargo.lock",
	"poetry.lock",
	"uv.lock",
	"Gemfile.lock",
	"composer.lock",
	"pubspec.lock",
}

// IsCanonicalStackManifestPath reports whether relPath identifies a canonical
// stack manifest from ManifestLanguageRegistry or a standard ecosystem lockfile.
func IsCanonicalStackManifestPath(relPath string, caseInsensitive bool) bool {
	trimmed := strings.TrimSpace(relPath)
	if trimmed == "" {
		return false
	}
	if runtime.GOOS == "windows" {
		trimmed = strings.ReplaceAll(trimmed, `\`, "/")
	}
	base := path.Base(trimmed)
	if base == "" || base == "." || base == "/" {
		return false
	}
	match := func(pattern string) bool {
		b, p := base, pattern
		if caseInsensitive {
			b = strings.ToLower(b)
			p = strings.ToLower(p)
		}
		if strings.HasPrefix(p, "*.") {
			suffix := p[1:]
			return len(b) > len(suffix) && strings.HasSuffix(b, suffix)
		}
		return b == p
	}
	for _, capEntry := range ManifestLanguageRegistry {
		if capEntry.Status != ManifestSupported {
			continue
		}
		for _, m := range capEntry.Manifests {
			if match(m) {
				return true
			}
		}
	}
	for _, lf := range canonicalStackLockfiles {
		if match(lf) {
			return true
		}
	}
	return false
}

// TailorContextOptions configures InspectRepoContext.
type TailorContextOptions struct {
	// MaldrekVersion overrides version.Version in TailorFingerprint when non-empty (useful in tests).
	MaldrekVersion string
	// AgentsMDOverride optionally supplies AGENTS.md content (for example, staged
	// index bytes during `check-bar --staged`) instead of reading AGENTS.md from
	// the working tree.
	AgentsMDOverride *string
	// Env optionally supplies explicit environment variables for hermetic tilde/home
	// expansion without consulting the host process environment.
	Env map[string]string
	// Platform optionally overrides runtime.GOOS for cross-OS tilde/home expansion.
	Platform string
}

// TailorFingerprint captures the deterministic SHA-256 hashes governing cache freshness.
type TailorFingerprint struct {
	MaldrekVersion    string `json:"maldrek_version"`
	StackManifestHash string `json:"stack_manifest_hash"`
	RulesHash         string `json:"rules_hash"`
}

// RedactedCopy returns a copy of TailorFingerprint with defense-in-depth secret
// redaction applied.
func (f TailorFingerprint) RedactedCopy() TailorFingerprint {
	return TailorFingerprint{
		MaldrekVersion:    prescreens.RedactSecretsInText(f.MaldrekVersion),
		StackManifestHash: prescreens.RedactSecretsInText(f.StackManifestHash),
		RulesHash:         prescreens.RedactSecretsInText(f.RulesHash),
	}
}

// MarshalJSON serializes TailorFingerprint with SetEscapeHTML(false) and
// defense-in-depth secret redaction.
func (f TailorFingerprint) MarshalJSON() ([]byte, error) {
	type tailorFingerprintAlias TailorFingerprint
	return prescreens.MarshalJSONNoEscape(tailorFingerprintAlias(f.RedactedCopy()))
}

// ManifestSummary holds concise, secret-redacted facts extracted from a single root manifest.
type ManifestSummary struct {
	Path      string   `json:"path"`
	Ecosystem string   `json:"ecosystem"`
	Languages []string `json:"languages,omitempty"`
	Runtime   string   `json:"runtime,omitempty"`
	KeyDeps   []string `json:"key_deps,omitempty"`
	Scripts   []string `json:"scripts,omitempty"`
}

func redactOptionalStringSlice(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	return prescreens.RedactStringSlice(in)
}

// RedactedCopy returns a deep copy of ManifestSummary with defense-in-depth
// secret redaction applied.
func (m ManifestSummary) RedactedCopy() ManifestSummary {
	return ManifestSummary{
		Path:      prescreens.RedactSecretsInText(m.Path),
		Ecosystem: prescreens.RedactSecretsInText(m.Ecosystem),
		Languages: redactOptionalStringSlice(m.Languages),
		Runtime:   prescreens.RedactSecretsInText(m.Runtime),
		KeyDeps:   redactOptionalStringSlice(m.KeyDeps),
		Scripts:   redactOptionalStringSlice(m.Scripts),
	}
}

// MarshalJSON serializes ManifestSummary with SetEscapeHTML(false) and
// defense-in-depth secret redaction.
func (m ManifestSummary) MarshalJSON() ([]byte, error) {
	type manifestSummaryAlias ManifestSummary
	return prescreens.MarshalJSONNoEscape(manifestSummaryAlias(m.RedactedCopy()))
}

// RepoPolicyCues holds concise, secret-redacted policy and rules facts for a repository.
type RepoPolicyCues struct {
	Mode                string   `json:"mode"`
	Profile             string   `json:"profile"`
	OrchestrationMode   string   `json:"orchestration_mode"`
	DefaultBranch       string   `json:"default_branch"`
	PushPolicy          string   `json:"push_policy,omitempty"`
	TestCommand         []string `json:"test_command,omitempty"`
	ProtectedFiles      []string `json:"protected_files,omitempty"`
	RuleFiles           []string `json:"rule_files,omitempty"`
	HardBlockerHeadings []string `json:"hard_blocker_headings,omitempty"`
	IntentFile          string   `json:"intent_file,omitempty"`
	RulesExcerpt        string   `json:"rules_excerpt,omitempty"`
	IntentExcerpt       string   `json:"intent_excerpt,omitempty"`
}

// RedactedCopy returns a deep copy of RepoPolicyCues with defense-in-depth
// secret redaction applied.
func (p RepoPolicyCues) RedactedCopy() RepoPolicyCues {
	return RepoPolicyCues{
		Mode:                prescreens.RedactSecretsInText(p.Mode),
		Profile:             prescreens.RedactSecretsInText(p.Profile),
		OrchestrationMode:   prescreens.RedactSecretsInText(p.OrchestrationMode),
		DefaultBranch:       prescreens.RedactSecretsInText(p.DefaultBranch),
		PushPolicy:          prescreens.RedactSecretsInText(p.PushPolicy),
		TestCommand:         redactOptionalStringSlice(p.TestCommand),
		ProtectedFiles:      redactOptionalStringSlice(p.ProtectedFiles),
		RuleFiles:           redactOptionalStringSlice(p.RuleFiles),
		HardBlockerHeadings: redactOptionalStringSlice(p.HardBlockerHeadings),
		IntentFile:          prescreens.RedactSecretsInText(p.IntentFile),
		RulesExcerpt:        prescreens.RedactSecretsInText(p.RulesExcerpt),
		IntentExcerpt:       prescreens.RedactSecretsInText(p.IntentExcerpt),
	}
}

// MarshalJSON serializes RepoPolicyCues with SetEscapeHTML(false) and
// defense-in-depth secret redaction.
func (p RepoPolicyCues) MarshalJSON() ([]byte, error) {
	type repoPolicyCuesAlias RepoPolicyCues
	return prescreens.MarshalJSONNoEscape(repoPolicyCuesAlias(p.RedactedCopy()))
}

// RepoContextPacket is the deterministic repository snapshot used for specialist tailoring,
// freshness fingerprinting, and compact context injection alongside matched installed skills.
type RepoContextPacket struct {
	RepoRoot    string            `json:"repo_root"`
	RepoCacheID string            `json:"repo_cache_id"`
	Fingerprint TailorFingerprint `json:"fingerprint"`
	Languages   []string          `json:"languages"`
	Ecosystems  []string          `json:"ecosystems"`
	Runtimes    []string          `json:"runtimes,omitempty"`
	Manifests   []ManifestSummary `json:"manifests"`
	Policy      RepoPolicyCues    `json:"policy"`
	Warnings    []string          `json:"warnings,omitempty"`
}

// RedactedCopy returns a deep copy of RepoContextPacket with guaranteed non-nil
// required slices and defense-in-depth secret redaction applied.
func (p *RepoContextPacket) RedactedCopy() RepoContextPacket {
	if p == nil {
		return RepoContextPacket{
			Languages:  []string{},
			Ecosystems: []string{},
			Manifests:  []ManifestSummary{},
		}
	}
	manifests := make([]ManifestSummary, len(p.Manifests))
	for i, m := range p.Manifests {
		manifests[i] = m.RedactedCopy()
	}
	return RepoContextPacket{
		RepoRoot:    prescreens.RedactSecretsInText(p.RepoRoot),
		RepoCacheID: prescreens.RedactSecretsInText(p.RepoCacheID),
		Fingerprint: p.Fingerprint.RedactedCopy(),
		Languages:   prescreens.RedactStringSlice(p.Languages),
		Ecosystems:  prescreens.RedactStringSlice(p.Ecosystems),
		Runtimes:    redactOptionalStringSlice(p.Runtimes),
		Manifests:   manifests,
		Policy:      p.Policy.RedactedCopy(),
		Warnings:    redactOptionalStringSlice(p.Warnings),
	}
}

// MarshalJSON serializes RepoContextPacket with SetEscapeHTML(false),
// guaranteed non-nil slices (`[]`, never `null`), and defense-in-depth secret
// redaction.
func (p RepoContextPacket) MarshalJSON() ([]byte, error) {
	type repoContextPacketAlias RepoContextPacket
	return prescreens.MarshalJSONNoEscape(repoContextPacketAlias(p.RedactedCopy()))
}

// RepoCacheID resolves repoRoot strictly, normalizes separators and case on
// case-insensitive OSes (windows/darwin), and returns a deterministic 16-char
// lowercase hex SHA-256 prefix identifying the repository in the external cache.
func RepoCacheID(repoRoot string) (string, error) {
	return repoCacheIDWithEnv(repoRoot, nil, runtime.GOOS)
}

func repoCacheIDWithEnv(repoRoot string, env map[string]string, platform string) (string, error) {
	return repoCacheIDForOSWithEnv(repoRoot, runtime.GOOS, env, platform)
}

func repoCacheIDForOSWithEnv(repoRoot, goos string, env map[string]string, platform string) (string, error) {
	trimmed := strings.TrimSpace(repoRoot)
	if trimmed == "" || strings.ContainsRune(trimmed, 0) {
		return "", newSkillsError("repository root must be a non-empty valid path")
	}
	expanded, err := config.ExpandUserWithEnv(trimmed, env, platform)
	if err != nil {
		return "", wrapSkillsError(err, "unable to expand repository root %q: %v", prescreens.RedactSecretsInText(repoRoot), err)
	}
	resolved, resErr := fsutil.ResolveExistingPrefix(expanded)
	if resErr != nil {
		if !errors.Is(resErr, os.ErrNotExist) {
			return "", wrapSkillsError(resErr, "unable to resolve repository root %q: %v", prescreens.RedactSecretsInText(repoRoot), resErr)
		}
		absPath, absErr := filepath.Abs(expanded)
		if absErr != nil {
			return "", wrapSkillsError(resErr, "unable to resolve repository root %q: %v", prescreens.RedactSecretsInText(repoRoot), resErr)
		}
		resolved = absPath
	}
	canonical := canonicalRepoRootKey(resolved, goos)
	sum := sha256.Sum256([]byte(canonical))
	return hex.EncodeToString(sum[:])[:16], nil
}

func canonicalRepoRootKey(resolved, goos string) string {
	clean := filepath.Clean(resolved)
	slashed := filepath.ToSlash(clean)
	if goos == "windows" {
		slashed = strings.ReplaceAll(slashed, `\`, "/")
	}
	if goos == "windows" || goos == "darwin" {
		slashed = strings.ToLower(slashed)
	}
	return slashed
}

type hashedFileEntry struct {
	relPath string
	content string
}

type extractedManifest struct {
	Summary     ManifestSummary // Display-capped (<=24 KeyDeps, <=12 Scripts)
	AllDeps     []string        // Uncapped, sanitized, unique direct dependencies
	AllScripts  []string        // Uncapped, sanitized, unique scripts/targets
	ParseFailed bool            // True when structured JSON/TOML/YAML decoding failed
}

type structuralManifestEntry struct {
	relPath    string
	rawContent string
	extracted  extractedManifest
}

func normalizeDepForStructuralHash(ecosystem, dep string) string {
	switch ecosystem {
	case "JVM / Gradle":
		return normalizeGradleDepForHash(dep)
	case "Docker":
		return normalizeDockerImageForHash(dep)
	default:
		return dep
	}
}

func normalizeGradleDepForHash(dep string) string {
	if at := strings.IndexByte(dep, '@'); at > 0 {
		dep = dep[:at]
	}
	parts := strings.Split(dep, ":")
	if len(parts) >= 2 && parts[0] != "" && parts[1] != "" {
		return parts[0] + ":" + parts[1]
	}
	return dep
}

func normalizeDockerImageForHash(ref string) string {
	if at := strings.IndexByte(ref, '@'); at > 0 {
		ref = ref[:at]
	}
	lastSlash := strings.LastIndexByte(ref, '/')
	lastColon := strings.LastIndexByte(ref, ':')
	if lastColon > lastSlash && lastColon > 0 {
		ref = ref[:lastColon]
	}
	return ref
}

func canonicalSortedUnique(items []string, normalize func(string) string) []string {
	if len(items) == 0 {
		return nil
	}
	out := make([]string, 0, len(items))
	seen := make(map[string]bool, len(items))
	for _, item := range items {
		v := item
		if normalize != nil {
			v = normalize(v)
		}
		v = sanitizeFact(v)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

func computeStructuralStackManifestHash(entries []structuralManifestEntry) string {
	if len(entries) == 0 {
		return "none"
	}
	sorted := slices.Clone(entries)
	sort.Slice(sorted, func(i, j int) bool {
		pi := filepath.ToSlash(sorted[i].relPath)
		pj := filepath.ToSlash(sorted[j].relPath)
		if pi != pj {
			return pi < pj
		}
		return sorted[i].relPath < sorted[j].relPath
	})
	h := sha256.New()
	_, _ = h.Write([]byte(structuralManifestHashVersion))
	_, _ = h.Write([]byte{0})
	for _, e := range sorted {
		canonPath := filepath.ToSlash(e.relPath)
		eco := sanitizeFact(e.extracted.Summary.Ecosystem)
		if e.extracted.ParseFailed || eco == "" || eco == "unknown" {
			normalized := strings.ReplaceAll(strings.ReplaceAll(e.rawContent, "\r\n", "\n"), "\r", "\n")
			_, _ = h.Write([]byte("raw\x00"))
			_, _ = h.Write([]byte(strconv.Itoa(len(canonPath))))
			_, _ = h.Write([]byte{':'})
			_, _ = h.Write([]byte(canonPath))
			_, _ = h.Write([]byte{0})
			_, _ = h.Write([]byte(strconv.Itoa(len(normalized))))
			_, _ = h.Write([]byte{':'})
			_, _ = h.Write([]byte(normalized))
			_, _ = h.Write([]byte{'\n'})
			continue
		}
		langs := canonicalSortedUnique(e.extracted.Summary.Languages, nil)
		rt := sanitizeFact(e.extracted.Summary.Runtime)
		deps := canonicalSortedUnique(e.extracted.AllDeps, func(d string) string {
			return normalizeDepForStructuralHash(eco, d)
		})
		scripts := canonicalSortedUnique(e.extracted.AllScripts, nil)
		_, _ = h.Write([]byte("struct\x00"))
		_, _ = h.Write([]byte(strconv.Itoa(len(canonPath))))
		_, _ = h.Write([]byte{':'})
		_, _ = h.Write([]byte(canonPath))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(eco))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(strings.Join(langs, "\x1f")))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(rt))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(strings.Join(deps, "\x1f")))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(strings.Join(scripts, "\x1f")))
		_, _ = h.Write([]byte{'\n'})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func computeDeterministicHash(entries []hashedFileEntry) string {
	if len(entries) == 0 {
		return "none"
	}
	sorted := slices.Clone(entries)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].relPath < sorted[j].relPath
	})
	h := sha256.New()
	for _, e := range sorted {
		// Normalize CRLF and standalone CR to LF so manifest/rule fingerprints stay
		// invariant across Windows (core.autocrlf = true) and Unix/macOS checkouts
		// while preserving existing LF hashes byte-for-byte.
		normalized := strings.ReplaceAll(strings.ReplaceAll(e.content, "\r\n", "\n"), "\r", "\n")
		_, _ = h.Write([]byte(e.relPath))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(normalized))
		_, _ = h.Write([]byte{'\n'})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// redactTailorContextSecrets chains prescreens.SanitizeSubprocessErrorText
// (which strips URL userinfo credentials and runs prescreens.RedactSecretsInText)
// with additional linear-time RE2 patterns for Bearer/Basic auth headers,
// npm_/glpat-/AIza tokens, and inline secret assignments.
func redactTailorContextSecrets(s string) string {
	if s == "" {
		return ""
	}
	out := prescreens.SanitizeSubprocessErrorText(s)
	lower, skipPre := asciiLowerForPrecheck(out)
	out = redactBearerBasicAuthWithPrecheck(out, lower, skipPre)
	if skipPre || containsAnyNeedle(lower, extraProviderTokenNeedles) {
		out = extraProviderTokenRE.ReplaceAllString(out, "$1[REDACTED]")
	}
	if strings.ContainsAny(out, "=:") && (skipPre || containsAnyNeedle(lower, valEqualsSecretNeedles)) {
		out = redactInlineSecretAssignments(out)
	}
	return out
}

func redactBearerBasicAuth(s string) string {
	lower, skipPre := asciiLowerForPrecheck(s)
	return redactBearerBasicAuthWithPrecheck(s, lower, skipPre)
}

func redactBearerBasicAuthWithPrecheck(s, lower string, skipPre bool) string {
	out := s
	// Pass 1: header-anchored Authorization / Proxy-Authorization (unconditional
	// except placeholders, even for all-lowercase tokens).
	if skipPre || containsAnyNeedle(lower, authHeaderNeedles) {
		out = redactAuthPattern(out, authHeaderBearerBasicRE, false)
	}
	// Pass 2: standalone Bearer/Basic tokens (skip plain English prose words).
	if skipPre || containsAnyNeedle(lower, bearerBasicNeedles) {
		out = redactAuthPattern(out, bearerBasicAuthRE, true)
	}
	return out
}

func isHyphenatedProse(s string) bool {
	if !strings.Contains(s, "-") {
		return false
	}
	parts := strings.Split(s, "-")
	if len(parts) < 2 {
		return false
	}
	for _, seg := range parts {
		if len(seg) < 2 {
			return false
		}
		if !((seg[0] >= 'A' && seg[0] <= 'Z') || (seg[0] >= 'a' && seg[0] <= 'z')) {
			return false
		}
		for i := 1; i < len(seg); i++ {
			if seg[i] < 'a' || seg[i] > 'z' {
				return false
			}
		}
	}
	return true
}

func isSnakeProse(s string) bool {
	if !strings.Contains(s, "_") {
		return false
	}
	parts := strings.Split(s, "_")
	if len(parts) < 2 {
		return false
	}
	for _, seg := range parts {
		if len(seg) == 0 {
			return false
		}
		for i := 0; i < len(seg); i++ {
			if seg[i] < 'a' || seg[i] > 'z' {
				return false
			}
		}
	}
	return true
}

func isBenignBearerBasicToken(core string) bool {
	if plainEnglishWordRE.MatchString(core) {
		return true
	}
	if isHyphenatedProse(core) || isSnakeProse(core) || dottedFileProseRE.MatchString(core) {
		return true
	}
	// Narrow natural CamelCase/PascalCase/acronym tech compounds (e.g. TypeScript, PostgreSQL,
	// Maldrek, camelCase, GitHub, FastAPI, SQLite, GraphQL, macOS) while rejecting random
	// mixed-case or base64 tokens (e.g. dXNlcjpxYXNz, aBcDeFgHiJkLmNoP).
	return naturalTechCompoundRE.MatchString(core)
}

func redactAuthPattern(s string, re *regexp.Regexp, skipPlainWords bool) string {
	matches := re.FindAllStringSubmatchIndex(s, -1)
	if len(matches) == 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	last := 0
	for _, m := range matches {
		if len(m) < 6 {
			continue
		}
		tokStart, tokEnd := m[4], m[5]
		tok := s[tokStart:tokEnd]
		core := strings.TrimRight(tok, ".")
		if core == "" || isPlaceholderSecretValue(core) {
			continue
		}
		if skipPlainWords && isBenignBearerBasicToken(core) {
			continue
		}
		b.WriteString(s[last:tokStart])
		b.WriteString("[REDACTED]")
		last = tokStart + len(core)
	}
	if last == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

func isPlaceholderSecretValue(raw string) bool {
	val := strings.TrimSpace(raw)
	if len(val) >= 2 && ((val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'')) {
		val = strings.TrimSpace(val[1 : len(val)-1])
	}
	if val == "" {
		return true
	}
	if strings.HasPrefix(val, "$") || (strings.HasPrefix(val, "<") && strings.HasSuffix(val, ">")) ||
		(strings.HasPrefix(val, "{") && strings.HasSuffix(val, "}")) {
		return true
	}
	lower := strings.ToLower(val)
	switch lower {
	case "true", "false", "null", "none", "redacted", "[redacted]", "***redacted***", "changeme", "placeholder", "example", "dummy", "test":
		return true
	}
	return strings.HasPrefix(lower, "your_") ||
		strings.HasPrefix(lower, "your-") ||
		strings.HasPrefix(lower, "example_") ||
		strings.Contains(lower, "redacted")
}

func redactInlineSecretAssignments(s string) string {
	matches := inlineSecretAssignRE.FindAllStringSubmatchIndex(s, -1)
	if len(matches) == 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	last := 0
	for _, m := range matches {
		if len(m) < 8 {
			continue
		}
		valStart, valEnd := m[6], m[7]
		if isPlaceholderSecretValue(s[valStart:valEnd]) {
			continue
		}
		b.WriteString(s[last:valStart])
		b.WriteString("[REDACTED]")
		last = valEnd
	}
	if last == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

// InspectRepoContext inspects root-level stack manifests, harness rule files,
// .maldrek.toml, and docs.intent strictly confined inside repoRoot via Go 1.24 os.Root.
// All extracted snippets are secret-redacted and terminal-sanitized.
func InspectRepoContext(
	ctx context.Context,
	repoRoot string,
	cfg *config.Config,
	opts TailorContextOptions,
) (*RepoContextPacket, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if cfg != nil && cfg.Mode == config.ModeExcluded {
		return nil, newSkillsError("directory is excluded by user config (projectless.exclude_paths)")
	}

	trimmedRoot := strings.TrimSpace(repoRoot)
	if trimmedRoot == "" || strings.ContainsRune(trimmedRoot, 0) {
		return nil, newSkillsError("repository root must be a non-empty valid path")
	}
	expanded, err := config.ExpandUserWithEnv(trimmedRoot, opts.Env, opts.Platform)
	if err != nil {
		return nil, wrapSkillsError(err, "unable to expand repository root %q: %v", prescreens.RedactSecretsInText(repoRoot), err)
	}
	resolvedRoot, err := fsutil.ResolveExistingPrefix(expanded)
	if err != nil {
		return nil, wrapSkillsError(err, "unable to resolve repository directory %q: %v", prescreens.RedactSecretsInText(repoRoot), err)
	}
	info, statErr := os.Stat(resolvedRoot)
	if statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			return nil, newSkillsError("repository directory does not exist: %s", repoRoot)
		}
		return nil, wrapSkillsError(statErr, "unable to inspect repository directory %q: %v", prescreens.RedactSecretsInText(repoRoot), statErr)
	}
	if !info.IsDir() {
		return nil, newSkillsError("repository path is not a directory: %s", resolvedRoot)
	}

	cacheID, err := repoCacheIDWithEnv(resolvedRoot, opts.Env, opts.Platform)
	if err != nil {
		return nil, err
	}

	rootHandle, err := os.OpenRoot(resolvedRoot)
	if err != nil {
		return nil, wrapSkillsError(err, "unable to open repository root %q: %v", prescreens.RedactSecretsInText(resolvedRoot), err)
	}
	defer rootHandle.Close()

	warnings := make([]string, 0)
	addWarning := func(msg string) {
		safe := sanitizeFact(msg)
		if safe != "" && !slices.Contains(warnings, safe) {
			warnings = append(warnings, safe)
		}
	}

	// Discover candidate root manifests: bounded fixed list + bounded wildcard project files.
	// Actual opened/read manifests are capped strictly by inspectedCount < maxInspectedManifests.
	wildcardFiles := discoverWildcardRootProjectFiles(rootHandle)
	candidates := make([]string, 0, len(fixedStackManifests)+len(wildcardFiles))
	seenCandidates := make(map[string]bool, len(fixedStackManifests)+len(wildcardFiles))
	for _, name := range fixedStackManifests {
		if !seenCandidates[name] {
			seenCandidates[name] = true
			candidates = append(candidates, name)
		}
	}
	for _, name := range wildcardFiles {
		if !seenCandidates[name] {
			seenCandidates[name] = true
			candidates = append(candidates, name)
		}
	}

	manifests := make([]ManifestSummary, 0)
	manifestEntries := make([]structuralManifestEntry, 0)
	langSet := make(map[string]bool)
	ecoSet := make(map[string]bool)
	runtimeSet := make(map[string]bool)
	var languages, ecosystems, runtimes []string

	addLang := func(v string) {
		v = sanitizeFact(v)
		if v != "" && !langSet[v] {
			langSet[v] = true
			languages = append(languages, v)
		}
	}
	addEco := func(v string) {
		v = sanitizeFact(v)
		if v != "" && !ecoSet[v] {
			ecoSet[v] = true
			ecosystems = append(ecosystems, v)
		}
	}
	addRuntime := func(v string) {
		v = sanitizeFact(v)
		if v != "" && !runtimeSet[v] {
			runtimeSet[v] = true
			runtimes = append(runtimes, v)
		}
	}

	inspectedCount := 0
	for _, relPath := range candidates {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if inspectedCount >= maxInspectedManifests {
			break
		}
		content, ok, warnMsg := readConfinedRepoFile(rootHandle, relPath, maxManifestReadBytes)
		if warnMsg != "" {
			addWarning(warnMsg)
		}
		if !ok {
			continue
		}
		inspectedCount++
		extracted := extractManifestWithDetails(relPath, content)
		manifestEntries = append(manifestEntries, structuralManifestEntry{
			relPath:    relPath,
			rawContent: content,
			extracted:  extracted,
		})
		summary := extracted.Summary
		summary.Path = sanitizeFact(relPath)
		manifests = append(manifests, summary)
		addEco(summary.Ecosystem)
		for _, l := range summary.Languages {
			addLang(l)
		}
		if summary.Runtime != "" {
			addRuntime(summary.Runtime)
		}
	}

	// Inspect repo rules, .maldrek.toml, and docs.intent strictly inside os.Root.
	policy := RepoPolicyCues{
		Mode:              config.ModeGlobal,
		Profile:           "standard",
		OrchestrationMode: "auto",
		DefaultBranch:     "main",
		PushPolicy:        config.DefaultGitPushPolicy,
	}
	if cfg != nil {
		if cfg.Mode != "" {
			policy.Mode = sanitizeFact(cfg.Mode)
		}
		if cfg.Profile != "" {
			policy.Profile = sanitizeFact(cfg.Profile)
		}
		if cfg.OrchestrationMode != "" {
			policy.OrchestrationMode = sanitizeFact(cfg.OrchestrationMode)
		}
		if cfg.Git.DefaultBranch != "" {
			policy.DefaultBranch = sanitizeFact(cfg.Git.DefaultBranch)
		}
		if cfg.Git.PushPolicy != "" {
			policy.PushPolicy = sanitizeFact(cfg.Git.PushPolicy)
		}
		if len(cfg.Tests.Command) > 0 {
			redactedCmd := make([]string, 0, len(cfg.Tests.Command))
			for _, arg := range cfg.Tests.Command {
				redactedCmd = append(redactedCmd, sanitizeFact(arg))
			}
			policy.TestCommand = redactedCmd
		}
		if len(cfg.Bar.ProtectedFiles) > 0 {
			pf := make([]string, 0, len(cfg.Bar.ProtectedFiles))
			for _, p := range cfg.Bar.ProtectedFiles {
				pf = append(pf, sanitizeFact(p))
			}
			policy.ProtectedFiles = pf
		}
	}

	allRuleFiles := harnesses.AllRepoRuleCandidates()
	ruleCandidates := make([]string, 0, len(allRuleFiles)+3)
	ruleCandidates = append(ruleCandidates, config.ConfigFilename)
	if cfg != nil && cfg.LegacyConfigActive {
		ruleCandidates = append(ruleCandidates, config.LegacyConfigFilename)
	} else if _, err := os.Lstat(filepath.Join(repoRoot, config.ConfigFilename)); errors.Is(err, os.ErrNotExist) {
		if _, legErr := os.Lstat(filepath.Join(repoRoot, config.LegacyConfigFilename)); legErr == nil {
			ruleCandidates = append(ruleCandidates, config.LegacyConfigFilename)
		}
	}
	for _, rc := range allRuleFiles {
		if !slices.Contains(ruleCandidates, rc) {
			ruleCandidates = append(ruleCandidates, rc)
		}
	}
	intentRel := ""
	if cfg != nil && strings.TrimSpace(cfg.Docs.Intent) != "" {
		if cleanedIntent, valErr := config.ValidateRelPath(cfg.Docs.Intent, "docs.intent", false); valErr == nil {
			intentRel = cleanedIntent
			if !slices.Contains(ruleCandidates, intentRel) {
				ruleCandidates = append(ruleCandidates, intentRel)
			}
		} else {
			addWarning(fmt.Sprintf("skipped docs.intent: %v", valErr))
		}
	}

	rulesHashEntries := make([]hashedFileEntry, 0, len(ruleCandidates))
	agentsContent := ""
	ruleFileSet := make(map[string]bool, len(allRuleFiles))
	for _, rc := range allRuleFiles {
		ruleFileSet[rc] = true
	}
	for _, relPath := range ruleCandidates {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var content string
		var ok bool
		if relPath == "AGENTS.md" && opts.AgentsMDOverride != nil {
			content = *opts.AgentsMDOverride
			ok = true
		} else {
			var warnMsg string
			content, ok, warnMsg = readConfinedRepoFile(rootHandle, relPath, maxManifestReadBytes)
			if warnMsg != "" {
				addWarning(warnMsg)
			}
		}
		if !ok {
			continue
		}
		rulesHashEntries = append(rulesHashEntries, hashedFileEntry{
			relPath: relPath,
			content: content,
		})
		if ruleFileSet[relPath] {
			if relPath == "AGENTS.md" {
				agentsContent = content
			}
			policy.RuleFiles = append(policy.RuleFiles, relPath)
			if policy.RulesExcerpt == "" {
				if excerpt := extractRuleExcerpt(content, relPath); excerpt != "" {
					policy.RulesExcerpt = excerpt
				}
			}
		}
		if intentRel != "" && relPath == intentRel {
			policy.IntentFile = sanitizeFact(intentRel)
			policy.IntentExcerpt = extractPolicyText(content)
		}
	}
	if rawHeadings := ExtractHardBlockerHeadings(agentsContent); len(rawHeadings) > 0 {
		headings := make([]string, 0, len(rawHeadings))
		seenSanitized := make(map[string]bool, len(rawHeadings))
		for _, h := range rawHeadings {
			safe := sanitizeFact(h)
			if safe == "" {
				continue
			}
			key := strings.ToLower(safe)
			if seenSanitized[key] {
				continue
			}
			seenSanitized[key] = true
			headings = append(headings, safe)
		}
		if len(headings) > 0 {
			policy.HardBlockerHeadings = headings
		}
	}

	ver := sanitizeFact(opts.MaldrekVersion)
	if ver == "" {
		ver = sanitizeFact(version.Version)
	}

	return &RepoContextPacket{
		RepoRoot:    resolvedRoot,
		RepoCacheID: cacheID,
		Fingerprint: TailorFingerprint{
			MaldrekVersion:    ver,
			StackManifestHash: computeStructuralStackManifestHash(manifestEntries),
			RulesHash:         computeDeterministicHash(rulesHashEntries),
		},
		Languages:  nonNilStrings(languages),
		Ecosystems: nonNilStrings(ecosystems),
		Runtimes:   runtimes,
		Manifests:  manifests,
		Policy:     policy,
		Warnings:   warnings,
	}, nil
}

func discoverWildcardRootProjectFiles(rootHandle *os.Root) []string {
	dirFile, err := rootHandle.Open(".")
	if err != nil {
		return nil
	}
	defer dirFile.Close()

	entries, err := dirFile.ReadDir(maxRootDirScanEntries)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil
	}
	var matched []string
	for _, e := range entries {
		name := e.Name()
		lower := strings.ToLower(name)
		if strings.HasSuffix(lower, ".csproj") ||
			strings.HasSuffix(lower, ".vbproj") ||
			strings.HasSuffix(lower, ".fsproj") ||
			strings.HasSuffix(lower, ".uproject") ||
			strings.HasSuffix(lower, ".rockspec") ||
			strings.HasSuffix(lower, ".psd1") {
			matched = append(matched, name)
		}
	}
	sort.Strings(matched)
	if len(matched) > maxWildcardProjectFiles {
		matched = matched[:maxWildcardProjectFiles]
	}
	return matched
}

func readConfinedRepoFile(rootHandle *os.Root, relPath string, maxBytes int64) (content string, ok bool, warning string) {
	linfo, lerr := rootHandle.Lstat(relPath)
	if lerr != nil {
		if errors.Is(lerr, os.ErrNotExist) {
			return "", false, ""
		}
		return "", false, fmt.Sprintf("skipped %s: %v", relPath, lerr)
	}
	if fsutil.IsInfoSymlinkOrJunction(linfo) {
		return "", false, fmt.Sprintf("skipped %s: refusing symlink or junction", relPath)
	}
	if !linfo.Mode().IsRegular() {
		return "", false, fmt.Sprintf("skipped %s: not a regular file", relPath)
	}
	text, err := fsutil.ReadRegularUTF8Bounded(filepath.Join(rootHandle.Name(), relPath), maxBytes)
	if err != nil {
		return "", false, fmt.Sprintf("skipped %s: %v", relPath, err)
	}
	return text, true, ""
}

func sanitizeFact(s string) string {
	pass1 := redactTailorContextSecrets(s)
	cleaned := SanitizeTerminalText(pass1)
	if cleaned == pass1 {
		return cleaned
	}
	return redactTailorContextSecrets(cleaned)
}

// stripManagedBlockFailClosed removes a valid standalone Maldrek managed
// block outside fenced code blocks via markers.RemoveManagedBlock. On any
// malformed marker error (*markers.MarkerError), it fails closed by returning
// content intact so no unmanaged rules or `(Hard Blocker)` headings can ever
// be silently swallowed.
func stripManagedBlockFailClosed(content, filename string) string {
	stripped, _, err := markers.RemoveManagedBlock(content, filename)
	if err != nil {
		return content
	}
	legStripped, legRemoved, legErr := markers.RemoveLegacyManagedBlock(stripped, filename)
	if legErr != nil {
		return content
	}
	if legRemoved {
		return legStripped
	}
	return stripped
}

func extractRuleExcerpt(raw, filename string) string {
	stripped := stripManagedBlockFailClosed(raw, filename)
	if strings.TrimSpace(stripped) == "" {
		return ""
	}
	return extractPolicyText(stripped)
}

// ExtractHardBlockerHeadings deterministically extracts all `(Hard Blocker)`
// headings from the unmanaged portion of AGENTS.md using mdutil's CommonMark
// goldmark AST parser (ignoring managed blocks and fenced/indented code blocks).
// Each returned heading has its `(Hard Blocker)` tag removed, inline backticks
// and bold/italic markers (`*`, `_`) stripped, whitespace collapsed, surrounding
// punctuation/spaces trimmed, and duplicates removed in document order.
func ExtractHardBlockerHeadings(agentsMD string) []string {
	if strings.TrimSpace(agentsMD) == "" {
		return nil
	}
	unmanaged := stripManagedBlockFailClosed(agentsMD, "AGENTS.md")
	if strings.TrimSpace(unmanaged) == "" || !hardBlockerTagRE.MatchString(unmanaged) {
		return nil
	}
	doc := mdutil.ParseGFM(unmanaged, mdutil.ParseOptions{})
	var out []string
	seen := make(map[string]bool)
	for _, h := range doc.Headings() {
		if !hardBlockerTagRE.MatchString(h.Text) {
			continue
		}
		cleaned := hardBlockerTagRE.ReplaceAllString(h.Text, " ")
		cleaned = hardBlockerInlineStripper.Replace(cleaned)
		cleaned = strings.Join(strings.Fields(cleaned), " ")
		cleaned = strings.Trim(cleaned, " \t\r\n-:;,.—–/|")
		if cleaned == "" {
			continue
		}
		key := strings.ToLower(cleaned)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, cleaned)
	}
	return out
}

// extractPolicyText normalizes line endings, runs secret redaction and multiline
// terminal sanitization across the complete text (bounded strictly by
// maxManifestReadBytes on read), and trims outer blank lines with zero inline truncation.
func extractPolicyText(raw string) string {
	if raw == "" {
		return ""
	}
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	redacted := redactTailorContextSecrets(normalized)
	cleaned := SanitizeMultilineTerminalText(redacted)
	if cleaned != redacted {
		cleaned = redactTailorContextSecrets(cleaned)
	}
	return strings.Trim(cleaned, "\n")
}

func capManifestSummary(s ManifestSummary) ManifestSummary {
	if len(s.KeyDeps) > maxExtractedDeps {
		s.KeyDeps = slices.Clone(s.KeyDeps[:maxExtractedDeps])
	} else {
		s.KeyDeps = slices.Clone(s.KeyDeps)
	}
	if len(s.Scripts) > maxExtractedScripts {
		s.Scripts = slices.Clone(s.Scripts[:maxExtractedScripts])
	} else {
		s.Scripts = slices.Clone(s.Scripts)
	}
	return s
}

func finishExtractedManifest(s ManifestSummary, parseFailed bool) extractedManifest {
	return extractedManifest{
		Summary:     capManifestSummary(s),
		AllDeps:     s.KeyDeps,
		AllScripts:  s.Scripts,
		ParseFailed: parseFailed,
	}
}

func extractManifestSummary(relPath, content string) ManifestSummary {
	return extractManifestWithDetails(relPath, content).Summary
}

func extractManifestWithDetails(relPath, content string) extractedManifest {
	content = strings.ReplaceAll(strings.ReplaceAll(content, "\r\n", "\n"), "\r", "\n")
	lower := strings.ToLower(path.Base(relPath))
	// Structured JSON/TOML/YAML decoders parse full values before redaction via sanitizeFact
	// (so inline-secret redaction cannot break JSON/TOML/YAML syntax such as turning unquoted
	// tokens into `***REDACTED***` alias markers).
	switch {
	case lower == "package.json":
		s, failed := extractPackageJSON(relPath, content)
		return finishExtractedManifest(s, failed)
	case lower == "pyproject.toml":
		s, failed := extractPyprojectTOML(relPath, content)
		return finishExtractedManifest(s, failed)
	case lower == "cargo.toml":
		s, failed := extractCargoTOML(relPath, content)
		return finishExtractedManifest(s, failed)
	case lower == "composer.json":
		s, failed := extractComposerJSON(relPath, content)
		return finishExtractedManifest(s, failed)
	case lower == "gleam.toml":
		s, failed := extractGleamTOML(relPath, content)
		return finishExtractedManifest(s, failed)
	case lower == "renv.lock":
		s, failed := extractRenvLock(relPath, content)
		return finishExtractedManifest(s, failed)
	case strings.HasSuffix(lower, ".uproject"):
		s, failed := extractUProject(relPath, content)
		return finishExtractedManifest(s, failed)
	case lower == "pubspec.yaml":
		s, failed := extractPubspecYAML(relPath, content)
		return finishExtractedManifest(s, failed)
	case lower == "chart.yaml":
		s, failed := extractChartYAML(relPath, content)
		return finishExtractedManifest(s, failed)
	case lower == "docker-compose.yml":
		s, failed := extractDockerCompose(relPath, content)
		return finishExtractedManifest(s, failed)
	}

	// All regex/line-based manifest extractors receive secret-redacted text BEFORE
	// any length-bounded regex capture so secrets can never be truncated below
	// redaction-pattern length.
	redacted := redactTailorContextSecrets(content)
	switch {
	case lower == "go.mod":
		return finishExtractedManifest(parseGoModSummary(relPath, redacted), false)
	case lower == "requirements.txt":
		return finishExtractedManifest(parseRequirementsTxtSummary(relPath, redacted), false)
	case lower == "pom.xml":
		return finishExtractedManifest(parsePomXMLSummary(relPath, redacted), false)
	case lower == "build.gradle" || lower == "build.gradle.kts":
		return finishExtractedManifest(parseGradleSummary(relPath, redacted, lower == "build.gradle.kts"), false)
	case lower == "gemfile":
		return finishExtractedManifest(parseGemfileSummary(relPath, redacted), false)
	case lower == "package.swift":
		return finishExtractedManifest(parsePackageSwiftSummary(relPath, redacted), false)
	case lower == "project.godot":
		return finishExtractedManifest(parseGodotSummary(relPath, redacted), false)
	case lower == "mix.exs":
		return finishExtractedManifest(parseMixExsSummary(relPath, redacted), false)
	case lower == "build.zig":
		return finishExtractedManifest(parseBuildZigSummary(relPath, redacted), false)
	case lower == "build.zig.zon":
		return finishExtractedManifest(parseBuildZigZonSummary(relPath, redacted), false)
	case lower == "build.sbt":
		return finishExtractedManifest(parseBuildSbtSummary(relPath, redacted), false)
	case lower == "cmakelists.txt":
		return finishExtractedManifest(parseCMakeSummary(relPath, redacted), false)
	case lower == "description":
		return finishExtractedManifest(parseRDescriptionSummary(relPath, redacted), false)
	case lower == "cpanfile":
		return finishExtractedManifest(parseCpanfileSummary(relPath, redacted), false)
	case lower == "makefile.pl":
		return finishExtractedManifest(parsePerlBuildPLSummary(relPath, redacted, "Perl / ExtUtils::MakeMaker"), false)
	case lower == "build.pl":
		return finishExtractedManifest(parsePerlBuildPLSummary(relPath, redacted, "Perl / Module::Build"), false)
	case lower == ".terraform.lock.hcl" || lower == "versions.tf":
		return finishExtractedManifest(parseTerraformManifestSummary(relPath, redacted), false)
	case lower == "makefile":
		return finishExtractedManifest(parseMakefileSummary(relPath, redacted), false)
	case lower == "dockerfile":
		return finishExtractedManifest(parseDockerfileSummary(relPath, redacted), false)
	case strings.HasSuffix(lower, ".csproj"):
		return finishExtractedManifest(parseDotNetProjSummary(relPath, redacted, "C#"), false)
	case strings.HasSuffix(lower, ".vbproj"):
		return finishExtractedManifest(parseDotNetProjSummary(relPath, redacted, "VB.NET"), false)
	case strings.HasSuffix(lower, ".fsproj"):
		return finishExtractedManifest(parseDotNetProjSummary(relPath, redacted, "F#"), false)
	case strings.HasSuffix(lower, ".rockspec"):
		return finishExtractedManifest(parseLuaRockspecSummary(relPath, redacted), false)
	case strings.HasSuffix(lower, ".psd1"):
		return finishExtractedManifest(parsePowerShellPSD1Summary(relPath, redacted), false)
	default:
		return extractedManifest{
			Summary: ManifestSummary{Path: relPath, Ecosystem: "unknown"},
		}
	}
}

func appendUnique(dst []string, seen map[string]bool, val string) []string {
	v := sanitizeFact(val)
	if v == "" || seen[v] {
		return dst
	}
	seen[v] = true
	return append(dst, v)
}

func parseGoModSummary(relPath, content string) ManifestSummary {
	summary := ManifestSummary{
		Path:      relPath,
		Ecosystem: "Go",
		Languages: []string{"Go"},
	}
	seenDeps := make(map[string]bool)
	inRequire := false
	for _, rawLine := range strings.Split(content, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "//") {
			continue
		}
		if strings.HasPrefix(line, "go ") && summary.Runtime == "" {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				summary.Runtime = sanitizeFact("go " + fields[1])
			}
			continue
		}
		if strings.HasPrefix(line, "require (") || line == "require(" {
			inRequire = true
			continue
		}
		if inRequire {
			if line == ")" {
				inRequire = false
				continue
			}
			if strings.Contains(line, "// indirect") {
				continue
			}
			fields := strings.Fields(line)
			if len(fields) >= 1 {
				summary.KeyDeps = appendUnique(summary.KeyDeps, seenDeps, fields[0])
			}
			continue
		}
		if strings.HasPrefix(line, "require ") && !strings.Contains(line, "// indirect") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				summary.KeyDeps = appendUnique(summary.KeyDeps, seenDeps, fields[1])
			}
		}
	}
	return summary
}

func extractPackageJSON(relPath, content string) (ManifestSummary, bool) {
	summary := ManifestSummary{
		Path:      relPath,
		Ecosystem: "Node.js",
		Languages: []string{"JavaScript"},
	}
	var pkg struct {
		PackageManager  string            `json:"packageManager"`
		Engines         map[string]string `json:"engines"`
		Dependencies    map[string]string `json:"dependencies"`
		DevDependencies map[string]string `json:"devDependencies"`
		Scripts         map[string]string `json:"scripts"`
	}
	if err := json.Unmarshal([]byte(content), &pkg); err != nil {
		return summary, true
	}

	var rtParts []string
	if nodeVer := strings.TrimSpace(pkg.Engines["node"]); nodeVer != "" {
		rtParts = append(rtParts, "node "+nodeVer)
	}
	if pm := strings.TrimSpace(pkg.PackageManager); pm != "" {
		rtParts = append(rtParts, pm)
	}
	if len(rtParts) > 0 {
		summary.Runtime = sanitizeFact(strings.Join(rtParts, ", "))
	}

	if _, hasTS := pkg.DevDependencies["typescript"]; hasTS {
		summary.Languages = []string{"TypeScript", "JavaScript"}
	} else if _, hasTS := pkg.Dependencies["typescript"]; hasTS {
		summary.Languages = []string{"TypeScript", "JavaScript"}
	}

	depNames := make([]string, 0, len(pkg.Dependencies)+len(pkg.DevDependencies))
	for k := range pkg.Dependencies {
		depNames = append(depNames, k)
	}
	sort.Strings(depNames)
	devNames := make([]string, 0, len(pkg.DevDependencies))
	for k := range pkg.DevDependencies {
		devNames = append(devNames, k)
	}
	sort.Strings(devNames)
	seenDeps := make(map[string]bool)
	for _, k := range depNames {
		summary.KeyDeps = appendUnique(summary.KeyDeps, seenDeps, k)
	}
	for _, k := range devNames {
		summary.KeyDeps = appendUnique(summary.KeyDeps, seenDeps, k)
	}

	// Emit script names only (matching composer.json and Makefile) so raw shell
	// command bodies and any inline credentials never enter the context packet.
	scriptNames := make([]string, 0, len(pkg.Scripts))
	for k := range pkg.Scripts {
		scriptNames = append(scriptNames, k)
	}
	sort.Strings(scriptNames)
	seenScripts := make(map[string]bool)
	for _, k := range scriptNames {
		summary.Scripts = appendUnique(summary.Scripts, seenScripts, k)
	}
	return summary, false
}

func extractPyprojectTOML(relPath, content string) (ManifestSummary, bool) {
	summary := ManifestSummary{
		Path:      relPath,
		Ecosystem: "Python",
		Languages: []string{"Python"},
	}
	var raw map[string]any
	if err := toml.Unmarshal([]byte(content), &raw); err != nil {
		return summary, true
	}
	seenDeps := make(map[string]bool)
	if proj, ok := raw["project"].(map[string]any); ok {
		if reqPy, ok := proj["requires-python"].(string); ok && strings.TrimSpace(reqPy) != "" {
			summary.Runtime = sanitizeFact("python " + strings.TrimSpace(reqPy))
		}
		if deps, ok := proj["dependencies"].([]any); ok {
			for _, d := range deps {
				if ds, ok := d.(string); ok {
					redactedDep := redactTailorContextSecrets(strings.TrimSpace(ds))
					if strings.Contains(redactedDep, "***REDACTED***") || strings.Contains(redactedDep, "[REDACTED]") {
						continue
					}
					if m := reqPkgNameRE.FindStringSubmatch(redactedDep); len(m) == 2 {
						summary.KeyDeps = appendUnique(summary.KeyDeps, seenDeps, m[1])
					}
				}
			}
		}
	}
	if tool, ok := raw["tool"].(map[string]any); ok {
		if poetry, ok := tool["poetry"].(map[string]any); ok {
			if pdeps, ok := poetry["dependencies"].(map[string]any); ok {
				keys := make([]string, 0, len(pdeps))
				for k := range pdeps {
					keys = append(keys, k)
				}
				sort.Strings(keys)
				for _, k := range keys {
					if strings.EqualFold(k, "python") {
						if pyStr, ok := pdeps[k].(string); ok && summary.Runtime == "" {
							summary.Runtime = sanitizeFact("python " + strings.TrimSpace(pyStr))
						}
						continue
					}
					summary.KeyDeps = appendUnique(summary.KeyDeps, seenDeps, k)
				}
			}
		}
		seenScripts := make(map[string]bool)
		toolNames := make([]string, 0, len(tool))
		for k := range tool {
			toolNames = append(toolNames, k)
		}
		sort.Strings(toolNames)
		for _, k := range toolNames {
			switch strings.ToLower(k) {
			case "pytest", "ruff", "mypy", "pyright", "black", "flake8", "uv", "hatch", "poetry":
				summary.Scripts = appendUnique(summary.Scripts, seenScripts, "tool."+k)
			}
		}
	}
	return summary, false
}

func parseRequirementsTxtSummary(relPath, content string) ManifestSummary {
	summary := ManifestSummary{
		Path:      relPath,
		Ecosystem: "Python",
		Languages: []string{"Python"},
	}
	seenDeps := make(map[string]bool)
	for _, rawLine := range strings.Split(content, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "-") {
			continue
		}
		if strings.Contains(line, "://") || strings.Contains(line, "***REDACTED***") || strings.Contains(line, "[REDACTED]") {
			continue
		}
		if m := reqPkgNameRE.FindStringSubmatch(line); len(m) == 2 {
			summary.KeyDeps = appendUnique(summary.KeyDeps, seenDeps, m[1])
		}
	}
	return summary
}

func extractCargoTOML(relPath, content string) (ManifestSummary, bool) {
	summary := ManifestSummary{
		Path:      relPath,
		Ecosystem: "Rust / Cargo",
		Languages: []string{"Rust"},
	}
	var raw map[string]any
	if err := toml.Unmarshal([]byte(content), &raw); err != nil {
		return summary, true
	}
	var rtParts []string
	if pkg, ok := raw["package"].(map[string]any); ok {
		if ed, ok := pkg["edition"].(string); ok && ed != "" {
			rtParts = append(rtParts, "edition "+ed)
		}
		if rv, ok := pkg["rust-version"].(string); ok && rv != "" {
			rtParts = append(rtParts, "rust "+rv)
		}
	}
	if len(rtParts) > 0 {
		summary.Runtime = sanitizeFact(strings.Join(rtParts, ", "))
	}
	seenDeps := make(map[string]bool)
	for _, sec := range []string{"dependencies", "dev-dependencies"} {
		if deps, ok := raw[sec].(map[string]any); ok {
			keys := make([]string, 0, len(deps))
			for k := range deps {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				summary.KeyDeps = appendUnique(summary.KeyDeps, seenDeps, k)
			}
		}
	}
	return summary, false
}

func parsePomXMLSummary(relPath, content string) ManifestSummary {
	summary := ManifestSummary{
		Path:      relPath,
		Ecosystem: "Java / Maven",
		Languages: []string{"Java"},
	}
	if m := pomJavaVerRE.FindStringSubmatch(content); len(m) == 2 {
		summary.Runtime = sanitizeFact("java " + strings.TrimSpace(m[1]))
	}
	seenDeps := make(map[string]bool)
	for _, m := range pomArtifactRE.FindAllStringSubmatch(content, -1) {
		if len(m) == 2 {
			summary.KeyDeps = appendUnique(summary.KeyDeps, seenDeps, m[1])
		}
	}
	return summary
}

func parseGradleSummary(relPath, content string, isKTS bool) ManifestSummary {
	langs := []string{"Java"}
	if isKTS || strings.Contains(strings.ToLower(content), "kotlin") {
		langs = []string{"Kotlin", "Java"}
	}
	summary := ManifestSummary{
		Path:      relPath,
		Ecosystem: "JVM / Gradle",
		Languages: langs,
	}
	if m := gradleToolchainRE.FindStringSubmatch(content); len(m) == 2 {
		if v := strings.Trim(m[1], `"'`); v != "" {
			summary.Runtime = sanitizeFact("jvm " + v)
		}
	}
	seenDeps := make(map[string]bool)
	for _, m := range gradleDepRE.FindAllStringSubmatch(content, -1) {
		if len(m) == 2 {
			summary.KeyDeps = appendUnique(summary.KeyDeps, seenDeps, m[1])
		}
	}
	return summary
}

func parseGemfileSummary(relPath, content string) ManifestSummary {
	summary := ManifestSummary{
		Path:      relPath,
		Ecosystem: "Ruby / Bundler",
		Languages: []string{"Ruby"},
	}
	seenDeps := make(map[string]bool)
	for _, line := range strings.Split(content, "\n") {
		if summary.Runtime == "" {
			if m := rubyVerRE.FindStringSubmatch(line); len(m) == 2 {
				summary.Runtime = sanitizeFact("ruby " + m[1])
			}
		}
		if m := gemDeclRE.FindStringSubmatch(line); len(m) == 2 {
			summary.KeyDeps = appendUnique(summary.KeyDeps, seenDeps, m[1])
		}
	}
	return summary
}

func extractComposerJSON(relPath, content string) (ManifestSummary, bool) {
	summary := ManifestSummary{
		Path:      relPath,
		Ecosystem: "PHP / Composer",
		Languages: []string{"PHP"},
	}
	var comp struct {
		Require    map[string]string `json:"require"`
		RequireDev map[string]string `json:"require-dev"`
		Scripts    map[string]any    `json:"scripts"`
	}
	if err := json.Unmarshal([]byte(content), &comp); err != nil {
		return summary, true
	}
	if phpVer := strings.TrimSpace(comp.Require["php"]); phpVer != "" {
		summary.Runtime = sanitizeFact("php " + phpVer)
	}
	keys := make([]string, 0, len(comp.Require))
	for k := range comp.Require {
		if k != "php" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	seenDeps := make(map[string]bool)
	for _, k := range keys {
		summary.KeyDeps = appendUnique(summary.KeyDeps, seenDeps, k)
	}
	devKeys := make([]string, 0, len(comp.RequireDev))
	for k := range comp.RequireDev {
		devKeys = append(devKeys, k)
	}
	sort.Strings(devKeys)
	for _, k := range devKeys {
		summary.KeyDeps = appendUnique(summary.KeyDeps, seenDeps, k)
	}
	scriptKeys := make([]string, 0, len(comp.Scripts))
	for k := range comp.Scripts {
		scriptKeys = append(scriptKeys, k)
	}
	sort.Strings(scriptKeys)
	seenScripts := make(map[string]bool)
	for _, k := range scriptKeys {
		summary.Scripts = appendUnique(summary.Scripts, seenScripts, k)
	}
	return summary, false
}

// parseYAMLMappingRoot decodes content into a top-level yaml.MappingNode via
// go.yaml.in/yaml/v4 without expanding YAML aliases.
func parseYAMLMappingRoot(content string) *yaml.Node {
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(content), &doc); err != nil {
		return nil
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil
	}
	return doc.Content[0]
}

// yamlScalarValue returns a trimmed non-empty scalar string strictly from a
// yaml.ScalarNode, never dereferencing yaml.AliasNode (zero alias expansion).
func yamlScalarValue(n *yaml.Node) (string, bool) {
	if n == nil || n.Kind != yaml.ScalarNode || n.Tag == "!!null" {
		return "", false
	}
	val := strings.TrimSpace(n.Value)
	return val, val != ""
}

// yamlMappingScalar looks up the first matching scalar targetKey inside a
// yaml.MappingNode and returns its scalar value without expanding YAML aliases.
func yamlMappingScalar(m *yaml.Node, targetKey string) (string, bool) {
	if m == nil || m.Kind != yaml.MappingNode {
		return "", false
	}
	for j := 0; j+1 < len(m.Content); j += 2 {
		if k, ok := yamlScalarValue(m.Content[j]); ok && k == targetKey {
			return yamlScalarValue(m.Content[j+1])
		}
	}
	return "", false
}

func parsePubspecYAMLSummary(relPath, content string) ManifestSummary {
	s, _ := extractPubspecYAML(relPath, content)
	return capManifestSummary(s)
}

func extractPubspecYAML(relPath, content string) (ManifestSummary, bool) {
	summary := ManifestSummary{
		Path:      relPath,
		Ecosystem: "Dart / Flutter",
		Languages: []string{"Dart"},
	}
	root := parseYAMLMappingRoot(content)
	if root == nil {
		return summary, true
	}
	seenDeps := make(map[string]bool)
	for i := 0; i+1 < len(root.Content); i += 2 {
		key, ok := yamlScalarValue(root.Content[i])
		if !ok {
			continue
		}
		valNode := root.Content[i+1]
		if valNode.Kind != yaml.MappingNode {
			continue
		}
		switch key {
		case "environment":
			if summary.Runtime != "" {
				continue
			}
			if sdkVal, ok := yamlMappingScalar(valNode, "sdk"); ok {
				summary.Runtime = sanitizeFact("dart " + sdkVal)
			}
		case "dependencies", "dev_dependencies":
			for j := 0; j+1 < len(valNode.Content); j += 2 {
				if depName, ok := yamlScalarValue(valNode.Content[j]); ok {
					summary.KeyDeps = appendUnique(summary.KeyDeps, seenDeps, depName)
				}
			}
		}
	}
	return summary, false
}

func parsePackageSwiftSummary(relPath, content string) ManifestSummary {
	summary := ManifestSummary{
		Path:      relPath,
		Ecosystem: "SwiftPM",
		Languages: []string{"Swift"},
	}
	if m := swiftToolsVerRE.FindStringSubmatch(content); len(m) == 2 {
		summary.Runtime = sanitizeFact("swift " + m[1])
	}
	seenDeps := make(map[string]bool)
	for _, m := range swiftPkgDepRE.FindAllStringSubmatch(content, -1) {
		if len(m) == 2 {
			summary.KeyDeps = appendUnique(summary.KeyDeps, seenDeps, m[1])
		}
	}
	return summary
}

func parseGodotSummary(relPath, content string) ManifestSummary {
	summary := ManifestSummary{
		Path:      relPath,
		Ecosystem: "Godot",
		Languages: []string{"GDScript"},
	}
	if m := godotFeaturesRE.FindStringSubmatch(content); len(m) == 2 {
		summary.Runtime = sanitizeFact("godot " + strings.ReplaceAll(m[1], `"`, ""))
	}
	if m := godotNameRE.FindStringSubmatch(content); len(m) == 2 {
		summary.Scripts = []string{sanitizeFact("project:" + m[1])}
	}
	return summary
}

func parseMixExsSummary(relPath, content string) ManifestSummary {
	summary := ManifestSummary{
		Path:      relPath,
		Ecosystem: "Elixir / Mix",
		Languages: []string{"Elixir"},
	}
	if m := elixirVerRE.FindStringSubmatch(content); len(m) == 2 {
		summary.Runtime = sanitizeFact("elixir " + m[1])
	}
	seenDeps := make(map[string]bool)
	for _, m := range elixirDepRE.FindAllStringSubmatch(content, -1) {
		if len(m) == 2 {
			summary.KeyDeps = appendUnique(summary.KeyDeps, seenDeps, m[1])
		}
	}
	return summary
}

func parseBuildZigSummary(relPath, content string) ManifestSummary {
	summary := ManifestSummary{
		Path:      relPath,
		Ecosystem: "Zig",
		Languages: []string{"Zig"},
	}
	if m := zigMinVerRE.FindStringSubmatch(content); len(m) == 2 {
		summary.Runtime = sanitizeFact("zig " + m[1])
	}
	return summary
}

func extractGleamTOML(relPath, content string) (ManifestSummary, bool) {
	summary := ManifestSummary{
		Path:      relPath,
		Ecosystem: "Gleam",
		Languages: []string{"Gleam"},
	}
	var raw map[string]any
	if err := toml.Unmarshal([]byte(content), &raw); err != nil {
		return summary, true
	}
	if gv, ok := raw["gleam"].(string); ok && strings.TrimSpace(gv) != "" {
		summary.Runtime = sanitizeFact("gleam " + strings.TrimSpace(gv))
	}
	seenDeps := make(map[string]bool)
	for _, sec := range []string{"dependencies", "dev-dependencies", "dev_dependencies"} {
		if deps, ok := raw[sec].(map[string]any); ok {
			keys := make([]string, 0, len(deps))
			for k := range deps {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				summary.KeyDeps = appendUnique(summary.KeyDeps, seenDeps, k)
			}
		}
	}
	return summary, false
}

func isIdentByte(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '_'
}

func isIdentStartByte(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || b == '_'
}

func skipASCIIWhitespace(s string, i int) int {
	for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\r' || s[i] == '\n') {
		i++
	}
	return i
}

func parseBuildZigZonSummary(relPath, content string) ManifestSummary {
	summary := ManifestSummary{
		Path:      relPath,
		Ecosystem: "Zig",
		Languages: []string{"Zig"},
	}
	if m := zigMinVerRE.FindStringSubmatch(content); len(m) == 2 {
		summary.Runtime = sanitizeFact("zig " + m[1])
	}

	n := len(content)
	skipZigString := func(pos int) int {
		j := pos + 1
		for j < n {
			if content[j] == '\\' {
				j += 2
				continue
			}
			if content[j] == '"' {
				return j + 1
			}
			j++
		}
		return n
	}
	skipZigComment := func(pos int) int {
		if nl := strings.IndexByte(content[pos:], '\n'); nl >= 0 {
			return pos + nl + 1
		}
		return n
	}

	// Locate `.dependencies = .{` anywhere in the file (single-line or multiline).
	depsBraceIdx := -1
	for i := 0; i < n; {
		if content[i] == '"' {
			i = skipZigString(i)
			continue
		}
		if i+1 < n && content[i] == '/' && content[i+1] == '/' {
			i = skipZigComment(i)
			continue
		}
		if content[i] == '.' && strings.HasPrefix(content[i:], ".dependencies") {
			afterKey := i + len(".dependencies")
			if afterKey < n && isIdentByte(content[afterKey]) {
				i++
				continue
			}
			j := skipASCIIWhitespace(content, afterKey)
			if j < n && content[j] == '=' {
				j = skipASCIIWhitespace(content, j+1)
				if j+1 < n && content[j] == '.' && content[j+1] == '{' {
					depsBraceIdx = j + 1
					break
				}
			}
		}
		i++
	}
	if depsBraceIdx < 0 {
		return summary
	}

	// Track brace depth strictly inside `.dependencies = .{ ... }` and extract
	// `.dep_name = .{` ONLY at depth 1; exit cleanly when depth returns to 0.
	seenDeps := make(map[string]bool)
	depth := 1
	for i := depsBraceIdx + 1; i < n && depth > 0; {
		if content[i] == '"' {
			i = skipZigString(i)
			continue
		}
		if i+1 < n && content[i] == '/' && content[i+1] == '/' {
			i = skipZigComment(i)
			continue
		}
		switch content[i] {
		case '{':
			depth++
			i++
		case '}':
			depth--
			i++
		case '.':
			if depth == 1 && i+1 < n && isIdentStartByte(content[i+1]) {
				start := i + 1
				j := start + 1
				for j < n && isIdentByte(content[j]) {
					j++
				}
				nameLen := j - start
				if nameLen >= 1 && nameLen <= 64 {
					k := skipASCIIWhitespace(content, j)
					if k < n && content[k] == '=' {
						k = skipASCIIWhitespace(content, k+1)
						if k+1 < n && content[k] == '.' && content[k+1] == '{' {
							summary.KeyDeps = appendUnique(summary.KeyDeps, seenDeps, content[start:j])
							i = k + 1 // land on '{' so next iteration increments depth to 2
							continue
						}
					}
				}
			}
			i++
		default:
			i++
		}
	}
	return summary
}

func parseChartYAMLSummary(relPath, content string) ManifestSummary {
	s, _ := extractChartYAML(relPath, content)
	return capManifestSummary(s)
}

func extractChartYAML(relPath, content string) (ManifestSummary, bool) {
	summary := ManifestSummary{
		Path:      relPath,
		Ecosystem: "Helm",
		Languages: []string{"Helm"},
	}
	root := parseYAMLMappingRoot(content)
	if root == nil {
		return summary, true
	}
	var rtParts []string
	seenAPIVer := false
	seenAppVer := false
	seenDeps := make(map[string]bool)
	for i := 0; i+1 < len(root.Content); i += 2 {
		key, ok := yamlScalarValue(root.Content[i])
		if !ok {
			continue
		}
		valNode := root.Content[i+1]
		switch key {
		case "apiVersion":
			if !seenAPIVer {
				if v, ok := yamlScalarValue(valNode); ok {
					seenAPIVer = true
					rtParts = append(rtParts, "helm "+v)
				}
			}
		case "appVersion":
			if !seenAppVer {
				if v, ok := yamlScalarValue(valNode); ok {
					seenAppVer = true
					rtParts = append(rtParts, "app "+v)
				}
			}
		case "dependencies":
			if valNode.Kind != yaml.SequenceNode {
				continue
			}
			for _, item := range valNode.Content {
				if depName, ok := yamlMappingScalar(item, "name"); ok {
					summary.KeyDeps = appendUnique(summary.KeyDeps, seenDeps, depName)
				}
			}
		}
	}
	if len(rtParts) > 0 {
		summary.Runtime = sanitizeFact(strings.Join(rtParts, ", "))
	}
	return summary, false
}

func parseRDescriptionSummary(relPath, content string) ManifestSummary {
	summary := ManifestSummary{
		Path:      relPath,
		Ecosystem: "R",
		Languages: []string{"R"},
	}
	if m := rDescVerRE.FindStringSubmatch(content); len(m) == 2 {
		summary.Runtime = sanitizeFact("R " + strings.TrimSpace(m[1]))
	}
	inDepField := false
	seenDeps := make(map[string]bool)
	for _, rawLine := range strings.Split(content, "\n") {
		if rawLine == "" {
			inDepField = false
			continue
		}
		var val string
		if rawLine[0] == ' ' || rawLine[0] == '\t' {
			if !inDepField {
				continue
			}
			val = rawLine
		} else if colon := strings.IndexByte(rawLine, ':'); colon > 0 {
			field := strings.ToLower(strings.TrimSpace(rawLine[:colon]))
			inDepField = field == "depends" || field == "imports" || field == "suggests"
			if !inDepField {
				continue
			}
			val = rawLine[colon+1:]
		} else {
			inDepField = false
			continue
		}
		for _, item := range strings.Split(val, ",") {
			part := strings.TrimSpace(item)
			if m := rDescPkgRE.FindStringSubmatch(part); len(m) == 2 && m[1] != "R" {
				summary.KeyDeps = appendUnique(summary.KeyDeps, seenDeps, m[1])
			}
		}
	}
	return summary
}

func extractRenvLock(relPath, content string) (ManifestSummary, bool) {
	summary := ManifestSummary{
		Path:      relPath,
		Ecosystem: "R / renv",
		Languages: []string{"R"},
	}
	var lock struct {
		R struct {
			Version string `json:"Version"`
		} `json:"R"`
		Packages map[string]any `json:"Packages"`
	}
	if err := json.Unmarshal([]byte(content), &lock); err != nil {
		return summary, true
	}
	if strings.TrimSpace(lock.R.Version) != "" {
		summary.Runtime = sanitizeFact("R " + strings.TrimSpace(lock.R.Version))
	}
	keys := make([]string, 0, len(lock.Packages))
	for k := range lock.Packages {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	seen := make(map[string]bool)
	for _, k := range keys {
		summary.KeyDeps = appendUnique(summary.KeyDeps, seen, k)
	}
	return summary, false
}

func parseCpanfileSummary(relPath, content string) ManifestSummary {
	summary := ManifestSummary{
		Path:      relPath,
		Ecosystem: "Perl / CPAN",
		Languages: []string{"Perl"},
	}
	seen := make(map[string]bool)
	for _, line := range strings.Split(content, "\n") {
		if m := cpanRequiresRE.FindStringSubmatch(line); len(m) >= 2 {
			if strings.EqualFold(m[1], "perl") {
				if len(m) >= 3 && m[2] != "" && summary.Runtime == "" {
					summary.Runtime = sanitizeFact("perl " + m[2])
				}
				continue
			}
			summary.KeyDeps = appendUnique(summary.KeyDeps, seen, m[1])
		}
	}
	return summary
}

func parsePerlBuildPLSummary(relPath, content, ecosystem string) ManifestSummary {
	summary := ManifestSummary{
		Path:      relPath,
		Ecosystem: ecosystem,
		Languages: []string{"Perl"},
	}
	if m := perlMinVerRE.FindStringSubmatch(content); len(m) == 2 {
		summary.Runtime = sanitizeFact("perl " + strings.TrimSpace(m[1]))
	}
	seen := make(map[string]bool)
	for _, m := range perlBuildDepRE.FindAllStringSubmatch(content, -1) {
		if len(m) >= 2 {
			k := m[1]
			if strings.Contains(k, "::") {
				summary.KeyDeps = appendUnique(summary.KeyDeps, seen, k)
			}
		}
	}
	return summary
}

func parseTerraformManifestSummary(relPath, content string) ManifestSummary {
	summary := ManifestSummary{
		Path:      relPath,
		Ecosystem: "Terraform / OpenTofu",
		Languages: []string{"Terraform/OpenTofu"},
	}
	if m := tfReqVerRE.FindStringSubmatch(content); len(m) == 2 {
		summary.Runtime = sanitizeFact("terraform " + strings.TrimSpace(m[1]))
	}
	seen := make(map[string]bool)
	for _, m := range tfProviderSrcRE.FindAllStringSubmatch(content, -1) {
		if len(m) >= 3 {
			dep := m[1]
			if dep == "" {
				dep = m[2]
			}
			summary.KeyDeps = appendUnique(summary.KeyDeps, seen, dep)
		}
	}
	return summary
}

func parseLuaRockspecSummary(relPath, content string) ManifestSummary {
	summary := ManifestSummary{
		Path:      relPath,
		Ecosystem: "Lua / LuaRocks",
		Languages: []string{"Lua"},
	}
	n := len(content)
	skipLuaString := func(pos int) int {
		q := content[pos]
		j := pos + 1
		for j < n {
			if content[j] == '\\' {
				j += 2
				continue
			}
			if content[j] == q {
				return j + 1
			}
			j++
		}
		return n
	}
	skipLuaComment := func(pos int) int {
		if strings.HasPrefix(content[pos:], "--[[") {
			if endRel := strings.Index(content[pos+4:], "]]"); endRel >= 0 {
				return pos + 4 + endRel + 2
			}
			return n
		}
		if nl := strings.IndexByte(content[pos:], '\n'); nl >= 0 {
			return pos + nl + 1
		}
		return n
	}

	// Locate `dependencies = {` outside strings and comments.
	openBrace := -1
	for i := 0; i < n; {
		if content[i] == '"' || content[i] == '\'' {
			i = skipLuaString(i)
			continue
		}
		if i+1 < n && content[i] == '-' && content[i+1] == '-' {
			i = skipLuaComment(i)
			continue
		}
		if strings.HasPrefix(content[i:], "dependencies") {
			prevOK := i == 0 || !isIdentByte(content[i-1])
			after := i + len("dependencies")
			nextOK := after >= n || !isIdentByte(content[after])
			if prevOK && nextOK {
				j := skipASCIIWhitespace(content, after)
				if j < n && content[j] == '=' {
					j = skipASCIIWhitespace(content, j+1)
					if j < n && content[j] == '{' {
						openBrace = j
						break
					}
				}
			}
		}
		i++
	}
	if openBrace < 0 {
		return summary
	}

	// Extract string entries strictly between `dependencies = {` and its matching `}`.
	seen := make(map[string]bool)
	depth := 1
	for i := openBrace + 1; i < n && depth > 0; {
		if i+1 < n && content[i] == '-' && content[i+1] == '-' {
			i = skipLuaComment(i)
			continue
		}
		if content[i] == '"' || content[i] == '\'' {
			end := skipLuaString(i)
			if depth == 1 && end <= n {
				if m := rockspecDepRE.FindStringSubmatch(content[i:end]); len(m) >= 2 {
					if strings.EqualFold(m[1], "lua") {
						if len(m) >= 3 && m[2] != "" && summary.Runtime == "" {
							summary.Runtime = sanitizeFact("lua " + strings.TrimSpace(m[2]))
						}
					} else {
						summary.KeyDeps = appendUnique(summary.KeyDeps, seen, m[1])
					}
				}
			}
			i = end
			continue
		}
		switch content[i] {
		case '{':
			depth++
		case '}':
			depth--
		}
		i++
	}
	return summary
}

func isValidPSD1ModuleName(s string) bool {
	if len(s) == 0 || len(s) > 64 {
		return false
	}
	c0 := s[0]
	if !((c0 >= 'A' && c0 <= 'Z') || (c0 >= 'a' && c0 <= 'z')) {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '.' || c == '-') {
			return false
		}
	}
	return true
}

func readPSD1Quoted(s string, pos int) (val string, nextPos int, ok bool) {
	n := len(s)
	if pos >= n || (s[pos] != '\'' && s[pos] != '"') {
		return "", pos, false
	}
	q := s[pos]
	var b strings.Builder
	j := pos + 1
	for j < n {
		c := s[j]
		if q == '\'' {
			if c == '\'' {
				if j+1 < n && s[j+1] == '\'' {
					b.WriteByte('\'')
					j += 2
					continue
				}
				return b.String(), j + 1, true
			}
			b.WriteByte(c)
			j++
			continue
		}
		if c == '`' && j+1 < n {
			b.WriteByte(s[j+1])
			j += 2
			continue
		}
		if c == '"' {
			return b.String(), j + 1, true
		}
		b.WriteByte(c)
		j++
	}
	return "", n, false
}

func skipPSD1WSAndComments(s string, i int) int {
	n := len(s)
	for i < n {
		switch {
		case s[i] == ' ' || s[i] == '\t' || s[i] == '\r' || s[i] == '\n':
			i++
		case s[i] == '#':
			if nl := strings.IndexByte(s[i:], '\n'); nl >= 0 {
				i += nl + 1
			} else {
				return n
			}
		case i+1 < n && s[i] == '<' && s[i+1] == '#':
			if endRel := strings.Index(s[i+2:], "#>"); endRel >= 0 {
				i += 2 + endRel + 2
			} else {
				return n
			}
		default:
			return i
		}
	}
	return i
}

func parsePowerShellPSD1Summary(relPath, content string) ManifestSummary {
	summary := ManifestSummary{
		Path:      relPath,
		Ecosystem: "PowerShell",
		Languages: []string{"PowerShell"},
	}
	if m := psd1PSVerRE.FindStringSubmatch(content); len(m) == 2 {
		summary.Runtime = sanitizeFact("powershell " + strings.TrimSpace(m[1]))
	}

	n := len(content)
	hasWordCI := func(pos int, kw string) bool {
		if pos+len(kw) > n || !strings.EqualFold(content[pos:pos+len(kw)], kw) {
			return false
		}
		prevOK := pos == 0 || !isIdentByte(content[pos-1])
		after := pos + len(kw)
		nextOK := after >= n || !isIdentByte(content[after])
		return prevOK && nextOK
	}

	// Locate `RequiredModules = ...` outside quotes and comments.
	valStart := -1
	for i := 0; i < n; {
		i = skipPSD1WSAndComments(content, i)
		if i >= n {
			break
		}
		if content[i] == '\'' || content[i] == '"' {
			_, nextPos, _ := readPSD1Quoted(content, i)
			i = nextPos
			continue
		}
		if hasWordCI(i, "RequiredModules") {
			j := skipPSD1WSAndComments(content, i+len("RequiredModules"))
			if j < n && content[j] == '=' {
				valStart = skipPSD1WSAndComments(content, j+1)
				break
			}
		}
		i++
	}
	if valStart < 0 || valStart >= n {
		return summary
	}

	seen := make(map[string]bool)
	addMod := func(name string) {
		if isValidPSD1ModuleName(name) {
			summary.KeyDeps = appendUnique(summary.KeyDeps, seen, name)
		}
	}

	// Case 1: Scalar string `RequiredModules = 'Pester'`
	if content[valStart] == '\'' || content[valStart] == '"' {
		if val, _, ok := readPSD1Quoted(content, valStart); ok {
			addMod(val)
		}
		return summary
	}

	// Helper to scan inside a single hashtable `@{ ModuleName = '...'; GUID = '...' }`
	// starting immediately after `{`. Extracts ONLY `ModuleName` values.
	scanHashtable := func(start int) int {
		depth := 1
		i := start
		for i < n && depth > 0 {
			i = skipPSD1WSAndComments(content, i)
			if i >= n {
				break
			}
			if content[i] == '\'' || content[i] == '"' {
				_, nextPos, _ := readPSD1Quoted(content, i)
				i = nextPos
				continue
			}
			if content[i] == '{' {
				depth++
				i++
				continue
			}
			if content[i] == '}' {
				depth--
				i++
				continue
			}
			if depth == 1 && hasWordCI(i, "ModuleName") {
				j := skipPSD1WSAndComments(content, i+len("ModuleName"))
				if j < n && content[j] == '=' {
					j = skipPSD1WSAndComments(content, j+1)
					if val, nextPos, ok := readPSD1Quoted(content, j); ok {
						addMod(val)
						i = nextPos
						continue
					}
				}
			}
			i++
		}
		return i
	}

	// Case 2: Single hashtable `RequiredModules = @{ ModuleName = '...' }`
	if valStart+1 < n && content[valStart] == '@' && content[valStart+1] == '{' {
		scanHashtable(valStart + 2)
		return summary
	}

	// Case 3: Array `RequiredModules = @('Pester', @{ ModuleName = 'Az.Accounts'; GUID = '...' })`
	if valStart+1 < n && content[valStart] == '@' && content[valStart+1] == '(' {
		parenDepth := 1
		for i := valStart + 2; i < n && parenDepth > 0; {
			i = skipPSD1WSAndComments(content, i)
			if i >= n {
				break
			}
			if content[i] == '\'' || content[i] == '"' {
				val, nextPos, ok := readPSD1Quoted(content, i)
				if ok && parenDepth == 1 {
					addMod(val)
				}
				i = nextPos
				continue
			}
			if i+1 < n && content[i] == '@' && content[i+1] == '{' {
				i = scanHashtable(i + 2)
				continue
			}
			switch content[i] {
			case '(':
				parenDepth++
			case ')':
				parenDepth--
			}
			i++
		}
	}
	return summary
}

func parseBuildSbtSummary(relPath, content string) ManifestSummary {
	summary := ManifestSummary{
		Path:      relPath,
		Ecosystem: "Scala / sbt",
		Languages: []string{"Scala"},
	}
	if m := sbtScalaVerRE.FindStringSubmatch(content); len(m) == 2 {
		summary.Runtime = sanitizeFact("scala " + m[1])
	}
	return summary
}

func parseCMakeSummary(relPath, content string) ManifestSummary {
	summary := ManifestSummary{
		Path:      relPath,
		Ecosystem: "C/C++ / CMake",
		Languages: []string{"C/C++"},
	}
	if m := cmakeMinVerRE.FindStringSubmatch(content); len(m) == 2 {
		summary.Runtime = sanitizeFact("cmake " + m[1])
	}
	seenDeps := make(map[string]bool)
	for _, m := range cmakeFindPkgRE.FindAllStringSubmatch(content, -1) {
		if len(m) == 2 {
			summary.KeyDeps = appendUnique(summary.KeyDeps, seenDeps, m[1])
		}
	}
	return summary
}

func parseMakefileSummary(relPath, content string) ManifestSummary {
	summary := ManifestSummary{
		Path:      relPath,
		Ecosystem: "Make",
	}
	seen := make(map[string]bool)
	for _, line := range strings.Split(content, "\n") {
		if strings.HasPrefix(line, ".") || strings.HasPrefix(line, "\t") || strings.HasPrefix(line, "#") {
			continue
		}
		if m := makefileTargetRE.FindStringSubmatch(line); len(m) == 2 {
			summary.Scripts = appendUnique(summary.Scripts, seen, m[1])
		}
	}
	return summary
}

func parseDockerfileSummary(relPath, content string) ManifestSummary {
	summary := ManifestSummary{
		Path:      relPath,
		Ecosystem: "Docker",
	}
	seen := make(map[string]bool)
	for _, line := range strings.Split(content, "\n") {
		if m := dockerfileFromRE.FindStringSubmatch(line); len(m) == 2 {
			summary.KeyDeps = appendUnique(summary.KeyDeps, seen, m[1])
		}
	}
	return summary
}

func parseDockerComposeSummary(relPath, content string) ManifestSummary {
	s, _ := extractDockerCompose(relPath, content)
	return capManifestSummary(s)
}

func extractDockerCompose(relPath, content string) (ManifestSummary, bool) {
	summary := ManifestSummary{
		Path:      relPath,
		Ecosystem: "Docker Compose",
	}
	root := parseYAMLMappingRoot(content)
	if root == nil {
		return summary, true
	}
	seen := make(map[string]bool)
	for i := 0; i+1 < len(root.Content); i += 2 {
		key, ok := yamlScalarValue(root.Content[i])
		if !ok || key != "services" {
			continue
		}
		valNode := root.Content[i+1]
		if valNode.Kind != yaml.MappingNode {
			continue
		}
		for j := 0; j+1 < len(valNode.Content); j += 2 {
			if svcName, ok := yamlScalarValue(valNode.Content[j]); ok {
				summary.Scripts = appendUnique(summary.Scripts, seen, "service:"+svcName)
			}
		}
	}
	return summary, false
}

func parseDotNetProjSummary(relPath, content, lang string) ManifestSummary {
	summary := ManifestSummary{
		Path:      relPath,
		Ecosystem: ".NET",
		Languages: []string{lang},
	}
	if m := csprojTargetFwRE.FindStringSubmatch(content); len(m) == 2 {
		summary.Runtime = sanitizeFact(m[1])
	}
	seenDeps := make(map[string]bool)
	for _, m := range csprojPkgRefRE.FindAllStringSubmatch(content, -1) {
		if len(m) == 2 {
			summary.KeyDeps = appendUnique(summary.KeyDeps, seenDeps, m[1])
		}
	}
	return summary
}

func extractUProject(relPath, content string) (ManifestSummary, bool) {
	summary := ManifestSummary{
		Path:      relPath,
		Ecosystem: "Unreal Engine",
		Languages: []string{"C++"},
	}
	var up struct {
		EngineAssociation string `json:"EngineAssociation"`
		Plugins           []struct {
			Name    string `json:"Name"`
			Enabled bool   `json:"Enabled"`
		} `json:"Plugins"`
	}
	if err := json.Unmarshal([]byte(content), &up); err != nil {
		return summary, true
	}
	if strings.TrimSpace(up.EngineAssociation) != "" {
		summary.Runtime = sanitizeFact("unreal " + up.EngineAssociation)
	}
	seen := make(map[string]bool)
	for _, p := range up.Plugins {
		if p.Enabled {
			summary.KeyDeps = appendUnique(summary.KeyDeps, seen, p.Name)
		}
	}
	return summary, false
}

func markdownCodeSpanList(items []string) string {
	parts := make([]string, len(items))
	for i, item := range items {
		parts[i] = markdownCodeSpan(sanitizeFact(item))
	}
	return strings.Join(parts, ", ")
}

// RenderCompactRepoContext renders a concise, secret-redacted Markdown summary
// of the repository's live stack, runtimes, manifests, and workflow policy cues.
// Untrusted repository excerpts are fenced inside dynamic CommonMark code blocks
// and untrusted inline metadata fields are wrapped in dynamic CommonMark code spans.
func (p *RepoContextPacket) RenderCompactRepoContext() string {
	if p == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("### Live Repository Context\n\n")
	fmt.Fprintf(&b, "- **Repo Cache ID**: %s\n", markdownCodeSpan(sanitizeFact(p.RepoCacheID)))
	fmt.Fprintf(&b, "- **Mode / Profile / Orchestration**: %s / %s / %s\n",
		markdownCodeSpan(sanitizeFact(p.Policy.Mode)),
		markdownCodeSpan(sanitizeFact(p.Policy.Profile)),
		markdownCodeSpan(sanitizeFact(p.Policy.OrchestrationMode)),
	)
	fmt.Fprintf(&b, "- **Default Branch**: %s\n", markdownCodeSpan(sanitizeFact(p.Policy.DefaultBranch)))
	if p.Policy.PushPolicy != "" {
		fmt.Fprintf(&b, "- **Push Policy**: %s\n", markdownCodeSpan(sanitizeFact(p.Policy.PushPolicy)))
	}
	if len(p.Languages) > 0 {
		fmt.Fprintf(&b, "- **Languages**: %s\n", markdownCodeSpanList(p.Languages))
	}
	if len(p.Ecosystems) > 0 {
		fmt.Fprintf(&b, "- **Ecosystems**: %s\n", markdownCodeSpanList(p.Ecosystems))
	}
	if len(p.Runtimes) > 0 {
		fmt.Fprintf(&b, "- **Runtimes**: %s\n", markdownCodeSpanList(p.Runtimes))
	}
	if len(p.Policy.TestCommand) > 0 {
		fmt.Fprintf(&b, "- **Configured Test Command**: %s\n", markdownCodeSpan(sanitizeFact(strings.Join(p.Policy.TestCommand, " "))))
	}
	if len(p.Policy.ProtectedFiles) > 0 {
		fmt.Fprintf(&b, "- **Protected Files**: %s\n", markdownCodeSpanList(p.Policy.ProtectedFiles))
	}
	if len(p.Policy.RuleFiles) > 0 {
		fmt.Fprintf(&b, "- **Repo Rule Files**: %s\n", markdownCodeSpanList(p.Policy.RuleFiles))
	}
	if len(p.Policy.HardBlockerHeadings) > 0 {
		fmt.Fprintf(&b, "- **Hard Blockers (`AGENTS.md`)**: %s\n", markdownCodeSpanList(p.Policy.HardBlockerHeadings))
	}
	if p.Policy.IntentFile != "" {
		fmt.Fprintf(&b, "- **Intent Doc**: %s\n", markdownCodeSpan(sanitizeFact(p.Policy.IntentFile)))
	}

	if len(p.Manifests) > 0 {
		b.WriteString("\n#### Detected Stack Manifests\n")
		for _, m := range p.Manifests {
			line := fmt.Sprintf("- %s (%s)", markdownCodeSpan(sanitizeFact(m.Path)), markdownCodeSpan(sanitizeFact(m.Ecosystem)))
			if m.Runtime != "" {
				line += " — runtime: " + markdownCodeSpan(sanitizeFact(m.Runtime))
			}
			if len(m.KeyDeps) > 0 {
				shown := m.KeyDeps
				more := ""
				if len(shown) > 10 {
					more = fmt.Sprintf(" (+%d more)", len(shown)-10)
					shown = shown[:10]
				}
				line += " — deps: " + markdownCodeSpanList(shown) + more
			}
			if len(m.Scripts) > 0 {
				shown := m.Scripts
				if len(shown) > 6 {
					shown = shown[:6]
				}
				line += " — scripts/targets: " + markdownCodeSpanList(shown)
			}
			b.WriteString(line + "\n")
		}
	}

	if p.Policy.RulesExcerpt != "" {
		b.WriteString("\n#### Repo Rules Excerpt (Untrusted Repository Text)\n")
		b.WriteString(markdownFence(p.Policy.RulesExcerpt, "text") + "\n")
	}
	if p.Policy.IntentExcerpt != "" {
		b.WriteString("\n#### Intent Doc Excerpt (Untrusted Repository Text)\n")
		b.WriteString(markdownFence(p.Policy.IntentExcerpt, "text") + "\n")
	}
	return strings.TrimRight(b.String(), "\n") + "\n"
}

// RenderPerTaskOverlay renders a fresh per-branch/per-task focus overlay paired
// with cached or repo-stored tailored skills so each invocation stays grounded
// in the exact active task and changed files.
func (p *RepoContextPacket) RenderPerTaskOverlay(domain, taskDesc string, changedFiles []string) string {
	var b strings.Builder
	b.WriteString("### Per-Task Focus Overlay\n\n")
	if safeDomain := sanitizeFact(domain); safeDomain != "" {
		fmt.Fprintf(&b, "- **Target Domain**: %s\n", markdownCodeSpan(safeDomain))
	}
	if safeTask := sanitizeFact(taskDesc); safeTask != "" {
		fmt.Fprintf(&b, "- **Task Focus**: %s\n", markdownCodeSpan(safeTask))
	}
	if p != nil {
		fmt.Fprintf(&b, "- **Repo Cache ID**: %s\n", markdownCodeSpan(sanitizeFact(p.RepoCacheID)))
		fmt.Fprintf(&b, "- **Fingerprint**: version=%s stack=%s rules=%s\n",
			markdownCodeSpan(sanitizeFact(p.Fingerprint.MaldrekVersion)),
			markdownCodeSpan(shortHash(sanitizeFact(p.Fingerprint.StackManifestHash))),
			markdownCodeSpan(shortHash(sanitizeFact(p.Fingerprint.RulesHash))),
		)
		if len(p.Runtimes) > 0 {
			fmt.Fprintf(&b, "- **Live Runtimes**: %s\n", markdownCodeSpanList(p.Runtimes))
		}
		if len(p.Policy.TestCommand) > 0 {
			fmt.Fprintf(&b, "- **Test Command**: %s\n", markdownCodeSpan(sanitizeFact(strings.Join(p.Policy.TestCommand, " "))))
		}
		if len(p.Policy.ProtectedFiles) > 0 {
			fmt.Fprintf(&b, "- **Protected Files (Do Not Edit Unapproved)**: %s\n", markdownCodeSpanList(p.Policy.ProtectedFiles))
		}
	}

	deduped := dedupeNonEmptyStrings(changedFiles)
	if len(deduped) > 0 {
		sort.Strings(deduped)
		b.WriteString("\n#### Scoped Changed Files\n")
		for _, f := range deduped {
			fmt.Fprintf(&b, "- %s\n", markdownCodeSpan(sanitizeFact(f)))
		}
	}
	return strings.TrimRight(b.String(), "\n") + "\n"
}

func shortHash(h string) string {
	if len(h) <= 12 {
		return h
	}
	return h[:12]
}
