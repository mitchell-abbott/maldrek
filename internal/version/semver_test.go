package version

import (
	"strings"
	"testing"
)

func TestParseSemVer(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		input  string
		want   SemVer
		wantOK bool
	}{
		{
			name:   "basic stable",
			input:  "1.2.3",
			want:   SemVer{Major: 1, Minor: 2, Patch: 3},
			wantOK: true,
		},
		{
			name:   "leading v prefix",
			input:  "v2.0.0",
			want:   SemVer{Major: 2, Minor: 0, Patch: 0},
			wantOK: true,
		},
		{
			name:   "surrounding ascii spaces",
			input:  "  v3.4.5  ",
			want:   SemVer{Major: 3, Minor: 4, Patch: 5},
			wantOK: true,
		},
		{
			name:   "zeros",
			input:  "0.0.0",
			want:   SemVer{Major: 0, Minor: 0, Patch: 0},
			wantOK: true,
		},
		{
			name:   "prerelease simple",
			input:  "1.0.0-alpha.1",
			want:   SemVer{Major: 1, Minor: 0, Patch: 0, Prerelease: "alpha.1"},
			wantOK: true,
		},
		{
			name:   "prerelease zero numeric token allowed",
			input:  "1.0.0-0",
			want:   SemVer{Major: 1, Minor: 0, Patch: 0, Prerelease: "0"},
			wantOK: true,
		},
		{
			name:   "prerelease alphanumeric starting with zero allowed",
			input:  "1.0.0-01a",
			want:   SemVer{Major: 1, Minor: 0, Patch: 0, Prerelease: "01a"},
			wantOK: true,
		},
		{
			name:   "prerelease hyphenated",
			input:  "1.0.0-x-y-z.--",
			want:   SemVer{Major: 1, Minor: 0, Patch: 0, Prerelease: "x-y-z.--"},
			wantOK: true,
		},
		{
			name:   "build metadata with leading zeros allowed",
			input:  "1.0.0+001.build.sha",
			want:   SemVer{Major: 1, Minor: 0, Patch: 0, Build: "001.build.sha"},
			wantOK: true,
		},
		{
			name:   "prerelease and build metadata",
			input:  "v1.2.3-rc.1+20261230.abc-123",
			want:   SemVer{Major: 1, Minor: 2, Patch: 3, Prerelease: "rc.1", Build: "20261230.abc-123"},
			wantOK: true,
		},
		{
			name:   "empty string",
			input:  "",
			wantOK: false,
		},
		{
			name:   "spaces only",
			input:  "   ",
			wantOK: false,
		},
		{
			name:   "too long over 128 bytes",
			input:  "1.0.0-" + strings.Repeat("a", 123),
			wantOK: false,
		},
		{
			name:   "exactly 128 bytes allowed",
			input:  "1.0.0-" + strings.Repeat("a", 122),
			want:   SemVer{Major: 1, Minor: 0, Patch: 0, Prerelease: strings.Repeat("a", 122)},
			wantOK: true,
		},
		{
			name:   "control char newline",
			input:  "1.2.3\n",
			wantOK: false,
		},
		{
			name:   "control char tab",
			input:  "\t1.2.3",
			wantOK: false,
		},
		{
			name:   "control char nul",
			input:  "1.2.3\x00",
			wantOK: false,
		},
		{
			name:   "control char del",
			input:  "1.2.3\x7f",
			wantOK: false,
		},
		{
			name:   "dev string",
			input:  "dev",
			wantOK: false,
		},
		{
			name:   "go devel string",
			input:  "(devel)",
			wantOK: false,
		},
		{
			name:   "uppercase V prefix rejected",
			input:  "V1.2.3",
			wantOK: false,
		},
		{
			name:   "double v prefix rejected",
			input:  "vv1.2.3",
			wantOK: false,
		},
		{
			name:   "leading zero major",
			input:  "01.0.0",
			wantOK: false,
		},
		{
			name:   "leading zero minor",
			input:  "1.02.0",
			wantOK: false,
		},
		{
			name:   "leading zero patch",
			input:  "1.2.03",
			wantOK: false,
		},
		{
			name:   "two segments",
			input:  "1.2",
			wantOK: false,
		},
		{
			name:   "four segments",
			input:  "1.2.3.4",
			wantOK: false,
		},
		{
			name:   "leading minus",
			input:  "-1.0.0",
			wantOK: false,
		},
		{
			name:   "leading plus",
			input:  "+1.0.0",
			wantOK: false,
		},
		{
			name:   "trailing hyphen",
			input:  "v1.2.3-",
			wantOK: false,
		},
		{
			name:   "trailing plus",
			input:  "v1.2.3+",
			wantOK: false,
		},
		{
			name:   "empty prerelease identifier",
			input:  "1.2.3-alpha..1",
			wantOK: false,
		},
		{
			name:   "leading zero numeric prerelease identifier",
			input:  "1.2.3-01",
			wantOK: false,
		},
		{
			name:   "leading zero numeric prerelease identifier after dot",
			input:  "1.2.3-alpha.01",
			wantOK: false,
		},
		{
			name:   "invalid char in prerelease",
			input:  "1.2.3-alpha_1",
			wantOK: false,
		},
		{
			name:   "empty build identifier",
			input:  "1.2.3+build..1",
			wantOK: false,
		},
		{
			name:   "invalid char in build",
			input:  "1.2.3+build_1",
			wantOK: false,
		},
		{
			name:   "multiple plus signs",
			input:  "1.2.3+a+b",
			wantOK: false,
		},
		{
			name:   "major overflows int",
			input:  "999999999999999999999999999999.0.0",
			wantOK: false,
		},
		{
			name:   "bare v",
			input:  "v",
			wantOK: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := ParseSemVer(tc.input)
			if ok != tc.wantOK {
				t.Fatalf("ParseSemVer(%q) ok = %v, want %v (got %+v)", tc.input, ok, tc.wantOK, got)
			}
			if ok && got != tc.want {
				t.Fatalf("ParseSemVer(%q) = %+v, want %+v", tc.input, got, tc.want)
			}
		})
	}
}

func TestSemVerStringAndIsPrerelease(t *testing.T) {
	t.Parallel()

	tests := []struct {
		raw     string
		wantStr string
		wantPre bool
	}{
		{"v1.2.3", "1.2.3", false},
		{"1.2.3+build.1", "1.2.3+build.1", false},
		{"v1.2.3-rc.1", "1.2.3-rc.1", true},
		{"v1.2.3-alpha.1+001", "1.2.3-alpha.1+001", true},
	}

	for _, tc := range tests {
		t.Run(tc.raw, func(t *testing.T) {
			t.Parallel()
			v, ok := ParseSemVer(tc.raw)
			if !ok {
				t.Fatalf("ParseSemVer(%q) failed unexpectedly", tc.raw)
			}
			if got := v.String(); got != tc.wantStr {
				t.Fatalf("String() = %q, want %q", got, tc.wantStr)
			}
			if got := v.IsPrerelease(); got != tc.wantPre {
				t.Fatalf("IsPrerelease() = %v, want %v", got, tc.wantPre)
			}
		})
	}
}

func TestCompareSemVer(t *testing.T) {
	t.Parallel()

	// Ordered ascending per SemVer 2.0.0 Section 11.
	chain := []string{
		"1.0.0-alpha",
		"1.0.0-alpha.1",
		"1.0.0-alpha.beta",
		"1.0.0-beta",
		"1.0.0-beta.2",
		"1.0.0-beta.11",
		"1.0.0-rc.1",
		"1.0.0",
		"1.0.1",
		"1.1.0",
		"2.0.0",
	}

	for i := range chain {
		a, ok := ParseSemVer(chain[i])
		if !ok {
			t.Fatalf("ParseSemVer(%q) failed", chain[i])
		}
		if got := CompareSemVer(a, a); got != 0 {
			t.Fatalf("CompareSemVer(%s, %s) = %d, want 0", a, a, got)
		}
		for j := i + 1; j < len(chain); j++ {
			b, ok := ParseSemVer(chain[j])
			if !ok {
				t.Fatalf("ParseSemVer(%q) failed", chain[j])
			}
			if got := CompareSemVer(a, b); got != -1 {
				t.Fatalf("CompareSemVer(%s, %s) = %d, want -1", a, b, got)
			}
			if got := CompareSemVer(b, a); got != 1 {
				t.Fatalf("CompareSemVer(%s, %s) = %d, want 1", b, a, got)
			}
		}
	}

	t.Run("build metadata ignored", func(t *testing.T) {
		t.Parallel()
		a, _ := ParseSemVer("1.2.3+build.1")
		b, _ := ParseSemVer("1.2.3+build.999")
		if got := CompareSemVer(a, b); got != 0 {
			t.Fatalf("CompareSemVer(%s, %s) = %d, want 0", a, b, got)
		}
		c, _ := ParseSemVer("1.2.3-alpha+001")
		d, _ := ParseSemVer("1.2.3-alpha+002")
		if got := CompareSemVer(c, d); got != 0 {
			t.Fatalf("CompareSemVer(%s, %s) = %d, want 0", c, d, got)
		}
	})

	t.Run("huge numeric prerelease identifiers compared without overflow", func(t *testing.T) {
		t.Parallel()
		small, ok := ParseSemVer("1.0.0-999999999999999999999999999998")
		if !ok {
			t.Fatal("failed to parse small")
		}
		large, ok := ParseSemVer("1.0.0-999999999999999999999999999999")
		if !ok {
			t.Fatal("failed to parse large")
		}
		longer, ok := ParseSemVer("1.0.0-1000000000000000000000000000000")
		if !ok {
			t.Fatal("failed to parse longer")
		}
		if got := CompareSemVer(small, large); got != -1 {
			t.Fatalf("CompareSemVer(small, large) = %d, want -1", got)
		}
		if got := CompareSemVer(large, longer); got != -1 {
			t.Fatalf("CompareSemVer(large, longer) = %d, want -1", got)
		}
		if got := CompareSemVer(longer, small); got != 1 {
			t.Fatalf("CompareSemVer(longer, small) = %d, want 1", got)
		}
	})

	t.Run("numeric vs alphanumeric prerelease", func(t *testing.T) {
		t.Parallel()
		num, _ := ParseSemVer("1.0.0-9999")
		alpha, _ := ParseSemVer("1.0.0-0a")
		if got := CompareSemVer(num, alpha); got != -1 {
			t.Fatalf("CompareSemVer(%s, %s) = %d, want -1", num, alpha, got)
		}
		if got := CompareSemVer(alpha, num); got != 1 {
			t.Fatalf("CompareSemVer(%s, %s) = %d, want 1", alpha, num, got)
		}
	})
}

func TestIsNewerStableRelease(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		current   string
		latest    string
		wantNewer bool
	}{
		{"newer patch", "2.0.0", "v2.0.1", true},
		{"newer minor", "v2.0.0", "2.1.0", true},
		{"newer major", "2.0.0", "v3.0.0", true},
		{"equal version", "2.0.0", "v2.0.0", false},
		{"equal with build metadata", "2.0.0+local", "v2.0.0+ci", false},
		{"older latest", "2.1.0", "v2.0.9", false},
		{"current prerelease latest matching stable", "2.1.0-rc.1", "v2.1.0", true},
		{"latest prerelease suppressed", "2.0.0", "v2.1.0-rc.1", false},
		{"current dev suppressed", "dev", "v2.1.0", false},
		{"current go devel suppressed", "(devel)", "v2.1.0", false},
		{"latest malformed suppressed", "2.0.0", "not-a-version", false},
		{"both malformed suppressed", "dev", "latest", false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cur, lat, newer := IsNewerStableRelease(tc.current, tc.latest)
			if newer != tc.wantNewer {
				t.Fatalf("IsNewerStableRelease(%q, %q) newer = %v, want %v (cur=%+v, lat=%+v)",
					tc.current, tc.latest, newer, tc.wantNewer, cur, lat)
			}
			if newer {
				if CompareSemVer(lat, cur) <= 0 {
					t.Fatalf("expected lat (%s) > cur (%s)", lat, cur)
				}
				if lat.IsPrerelease() {
					t.Fatalf("expected non-prerelease latest, got %s", lat)
				}
			}
		})
	}
}
