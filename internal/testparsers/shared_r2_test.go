package testparsers

import (
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mitchell-abbott/maldrek/v3/internal/testutil"
)

func TestSharedR2LanguageAdapterSourceHooks(t *testing.T) {
	t.Parallel()
	adapter := LanguageAdapter{
		Name: "probe-lang",
		MatchesFile: func(path, relPosix string) bool {
			return strings.HasSuffix(relPosix, ".probe")
		},
		MatchesPathOnly: func(path, relPosix string) (bool, bool) {
			if strings.HasSuffix(relPosix, "_test.probe") {
				return true, false
			}
			if strings.HasSuffix(relPosix, ".probe") {
				return false, true
			}
			return false, false
		},
		MatchesContent: func(source string) bool {
			return strings.Contains(source, "@test")
		},
		DiscoverSource: func(source string) DiscoveredFileTests {
			return DiscoveredFileTests{LiteralTests: []string{"test_a"}}
		},
		CheckDocReadersSource: func(source, relFile string) ([]DocReaderFinding, error) {
			return nil, nil
		},
		DiscoverAndCheckDocReadersSource: func(source, relFile string) (DiscoveredFileTests, []DocReaderFinding, error) {
			return DiscoveredFileTests{LiteralTests: []string{"test_a"}}, nil, nil
		},
		DocReaderMode: DocReaderModeAST,
	}

	if matched, needs := adapter.MatchesPathOnly("a_test.probe", "a_test.probe"); !matched || needs {
		t.Errorf("MatchesPathOnly immediate match = (%v, %v), want (true, false)", matched, needs)
	}
	if matched, needs := adapter.MatchesPathOnly("lib.probe", "lib.probe"); matched || !needs {
		t.Errorf("MatchesPathOnly probe = (%v, %v), want (false, true)", matched, needs)
	}
	if !adapter.MatchesContent("@test fn a() {}") {
		t.Errorf("MatchesContent expected true")
	}
	disc, findings, err := adapter.DiscoverAndCheckDocReadersSource("@test fn a() {}", "lib.probe")
	if err != nil || len(findings) != 0 || !reflect.DeepEqual(disc.LiteralTests, []string{"test_a"}) {
		t.Errorf("DiscoverAndCheckDocReadersSource = (%+v, %+v, %v)", disc, findings, err)
	}
}

func TestSharedR2ScopeNode(t *testing.T) {
	t.Parallel()
	var nilScope *ScopeNode
	if got := nilScope.Path(); got != nil {
		t.Errorf("nil ScopeNode.Path() = %v, want nil", got)
	}
	if got := nilScope.Join("::"); got != "" {
		t.Errorf("nil ScopeNode.Join() = %q, want empty", got)
	}

	root := PushScope(nil, "Outer")
	if !reflect.DeepEqual(root.Path(), []string{"Outer"}) {
		t.Errorf("root.Path() = %v, want [Outer]", root.Path())
	}
	if got := root.Join("::"); got != "Outer" {
		t.Errorf("root.Join = %q, want Outer", got)
	}

	mid := PushScope(root, "Middle")
	leafA := PushScope(mid, "LeafA")
	leafB := PushScope(mid, "LeafB")

	if !reflect.DeepEqual(leafA.Path(), []string{"Outer", "Middle", "LeafA"}) {
		t.Errorf("leafA.Path() = %v", leafA.Path())
	}
	if !reflect.DeepEqual(leafB.Path(), []string{"Outer", "Middle", "LeafB"}) {
		t.Errorf("leafB.Path() = %v", leafB.Path())
	}
	if got := leafA.Join("::"); got != "Outer::Middle::LeafA" {
		t.Errorf("leafA.Join = %q", got)
	}
	if got := leafB.Join(" > "); got != "Outer > Middle > LeafB" {
		t.Errorf("leafB.Join = %q", got)
	}

	// Verify O(1) push scaling for deep scope chains.
	var cur *ScopeNode
	for i := 0; i < 10000; i++ {
		cur = PushScope(cur, "s")
	}
	if len(cur.Path()) != 10000 {
		t.Fatalf("deep ScopeNode.Path() len = %d, want 10000", len(cur.Path()))
	}
	if cur.Depth != 10000 || cur.TotalNameBytes != 10000 {
		t.Errorf("deep ScopeNode metadata = (Depth:%d, TotalNameBytes:%d), want (10000, 10000)", cur.Depth, cur.TotalNameBytes)
	}
	if got := cur.JoinedLen(3); got != 10000+9999*3 {
		t.Errorf("deep ScopeNode.JoinedLen(3) = %d, want %d", got, 10000+9999*3)
	}
}

func TestSharedR2ScopeNodeJoinedLenAndCache(t *testing.T) {
	t.Parallel()
	var nilScope *ScopeNode
	if got := nilScope.JoinedLen(2); got != 0 {
		t.Errorf("nil ScopeNode.JoinedLen(2) = %d, want 0", got)
	}
	cache := make(map[*ScopeNode]string)
	if got := nilScope.JoinCached("::", cache); got != "" {
		t.Errorf("nil ScopeNode.JoinCached = %q, want empty", got)
	}
	if len(cache) != 0 {
		t.Errorf("nil ScopeNode.JoinCached mutated cache: %v", cache)
	}

	root := PushScope(nil, "Outer")
	mid := PushScope(root, "Middle")
	leaf := PushScope(mid, "Leaf")

	for _, sep := range []string{"", ".", "::", " > "} {
		for _, node := range []*ScopeNode{root, mid, leaf} {
			want := node.Join(sep)
			if got := node.JoinedLen(len(sep)); got != len(want) {
				t.Errorf("JoinedLen(%d) for %q = %d, want %d", len(sep), want, got, len(want))
			}
		}
	}
	if got := leaf.JoinedLen(-5); got != leaf.TotalNameBytes {
		t.Errorf("JoinedLen(-5) = %d, want %d", got, leaf.TotalNameBytes)
	}

	// Empty-name scopes: JoinedLen still counts separators between empty segments.
	emptyRoot := PushScope(nil, "")
	emptyChild := PushScope(emptyRoot, "")
	if got := emptyRoot.JoinedLen(2); got != 0 {
		t.Errorf("emptyRoot.JoinedLen(2) = %d, want 0", got)
	}
	if got := emptyChild.JoinedLen(2); got != 2 {
		t.Errorf("emptyChild.JoinedLen(2) = %d, want 2", got)
	}

	// JoinCached with nil cache must not panic.
	if got := leaf.JoinCached(" > ", nil); got != "Outer > Middle > Leaf" {
		t.Errorf("JoinCached(nil cache) = %q, want %q", got, "Outer > Middle > Leaf")
	}

	// JoinCached populates and reuses cache entries (including empty string).
	if got := leaf.JoinCached(" > ", cache); got != "Outer > Middle > Leaf" {
		t.Errorf("JoinCached first call = %q", got)
	}
	if cache[leaf] != "Outer > Middle > Leaf" {
		t.Errorf("cache[leaf] = %q, want %q", cache[leaf], "Outer > Middle > Leaf")
	}
	// Mutate cache entry to prove subsequent JoinCached returns cached value without recomputing.
	cache[leaf] = "cached-sentinel"
	if got := leaf.JoinCached(" > ", cache); got != "cached-sentinel" {
		t.Errorf("JoinCached cached call = %q, want cached-sentinel", got)
	}
	if got := emptyRoot.JoinCached("::", cache); got != "" {
		t.Errorf("emptyRoot.JoinCached = %q, want empty", got)
	}
	if _, ok := cache[emptyRoot]; !ok {
		t.Errorf("emptyRoot should be stored in cache")
	}

	// JoinCached uses cache[s.Parent] directly without walking to root.
	parentCache := map[*ScopeNode]string{mid: "parent-sentinel"}
	child := PushScope(mid, "Child")
	if got := child.JoinCached(" > ", parentCache); got != "parent-sentinel > Child" {
		t.Errorf("JoinCached with cached parent = %q, want %q", got, "parent-sentinel > Child")
	}
	if parentCache[child] != "parent-sentinel > Child" {
		t.Errorf("parentCache[child] = %q, want %q", parentCache[child], "parent-sentinel > Child")
	}

	// ScopeNode.Path falls back cleanly even if Depth was left unset.
	manual := &ScopeNode{Parent: &ScopeNode{Name: "A"}, Name: "B"}
	if got := manual.Path(); !reflect.DeepEqual(got, []string{"A", "B"}) {
		t.Errorf("manual zero-Depth ScopeNode.Path() = %v, want [A B]", got)
	}
}

func TestSharedR2TestOutputBudget(t *testing.T) {
	t.Parallel()
	b := NewTestOutputBudget()
	if b.Used != 0 || b.Limit != int(MaxDiscoveredTestBytes) {
		t.Fatalf("NewTestOutputBudget() = %+v, want Used=0 Limit=%d", b, MaxDiscoveredTestBytes)
	}
	if MaxDiscoveredTestBytes != 4*MaxParserReadBytes {
		t.Errorf("MaxDiscoveredTestBytes = %d, want %d", MaxDiscoveredTestBytes, 4*MaxParserReadBytes)
	}

	small := TestOutputBudget{Limit: 100}
	if !small.Reserve(0) || small.Used != 0 {
		t.Errorf("Reserve(0) failed or mutated Used: %+v", small)
	}
	if small.Reserve(-1) || small.Used != 0 {
		t.Errorf("Reserve(-1) should fail without mutating Used: %+v", small)
	}
	if !small.Reserve(60) || small.Used != 60 {
		t.Errorf("Reserve(60) = %+v, want Used=60", small)
	}
	if small.Reserve(41) || small.Used != 60 {
		t.Errorf("Reserve(41) should fail without mutating Used: %+v", small)
	}
	if small.Reserve(math.MaxInt) || small.Used != 60 {
		t.Errorf("Reserve(MaxInt) should fail without mutating Used: %+v", small)
	}
	if !small.Reserve(40) || small.Used != 100 {
		t.Errorf("Reserve(40) exact limit fit failed: %+v", small)
	}
	if small.Reserve(1) || small.Used != 100 {
		t.Errorf("Reserve(1) at full budget should fail: %+v", small)
	}

	// ReserveQualified overflow safety and atomic failure rollback.
	qb := TestOutputBudget{Limit: 50}
	if !qb.ReserveQualified(10, 3, 7) || qb.Used != 20 {
		t.Errorf("ReserveQualified(10,3,7) = %+v, want Used=20", qb)
	}
	for _, tc := range []struct {
		name    string
		p, s, n int
	}{
		{"negative_prefix", -1, 2, 3},
		{"negative_sep", 1, -2, 3},
		{"negative_name", 1, 2, -3},
		{"overflow_prefix", math.MaxInt, 3, 5},
		{"overflow_sep", 5, math.MaxInt, 5},
		{"overflow_name", 5, 3, math.MaxInt},
		{"exceed_on_prefix", 31, 0, 0},
		{"exceed_on_sep", 25, 6, 0},
		{"exceed_on_name", 20, 5, 6},
	} {
		if qb.ReserveQualified(tc.p, tc.s, tc.n) {
			t.Errorf("%s: expected ReserveQualified to fail", tc.name)
		}
		if qb.Used != 20 {
			t.Errorf("%s: Used mutated to %d, want 20", tc.name, qb.Used)
		}
	}
	if !qb.ReserveQualified(20, 3, 7) || qb.Used != 50 {
		t.Errorf("ReserveQualified exact fit failed: %+v", qb)
	}

	res := ExceededOutputBudgetResult()
	if res.LiteralTests == nil || len(res.LiteralTests) != 0 {
		t.Errorf("ExceededOutputBudgetResult().LiteralTests = %#v, want non-nil empty slice", res.LiteralTests)
	}
	if res.DynamicCount != 0 {
		t.Errorf("ExceededOutputBudgetResult().DynamicCount = %d, want 0", res.DynamicCount)
	}
	if res.ParseError != DiscoveredOutputBudgetError {
		t.Errorf("ExceededOutputBudgetResult().ParseError = %q, want %q", res.ParseError, DiscoveredOutputBudgetError)
	}
}

func TestSharedR2DelimTable(t *testing.T) {
	t.Parallel()
	// 1. Matched (), [], {}, and nested <...> generics with => / -> arrows.
	src := `fn foo<Map<List<Fn(a) => b>, Vec<int -> str>>>(x[0]) { return bar(1); }`
	tokens := TokenizeCFamily(src, nil)
	dt := PrecomputeDelims(tokens)

	findTok := func(val string) int {
		for i, tk := range tokens {
			if tk.Kind == TokPunct && tk.Value == val {
				return i
			}
		}
		t.Fatalf("token %q not found in %+v", val, tokens)
		return -1
	}

	angleIdx := findTok("<")
	afterAngle, ok := dt.SkipAngle(tokens, angleIdx)
	if !ok {
		t.Fatalf("dt.SkipAngle failed at %d", angleIdx)
	}
	if tokens[afterAngle].Value != "(" {
		t.Errorf("token after outer <...> = %+v, want '('", tokens[afterAngle])
	}
	afterAngleFn, okFn := SkipAngleWithTable(tokens, angleIdx, dt)
	if !okFn || afterAngleFn != afterAngle {
		t.Errorf("SkipAngleWithTable = (%d, %v), want (%d, true)", afterAngleFn, okFn, afterAngle)
	}

	parenIdx := afterAngle
	if closeIdx := dt.Match(parenIdx); closeIdx < 0 || tokens[closeIdx].Value != ")" {
		t.Errorf("dt.Match(parenIdx) = %d, want ')'", closeIdx)
	}
	afterParen := SkipBalancedWithTable(tokens, parenIdx, dt)
	if tokens[afterParen].Value != "{" {
		t.Errorf("token after (...) = %+v, want '{'", tokens[afterParen])
	}

	bracketIdx := findTok("[")
	afterBracket, okB := dt.SkipBalanced(tokens, bracketIdx, "[")
	if !okB || tokens[afterBracket].Value != ")" {
		t.Errorf("dt.SkipBalanced('[') = (%d, %v)", afterBracket, okB)
	}

	braceIdx := afterParen
	if dt.LastOpenBrace() != braceIdx {
		t.Errorf("LastOpenBrace() = %d, want %d", dt.LastOpenBrace(), braceIdx)
	}
	if afterBrace := SkipBalancedWithTable(tokens, braceIdx, dt); afterBrace != len(tokens) {
		t.Errorf("SkipBalancedWithTable('{') = %d, want %d", afterBrace, len(tokens))
	}

	// 2. Interrupted / mismatched delimiters.
	badTokens := TokenizeCFamily(`a < b; c > d; ( [ ) {`, nil)
	badDT := PrecomputeDelims(badTokens)
	if badDT.MatchAngle(1) != -1 {
		t.Errorf("expected interrupted '<' to return -1, got %d", badDT.MatchAngle(1))
	}
	if _, ok := badDT.SkipAngle(badTokens, 1); ok {
		t.Errorf("expected SkipAngle on interrupted '<' to return false")
	}
	// Unclosed '{' at end -> SkipBalancedWithTable returns len(tokens).
	lastIdx := len(badTokens) - 1
	if got := SkipBalancedWithTable(badTokens, lastIdx, badDT); got != len(badTokens) {
		t.Errorf("unclosed '{' SkipBalancedWithTable = %d, want %d", got, len(badTokens))
	}

	// 3. Nil DelimTable safety & fallback.
	var nilDT *DelimTable
	if nilDT.Match(0) != -1 || nilDT.MatchAngle(0) != -1 || nilDT.LastOpenBrace() != -1 {
		t.Errorf("nil DelimTable methods must return -1")
	}
	if got := SkipBalancedWithTable(tokens, parenIdx, nil); got != afterParen {
		t.Errorf("SkipBalancedWithTable(nil) = %d, want %d", got, afterParen)
	}
	if got, ok := SkipAngleWithTable(tokens, angleIdx, nil); !ok || got != afterAngle {
		t.Errorf("SkipAngleWithTable(nil) = (%d, %v), want (%d, true)", got, ok, afterAngle)
	}

	// 4. 100,000 unclosed '(' in strictly linear time.
	const n = 100000
	unclosedParens := make([]Token, n)
	for i := range unclosedParens {
		unclosedParens[i] = Token{Kind: TokPunct, Value: "(", Line: 1}
	}
	start := time.Now()
	parenDT := PrecomputeDelims(unclosedParens)
	for i := 0; i < n; i++ {
		if got := SkipBalancedWithTable(unclosedParens, i, parenDT); got != n {
			t.Fatalf("unclosed '(' at %d returned %d, want %d", i, got, n)
		}
	}
	if elapsed := time.Since(start); elapsed > testutil.LinearBudget(2*time.Second) {
		t.Errorf("100k unclosed '(' took %v, expected linear time", elapsed)
	}

	// 5. 100,000 unclosed '<' in strictly linear time.
	unclosedAngles := make([]Token, n)
	for i := range unclosedAngles {
		unclosedAngles[i] = Token{Kind: TokPunct, Value: "<", Line: 1}
	}
	start = time.Now()
	angleDT := PrecomputeDelims(unclosedAngles)
	for i := 0; i < n; i++ {
		if got := angleDT.MatchAngle(i); got != -1 {
			t.Fatalf("unclosed '<' at %d returned %d, want -1", i, got)
		}
	}
	if elapsed := time.Since(start); elapsed > testutil.LinearBudget(2*time.Second) {
		t.Errorf("100k unclosed '<' took %v, expected linear time", elapsed)
	}
}

func TestSharedR2CFamilyNestedInterpolationCompact(t *testing.T) {
	t.Parallel()
	// Compact depth regression proving iterative nesting handles bounded depth without stack overflow.
	const depth = 64
	lexerCfg := func(set func(*LexerConfig)) LexerConfig {
		c := DefaultLexerConfig()
		set(&c)
		return c
	}
	cases := []struct {
		name string
		cfg  LexerConfig
		open string
		shut string
	}{
		{"swift_double_quote", lexerCfg(func(c *LexerConfig) { c.SwiftInterpolatedStrings = true }), `"\(`, `)"`},
		{"csharp_interpolated", lexerCfg(func(c *LexerConfig) { c.CSharpInterpolatedStrings = true }), `$"{`, `}"`},
		{"kotlin_interpolated", lexerCfg(func(c *LexerConfig) { c.KotlinInterpolatedStrings = true }), `"${`, `}"`},
		{"dart_interpolated", lexerCfg(func(c *LexerConfig) { c.DartStrings = true }), `"${`, `}"`},
		{"scala_interpolated", lexerCfg(func(c *LexerConfig) { c.ScalaStrings = true }), `s"${`, `}"`},
		{"php_interpolated", lexerCfg(func(c *LexerConfig) { c.PHPInterpolatedStrings = true }), `"${`, `}"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := tc.cfg
			src := strings.Repeat(tc.open, depth) + "x" + strings.Repeat(tc.shut, depth) + " after"
			toks := TokenizeCFamily(src, &cfg)
			if len(toks) != 2 || toks[1].Value != "after" {
				t.Errorf("%s expected [string, after], got len=%d last=%+v", tc.name, len(toks), toks[len(toks)-1])
			}
		})
	}
}
