// Package testparity implements static multi-language test discovery,
// docs/tests.md 1:1 parity checking, universal doc-reader scanning, and
// source-ordered Markdown stub scaffolding.
package testparity

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/fsutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/gitutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
	"github.com/mitchell-abbott/maldrek/v3/internal/testparsers"
)

// Heading & bullet patterns for docs/tests.md (all linear-time RE2).
var (
	h12RE           = regexp.MustCompile(`^#{1,2}[ \t]+`)
	h3RE            = regexp.MustCompile(`^###[ \t]+(.+)$`)
	bulletRE        = regexp.MustCompile(`^- (.+)$`)
	backtickQuoteRE = regexp.MustCompile(`^` + "`" + `("(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*')` + "`" + `(?:\s*\([^)]*\))?\s*:`)
	doubleQuoteRE   = regexp.MustCompile(`^"((?:[^"\\]|\\.)*)"(?:\s*\([^)]*\))?\s*:`)
	singleQuoteRE   = regexp.MustCompile(`^'((?:[^'\\]|\\.)*)'(?:\s*\([^)]*\))?\s*:`)
	backtickIdentRE = regexp.MustCompile("^`([^`]+)`" + `(?:\s*\([^)]*\))?\s*:`)
	bareTestIdentRE = regexp.MustCompile(
		`^(` +
			`[A-Za-z_][A-Za-z0-9_]*(?:(?:\.|::)[A-Za-z_][A-Za-z0-9_]*)+` +
			`|test_[A-Za-z0-9_]+` +
			`|(?:Test|Benchmark|Fuzz|Example)(?:[A-Z0-9_][A-Za-z0-9_]*)?` +
			`)(?:\s*\([^)]*\))?\s*:`,
	)
)

// DocTestEntry represents one test bullet parsed from docs/tests.md (or a file
// inside a tests-doc directory).
type DocTestEntry struct {
	File          string
	Name          string
	Line          int
	IsDescriptive bool
	SourceDoc     string
}

// WrongSectionEntry represents a test found in code under ActualFile but
// documented under DocumentedFile.
type WrongSectionEntry struct {
	Name           string `json:"name"`
	ActualFile     string `json:"actual_file"`
	DocumentedFile string `json:"documented_file"`
	DocLine        int    `json:"doc_line"`
}

// TestParityReport holds the full comparison between statically discovered test
// files and the configured tests documentation.
type TestParityReport struct {
	DiscoveredCount      int                            `json:"discovered"`
	DocumentedCount      int                            `json:"documented"`
	Missing              []string                       `json:"missing"`
	Extra                []string                       `json:"extra"`
	WrongSection         []WrongSectionEntry            `json:"wrong_section"`
	Duplicates           []string                       `json:"duplicates"`
	DocReaders           []testparsers.DocReaderFinding `json:"doc_readers"`
	ParseErrors          []string                       `json:"parse_errors"`
	UnsupportedTestFiles []string                       `json:"unsupported_test_files"`
	DiscoveredByFile     map[string][]string            `json:"-"`
}

// NewTestParityReport constructs an initialized TestParityReport with non-nil
// empty slices and maps for deterministic JSON serialization.
func NewTestParityReport() *TestParityReport {
	return &TestParityReport{
		Missing:              []string{},
		Extra:                []string{},
		WrongSection:         []WrongSectionEntry{},
		Duplicates:           []string{},
		DocReaders:           []testparsers.DocReaderFinding{},
		ParseErrors:          []string{},
		UnsupportedTestFiles: []string{},
		DiscoveredByFile:     make(map[string][]string),
	}
}

// RedactedCopy returns a deep-copied TestParityReport with guaranteed non-nil
// slices (`[]`, never `null`) and defense-in-depth secret redaction across
// Missing, Extra, WrongSection, Duplicates, DocReaders, ParseErrors, and
// UnsupportedTestFiles without mutating the receiver.
func (r *TestParityReport) RedactedCopy() TestParityReport {
	if r == nil {
		return TestParityReport{
			Missing:              []string{},
			Extra:                []string{},
			WrongSection:         []WrongSectionEntry{},
			Duplicates:           []string{},
			DocReaders:           []testparsers.DocReaderFinding{},
			ParseErrors:          []string{},
			UnsupportedTestFiles: []string{},
			DiscoveredByFile:     make(map[string][]string),
		}
	}

	wrongOut := make([]WrongSectionEntry, len(r.WrongSection))
	for i, ws := range r.WrongSection {
		ws.Name = prescreens.RedactSecretsInText(ws.Name)
		ws.ActualFile = prescreens.RedactSecretsInText(ws.ActualFile)
		ws.DocumentedFile = prescreens.RedactSecretsInText(ws.DocumentedFile)
		wrongOut[i] = ws
	}

	docReadersOut := make([]testparsers.DocReaderFinding, len(r.DocReaders))
	for i, dr := range r.DocReaders {
		dr.File = prescreens.RedactSecretsInText(dr.File)
		dr.TestName = prescreens.RedactSecretsInText(dr.TestName)
		dr.DocRef = prescreens.RedactSecretsInText(dr.DocRef)
		dr.Language = prescreens.RedactSecretsInText(dr.Language)
		docReadersOut[i] = dr
	}

	byFileOut := make(map[string][]string, len(r.DiscoveredByFile))
	for k, tests := range r.DiscoveredByFile {
		rk := prescreens.RedactSecretsInText(k)
		byFileOut[rk] = append(byFileOut[rk], prescreens.RedactStringSlice(tests)...)
	}

	return TestParityReport{
		DiscoveredCount:      r.DiscoveredCount,
		DocumentedCount:      r.DocumentedCount,
		Missing:              prescreens.RedactStringSlice(r.Missing),
		Extra:                prescreens.RedactStringSlice(r.Extra),
		WrongSection:         wrongOut,
		Duplicates:           prescreens.RedactStringSlice(r.Duplicates),
		DocReaders:           docReadersOut,
		ParseErrors:          prescreens.RedactStringSlice(r.ParseErrors),
		UnsupportedTestFiles: prescreens.RedactStringSlice(r.UnsupportedTestFiles),
		DiscoveredByFile:     byFileOut,
	}
}

// MarshalJSON serializes TestParityReport with SetEscapeHTML(false), guaranteed
// non-nil slices (`[]`, never `null`), and defense-in-depth secret redaction.
func (r TestParityReport) MarshalJSON() ([]byte, error) {
	type testParityReportAlias TestParityReport
	return prescreens.MarshalJSONNoEscape(testParityReportAlias(r.RedactedCopy()))
}

// OK reports whether parity passed with zero missing, extra, wrong-section,
// duplicate, doc-reader, or parse-error findings.
func (r *TestParityReport) OK() bool {
	return len(r.Missing) == 0 &&
		len(r.Extra) == 0 &&
		len(r.WrongSection) == 0 &&
		len(r.Duplicates) == 0 &&
		len(r.DocReaders) == 0 &&
		len(r.ParseErrors) == 0
}

// CheckOptions configures CheckTestsParity.
type CheckOptions struct {
	DocsTestsPath  string
	TestRoots      []string
	IgnoreGlobs    []string
	SkipDocReaders bool
}

// FindDocReadersOptions configures FindDocReaderTests.
type FindDocReadersOptions struct {
	TestRoots          []string
	IgnoreGlobs        []string
	CollectParseErrors bool
}

func relPosixPath(root, target string) (string, error) {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return "", err
	}
	return filepath.ToSlash(rel), nil
}

func resolveContainedTestRoot(repoRoot, testRoot string) (string, string) {
	safeTestRoot := prescreens.RedactSecretsInText(testRoot)
	safeRepoRoot := prescreens.RedactSecretsInText(repoRoot)
	raw := strings.TrimSpace(testRoot)
	if raw == "" {
		return "", fmt.Sprintf("invalid test root '%s': must be a non-empty relative path inside %s", safeTestRoot, safeRepoRoot)
	}
	if fsutil.IsAnchoredPath(raw) {
		return "", fmt.Sprintf("test root '%s' must be a relative path inside %s", safeTestRoot, safeRepoRoot)
	}
	candidate := filepath.Join(repoRoot, filepath.FromSlash(raw))
	resolved, err := fsutil.ResolveExistingPrefix(candidate)
	if err != nil {
		return "", fmt.Sprintf("test root '%s' cannot be resolved: %s", safeTestRoot, prescreens.RedactSecretsInText(err.Error()))
	}
	if !fsutil.IsWithinRoot(repoRoot, resolved) {
		return "", fmt.Sprintf("test root '%s' resolves outside repository root %s", safeTestRoot, safeRepoRoot)
	}
	return resolved, ""
}

const maxWalkDepth = 256

// walkDirPreOrder walks startAbs in deterministic pre-order (via stdlib
// filepath.WalkDir), skipping symlinks, default skip directories, pruned
// directories, and directories deeper than maxWalkDepth.
func walkDirPreOrder(
	startAbs string,
	repoRootAbs string,
	shouldPruneDir func(relDirPosix string) bool,
	visitFile func(relFilePosix, absPath, fname string),
) {
	_ = filepath.WalkDir(startAbs, func(fpath string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if fsutil.IsDirEntrySymlinkOrJunction(d) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		relFromStart, serr := relPosixPath(startAbs, fpath)
		if serr != nil {
			return nil
		}
		depth := 0
		if relFromStart != "." {
			depth = strings.Count(relFromStart, "/")
		}
		relPosix, rerr := relPosixPath(repoRootAbs, fpath)
		if rerr != nil {
			return nil
		}
		if d.IsDir() {
			if relFromStart != "." {
				if fsutil.IsDefaultSkipDirExact(d.Name()) || (shouldPruneDir != nil && shouldPruneDir(relPosix)) {
					return filepath.SkipDir
				}
				if depth >= maxWalkDepth {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if depth > maxWalkDepth {
			return nil
		}
		typ := d.Type()
		if !typ.IsRegular() {
			if typ != 0 {
				return nil
			}
			info, ierr := d.Info()
			if ierr != nil || fsutil.IsInfoSymlinkOrJunction(info) || !info.Mode().IsRegular() {
				return nil
			}
		}
		if visitFile != nil {
			visitFile(relPosix, fpath, d.Name())
		}
		return nil
	})
}

func compileIgnoreMatcher(ignoreGlobs []string) (*gitutil.IgnoreGlobMatcher, func(string) bool) {
	if len(ignoreGlobs) == 0 {
		return nil, nil
	}
	matcher := gitutil.CompileIgnoreGlobs(ignoreGlobs)
	return matcher, matcher.ShouldPruneDir
}

func unescapeQuoted(text string) string {
	text = strings.ReplaceAll(text, `\"`, `"`)
	text = strings.ReplaceAll(text, `\'`, `'`)
	text = strings.ReplaceAll(text, `\\`, `\`)
	return text
}

func splitLFLines(text string) []string {
	if text == "" {
		return nil
	}
	normalized := strings.TrimSuffix(fsutil.NormalizeLineEndings(text), "\n")
	return strings.Split(normalized, "\n")
}

// ParseTestsDocEntries parses docs/tests.md Markdown text into per-file test
// entries, resetting file context on `#` and `##` headings.
func ParseTestsDocEntries(text, sourceDoc string) []DocTestEntry {
	var entries []DocTestEntry
	currentFile := ""
	hasCurrentFile := false

	for idx, rawLine := range splitLFLines(text) {
		lineNo := idx + 1
		if h3 := h3RE.FindStringSubmatch(rawLine); h3 != nil {
			heading := strings.ReplaceAll(strings.Trim(strings.TrimSpace(h3[1]), "`"), `\`, "/")
			if heading != "" {
				currentFile = heading
				hasCurrentFile = true
				continue
			}
		}
		if h12RE.MatchString(rawLine) {
			currentFile = ""
			hasCurrentFile = false
			continue
		}
		if !hasCurrentFile {
			continue
		}

		name, isDescriptive, ok := parseTestsDocBulletLine(rawLine)
		if !ok {
			continue
		}
		entries = append(entries, DocTestEntry{
			File:          currentFile,
			Name:          name,
			Line:          lineNo,
			IsDescriptive: isDescriptive,
			SourceDoc:     sourceDoc,
		})
	}

	return entries
}

// ParseTestsDoc reads a regular UTF-8 tests doc file and parses its entries.
func ParseTestsDoc(docPath, sourceDoc string) ([]DocTestEntry, error) {
	raw, err := fsutil.ReadRegularUTF8Bounded(docPath, testparsers.MaxParserReadBytes)
	if err != nil {
		return nil, err
	}
	return ParseTestsDocEntries(raw, sourceDoc), nil
}

type testsDocFile struct {
	rel string
	abs string
}

func collectTestsDocFiles(repoRoot, docPath string, docIsDir bool) []testsDocFile {
	relDoc, err := relPosixPath(repoRoot, docPath)
	if err != nil {
		return nil
	}
	if !docIsDir {
		return []testsDocFile{{rel: relDoc, abs: docPath}}
	}

	var collected []testsDocFile
	walkDirPreOrder(docPath, repoRoot, nil, func(relFile, absPath, fname string) {
		lower := strings.ToLower(fname)
		if !strings.HasSuffix(lower, ".md") || lower == "readme.md" {
			return
		}
		collected = append(collected, testsDocFile{rel: relFile, abs: absPath})
	})

	sort.Slice(collected, func(i, j int) bool {
		return collected[i].rel < collected[j].rel
	})
	return collected
}

func defaultTestRoots(roots []string) []string {
	if len(roots) == 0 {
		return []string{"tests"}
	}
	return roots
}

// FindDocReaderTests scans test files across all supported file-I/O languages
// for reads of repository Markdown docs.
func FindDocReaderTests(repoRoot string, opts FindDocReadersOptions) ([]testparsers.DocReaderFinding, []string, error) {
	expanded, err := config.ExpandUser(repoRoot)
	if err != nil {
		return nil, nil, err
	}
	root, err := fsutil.ResolveExistingPrefix(expanded)
	if err != nil {
		return nil, nil, err
	}

	findings := []testparsers.DocReaderFinding{}
	parseErrors := []string{}
	visited := make(map[string]bool)
	ignoreMatcher, pruneDir := compileIgnoreMatcher(opts.IgnoreGlobs)

	for _, testRoot := range defaultTestRoots(opts.TestRoots) {
		absRoot, errMsg := resolveContainedTestRoot(root, testRoot)
		if errMsg != "" {
			if opts.CollectParseErrors {
				parseErrors = append(parseErrors, errMsg)
				continue
			}
			return nil, nil, errors.New(errMsg)
		}
		relStart, rerr := relPosixPath(root, absRoot)
		if rerr != nil {
			continue
		}
		if pruneDir != nil && pruneDir(relStart) {
			continue
		}

		walkDirPreOrder(absRoot, root, pruneDir, func(relFile, fpath, fname string) {
			if visited[relFile] {
				return
			}
			visited[relFile] = true
			if ignoreMatcher.Match(relFile) {
				return
			}
			adapter, source, hasSource, merr := testparsers.MatchAdapter(fpath, relFile)
			if merr != nil || adapter == nil || adapter.DocReaderMode == testparsers.DocReaderModeNonFileIODSL || adapter.CheckDocReadersSource == nil {
				return
			}
			if !hasSource {
				var readErr error
				source, readErr = testparsers.ReadTestFileUTF8(fpath)
				if readErr != nil {
					if opts.CollectParseErrors {
						parseErrors = append(parseErrors, formatParserError(relFile, adapter.Name, readErr))
					}
					return
				}
			}
			fileFindings, ferr := adapter.CheckDocReadersSource(source, relFile)
			if ferr != nil {
				if opts.CollectParseErrors {
					parseErrors = append(parseErrors, formatParserError(relFile, adapter.Name, ferr))
				}
				return
			}
			findings = append(findings, fileFindings...)
		})
	}

	return findings, parseErrors, nil
}

func formatParserError(relFile, langName string, err error) string {
	safeFile := prescreens.RedactSecretsInText(relFile)
	safeMsg := prescreens.RedactSecretsInText(err.Error())
	if errors.Is(err, fsutil.ErrInvalidUTF8) {
		return fmt.Sprintf("%s: unable to decode UTF-8: %s", safeFile, safeMsg)
	}
	msg := err.Error()
	if msg == testparsers.DiscoveredOutputBudgetError || strings.HasPrefix(msg, langName+" syntax error:") {
		return fmt.Sprintf("%s: %s", safeFile, safeMsg)
	}
	return fmt.Sprintf("%s: unable to read file: %s", safeFile, safeMsg)
}

// FindUnsupportedLanguageTestFiles returns sorted repo-relative paths of
// unsupported-language test files under testRoots.
func FindUnsupportedLanguageTestFiles(repoRoot string, testRoots, ignoreGlobs []string) ([]string, error) {
	expanded, err := config.ExpandUser(repoRoot)
	if err != nil {
		return nil, err
	}
	root, err := fsutil.ResolveExistingPrefix(expanded)
	if err != nil {
		return nil, err
	}

	found := []string{}
	visited := make(map[string]bool)
	ignoreMatcher, pruneDir := compileIgnoreMatcher(ignoreGlobs)

	for _, testRoot := range defaultTestRoots(testRoots) {
		absRoot, errMsg := resolveContainedTestRoot(root, testRoot)
		if errMsg != "" {
			continue
		}
		relStart, rerr := relPosixPath(root, absRoot)
		if rerr != nil {
			continue
		}
		if pruneDir != nil && pruneDir(relStart) {
			continue
		}

		walkDirPreOrder(absRoot, root, pruneDir, func(relFile, fpath, fname string) {
			if testparsers.IsPythonTestFile(fpath, "") || testparsers.IsJSTestFile(fpath, "") {
				return
			}
			if visited[relFile] {
				return
			}
			visited[relFile] = true
			if ignoreMatcher.Match(relFile) {
				return
			}
			if !testparsers.UnsupportedTestFileRe.MatchString(fname) {
				return
			}
			if adapter, _, _, merr := testparsers.MatchAdapter(fpath, relFile); merr != nil || adapter != nil {
				return
			}
			found = append(found, relFile)
		})
	}

	sort.Strings(found)
	return found, nil
}

type docEntryLoc struct {
	line      int
	sourceDoc string
}

type codeEntryKey struct {
	file string
	name string
}

type docUnmatchedEntry struct {
	file string
	name string
	line int
}

// CheckTestsParity compares statically discovered tests across all 27 supported
// languages against docs/tests.md (or a tests-doc directory).
func CheckTestsParity(repoRoot string, opts CheckOptions) (*TestParityReport, error) {
	expandedRepo, err := config.ExpandUser(repoRoot)
	if err != nil {
		return nil, err
	}
	root, err := fsutil.ResolveExistingPrefix(expandedRepo)
	if err != nil {
		return nil, err
	}

	docsTestsPath := opts.DocsTestsPath
	if docsTestsPath == "" {
		docsTestsPath = "docs/tests.md"
	}
	expandedDoc, err := config.ExpandUser(docsTestsPath)
	if err != nil {
		return nil, err
	}

	docCandidate := expandedDoc
	if !fsutil.IsAnchoredPath(docsTestsPath) && !fsutil.IsAnchoredPath(expandedDoc) {
		docCandidate = filepath.Join(root, filepath.FromSlash(expandedDoc))
	}

	report := NewTestParityReport()

	docPath := ""
	docExists := false
	docIsDir := false
	if isSym, _ := fsutil.IsSymlinkOrJunction(docCandidate); isSym {
		report.ParseErrors = append(report.ParseErrors, fmt.Sprintf("refusing symlink or junction tests doc: %s", docCandidate))
	} else if contained, cerr := fsutil.EnsureContained(root, docCandidate); cerr != nil {
		if errors.Is(cerr, fsutil.ErrPathEscapesRoot) {
			report.ParseErrors = append(report.ParseErrors, fmt.Sprintf("path %s escapes repository root %s", docCandidate, root))
		} else {
			report.ParseErrors = append(report.ParseErrors, cerr.Error())
		}
	} else {
		docPath = contained
		info, serr := os.Lstat(docPath)
		if serr == nil && (info.Mode().IsRegular() || info.IsDir()) {
			docExists = true
			docIsDir = info.IsDir()
		} else {
			report.ParseErrors = append(report.ParseErrors, fmt.Sprintf("tests doc not found: %s", docPath))
		}
	}

	// 1. Validate test_roots and discover tests (plus doc-reader findings when
	// enabled) in a single pass across all contained test_roots.
	var resolvedRoots []string
	for _, testRoot := range defaultTestRoots(opts.TestRoots) {
		absRoot, errMsg := resolveContainedTestRoot(root, testRoot)
		if errMsg != "" {
			report.ParseErrors = append(report.ParseErrors, errMsg)
			continue
		}
		resolvedRoots = append(resolvedRoots, absRoot)
	}

	codeNamedByFile := make(map[string][]string)
	dynamicCountsByFile := make(map[string]int)
	var unsupportedFiles []string
	visitedFiles := make(map[string]bool)
	ignoreMatcher, pruneDir := compileIgnoreMatcher(opts.IgnoreGlobs)

	for _, absRoot := range resolvedRoots {
		relStart, rerr := relPosixPath(root, absRoot)
		if rerr != nil {
			continue
		}
		if pruneDir != nil && pruneDir(relStart) {
			continue
		}
		walkDirPreOrder(absRoot, root, pruneDir, func(relFile, fpath, fname string) {
			if visitedFiles[relFile] {
				return
			}
			visitedFiles[relFile] = true
			if ignoreMatcher.Match(relFile) {
				return
			}

			adapter, source, hasSource, merr := testparsers.MatchAdapter(fpath, relFile)
			if merr != nil {
				return
			}
			if adapter != nil {
				if !hasSource {
					var readErr error
					source, readErr = testparsers.ReadTestFileUTF8(fpath)
					if readErr != nil {
						report.ParseErrors = append(report.ParseErrors, formatParserError(relFile, adapter.Name, readErr))
						return
					}
				}

				var discovered testparsers.DiscoveredFileTests
				var docFindings []testparsers.DocReaderFinding
				if !opts.SkipDocReaders && adapter.DiscoverAndCheckDocReadersSource != nil {
					var derr error
					discovered, docFindings, derr = adapter.DiscoverAndCheckDocReadersSource(source, relFile)
					if derr != nil && discovered.ParseError == "" {
						report.ParseErrors = append(report.ParseErrors, formatParserError(relFile, adapter.Name, derr))
						return
					}
				} else {
					discovered = testparsers.DiscoverTestsSourceWithPath(adapter, source, relFile)
					if !opts.SkipDocReaders && adapter.DocReaderMode != testparsers.DocReaderModeNonFileIODSL && adapter.CheckDocReadersSource != nil {
						if found, ferr := adapter.CheckDocReadersSource(source, relFile); ferr == nil {
							docFindings = found
						}
					}
				}

				if len(docFindings) > 0 {
					report.DocReaders = append(report.DocReaders, docFindings...)
				}
				if discovered.ParseError != "" {
					report.ParseErrors = append(report.ParseErrors, fmt.Sprintf("%s: %s", relFile, discovered.ParseError))
					return
				}
				if len(discovered.LiteralTests) > 0 {
					copied := make([]string, len(discovered.LiteralTests))
					copy(copied, discovered.LiteralTests)
					codeNamedByFile[relFile] = copied
				}
				if discovered.DynamicCount > 0 {
					dynamicCountsByFile[relFile] = discovered.DynamicCount
				}
			} else if testparsers.UnsupportedTestFileRe.MatchString(fname) {
				unsupportedFiles = append(unsupportedFiles, relFile)
			}
		})
	}

	sort.Strings(unsupportedFiles)
	if len(unsupportedFiles) > 0 {
		report.UnsupportedTestFiles = unsupportedFiles
	}

	// 2. Parse docs/tests.md or all *.md files inside a docs/tests/ directory.
	var docEntries []DocTestEntry
	if docExists {
		for _, df := range collectTestsDocFiles(root, docPath, docIsDir) {
			relDoc := ""
			if docIsDir {
				relDoc = df.rel
			}
			raw, readErr := fsutil.ReadRegularUTF8Bounded(df.abs, testparsers.MaxParserReadBytes)
			if readErr != nil {
				if errors.Is(readErr, fsutil.ErrInvalidUTF8) {
					report.ParseErrors = append(report.ParseErrors, fmt.Sprintf("%s: unable to decode UTF-8: %v", df.abs, readErr))
				} else {
					report.ParseErrors = append(report.ParseErrors, fmt.Sprintf("%s: unable to read file: %v", df.abs, readErr))
				}
				continue
			}
			docEntries = append(docEntries, ParseTestsDocEntries(raw, relDoc)...)
		}
	}
	report.DocumentedCount = len(docEntries)

	docNamedByFile := make(map[string]map[string]docEntryLoc)
	docNamedOrderByFile := make(map[string][]string)
	docDescriptiveByFile := make(map[string][]DocTestEntry)

	for _, entry := range docEntries {
		if entry.IsDescriptive {
			docDescriptiveByFile[entry.File] = append(docDescriptiveByFile[entry.File], entry)
			continue
		}
		fileMap := docNamedByFile[entry.File]
		if fileMap == nil {
			fileMap = make(map[string]docEntryLoc)
			docNamedByFile[entry.File] = fileMap
		}
		if existing, dup := fileMap[entry.Name]; dup {
			if existing.sourceDoc != "" && entry.SourceDoc != "" && existing.sourceDoc != entry.SourceDoc {
				report.Duplicates = append(
					report.Duplicates,
					fmt.Sprintf("%s::%s (%s:%d and %s:%d)", entry.File, entry.Name, existing.sourceDoc, existing.line, entry.SourceDoc, entry.Line),
				)
			} else {
				report.Duplicates = append(
					report.Duplicates,
					fmt.Sprintf("%s::%s (lines %d and %d)", entry.File, entry.Name, existing.line, entry.Line),
				)
			}
		} else {
			fileMap[entry.Name] = docEntryLoc{line: entry.Line, sourceDoc: entry.SourceDoc}
			docNamedOrderByFile[entry.File] = append(docNamedOrderByFile[entry.File], entry.Name)
		}
	}

	// 3. Compare named and dynamic tests per file.
	discoveredCount := 0
	for k, v := range codeNamedByFile {
		copied := make([]string, len(v))
		copy(copied, v)
		report.DiscoveredByFile[k] = copied
		discoveredCount += len(v)
	}
	for _, n := range dynamicCountsByFile {
		discoveredCount += n
	}
	report.DiscoveredCount = discoveredCount

	allFilesSet := make(map[string]bool)
	for f := range codeNamedByFile {
		allFilesSet[f] = true
	}
	for f := range docNamedByFile {
		allFilesSet[f] = true
	}
	for f := range dynamicCountsByFile {
		allFilesSet[f] = true
	}
	for f := range docDescriptiveByFile {
		allFilesSet[f] = true
	}
	allFiles := make([]string, 0, len(allFilesSet))
	for f := range allFilesSet {
		allFiles = append(allFiles, f)
	}
	sort.Strings(allFiles)

	var unmatchedCode []codeEntryKey
	var unmatchedDoc []docUnmatchedEntry

	for _, relFile := range allFiles {
		codeNames := codeNamedByFile[relFile]
		docMap := docNamedByFile[relFile]

		codeSet := make(map[string]bool, len(codeNames))
		for _, name := range codeNames {
			codeSet[name] = true
			if _, ok := docMap[name]; !ok {
				unmatchedCode = append(unmatchedCode, codeEntryKey{file: relFile, name: name})
			}
		}
		for _, name := range docNamedOrderByFile[relFile] {
			if !codeSet[name] {
				loc := docMap[name]
				unmatchedDoc = append(unmatchedDoc, docUnmatchedEntry{file: relFile, name: name, line: loc.line})
			}
		}

		// Dynamic test registrations vs descriptive bullets
		dynCount := dynamicCountsByFile[relFile]
		descEntries := docDescriptiveByFile[relFile]
		if dynCount > len(descEntries) {
			deficit := dynCount - len(descEntries)
			for idx := 0; idx < deficit; idx++ {
				suffix := ""
				if deficit > 1 {
					suffix = fmt.Sprintf(" #%d", idx+1)
				}
				report.Missing = append(report.Missing, fmt.Sprintf("%s::<dynamic test registration%s>", relFile, suffix))
			}
		} else if len(descEntries) > dynCount {
			for _, extraEntry := range descEntries[dynCount:] {
				report.Extra = append(report.Extra, fmt.Sprintf("%s::%s (line %d)", relFile, extraEntry.Name, extraEntry.Line))
			}
		}
	}

	// 4. Pair unmatched code vs unmatched doc entries into wrong_section.
	type docFileLine struct {
		file string
		line int
	}
	unmatchedDocByName := make(map[string][]docFileLine)
	for _, d := range unmatchedDoc {
		unmatchedDocByName[d.name] = append(unmatchedDocByName[d.name], docFileLine{file: d.file, line: d.line})
	}

	matchedDocKeys := make(map[docUnmatchedEntry]bool)
	for _, c := range unmatchedCode {
		candidates := unmatchedDocByName[c.name]
		if len(candidates) > 0 {
			cand := candidates[0]
			unmatchedDocByName[c.name] = candidates[1:]
			matchedDocKeys[docUnmatchedEntry{file: cand.file, name: c.name, line: cand.line}] = true
			report.WrongSection = append(report.WrongSection, WrongSectionEntry{
				Name:           c.name,
				ActualFile:     c.file,
				DocumentedFile: cand.file,
				DocLine:        cand.line,
			})
		} else {
			report.Missing = append(report.Missing, fmt.Sprintf("%s::%s", c.file, c.name))
		}
	}

	for _, d := range unmatchedDoc {
		if !matchedDocKeys[d] {
			report.Extra = append(report.Extra, fmt.Sprintf("%s::%s (line %d)", d.file, d.name, d.line))
		}
	}

	return report, nil
}
