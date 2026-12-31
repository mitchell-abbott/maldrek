// Package markers implements strict, byte-preserving managed-block marker
// scanning, validation, extraction, upsert, and removal utilities.
package markers

import (
	"fmt"
	"strconv"
	"strings"
)

const (
	// StartMarker opens a Maldrek managed block.
	StartMarker = "<!-- maldrek:start -->"
	// EndMarker closes a Maldrek managed block.
	EndMarker = "<!-- maldrek:end -->"
	// LegacyStartMarker opens a pre-v3 StewardKit managed block.
	LegacyStartMarker = "<!-- stewardkit:start -->"
	// LegacyEndMarker closes a pre-v3 StewardKit managed block.
	LegacyEndMarker = "<!-- stewardkit:end -->"
)

// MarkerError is returned when maldrek managed-block markers are malformed.
type MarkerError struct {
	Msg string
}

func (e *MarkerError) Error() string {
	return e.Msg
}

// MarkerMatch records the exact 1-based line number and byte offsets of a
// standalone managed-block marker outside fenced code blocks.
type MarkerMatch struct {
	LineNo      int
	LineStart   int
	MarkerStart int
	MarkerEnd   int
	LineEnd     int
	EOLLen      int
}

func normalizePathLabel(pathLabel string) string {
	if pathLabel == "" {
		return "<string>"
	}
	return pathLabel
}

func detectEOL(text string) string {
	if strings.Contains(text, "\r\n") {
		return "\r\n"
	}
	return "\n"
}

// ParseCodeFenceOpen checks whether line opens a CommonMark fenced code block:
// 0-3 leading spaces, >=3 backticks (with no backtick in the info string) or >=3 tildes.
func ParseCodeFenceOpen(line string) (byte, int, bool) {
	stripped := strings.TrimLeft(line, " ")
	if len(line)-len(stripped) > 3 || len(stripped) == 0 {
		return 0, 0, false
	}
	ch := stripped[0]
	if ch != '`' && ch != '~' {
		return 0, 0, false
	}
	run := 0
	for run < len(stripped) && stripped[run] == ch {
		run++
	}
	if run < 3 {
		return 0, 0, false
	}
	info := stripped[run:]
	if ch == '`' && strings.IndexByte(info, '`') >= 0 {
		return 0, 0, false
	}
	return ch, run, true
}

// IsCodeFenceClose checks whether line closes an open CommonMark fenced code
// block: 0-3 leading spaces, >= fenceLen of fenceChar, followed only by optional
// spaces or tabs.
func IsCodeFenceClose(line string, fenceChar byte, fenceLen int) bool {
	stripped := strings.TrimLeft(line, " ")
	if len(line)-len(stripped) > 3 || len(stripped) == 0 || stripped[0] != fenceChar {
		return false
	}
	run := 0
	for run < len(stripped) && stripped[run] == fenceChar {
		run++
	}
	if run < fenceLen {
		return false
	}
	return strings.Trim(stripped[run:], " \t") == ""
}

// ScanMarkers scans text line-by-line for standalone start/end markers outside
// CommonMark fenced code blocks.
func ScanMarkers(text string) (starts, ends []MarkerMatch) {
	return scanMarkers(text, StartMarker, EndMarker)
}

// ScanLegacyMarkers scans text line-by-line for standalone legacy stewardkit
// start/end markers outside CommonMark fenced code blocks.
func ScanLegacyMarkers(text string) (starts, ends []MarkerMatch) {
	return scanMarkers(text, LegacyStartMarker, LegacyEndMarker)
}

func scanMarkers(text, startMarker, endMarker string) (starts, ends []MarkerMatch) {
	var inFence bool
	var fenceChar byte
	var fenceLen int

	lineNo := 0
	offset := 0
	n := len(text)

	for offset < n {
		lineNo++
		lineStart := offset
		eolLen := 0
		i := offset
		for i < n {
			if text[i] == '\r' {
				if i+1 < n && text[i+1] == '\n' {
					eolLen = 2
					i += 2
				} else {
					eolLen = 1
					i++
				}
				break
			}
			if text[i] == '\n' {
				eolLen = 1
				i++
				break
			}
			i++
		}
		lineEnd := i
		lineBody := text[lineStart : lineEnd-eolLen]

		if inFence {
			if IsCodeFenceClose(lineBody, fenceChar, fenceLen) {
				inFence = false
			}
		} else if ch, run, opened := ParseCodeFenceOpen(lineBody); opened {
			inFence = true
			fenceChar = ch
			fenceLen = run
		} else {
			trimmed := strings.Trim(lineBody, " \t")
			if trimmed == startMarker {
				mStart := lineStart + strings.Index(lineBody, startMarker)
				starts = append(starts, MarkerMatch{
					LineNo:      lineNo,
					LineStart:   lineStart,
					MarkerStart: mStart,
					MarkerEnd:   mStart + len(startMarker),
					LineEnd:     lineEnd,
					EOLLen:      eolLen,
				})
			} else if trimmed == endMarker {
				mStart := lineStart + strings.Index(lineBody, endMarker)
				ends = append(ends, MarkerMatch{
					LineNo:      lineNo,
					LineStart:   lineStart,
					MarkerStart: mStart,
					MarkerEnd:   mStart + len(endMarker),
					LineEnd:     lineEnd,
					EOLLen:      eolLen,
				})
			}
		}
		offset = lineEnd
	}

	return starts, ends
}

// HasMarkers reports whether text contains at least one standalone start and
// end marker outside fenced code blocks.
func HasMarkers(text string) bool {
	starts, ends := ScanMarkers(text)
	return len(starts) > 0 && len(ends) > 0
}

// HasLegacyMarkers reports whether text contains at least one standalone legacy
// start and end marker outside fenced code blocks.
func HasLegacyMarkers(text string) bool {
	starts, ends := ScanLegacyMarkers(text)
	return len(starts) > 0 && len(ends) > 0
}

// SwapLegacyMarkers replaces a valid standalone legacy stewardkit marker pair
// outside fenced code blocks with StartMarker/EndMarker, preserving all other
// bytes (including fenced code examples and EOLs). Returns (text, false) if
// Maldrek markers already exist outside fences or no valid legacy pair exists.
func SwapLegacyMarkers(text string) (swapped string, changed bool) {
	if HasMarkers(text) {
		return text, false
	}
	starts, ends := ScanLegacyMarkers(text)
	if len(starts) != 1 || len(ends) != 1 || ends[0].MarkerStart < starts[0].MarkerStart {
		return text, false
	}
	s := starts[0]
	e := ends[0]
	return text[:s.MarkerStart] + StartMarker + text[s.MarkerEnd:e.MarkerStart] + EndMarker + text[e.MarkerEnd:], true
}

// PrepareLegacyMarkersForUpsert validates canonical and legacy stewardkit
// managed-block markers in text and prepares text for UpsertManagedBlock.
//
//   - Fails closed with *MarkerError if canonical markers are malformed.
//   - Fails closed with *MarkerError if legacy markers are malformed (unclosed
//     start, stray end, reversed, duplicate start, or duplicate end).
//   - Returns (text, nil) unchanged if no legacy markers exist.
//   - When both canonical and legacy marker pairs exist: fails closed with
//     *MarkerError if their line spans overlap or interleave; otherwise removes
//     the legacy managed block via RemoveLegacyManagedBlock.
//   - When only a valid legacy marker pair exists: swaps the legacy markers in
//     place to StartMarker/EndMarker, preserving exact byte offsets, fenced
//     code blocks, and EOLs.
func PrepareLegacyMarkersForUpsert(text, pathLabel string) (string, error) {
	canonStart, canonEnd, hasCanonical, err := locateMarkers(text, pathLabel)
	if err != nil {
		return "", err
	}
	legStart, legEnd, hasLegacy, err := locateMarkersFor(text, pathLabel, LegacyStartMarker, LegacyEndMarker)
	if err != nil {
		return "", err
	}
	if !hasLegacy {
		return text, nil
	}
	if hasCanonical {
		if legStart.LineStart < canonEnd.LineEnd && canonStart.LineStart < legEnd.LineEnd {
			return "", &MarkerError{
				Msg: fmt.Sprintf(
					"%s: overlapping canonical and legacy managed-block markers (lines %d-%d and %d-%d)",
					normalizePathLabel(pathLabel),
					canonStart.LineNo, canonEnd.LineNo,
					legStart.LineNo, legEnd.LineNo,
				),
			}
		}
		cleaned, _, err := RemoveLegacyManagedBlock(text, pathLabel)
		return cleaned, err
	}
	return text[:legStart.MarkerStart] + StartMarker + text[legStart.MarkerEnd:legEnd.MarkerStart] + EndMarker + text[legEnd.MarkerEnd:], nil
}

func joinLineNumbers(matches []MarkerMatch) string {
	parts := make([]string, len(matches))
	for i, m := range matches {
		parts[i] = strconv.Itoa(m.LineNo)
	}
	return strings.Join(parts, ", ")
}

func locateMarkers(text, pathLabel string) (startM, endM MarkerMatch, found bool, err error) {
	return locateMarkersFor(text, pathLabel, StartMarker, EndMarker)
}

func locateMarkersFor(text, pathLabel, startMarker, endMarker string) (startM, endM MarkerMatch, found bool, err error) {
	label := normalizePathLabel(pathLabel)
	starts, ends := scanMarkers(text, startMarker, endMarker)

	if len(starts) > 1 {
		return MarkerMatch{}, MarkerMatch{}, false, &MarkerError{
			Msg: fmt.Sprintf("%s: duplicate start marker (%s) on lines %s", label, startMarker, joinLineNumbers(starts)),
		}
	}
	if len(ends) > 1 {
		return MarkerMatch{}, MarkerMatch{}, false, &MarkerError{
			Msg: fmt.Sprintf("%s: duplicate end marker (%s) on lines %s", label, endMarker, joinLineNumbers(ends)),
		}
	}
	if len(starts) == 1 && len(ends) == 0 {
		return MarkerMatch{}, MarkerMatch{}, false, &MarkerError{
			Msg: fmt.Sprintf("%s: unclosed start marker (%s) on line %d", label, startMarker, starts[0].LineNo),
		}
	}
	if len(starts) == 0 && len(ends) == 1 {
		return MarkerMatch{}, MarkerMatch{}, false, &MarkerError{
			Msg: fmt.Sprintf("%s: stray end marker (%s) on line %d", label, endMarker, ends[0].LineNo),
		}
	}
	if len(starts) == 0 && len(ends) == 0 {
		return MarkerMatch{}, MarkerMatch{}, false, nil
	}

	startM = starts[0]
	endM = ends[0]
	if endM.MarkerStart < startM.MarkerStart {
		return MarkerMatch{}, MarkerMatch{}, false, &MarkerError{
			Msg: fmt.Sprintf(
				"%s: reversed markers — end marker on line %d appears before start marker on line %d",
				label,
				endM.LineNo,
				startM.LineNo,
			),
		}
	}
	return startM, endM, true, nil
}

// ValidateMarkers verifies that managed-block markers in text are either absent
// or strictly paired in valid order outside fenced code blocks.
func ValidateMarkers(text, pathLabel string) error {
	_, _, _, err := locateMarkers(text, pathLabel)
	return err
}

// ExtractManagedBlock returns the body inside the managed block. Returns
// ("", false, nil) if no managed block exists, or a *MarkerError if malformed.
func ExtractManagedBlock(text, pathLabel string) (string, bool, error) {
	startM, endM, found, err := locateMarkers(text, pathLabel)
	if err != nil || !found {
		return "", false, err
	}
	inner := text[startM.LineEnd:endM.LineStart]
	if strings.HasSuffix(inner, "\r\n") {
		inner = inner[:len(inner)-2]
	} else if strings.HasSuffix(inner, "\n") {
		inner = inner[:len(inner)-1]
	}
	return inner, true, nil
}

func formatBlock(blockBody, pathLabel, eol string) (string, error) {
	label := normalizePathLabel(pathLabel)
	if strings.Contains(blockBody, StartMarker) || strings.Contains(blockBody, EndMarker) {
		return "", &MarkerError{
			Msg: fmt.Sprintf("%s: block_body must not itself contain maldrek markers", label),
		}
	}
	normalized := strings.ReplaceAll(blockBody, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	normalized = strings.Trim(normalized, "\n")
	if normalized != "" {
		bodyWithEOL := strings.ReplaceAll(normalized, "\n", eol)
		return StartMarker + eol + bodyWithEOL + eol + EndMarker, nil
	}
	return StartMarker + eol + EndMarker, nil
}

func stripTrailingEOLsCount(text string) (string, int) {
	count := 0
	for {
		if strings.HasSuffix(text, "\r\n") {
			text = text[:len(text)-2]
			count++
		} else if strings.HasSuffix(text, "\n") {
			text = text[:len(text)-1]
			count++
		} else {
			break
		}
	}
	return text, count
}

func stripLeadingEOLsCount(text string) (string, int) {
	count := 0
	for {
		if strings.HasPrefix(text, "\r\n") {
			text = text[2:]
			count++
		} else if strings.HasPrefix(text, "\n") {
			text = text[1:]
			count++
		} else {
			break
		}
	}
	return text, count
}

// UpsertManagedBlock inserts or replaces ONLY the maldrek managed block while
// preserving all surrounding bytes and dominant EOL (\r\n vs \n).
//
//   - If existing is empty (""): returns the managed block terminated by a single \n.
//   - If markers exist in existing: validates them strictly and replaces ONLY the
//     span from StartMarker through EndMarker, preserving every byte before and after.
//   - If existing has no markers: appends a clean blank-line separator plus the
//     managed block without modifying any existing lines.
func UpsertManagedBlock(existing, blockBody, pathLabel string) (string, error) {
	eol := detectEOL(existing)
	rendered, err := formatBlock(blockBody, pathLabel, eol)
	if err != nil {
		return "", err
	}

	if existing == "" {
		return rendered + "\n", nil
	}

	startM, endM, found, err := locateMarkers(existing, pathLabel)
	if err != nil {
		return "", err
	}
	if found {
		endCut := endM.LineEnd - endM.EOLLen
		return existing[:startM.LineStart] + rendered + existing[endCut:], nil
	}

	var sep string
	switch {
	case strings.HasSuffix(existing, "\n\n") || strings.HasSuffix(existing, "\r\n\r\n"):
		sep = ""
	case strings.HasSuffix(existing, "\r\n") || strings.HasSuffix(existing, "\n"):
		sep = eol
	default:
		sep = eol + eol
	}
	return existing + sep + rendered + eol, nil
}

// RemoveManagedBlock strips the maldrek managed block cleanly, preserving
// surrounding user content and dominant EOL.
//
//   - Returns (existing, false, nil) if no managed block exists.
//   - Returns ("", true, nil) if removing the block leaves the file empty or whitespace-only.
//   - Returns a *MarkerError if markers are malformed.
func RemoveManagedBlock(existing, pathLabel string) (string, bool, error) {
	return removeManagedBlockFor(existing, pathLabel, StartMarker, EndMarker)
}

// RemoveLegacyManagedBlock strips a standalone legacy stewardkit managed block
// outside fenced code blocks, preserving surrounding user content and dominant
// EOL. Returns (existing, false, nil) if absent, ("", true, nil) if only the
// block existed, or *MarkerError if legacy markers are malformed.
func RemoveLegacyManagedBlock(existing, pathLabel string) (string, bool, error) {
	return removeManagedBlockFor(existing, pathLabel, LegacyStartMarker, LegacyEndMarker)
}

func removeManagedBlockFor(existing, pathLabel, startMarker, endMarker string) (string, bool, error) {
	startM, endM, found, err := locateMarkersFor(existing, pathLabel, startMarker, endMarker)
	if err != nil || !found {
		return existing, false, err
	}

	eol := detectEOL(existing)
	before := existing[:startM.LineStart]
	after := existing[endM.LineEnd:]

	beforeEmpty := strings.TrimSpace(before) == ""
	afterEmpty := strings.TrimSpace(after) == ""

	if beforeEmpty && afterEmpty {
		return "", true, nil
	}
	if afterEmpty {
		beforeTrimmed, _ := stripTrailingEOLsCount(before)
		return beforeTrimmed + eol, true, nil
	}
	if beforeEmpty {
		afterTrimmed, _ := stripLeadingEOLsCount(after)
		return afterTrimmed, true, nil
	}

	beforeTrimmed, beforeEOLs := stripTrailingEOLsCount(before)
	afterTrimmed, afterEOLs := stripLeadingEOLsCount(after)
	sep := eol
	if beforeEOLs >= 2 || afterEOLs >= 1 {
		sep = eol + eol
	}
	return beforeTrimmed + sep + afterTrimmed, true, nil
}
