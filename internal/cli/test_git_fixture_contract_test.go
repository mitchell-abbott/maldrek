package cli_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// TestTestGitFixtureASTContract enforces six structural AST rules across
// *_test.go files outside minimal, stale-checked allowlists:
//  1. Raw exec.Command("git", ...) / exec.CommandContext(..., "git", ...) calls.
//  2. Direct "init" arguments on git-runner calls (use testutil.CloneGitRepo / CloneSeededGitRepo).
//  3. Trailing "rev-parse", "HEAD" args on git-runner calls (use testutil.HeadOIDPureFS).
//  4. Single-ref "checkout", "-b", <branch> or "switch", "-c", <branch> args on git-runner calls (use testutil.SetBranchPureFS).
//  5. In-test exec.Command("go", "build", ...) / exec.CommandContext(..., "go", "build", ...).
//  6. Top-level env-free func Test*(t *testing.T) functions must call t.Parallel() in their top-level body.
func TestTestGitFixtureASTContract(t *testing.T) {
	t.Parallel()
	root := repoRootForContractTest(t)

	allowedGitFixtureSites := map[string]string{
		"internal/cli/config_matrix_contract_test.go:TestConfigMatrixDeliveryFailsClosedExcludedCleanupAndRemoteBaseRefs": "bare remote origin fixture (git init --bare)",
		"internal/gitutil/gitutil_test.go:TestRepoRootAndInferDefaultBranchPureFSFastPaths":                               "bare repository pure-FS detection fixture (RunGit init --bare)",
	}
	allowedHeadOIDRevParseSites := map[string]string{}
	allowedBranchCreateSites := map[string]string{}
	allowedGoBuildSites := map[string]string{}
	allowedSerialTests := map[string]string{
		"internal/version/version_test.go:TestFormatted":                                                  "mutates package-level version.Version",
		"internal/config/jsonschema_test.go:TestGeneratedJSONSchemasFresh":                                "writes committed schema files when -update-schemas flag is enabled",
		"internal/findings/findings_test.go:TestFindingsGlobalModesLightProfileDisabledAndSecurityGuards": "mutates package-level simulated junction hook",
		"internal/findings/findings_test.go:TestFindingsSymlinkAndJunctionGuards":                         "mutates package-level simulated junction hook",
		"internal/findings/findings_test.go:TestListFindingsSymlinkAndJunctionRefusal":                    "mutates package-level simulated junction hook",
		"tools/bump-version/bump_test.go:TestAtomicPrevalidationAndRollbackOnMidWriteFailure":             "mutates package-level atomicWriteInRootFn hook",
	}

	hitGitAllowlist := make(map[string]bool, len(allowedGitFixtureSites))
	hitHeadOIDAllowlist := make(map[string]bool, len(allowedHeadOIDRevParseSites))
	hitBranchCreateAllowlist := make(map[string]bool, len(allowedBranchCreateSites))
	hitGoBuildAllowlist := make(map[string]bool, len(allowedGoBuildSites))
	hitSerialAllowlist := make(map[string]bool, len(allowedSerialTests))

	var testFiles []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".") || d.Name() == "vendor" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		rel := relSlashPath(root, p)
		if strings.HasPrefix(rel, "internal/testutil/gittemplate") {
			return nil
		}
		testFiles = append(testFiles, p)
		return nil
	})
	if err != nil {
		t.Fatalf("walk repo for *_test.go: %v", err)
	}
	sort.Strings(testFiles)

	unquotedStr := func(expr ast.Expr) (string, bool) {
		lit, ok := expr.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return "", false
		}
		s, err := strconv.Unquote(lit.Value)
		if err != nil {
			return "", false
		}
		return s, true
	}

	isGitRunnerCall := func(callName string) bool {
		lower := strings.ToLower(callName)
		return strings.Contains(lower, "rungit") || strings.Contains(lower, "gitcmd") || (strings.HasPrefix(lower, "run") && strings.Contains(lower, "git"))
	}

	isTestingTFunc := func(fn *ast.FuncDecl) (paramName string, ok bool) {
		if fn.Recv != nil || fn.Type == nil || fn.Type.Params == nil || fn.Body == nil {
			return "", false
		}
		if !strings.HasPrefix(fn.Name.Name, "Test") || fn.Name.Name == "TestMain" {
			return "", false
		}
		if len(fn.Type.Params.List) != 1 || len(fn.Type.Params.List[0].Names) != 1 {
			return "", false
		}
		star, ok := fn.Type.Params.List[0].Type.(*ast.StarExpr)
		if !ok {
			return "", false
		}
		sel, ok := star.X.(*ast.SelectorExpr)
		if !ok {
			return "", false
		}
		id, ok := sel.X.(*ast.Ident)
		if !ok || sel.Sel.Name != "T" || id.Name == "" {
			return "", false
		}
		return fn.Type.Params.List[0].Names[0].Name, true
	}

	hasTopLevelParallel := func(fn *ast.FuncDecl, paramName string) bool {
		for _, stmt := range fn.Body.List {
			es, ok := stmt.(*ast.ExprStmt)
			if !ok {
				continue
			}
			call, ok := es.X.(*ast.CallExpr)
			if !ok || len(call.Args) != 0 {
				continue
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Parallel" {
				continue
			}
			if id, ok := sel.X.(*ast.Ident); ok && id.Name == paramName {
				return true
			}
		}
		return false
	}

	type parsedTestFile struct {
		relFile string
		parsed  *ast.File
		imports map[string]string
	}
	pkgGroups := make(map[string][]parsedTestFile)
	var pkgDirs []string

	fset := token.NewFileSet()
	for _, file := range testFiles {
		parsed, err := parser.ParseFile(fset, file, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", file, err)
		}
		relFile := relSlashPath(root, file)
		imports := importAliasMap(parsed)

		pkgDir := filepath.Dir(file)
		if _, exists := pkgGroups[pkgDir]; !exists {
			pkgDirs = append(pkgDirs, pkgDir)
		}
		pkgGroups[pkgDir] = append(pkgGroups[pkgDir], parsedTestFile{
			relFile: relFile,
			parsed:  parsed,
			imports: imports,
		})

		for _, decl := range parsed.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			fnKey := relFile + ":" + fn.Name.Name
			_, allowlistedGit := allowedGitFixtureSites[fnKey]
			_, allowlistedHeadOID := allowedHeadOIDRevParseSites[fnKey]
			_, allowlistedBranchCreate := allowedBranchCreateSites[fnKey]
			_, allowlistedGoBuild := allowedGoBuildSites[fnKey]

			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				pos := fset.Position(call.Pos())

				// Rules 1 & 5: direct exec.Command / exec.CommandContext for "git" or "go build".
				if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
					if pkgID, ok := sel.X.(*ast.Ident); ok && imports[pkgID.Name] == "os/exec" {
						cmdIdx := -1
						switch sel.Sel.Name {
						case "Command":
							cmdIdx = 0
						case "CommandContext":
							cmdIdx = 1
						}
						if cmdIdx >= 0 && len(call.Args) > cmdIdx {
							if arg, ok := unquotedStr(call.Args[cmdIdx]); ok {
								switch arg {
								case "git":
									if allowlistedGit {
										hitGitAllowlist[fnKey] = true
									} else {
										t.Errorf("%s:%d (%s): raw exec.%s(\"git\", ...) — use internal/testutil helpers", relFile, pos.Line, fn.Name.Name, sel.Sel.Name)
									}
								case "go":
									if len(call.Args) > cmdIdx+1 {
										if sub, ok := unquotedStr(call.Args[cmdIdx+1]); ok && sub == "build" {
											if allowlistedGoBuild {
												hitGoBuildAllowlist[fnKey] = true
											} else {
												t.Errorf("%s:%d (%s): in-test exec.%s(\"go\", \"build\", ...) — use in-process cli.NewApp or os.Executable() TestHelperProcess", relFile, pos.Line, fn.Name.Name, sel.Sel.Name)
											}
										}
									}
								}
							}
						}
					}
				}

				// Rules 2, 3, 4: git-runner calls.
				var callName string
				switch f := call.Fun.(type) {
				case *ast.Ident:
					callName = f.Name
				case *ast.SelectorExpr:
					callName = f.Sel.Name
				}
				if isGitRunnerCall(callName) {
					// Rule 2: direct literal "init" arg (excluding -m "init").
					for i, argExpr := range call.Args {
						arg, ok := unquotedStr(argExpr)
						if !ok || arg != "init" {
							continue
						}
						if i > 0 {
							if prev, prevOK := unquotedStr(call.Args[i-1]); prevOK && prev == "-m" {
								continue
							}
						}
						if allowlistedGit {
							hitGitAllowlist[fnKey] = true
						} else {
							t.Errorf("%s:%d (%s): direct %s(..., \"init\", ...) — use testutil.CloneGitRepo / CloneSeededGitRepo", relFile, pos.Line, fn.Name.Name, callName)
						}
					}

					// Rule 3: trailing "rev-parse", "HEAD".
					if nArgs := len(call.Args); nArgs >= 2 {
						a, aOK := unquotedStr(call.Args[nArgs-2])
						b, bOK := unquotedStr(call.Args[nArgs-1])
						if aOK && bOK && a == "rev-parse" && b == "HEAD" {
							if allowlistedHeadOID {
								hitHeadOIDAllowlist[fnKey] = true
							} else {
								t.Errorf("%s:%d (%s): %s(..., \"rev-parse\", \"HEAD\") — use testutil.HeadOIDPureFS", relFile, pos.Line, fn.Name.Name, callName)
							}
						}
					}

					// Rule 4: trailing ("checkout", "-b", <branch>) or ("switch", "-c", <branch>) with no 4th start-point arg.
					if nArgs := len(call.Args); nArgs >= 3 {
						a, aOK := unquotedStr(call.Args[nArgs-3])
						b, bOK := unquotedStr(call.Args[nArgs-2])
						if aOK && bOK && ((a == "checkout" && b == "-b") || (a == "switch" && b == "-c")) {
							if allowlistedBranchCreate {
								hitBranchCreateAllowlist[fnKey] = true
							} else {
								t.Errorf("%s:%d (%s): single-ref %s(..., %q, %q, <branch>) — use testutil.SetBranchPureFS", relFile, pos.Line, fn.Name.Name, callName, a, b)
							}
						}
					}
				}
				return true
			})
		}
	}

	// Rule 6: package-local env-mutation call graph + top-level t.Parallel() lock.
	sort.Strings(pkgDirs)
	for _, pkgDir := range pkgDirs {
		files := pkgGroups[pkgDir]
		mutates := make(map[string]bool)
		calls := make(map[string][]string)

		for _, pf := range files {
			for _, decl := range pf.parsed.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Recv != nil || fn.Body == nil {
					continue
				}
				name := fn.Name.Name
				ast.Inspect(fn.Body, func(n ast.Node) bool {
					call, ok := n.(*ast.CallExpr)
					if !ok {
						return true
					}
					switch fun := call.Fun.(type) {
					case *ast.SelectorExpr:
						if fun.Sel.Name == "Setenv" && len(call.Args) == 2 {
							mutates[name] = true
							return true
						}
						if pkgID, ok := fun.X.(*ast.Ident); ok {
							imp := pf.imports[pkgID.Name]
							if imp == "os" && (fun.Sel.Name == "Unsetenv" || fun.Sel.Name == "Chdir") {
								mutates[name] = true
							} else if imp == "testing" && fun.Sel.Name == "AllocsPerRun" {
								mutates[name] = true
							}
						}
					case *ast.Ident:
						calls[name] = append(calls[name], fun.Name)
					}
					return true
				})
			}
		}

		// Fixed-point propagation across package-local helper calls.
		changed := true
		for changed {
			changed = false
			for caller, callees := range calls {
				if mutates[caller] {
					continue
				}
				for _, callee := range callees {
					if mutates[callee] {
						mutates[caller] = true
						changed = true
						break
					}
				}
			}
		}

		for _, pf := range files {
			for _, decl := range pf.parsed.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok {
					continue
				}
				paramName, ok := isTestingTFunc(fn)
				if !ok {
					continue
				}
				if mutates[fn.Name.Name] || hasTopLevelParallel(fn, paramName) {
					continue
				}
				fnKey := pf.relFile + ":" + fn.Name.Name
				if _, allowlisted := allowedSerialTests[fnKey]; allowlisted {
					hitSerialAllowlist[fnKey] = true
				} else {
					pos := fset.Position(fn.Pos())
					t.Errorf("%s:%d (%s): env-free top-level test missing t.Parallel() — add t.Parallel() or justify in allowedSerialTests", pf.relFile, pos.Line, fn.Name.Name)
				}
			}
		}
	}

	checkStaleAllowlist := func(name string, allowlist map[string]string, hits map[string]bool) {
		keys := make([]string, 0, len(allowlist))
		for k := range allowlist {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if !hits[k] {
				t.Errorf("stale allowlist entry in %s: %s (%s) did not match any violation", name, k, allowlist[k])
			}
		}
	}
	checkStaleAllowlist("allowedGitFixtureSites", allowedGitFixtureSites, hitGitAllowlist)
	checkStaleAllowlist("allowedHeadOIDRevParseSites", allowedHeadOIDRevParseSites, hitHeadOIDAllowlist)
	checkStaleAllowlist("allowedBranchCreateSites", allowedBranchCreateSites, hitBranchCreateAllowlist)
	checkStaleAllowlist("allowedGoBuildSites", allowedGoBuildSites, hitGoBuildAllowlist)
	checkStaleAllowlist("allowedSerialTests", allowedSerialTests, hitSerialAllowlist)
}
