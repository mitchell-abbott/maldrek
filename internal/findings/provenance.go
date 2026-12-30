package findings

import (
	"regexp"
	"strings"
)

var (
	// Linear-time RE2 provenance patterns (moved verbatim from internal/checkbar/gates_wave4a.go).
	realCaseDateRE   = regexp.MustCompile(`(?i)\b(?:(?:19|20)\d{2}-\d{2}-\d{2}|(?:jan(?:uary)?|feb(?:ruary)?|mar(?:ch)?|apr(?:il)?|may|jun(?:e)?|jul(?:y)?|aug(?:ust)?|sep(?:t(?:ember)?)?|oct(?:ober)?|nov(?:ember)?|dec(?:ember)?)\s+(?:19|20)\d{2})\b`)
	realCaseSourceRE = regexp.MustCompile(`(?i)(?:https?://|\b(?:real[_ -]?case|source|ref|incident|ticket|issue)\s*:|\b(?:issue|pr|incident|ticket)\s*#\d+|\bCVE-\d{4}-\d+\b|\bRFC\s+\d+\b|\bSEC\b)`)

	// Linear-time RE2 prefix for explicit docs.intent / safety guard-invariant markers in Summary.
	guardInvariantPrefixRE = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9_])guard\s+invariant\s*:`)

	realCasePlaceholderRefs = map[string]bool{
		"":         true,
		"-":        true,
		"--":       true,
		"\u2014":   true,
		"\u2013":   true,
		"none":     true,
		"none yet": true,
		"n/a":      true,
		"na":       true,
		"tbd":      true,
		"todo":     true,
	}
)

// CheckRealCaseProvenance checks whether text includes both a structured date
// and a structured source citation using linear-time RE2 patterns (zero NLP).
// Returns "" when valid, or one of:
//   - "missing date and source citation"
//   - "missing date"
//   - "missing source citation"
func CheckRealCaseProvenance(text string) string {
	hasDate := realCaseDateRE.MatchString(text)
	hasSource := realCaseSourceRE.MatchString(text)
	switch {
	case !hasDate && !hasSource:
		return "missing date and source citation"
	case !hasDate:
		return "missing date"
	case !hasSource:
		return "missing source citation"
	default:
		return ""
	}
}

// isValidGuardInvariantRef reports whether ref is non-empty and not a bare
// placeholder ("-", "--", "—", "–", "none", "none yet", "n/a", "na", "tbd", "todo")
// after stripping surrounding whitespace and inline backticks.
func isValidGuardInvariantRef(ref string) bool {
	cleaned := strings.TrimSpace(strings.Trim(strings.TrimSpace(ref), "`"))
	return !realCasePlaceholderRefs[strings.ToLower(cleaned)]
}

// hasGuardInvariantMarker reports whether summary contains a structural
// "Guard invariant: <ref>" marker with a valid non-placeholder reference
// (evaluating the segment before any " — " delimiter).
func hasGuardInvariantMarker(summary string) bool {
	offset := 0
	for offset < len(summary) {
		loc := guardInvariantPrefixRE.FindStringIndex(summary[offset:])
		if loc == nil {
			return false
		}
		after := summary[offset+loc[1]:]
		if before, _, ok := strings.Cut(after, " \u2014 "); ok {
			after = before
		}
		if isValidGuardInvariantRef(after) {
			return true
		}
		offset += loc[1]
	}
	return false
}

// isRealCaseExemptGuard reports whether a finding row is structurally exempt
// from bar.real_cases_only provenance checks via Bar #3/Safety/Security,
// SEC/SECURITY finding ID, or an explicit "Guard invariant: <ref>" marker.
func isRealCaseExemptGuard(id, bar, summary string) bool {
	return isSecurityBarField(bar) || isSecurityFindingID(id) || hasGuardInvariantMarker(summary)
}
