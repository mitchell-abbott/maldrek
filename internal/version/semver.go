package version

import (
	"fmt"
	"strconv"
	"strings"
)

const maxSemVerBytes = 128

// SemVer represents a parsed Semantic Version 2.0.0 value.
type SemVer struct {
	Major      int
	Minor      int
	Patch      int
	Prerelease string
	Build      string
}

// IsPrerelease reports whether v carries a pre-release suffix.
func (v SemVer) IsPrerelease() bool {
	return v.Prerelease != ""
}

// String formats v as MAJOR.MINOR.PATCH with optional -prerelease and +build
// suffixes and no leading "v".
func (v SemVer) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%d.%d.%d", v.Major, v.Minor, v.Patch)
	if v.Prerelease != "" {
		b.WriteByte('-')
		b.WriteString(v.Prerelease)
	}
	if v.Build != "" {
		b.WriteByte('+')
		b.WriteString(v.Build)
	}
	return b.String()
}

// ParseSemVer parses a Semantic Version 2.0.0 string, allowing at most one
// leading lowercase 'v' and surrounding ASCII spaces.
func ParseSemVer(raw string) (SemVer, bool) {
	s := strings.Trim(raw, " ")
	if s == "" || len(s) > maxSemVerBytes {
		return SemVer{}, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return SemVer{}, false
		}
	}

	s = strings.TrimPrefix(s, "v")
	if s == "" {
		return SemVer{}, false
	}

	var build string
	if idx := strings.IndexByte(s, '+'); idx >= 0 {
		build = s[idx+1:]
		s = s[:idx]
		if !isValidBuildMetadata(build) {
			return SemVer{}, false
		}
	}

	var prerelease string
	if idx := strings.IndexByte(s, '-'); idx >= 0 {
		prerelease = s[idx+1:]
		s = s[:idx]
		if !isValidPrerelease(prerelease) {
			return SemVer{}, false
		}
	}

	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return SemVer{}, false
	}

	major, ok := parseCoreSegment(parts[0])
	if !ok {
		return SemVer{}, false
	}
	minor, ok := parseCoreSegment(parts[1])
	if !ok {
		return SemVer{}, false
	}
	patch, ok := parseCoreSegment(parts[2])
	if !ok {
		return SemVer{}, false
	}

	return SemVer{
		Major:      major,
		Minor:      minor,
		Patch:      patch,
		Prerelease: prerelease,
		Build:      build,
	}, true
}

// CompareSemVer compares a and b according to SemVer 2.0.0 Section 11
// precedence rules, returning -1 if a < b, 0 if a == b, and +1 if a > b.
// Build metadata is ignored.
func CompareSemVer(a, b SemVer) int {
	if c := compareInts(a.Major, b.Major); c != 0 {
		return c
	}
	if c := compareInts(a.Minor, b.Minor); c != 0 {
		return c
	}
	if c := compareInts(a.Patch, b.Patch); c != 0 {
		return c
	}

	if a.Prerelease == b.Prerelease {
		return 0
	}
	if a.Prerelease == "" {
		return 1
	}
	if b.Prerelease == "" {
		return -1
	}

	aParts := strings.Split(a.Prerelease, ".")
	bParts := strings.Split(b.Prerelease, ".")
	limit := len(aParts)
	if len(bParts) < limit {
		limit = len(bParts)
	}

	for i := 0; i < limit; i++ {
		ai, bi := aParts[i], bParts[i]
		if ai == bi {
			continue
		}
		aNum := isAllASCIIDigits(ai)
		bNum := isAllASCIIDigits(bi)
		switch {
		case aNum && bNum:
			if c := compareNumericStrings(ai, bi); c != 0 {
				return c
			}
		case aNum:
			return -1
		case bNum:
			return 1
		default:
			if ai < bi {
				return -1
			}
			return 1
		}
	}

	return compareInts(len(aParts), len(bParts))
}

// IsNewerStableRelease reports whether latestRaw represents a valid stable
// (non-prerelease) SemVer release strictly newer than currentRaw.
func IsNewerStableRelease(currentRaw, latestRaw string) (current SemVer, latest SemVer, newer bool) {
	cur, ok := ParseSemVer(currentRaw)
	if !ok {
		return SemVer{}, SemVer{}, false
	}
	lat, ok := ParseSemVer(latestRaw)
	if !ok {
		return SemVer{}, SemVer{}, false
	}
	if lat.IsPrerelease() {
		return cur, lat, false
	}
	return cur, lat, CompareSemVer(lat, cur) > 0
}

func parseCoreSegment(seg string) (int, bool) {
	if !isAllASCIIDigits(seg) {
		return 0, false
	}
	if len(seg) > 1 && seg[0] == '0' {
		return 0, false
	}
	n, err := strconv.Atoi(seg)
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}

func isValidPrerelease(s string) bool {
	if s == "" {
		return false
	}
	for _, tok := range strings.Split(s, ".") {
		if !isValidIdentifier(tok) {
			return false
		}
		if isAllASCIIDigits(tok) && len(tok) > 1 && tok[0] == '0' {
			return false
		}
	}
	return true
}

func isValidBuildMetadata(s string) bool {
	if s == "" {
		return false
	}
	for _, tok := range strings.Split(s, ".") {
		if !isValidIdentifier(tok) {
			return false
		}
	}
	return true
}

func isValidIdentifier(tok string) bool {
	if tok == "" {
		return false
	}
	for i := 0; i < len(tok); i++ {
		c := tok[i]
		isDigit := c >= '0' && c <= '9'
		isUpper := c >= 'A' && c <= 'Z'
		isLower := c >= 'a' && c <= 'z'
		if !isDigit && !isUpper && !isLower && c != '-' {
			return false
		}
	}
	return true
}

func isAllASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func compareInts(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	default:
		return 0
	}
}

func compareNumericStrings(a, b string) int {
	a = trimLeadingZeros(a)
	b = trimLeadingZeros(b)
	if c := compareInts(len(a), len(b)); c != 0 {
		return c
	}
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	default:
		return 0
	}
}

func trimLeadingZeros(s string) string {
	i := 0
	for i < len(s)-1 && s[i] == '0' {
		i++
	}
	return s[i:]
}
