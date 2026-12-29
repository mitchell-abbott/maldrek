package simplify

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"

	"github.com/mitchell-abbott/maldrek/v3/internal/fsutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/gitutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
)

type validatedScopeTarget struct {
	relPath string // "." for repo root, or clean slash-separated repo-relative path
	isDir   bool
}

// ValidateScopePaths validates user-supplied `--scope` paths fail-closed inside repoRoot.
// Rejects empty paths, NUL bytes, anchored paths, `..` traversal, symlinks/junctions,
// non-regular/non-dir targets, and nonexistent paths with actionable *SimplifyError messages.
func ValidateScopePaths(repoRoot string, rawPaths []string) ([]string, error) {
	resolvedRoot, err := resolveSimplifyRepoRoot(repoRoot)
	if err != nil {
		return nil, err
	}
	targets, err := validateScopeTargets(resolvedRoot, rawPaths)
	if err != nil {
		return nil, err
	}
	out := make([]string, len(targets))
	for i, t := range targets {
		out[i] = t.relPath
	}
	return out, nil
}

func resolveSimplifyRepoRoot(repoRoot string) (string, error) {
	if strings.TrimSpace(repoRoot) == "" {
		return "", &SimplifyError{Msg: "repository root path must be non-empty"}
	}
	resolved, err := fsutil.ResolveExistingPrefix(repoRoot)
	if err != nil {
		return "", &SimplifyError{
			Msg: fmt.Sprintf("unable to resolve repository root %q: %v", prescreens.RedactSecretsInText(repoRoot), err),
			Err: err,
		}
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return "", &SimplifyError{
			Msg: fmt.Sprintf("repository root %q is not an accessible directory", prescreens.RedactSecretsInText(repoRoot)),
			Err: err,
		}
	}
	return resolved, nil
}

func validateScopeTargets(resolvedRoot string, rawPaths []string) ([]validatedScopeTarget, error) {
	if len(rawPaths) == 0 {
		return nil, &SimplifyError{Msg: "--scope requires at least one repository-relative path"}
	}

	seen := make(map[string]bool, len(rawPaths))
	targets := make([]validatedScopeTarget, 0, len(rawPaths))

	for _, raw := range rawPaths {
		if strings.TrimSpace(raw) == "" {
			return nil, &SimplifyError{Msg: "invalid --scope path: path must be non-empty"}
		}
		safeRaw := prescreens.RedactSecretsInText(raw)
		if strings.IndexByte(raw, 0) >= 0 {
			return nil, &SimplifyError{Msg: fmt.Sprintf("invalid --scope path %q: contains NUL byte", safeRaw)}
		}
		if fsutil.IsAnchoredPath(raw) {
			return nil, &SimplifyError{Msg: fmt.Sprintf("invalid --scope path %q: path must be relative to repository root", safeRaw)}
		}
		if slices.Contains(strings.Split(strings.ReplaceAll(raw, `\`, "/"), "/"), "..") {
			return nil, &SimplifyError{Msg: fmt.Sprintf("invalid --scope path %q: parent traversal ('..') is not allowed", safeRaw)}
		}

		candidate := filepath.Join(resolvedRoot, filepath.FromSlash(raw))
		if !fsutil.IsWithinRoot(resolvedRoot, candidate) {
			return nil, &SimplifyError{Msg: fmt.Sprintf("invalid --scope path %q: escapes repository root", safeRaw)}
		}
		if isSym, _ := fsutil.IsSymlinkOrJunction(candidate); isSym {
			return nil, &SimplifyError{
				Msg: fmt.Sprintf("invalid --scope path %q: refusing to traverse symlink or junction", safeRaw),
				Err: fsutil.ErrSymlinkOrJunction,
			}
		}
		contained, cerr := fsutil.EnsureContained(resolvedRoot, candidate)
		if cerr != nil {
			return nil, &SimplifyError{
				Msg: fmt.Sprintf("invalid --scope path %q: %s", safeRaw, prescreens.RedactSecretsInText(cerr.Error())),
				Err: cerr,
			}
		}
		info, serr := os.Stat(contained)
		if serr != nil {
			return nil, &SimplifyError{
				Msg: fmt.Sprintf("invalid --scope path %q: path does not exist inside repository", safeRaw),
				Err: serr,
			}
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			return nil, &SimplifyError{
				Msg: fmt.Sprintf("invalid --scope path %q: target is neither a regular file nor a directory", safeRaw),
				Err: fsutil.ErrNotRegularFile,
			}
		}

		relOS, rerr := filepath.Rel(resolvedRoot, candidate)
		if rerr != nil {
			return nil, &SimplifyError{Msg: fmt.Sprintf("invalid --scope path %q: %v", safeRaw, rerr), Err: rerr}
		}
		relPath := filepath.ToSlash(relOS)
		if relPath == "" {
			relPath = "."
		}
		if !seen[relPath] {
			seen[relPath] = true
			targets = append(targets, validatedScopeTarget{relPath: relPath, isDir: info.IsDir()})
		}
	}

	sort.Slice(targets, func(i, j int) bool {
		return targets[i].relPath < targets[j].relPath
	})
	return targets, nil
}

var simplifyWalkBudget = fsutil.RootWalkBudget{
	MaxFiles:      maxFiles,
	MaxDirs:       maxWalkDirs,
	MaxEntries:    maxWalkEntries,
	MaxDirDepth:   maxDirDepth,
	MaxFileBytes:  maxFileBytes,
	MaxTotalBytes: maxTotalBytes,
}

func newSimplifyWalkState(caseInsensitive bool) *fsutil.RootWalkState {
	return fsutil.NewRootWalkState(simplifyWalkBudget, caseInsensitive)
}

type loadedSourceFile struct {
	relPath   string
	partition string
	spec      langSpec
	content   string
}

// loadSourceFile opens and reads a single regular UTF-8 source file,
// charging attempted reads against state budgets.
func loadSourceFile(
	absPath string,
	relPath string,
	state *fsutil.RootWalkState,
	normExempt []string,
	ignoreMatcher *gitutil.BlockedGlobMatcher,
) (loadedSourceFile, bool) {
	if state.BudgetExhausted() || state.IsLoaded(relPath) {
		return loadedSourceFile{}, false
	}
	spec, ok := langSpecForPath(relPath)
	if !ok {
		return loadedSourceFile{}, false
	}
	if len(normExempt) > 0 && prescreens.IsPathExempt(relPath, normExempt) {
		return loadedSourceFile{}, false
	}
	if ignoreMatcher != nil && ignoreMatcher.Match(relPath) {
		return loadedSourceFile{}, false
	}

	content, ok, err := fsutil.ReadBudgetedRegularUTF8(absPath, relPath, state)
	if err != nil || !ok {
		return loadedSourceFile{}, false
	}
	return loadedSourceFile{
		relPath:   relPath,
		partition: prescreens.ClassifyDedupPartition(relPath),
		spec:      spec,
		content:   fsutil.NormalizeLineEndings(content),
	}, true
}

// walkSubtreeStreaming traverses startDir via fsutil.WalkRepoBounded.
func walkSubtreeStreaming(
	startDir string,
	startRelDir string,
	state *fsutil.RootWalkState,
	normExempt []string,
	ignoreMatcher *gitutil.BlockedGlobMatcher,
	onFile func(loadedSourceFile),
) {
	fsutil.WalkRepoBounded(startDir, fsutil.BoundedWalkOptions{
		StartRelDir: startRelDir,
		State:       state,
		SkipDir: func(name, relPath string) bool {
			if fsutil.IsDefaultSkipDir(name) {
				return true
			}
			return len(normExempt) > 0 && prescreens.IsPathExempt(relPath, normExempt)
		},
		VisitFile: func(fullPath, _, relPath string, _ os.FileInfo) {
			if sf, ok := loadSourceFile(fullPath, relPath, state, normExempt, ignoreMatcher); ok {
				onFile(sf)
			}
		},
	})
}

func loadRelFile(
	resolvedRoot string,
	relPath string,
	state *fsutil.RootWalkState,
	normExempt []string,
	ignoreMatcher *gitutil.BlockedGlobMatcher,
) (loadedSourceFile, bool) {
	norm := path.Clean(normalizeRelPathForOS(relPath))
	if norm == "" || norm == "." || norm == ".." || strings.HasPrefix(norm, "/") || strings.HasPrefix(norm, "../") {
		return loadedSourceFile{}, false
	}
	full := filepath.Join(resolvedRoot, filepath.FromSlash(norm))
	return loadSourceFile(full, norm, state, normExempt, ignoreMatcher)
}

func readFileLines(resolvedRoot, relPath string) ([]string, bool) {
	norm := path.Clean(normalizeRelPathForOS(relPath))
	if norm == "" || norm == "." || norm == ".." || strings.HasPrefix(norm, "/") || strings.HasPrefix(norm, "../") {
		return nil, false
	}
	full := filepath.Join(resolvedRoot, filepath.FromSlash(norm))
	content, err := fsutil.ReadRegularUTF8Bounded(full, maxFileBytes)
	if err != nil || strings.IndexByte(content, 0) >= 0 {
		return nil, false
	}
	return strings.Split(fsutil.NormalizeLineEndings(content), "\n"), true
}

func populateWinningSnippets(
	resolvedRoot string,
	hotspots []ComplexityHotspot,
	candidates []UnusedHelperCandidate,
	redundancies []RedundancyPattern,
) {
	if resolvedRoot == "" || (len(hotspots) == 0 && len(candidates) == 0 && len(redundancies) == 0) {
		return
	}
	lineCache := make(map[string][]string, len(hotspots)+len(candidates)+len(redundancies))
	getLines := func(p string) []string {
		lines, cached := lineCache[p]
		if !cached {
			if loaded, ok := readFileLines(resolvedRoot, p); ok {
				lines = loaded
			}
			lineCache[p] = lines
		}
		return lines
	}
	for i := range hotspots {
		if lines := getLines(hotspots[i].Path); len(lines) > 0 {
			hotspots[i].Snippet = prescreens.ExtractRedactedSnippet(lines, hotspots[i].StartLine, min(hotspots[i].StartLine+2, hotspots[i].EndLine))
		}
	}
	for i := range candidates {
		if lines := getLines(candidates[i].Path); len(lines) > 0 {
			candidates[i].Snippet = prescreens.ExtractRedactedSnippet(lines, candidates[i].Line, candidates[i].Line)
		}
	}
	for i := range redundancies {
		if lines := getLines(redundancies[i].Path); len(lines) > 0 {
			redundancies[i].Snippet = prescreens.ExtractRedactedSnippet(lines, redundancies[i].StartLine, min(redundancies[i].StartLine+2, redundancies[i].EndLine))
		}
	}
}

func hasRootScopeTarget(targets []validatedScopeTarget) bool {
	for _, t := range targets {
		if t.relPath == "." {
			return true
		}
	}
	return false
}

// Analyze executes all 4 deterministic Tier 2 simplification detectors over repoRoot
// within the requested scope (ScopeDiff, ScopePaths, or ScopeBaseline).
func Analyze(repoRoot string, opts Options) (*SimplifyReport, error) {
	rep, _, err := AnalyzeWithDiffPrescreen(repoRoot, opts, nil)
	return rep, err
}

type resolvedSimplifyScope struct {
	scopeKind        string
	validatedTargets []validatedScopeTarget
	cleanScopePaths  []string
	diffTargetPaths  []string
	coversWholeRepo  bool
}

func normalizeSimplifyScopeKind(raw string) (string, error) {
	scopeKind := strings.TrimSpace(raw)
	if scopeKind == "" {
		return ScopeDiff, nil
	}
	switch scopeKind {
	case ScopeDiff, ScopePaths, ScopeBaseline:
		return scopeKind, nil
	default:
		return "", &SimplifyError{Msg: fmt.Sprintf("invalid simplify scope kind %q", prescreens.RedactSecretsInText(scopeKind))}
	}
}

func resolveSimplifyScope(
	resolvedRoot string,
	scopeKind string,
	rawScopePaths []string,
) (resolvedSimplifyScope, error) {
	scope := resolvedSimplifyScope{
		scopeKind:       scopeKind,
		cleanScopePaths: []string{},
	}
	switch scopeKind {
	case ScopePaths:
		targets, err := validateScopeTargets(resolvedRoot, rawScopePaths)
		if err != nil {
			return resolvedSimplifyScope{}, err
		}
		scope.validatedTargets = targets
		scope.cleanScopePaths = make([]string, len(targets))
		for i, t := range targets {
			scope.cleanScopePaths[i] = t.relPath
		}
		scope.coversWholeRepo = hasRootScopeTarget(targets)
	case ScopeDiff:
		seen := make(map[string]bool, len(rawScopePaths))
		for _, p := range rawScopePaths {
			norm := path.Clean(normalizeRelPathForOS(p))
			if norm == "" || norm == "." || norm == ".." || strings.HasPrefix(norm, "/") || strings.HasPrefix(norm, "../") {
				continue
			}
			if !seen[norm] {
				seen[norm] = true
				scope.diffTargetPaths = append(scope.diffTargetPaths, norm)
			}
		}
		sort.Strings(scope.diffTargetPaths)
	case ScopeBaseline:
		scope.coversWholeRepo = true
	}
	return scope, nil
}

func matchesSimplifyLangSpec(relPath string) bool {
	_, ok := langSpecForPath(relPath)
	return ok
}

func newUnusedHelperCandidate(def privateHelperDef) UnusedHelperCandidate {
	return UnusedHelperCandidate{
		Path:                 def.path,
		Symbol:               def.symbol,
		Line:                 def.line,
		VerifyBeforeDeleting: true,
		Note:                 UnusedHelperNote,
	}
}

func collectUnusedFromHashes(helperDefs []privateHelperDef, hashes map[uint64]uint8) []UnusedHelperCandidate {
	var out []UnusedHelperCandidate
	for _, def := range helperDefs {
		if int(hashes[hashIdentFNV1aFold(def.symbol, def.foldCase)]) <= def.selfRefCap() {
			out = append(out, newUnusedHelperCandidate(def))
		}
	}
	return out
}

func collectUnusedFromCounts(helperDefs []privateHelperDef, counts map[string]*int) []UnusedHelperCandidate {
	var out []UnusedHelperCandidate
	for _, def := range helperDefs {
		if ptr := counts[def.countKey()]; ptr != nil && *ptr <= def.selfRefCap() {
			out = append(out, newUnusedHelperCandidate(def))
		}
	}
	return out
}

// simplifyAnalysisState holds streaming accumulator state across Pass 1 and Pass 2
// for a single AnalyzeWithDiffPrescreen invocation.
type simplifyAnalysisState struct {
	resolvedRoot    string
	scope           resolvedSimplifyScope
	dedupCfg        prescreens.DedupConfig
	diffOpts        *prescreens.DiffDedupFusionOptions
	normExempt      []string
	ignoreMatcher   *gitutil.BlockedGlobMatcher
	caseInsensitive bool
	walkState       *fsutil.RootWalkState

	hotspots              []ComplexityHotspot
	redundancies          []RedundancyPattern
	helperDefs            []privateHelperDef
	scannedFiles          []string
	inScopeFileSet        map[string]bool
	baselineIdentHashes   map[uint64]uint8
	baselineHashOverflow  bool
	candidateSymbolCounts map[string]*int
	hasFoldedCandidate    bool
	totalRepoFilesScanned int
	unusedCandidates      []UnusedHelperCandidate
}

func newSimplifyAnalysisState(
	resolvedRoot string,
	scope resolvedSimplifyScope,
	dedupCfg prescreens.DedupConfig,
	diffOpts *prescreens.DiffDedupFusionOptions,
	opts Options,
) *simplifyAnalysisState {
	caseInsensitive := opts.CaseInsensitive || runtime.GOOS == "windows"
	s := &simplifyAnalysisState{
		resolvedRoot:    resolvedRoot,
		scope:           scope,
		dedupCfg:        dedupCfg,
		diffOpts:        diffOpts,
		normExempt:      prescreens.NormalizeExemptPatterns(opts.ExemptPatterns),
		ignoreMatcher:   gitutil.CompileBlockedStagedGlobs(opts.IgnoreGlobs),
		caseInsensitive: caseInsensitive,
		walkState:       newSimplifyWalkState(caseInsensitive),
		inScopeFileSet:  make(map[string]bool),
	}
	// Identifier counting state for Detector 3 Pass 2.
	// For ScopeBaseline and `--scope .` (coversWholeRepo): stream FNV-1a hashes during the
	// single unified repo walk; fall back to a targeted counting walk only if the 250k unique-hash
	// cap is reached. For ScopeDiff/subset ScopePaths: count only candidate symbols during the
	// unified repo dedup walk.
	if scope.coversWholeRepo {
		s.baselineIdentHashes = make(map[uint64]uint8, 4096)
	}
	return s
}

func (s *simplifyAnalysisState) analyzeInScopeFile(sf loadedSourceFile) {
	s.totalRepoFilesScanned++
	s.scannedFiles = append(s.scannedFiles, sf.relPath)
	s.inScopeFileSet[sf.relPath] = true

	var (
		hotspots     []ComplexityHotspot
		redundancies []RedundancyPattern
		helperDefs   []privateHelperDef
	)

	if sf.spec.id == langGo {
		hotspots, redundancies, helperDefs = analyzeGoFileAST(sf.relPath, sf.content, sf.partition == prescreens.PartitionProd)
	} else {
		var lines []string
		if sf.partition == prescreens.PartitionProd &&
			(sf.spec.id == langRust || sf.spec.id == langDart || sf.spec.id == langElixir) {
			lines = strings.Split(sf.content, "\n")
		}
		var tokens []token
		var strippedIndent []indentLine
		if sf.spec.family == familyIndent {
			strippedIndent = stripIndentLangLines(sf.content)
		} else if sf.spec.family == familyBrace || sf.spec.family == familyKeyword {
			tokens = tokenizeFile(sf.content, sf.spec.style)
		}

		// Detector 2: Structural Complexity Hotspots.
		hotspots = scanComplexityHotspots(sf.relPath, sf.spec, tokens, strippedIndent)
		// Detector 4: Trivial Redundancy Patterns.
		redundancies = scanRedundancyPatterns(sf.relPath, sf.spec, tokens, strippedIndent)
		// Detector 3 Pass 1: Private helper definitions in non-test source files.
		if sf.partition == prescreens.PartitionProd {
			helperDefs = extractPrivateHelpers(sf.relPath, sf.spec, tokens, lines, strippedIndent)
		}
	}

	// Periodically prune accumulated hotspots/redundancies to bound memory.
	if len(hotspots) > 0 {
		s.hotspots = append(s.hotspots, hotspots...)
		if len(s.hotspots) >= 4*maxFindingsPerDetector {
			s.hotspots = sortAndCapComplexityHotspots(s.hotspots)
		}
	}
	if len(redundancies) > 0 {
		s.redundancies = append(s.redundancies, redundancies...)
		if len(s.redundancies) >= 4*maxFindingsPerDetector {
			s.redundancies = sortAndCapRedundancyPatterns(s.redundancies)
		}
	}
	if len(helperDefs) > 0 {
		s.helperDefs = append(s.helperDefs, helperDefs...)
	}

	if s.scope.coversWholeRepo && !s.baselineHashOverflow {
		fold := sf.spec.style&lexFoldCase != 0
		scanIdentifiers(sf.content, sf.spec.style, func(ident string) {
			if s.baselineHashOverflow {
				return
			}
			h := hashIdentFNV1aFold(ident, fold)
			cur, exists := s.baselineIdentHashes[h]
			if !exists {
				if len(s.baselineIdentHashes) >= maxIdentMapEntries {
					s.baselineHashOverflow = true
					return
				}
				s.baselineIdentHashes[h] = 1
			} else if cur < 250 {
				s.baselineIdentHashes[h] = cur + 1
			}
		})
	}
}

// runWholeRepoWalk executes a single unified os.Root repository walk feeding Detectors 2, 3, 4
// and Tier 1 clone clustering (+ fused diff-scoped dedup_prescreen when requested).
func (s *simplifyAnalysisState) runWholeRepoWalk() ([]prescreens.CloneCluster, []prescreens.PrescreenFinding, bool) {
	return prescreens.ScanRepoDedupClustersAndDiffWithOptions(
		s.resolvedRoot,
		s.dedupCfg,
		prescreens.RepoDedupScanOptions{
			CaseInsensitive:  s.caseInsensitive,
			ExtraFileMatcher: matchesSimplifyLangSpec,
			DiffPrescreen:    s.diffOpts,
			OnFile: func(relPath, partition, content string) {
				spec, ok := langSpecForPath(relPath)
				if !ok {
					return
				}
				s.analyzeInScopeFile(loadedSourceFile{
					relPath:   relPath,
					partition: partition,
					spec:      spec,
					content:   content,
				})
			},
			OnWalkComplete: s.finalizeWholeRepoWalk,
		},
	)
}

func (s *simplifyAnalysisState) finalizeWholeRepoWalk() {
	if len(s.helperDefs) > 0 {
		if !s.baselineHashOverflow {
			s.unusedCandidates = collectUnusedFromHashes(s.helperDefs, s.baselineIdentHashes)
		} else {
			s.candidateSymbolCounts, s.hasFoldedCandidate = initCandidateSymbolCounts(s.helperDefs)
			pass2State := newSimplifyWalkState(s.caseInsensitive)
			walkSubtreeStreaming(s.resolvedRoot, "", pass2State, s.normExempt, s.ignoreMatcher, func(sf loadedSourceFile) {
				countCandidateIdentifiers(sf.content, sf.spec.style, s.candidateSymbolCounts, s.hasFoldedCandidate)
			})
			if pass2State.Truncated {
				s.walkState.Truncated = true
			}
			s.unusedCandidates = collectUnusedFromCounts(s.helperDefs, s.candidateSymbolCounts)
		}
		s.unusedCandidates = sortAndCapUnusedHelpers(s.unusedCandidates)
	}
	s.hotspots = sortAndCapComplexityHotspots(s.hotspots)
	s.redundancies = sortAndCapRedundancyPatterns(s.redundancies)
	// Release identifier maps and helper definitions before clone hash index allocation.
	s.baselineIdentHashes = nil
	s.helperDefs = nil
	s.candidateSymbolCounts = nil
}

// analyzeScopedPass1 loads and analyzes only in-scope files for ScopeDiff and non-root ScopePaths requests.
func (s *simplifyAnalysisState) analyzeScopedPass1() {
	switch s.scope.scopeKind {
	case ScopeDiff:
		for _, relPath := range s.scope.diffTargetPaths {
			if sf, ok := loadRelFile(s.resolvedRoot, relPath, s.walkState, s.normExempt, s.ignoreMatcher); ok {
				s.analyzeInScopeFile(sf)
			}
		}
	case ScopePaths:
		for _, target := range s.scope.validatedTargets {
			if target.isDir {
				startDir := filepath.Join(s.resolvedRoot, filepath.FromSlash(target.relPath))
				walkSubtreeStreaming(startDir, target.relPath, s.walkState, s.normExempt, s.ignoreMatcher, s.analyzeInScopeFile)
			} else {
				if sf, ok := loadRelFile(s.resolvedRoot, target.relPath, s.walkState, s.normExempt, s.ignoreMatcher); ok {
					s.analyzeInScopeFile(sf)
				}
			}
		}
	}
}

// runSeededRepoWalk executes a unified single seed-scoped repo walk for Detector 3 Pass 2
// caller counting + Detector 1 clone clustering (+ fused diff-scoped dedup_prescreen when requested).
func (s *simplifyAnalysisState) runSeededRepoWalk() ([]prescreens.CloneCluster, []prescreens.PrescreenFinding, bool) {
	if len(s.inScopeFileSet) == 0 {
		if s.diffOpts != nil {
			// No in-scope source files exist on disk (e.g., deletion-only or non-source diff);
			// run standalone ScanDiffDedup (O(1) fast path when diff has 0 eligible added lines).
			diffFindings := prescreens.ScanDiffDedup(
				s.resolvedRoot,
				s.diffOpts.DiffText,
				s.diffOpts.RepoSubpath,
				s.diffOpts.CaseInsensitiveSubpath,
				s.dedupCfg,
			)
			return nil, diffFindings, false
		}
		return nil, nil, false
	}

	seedPaths := make([]string, 0, len(s.inScopeFileSet))
	for p := range s.inScopeFileSet {
		seedPaths = append(seedPaths, p)
	}
	sort.Strings(seedPaths)

	var (
		visitedInScope      map[string]bool
		inScopeLower        map[string]bool
		visitedInScopeLower map[string]bool
		walkOpts            = prescreens.RepoDedupScanOptions{
			CaseInsensitive: s.caseInsensitive,
			SeedPaths:       seedPaths,
			DiffPrescreen:   s.diffOpts,
		}
	)
	if len(s.helperDefs) > 0 {
		s.candidateSymbolCounts, s.hasFoldedCandidate = initCandidateSymbolCounts(s.helperDefs)
		visitedInScope = make(map[string]bool, len(s.inScopeFileSet))
		if s.caseInsensitive {
			inScopeLower = make(map[string]bool, len(s.inScopeFileSet))
			visitedInScopeLower = make(map[string]bool, len(s.inScopeFileSet))
			for p := range s.inScopeFileSet {
				inScopeLower[strings.ToLower(p)] = true
			}
		}
		walkOpts.ExtraFileMatcher = matchesSimplifyLangSpec
		walkOpts.OnFile = func(relPath, partition, content string) {
			spec, ok := langSpecForPath(relPath)
			if !ok {
				return
			}
			if s.inScopeFileSet[relPath] {
				visitedInScope[relPath] = true
				if s.caseInsensitive {
					visitedInScopeLower[strings.ToLower(relPath)] = true
				}
			} else if s.caseInsensitive && inScopeLower[strings.ToLower(relPath)] {
				visitedInScope[relPath] = true
				visitedInScopeLower[strings.ToLower(relPath)] = true
			} else {
				s.totalRepoFilesScanned++
			}
			countCandidateIdentifiers(content, spec.style, s.candidateSymbolCounts, s.hasFoldedCandidate)
		}
	}
	walkOpts.OnWalkComplete = func() {
		if len(s.helperDefs) > 0 {
			// Tiny bounded fallback only for in-scope files not visited if repo walk truncated early.
			if len(visitedInScope) < len(s.scannedFiles) {
				fallbackState := newSimplifyWalkState(s.caseInsensitive)
				for _, relPath := range s.scannedFiles {
					if visitedInScope[relPath] || (s.caseInsensitive && visitedInScopeLower[strings.ToLower(relPath)]) {
						continue
					}
					if sf, ok := loadRelFile(s.resolvedRoot, relPath, fallbackState, s.normExempt, s.ignoreMatcher); ok {
						countCandidateIdentifiers(sf.content, sf.spec.style, s.candidateSymbolCounts, s.hasFoldedCandidate)
					}
				}
			}
			s.unusedCandidates = sortAndCapUnusedHelpers(collectUnusedFromCounts(s.helperDefs, s.candidateSymbolCounts))
		}
		s.hotspots = sortAndCapComplexityHotspots(s.hotspots)
		s.redundancies = sortAndCapRedundancyPatterns(s.redundancies)
		// Release temporary maps before clone hash index allocation.
		s.helperDefs = nil
		s.candidateSymbolCounts = nil
		visitedInScope = nil
		inScopeLower = nil
		visitedInScopeLower = nil
	}
	return prescreens.ScanRepoDedupClustersAndDiffWithOptions(s.resolvedRoot, s.dedupCfg, walkOpts)
}

func (s *simplifyAnalysisState) populateReport(
	report *SimplifyReport,
	rawClusters []prescreens.CloneCluster,
	dedupTruncated bool,
) {
	if dedupTruncated {
		s.walkState.Truncated = true
	}

	filteredClusters := filterAndRankCloneClusters(
		rawClusters,
		s.scope.scopeKind,
		s.inScopeFileSet,
		s.scope.validatedTargets,
		s.caseInsensitive,
	)

	// Lazily extract redacted snippets only for the <= 150 winning findings.
	s.hotspots = sortAndCapComplexityHotspots(s.hotspots)
	s.unusedCandidates = sortAndCapUnusedHelpers(s.unusedCandidates)
	s.redundancies = sortAndCapRedundancyPatterns(s.redundancies)
	populateWinningSnippets(s.resolvedRoot, s.hotspots, s.unusedCandidates, s.redundancies)

	sort.Strings(s.scannedFiles)

	report.ScannedFiles = nonNilStrings(s.scannedFiles)
	report.ScannedFileCount = len(s.scannedFiles)
	report.TotalRepoFilesScanned = s.totalRepoFilesScanned
	report.Truncated = s.walkState.Truncated
	report.CloneClusters = filteredClusters
	report.ComplexityHotspots = s.hotspots
	report.UnusedHelperCandidates = s.unusedCandidates
	report.RedundancyPatterns = s.redundancies
}

// AnalyzeWithDiffPrescreen executes all 4 deterministic Tier 2 simplification detectors
// over repoRoot and, when diffOpts != nil, fuses diff-scoped Tier 1 dedup_prescreen onto
// the same single os.Root repository walk without changing SimplifyReport's JSON schema.
func AnalyzeWithDiffPrescreen(
	repoRoot string,
	opts Options,
	diffOpts *prescreens.DiffDedupFusionOptions,
) (*SimplifyReport, []prescreens.PrescreenFinding, error) {
	scopeKind, err := normalizeSimplifyScopeKind(opts.ScopeKind)
	if err != nil {
		return nil, nil, err
	}

	resolvedRoot, err := resolveSimplifyRepoRoot(repoRoot)
	if err != nil {
		return nil, nil, err
	}

	scope, err := resolveSimplifyScope(resolvedRoot, scopeKind, opts.ScopePaths)
	if err != nil {
		return nil, nil, err
	}

	report := &SimplifyReport{
		ScopeKind:              scope.scopeKind,
		ScopePaths:             scope.cleanScopePaths,
		ScannedFiles:           []string{},
		CloneClusters:          []prescreens.CloneCluster{},
		ComplexityHotspots:     []ComplexityHotspot{},
		UnusedHelperCandidates: []UnusedHelperCandidate{},
		RedundancyPatterns:     []RedundancyPattern{},
	}

	dedupCfg := prescreens.DedupConfig{
		MinLines:       opts.MinLines,
		TestMinLines:   opts.TestMinLines,
		MinTokens:      opts.MinTokens,
		IgnoreGlobs:    opts.IgnoreGlobs,
		ExemptPatterns: opts.ExemptPatterns,
	}

	if scope.scopeKind == ScopeDiff && len(scope.diffTargetPaths) == 0 {
		var diffFindings []prescreens.PrescreenFinding
		if diffOpts != nil {
			diffFindings = prescreens.ScanDiffDedup(
				resolvedRoot,
				diffOpts.DiffText,
				diffOpts.RepoSubpath,
				diffOpts.CaseInsensitiveSubpath,
				dedupCfg,
			)
		}
		return report, diffFindings, nil
	}

	analysis := newSimplifyAnalysisState(resolvedRoot, scope, dedupCfg, diffOpts, opts)

	var (
		rawClusters    []prescreens.CloneCluster
		diffFindings   []prescreens.PrescreenFinding
		dedupTruncated bool
	)
	if scope.coversWholeRepo {
		rawClusters, diffFindings, dedupTruncated = analysis.runWholeRepoWalk()
	} else {
		analysis.analyzeScopedPass1()
		rawClusters, diffFindings, dedupTruncated = analysis.runSeededRepoWalk()
	}

	if diffOpts != nil && diffFindings == nil {
		diffFindings = []prescreens.PrescreenFinding{}
	}

	analysis.populateReport(report, rawClusters, dedupTruncated)
	return report, diffFindings, nil
}

func initCandidateSymbolCounts(helperDefs []privateHelperDef) (map[string]*int, bool) {
	counts := make([]int, len(helperDefs))
	m := make(map[string]*int, len(helperDefs))
	hasFoldedCandidate := false
	for idx, def := range helperDefs {
		if def.foldCase {
			hasFoldedCandidate = true
		}
		key := def.countKey()
		if _, exists := m[key]; !exists {
			m[key] = &counts[idx]
		}
	}
	return m, hasFoldedCandidate
}

func countCandidateIdentifiers(
	content string,
	style lexStyle,
	candidateSymbolCounts map[string]*int,
	hasFoldedCandidate bool,
) {
	fold := hasFoldedCandidate && (style&lexFoldCase != 0)
	scanIdentifiers(content, style, func(ident string) {
		if !fold {
			if ptr, tracked := candidateSymbolCounts[ident]; tracked && *ptr < 250 {
				*ptr++
			}
			return
		}
		var lowBuf [128]byte
		if n := asciiLowerInto(ident, lowBuf[:]); n >= 0 {
			if ptr, tracked := candidateSymbolCounts[string(lowBuf[:n])]; tracked && *ptr < 250 {
				*ptr++
			}
			return
		}
		if ptr, tracked := candidateSymbolCounts[strings.ToLower(ident)]; tracked && *ptr < 250 {
			*ptr++
		}
	})
}

func filterAndRankCloneClusters(
	raw []prescreens.CloneCluster,
	scopeKind string,
	inScopeFiles map[string]bool,
	targets []validatedScopeTarget,
	caseInsensitive bool,
) []prescreens.CloneCluster {
	if len(raw) == 0 {
		return []prescreens.CloneCluster{}
	}

	var inScopeLower map[string]bool
	if caseInsensitive && len(inScopeFiles) > 0 {
		inScopeLower = make(map[string]bool, len(inScopeFiles))
		for p := range inScopeFiles {
			inScopeLower[strings.ToLower(p)] = true
		}
	}

	pathInScope := func(p string) bool {
		if scopeKind == ScopeBaseline {
			return true
		}
		norm := path.Clean(normalizeRelPathForOS(p))
		if inScopeFiles[norm] {
			return true
		}
		if caseInsensitive && inScopeLower[strings.ToLower(norm)] {
			return true
		}
		if scopeKind == ScopePaths {
			for _, t := range targets {
				if t.relPath == "." {
					return true
				}
				if matchScopeTarget(norm, t, caseInsensitive) {
					return true
				}
			}
		}
		return false
	}

	filtered := make([]prescreens.CloneCluster, 0, len(raw))
	for _, c := range raw {
		inScope := scopeKind == ScopeBaseline
		if !inScope {
			for _, occ := range c.Occurrences {
				if pathInScope(occ.Path) {
					inScope = true
					break
				}
			}
		}
		if !inScope {
			continue
		}
		c.Snippet = prescreens.RedactSecretsInText(c.Snippet)
		filtered = append(filtered, c)
	}

	sort.Slice(filtered, func(i, j int) bool {
		wi := filtered[i].LineCount * len(filtered[i].Occurrences)
		wj := filtered[j].LineCount * len(filtered[j].Occurrences)
		if wi != wj {
			return wi > wj
		}
		if filtered[i].TokenCount != filtered[j].TokenCount {
			return filtered[i].TokenCount > filtered[j].TokenCount
		}
		if filtered[i].Partition != filtered[j].Partition {
			return filtered[i].Partition < filtered[j].Partition
		}
		if len(filtered[i].Occurrences) > 0 && len(filtered[j].Occurrences) > 0 {
			oi, oj := filtered[i].Occurrences[0], filtered[j].Occurrences[0]
			if oi.Path != oj.Path {
				return oi.Path < oj.Path
			}
			return oi.StartLine < oj.StartLine
		}
		return len(filtered[i].Occurrences) > len(filtered[j].Occurrences)
	})

	if len(filtered) > maxFindingsPerDetector {
		filtered = slices.Clone(filtered[:maxFindingsPerDetector])
	}
	return filtered
}

func matchScopeTarget(normPath string, t validatedScopeTarget, caseInsensitive bool) bool {
	p := normPath
	tp := t.relPath
	if caseInsensitive {
		p = strings.ToLower(p)
		tp = strings.ToLower(tp)
	}
	if p == tp {
		return true
	}
	return t.isDir && strings.HasPrefix(p, tp+"/")
}
