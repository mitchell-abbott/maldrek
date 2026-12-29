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

// TestTestGitFixtureASTContract blocks raw exec.Command("git", ...) /
// exec.CommandContext(..., "git", ...) calls and direct "init" arguments on
// *git*-named calls across *_test.go files outside a minimal, stale-checked
// allowlist. Tests should reuse internal/testutil (CloneGitRepo,
// CloneSeededGitRepo, SetBranchPureFS, WriteMinimalGitDirPureFS, RunGit).
func TestTestGitFixtureASTContract(t *testing.T) {
	t.Parallel()
	root := repoRootForContractTest(t)

	allowedGitFixtureSites := map[string]string{
		"internal/cli/config_matrix_contract_test.go:TestConfigMatrixDeliveryFailsClosedExcludedCleanupAndRemoteBaseRefs": "bare remote origin fixture (git init --bare)",
		"internal/gitutil/gitutil_test.go:TestRepoRootAndInferDefaultBranchPureFSFastPaths":                               "bare repository pure-FS detection fixture (RunGit init --bare)",
	}
	hitAllowlist := make(map[string]bool, len(allowedGitFixtureSites))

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

	fset := token.NewFileSet()
	for _, file := range testFiles {
		parsed, err := parser.ParseFile(fset, file, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", file, err)
		}
		relFile := relSlashPath(root, file)
		imports := importAliasMap(parsed)

		for _, decl := range parsed.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			fnKey := relFile + ":" + fn.Name.Name
			_, allowlisted := allowedGitFixtureSites[fnKey]

			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				pos := fset.Position(call.Pos())

				// Rule 1: direct exec.Command("git", ...) / exec.CommandContext(ctx, "git", ...).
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
							if arg, ok := unquotedStr(call.Args[cmdIdx]); ok && arg == "git" {
								if allowlisted {
									hitAllowlist[fnKey] = true
								} else {
									t.Errorf("%s:%d (%s): raw exec.%s(\"git\", ...) — use internal/testutil helpers", relFile, pos.Line, fn.Name.Name, sel.Sel.Name)
								}
							}
						}
					}
				}

				// Rule 2: direct literal "init" arg on git-runner calls (excluding -m "init").
				var callName string
				switch f := call.Fun.(type) {
				case *ast.Ident:
					callName = f.Name
				case *ast.SelectorExpr:
					callName = f.Sel.Name
				}
				lower := strings.ToLower(callName)
				if strings.Contains(lower, "rungit") || strings.Contains(lower, "gitcmd") || (strings.HasPrefix(lower, "run") && strings.Contains(lower, "git")) {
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
						if allowlisted {
							hitAllowlist[fnKey] = true
						} else {
							t.Errorf("%s:%d (%s): direct %s(..., \"init\", ...) — use testutil.CloneGitRepo / CloneSeededGitRepo", relFile, pos.Line, fn.Name.Name, callName)
						}
					}
				}
				return true
			})
		}
	}

	keys := make([]string, 0, len(allowedGitFixtureSites))
	for k := range allowedGitFixtureSites {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if !hitAllowlist[k] {
			t.Errorf("stale allowlist entry in allowedGitFixtureSites: %s (%s) did not match any git fixture call", k, allowedGitFixtureSites[k])
		}
	}
}
