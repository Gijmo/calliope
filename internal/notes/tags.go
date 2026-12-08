package notes

import (
	"regexp"
	"slices"
	"strings"
	"unicode/utf16"
)

// The provenance of a stored tag.
const (
	SourceInline   = "inline"
	SourceExplicit = "explicit"
)

// jsSpace is JavaScript's \s: RE2's \s lacks the vertical tab and the Unicode
// spaces.
const jsSpace = `[\t\n\v\f\r \x{00a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]`

var (
	tagRE   = regexp.MustCompile(`(?:^|` + jsSpace + `)#([A-Za-z][A-Za-z0-9_/-]*)`)
	fenceRE = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})")
	tickRun = regexp.MustCompile("`+")
	hexRE   = regexp.MustCompile(`^[0-9a-fA-F]+$`)
)

// isHexColor is the CSS hex shorthands (RGB, RGBA, RRGGBB, RRGGBBAA): a tag
// grammar match whose every character is a hex digit and whose length is one of
// those.
func isHexColor(tag string) bool {
	switch len(tag) {
	case hexShortLen, hexShortAlphaLen, hexLongLen, hexLongAlphaLen:
		return hexRE.MatchString(tag)
	}

	return false
}

// IsJunkTag is the F11 hygiene rule on a normalized tag: a hex-color-shaped tag
// is junk on every write path, not only at inline extraction.
func IsJunkTag(normalized string) bool {
	return isHexColor(strings.TrimPrefix(normalized, "#"))
}

// TagRow is a stored tag with its write provenance.
type TagRow struct {
	Tag    string `json:"tag"`
	Source string `json:"source"`
}

// NormalizeTag is the canonical stored form of a tag: #lowercase, trailing
// slashes stripped.
func NormalizeTag(raw string) string {
	bare := strings.TrimRight(strings.TrimPrefix(raw, "#"), "/")

	return "#" + strings.ToLower(bare)
}

// MaskCode blanks the code in a body so the tag grammar never reads it: a
// fenced block or an inline code span is code, not a tag.
func MaskCode(text string) string {
	lines := strings.Split(text, "\n")
	fence := ""
	for idx, line := range lines {
		marker := ""
		if m := fenceRE.FindStringSubmatch(line); m != nil {
			marker = m[1]
		}
		if fence == "" {
			if marker == "" {
				lines[idx] = maskInlineCode(line)

				continue
			}
			fence = marker
			lines[idx] = ""

			continue
		}
		if marker != "" && strings.Contains(marker, fence) && strings.TrimSpace(line) == marker {
			fence = ""
		}
		lines[idx] = ""
	}

	return strings.Join(lines, "\n")
}

// splitTicks is line split on backtick runs, the runs kept: even indices are
// text, odd indices runs.
func splitTicks(line string) []string {
	parts := []string{}
	last := 0
	for _, loc := range tickRun.FindAllStringIndex(line, -1) {
		parts = append(parts, line[last:loc[0]], line[loc[0]:loc[1]])
		last = loc[1]
	}

	return append(parts, line[last:])
}

func blank(s string) string {
	return strings.Repeat(" ", len(utf16.Encode([]rune(s))))
}

// maskInlineCode blanks every paired backtick span of one line (CommonMark
// 6.1): each run pairs with the next run of exactly the same width; an unpaired
// run stays literal.
func maskInlineCode(line string) string {
	parts := splitTicks(line)
	closeAt := -1
	var out strings.Builder
	for key, part := range parts {
		switch {
		case key <= closeAt:
			out.WriteString(blank(part))
		case key%2 == 0:
			out.WriteString(part)
		default:
			closeAt = -1
			for j := key + 1; j < len(parts); j++ {
				if parts[j] == part {
					closeAt = j

					break
				}
			}
			if closeAt == -1 {
				out.WriteString(part)
			} else {
				out.WriteString(blank(part))
			}
		}
	}

	return out.String()
}

// ExtractInlineTags is the inline #tags of a body text, normalized, deduped and
// sorted, with code masked first. The answer is never nil.
func ExtractInlineTags(text string) []string {
	seen := map[string]struct{}{}
	out := []string{}
	for _, m := range tagRE.FindAllStringSubmatch(MaskCode(text), -1) {
		if isHexColor(m[1]) {
			continue
		}
		tag := NormalizeTag(m[1])
		if _, dup := seen[tag]; !dup {
			seen[tag] = struct{}{}
			out = append(out, tag)
		}
	}
	slices.Sort(out)

	return out
}

// TagDelta is the reconcile's computed delta.
type TagDelta struct {
	// ToAdd is the tags to write (edge and mirror row), with their provenance.
	ToAdd []TagRow
	// ToRemove is the tags to retract, inline-sourced only, ever.
	ToRemove []string
}

// TagNext is what a reconcile wants. A nil slice means that side is not
// asserted; a non-nil empty one asserts none.
type TagNext struct {
	Inline   []string
	Explicit []string
}

// collateWeight orders a character the way an ICU root collation does for the
// tag alphabet: punctuation, then digits, then letters.
func collateWeight(reader rune) rune {
	switch reader {
	case '_':
		return 1
	case '-':
		return weightDash
	case '/':
		return weightSlash
	}

	return weightLetters + reader
}

// Collate is localeCompare for tags: the order a tag listing is returned in.
func Collate(a, b string) int {
	readA, readB := []rune(a), []rune(b)
	for i := range min(len(readA), len(readB)) {
		if wa, wb := collateWeight(readA[i]), collateWeight(readB[i]); wa != wb {
			if wa < wb {
				return -1
			}

			return 1
		}
	}

	return len(readA) - len(readB)
}

// ComputeTagDelta is the reconcile against the standing rows.
func ComputeTagDelta(standing []TagRow, next TagNext) TagDelta {
	ledger := &tagLedger{have: map[string]string{}}
	for _, r := range standing {
		ledger.hold(r.Tag, r.Source)
	}
	toAdd := []TagRow{}
	toRemove := []string{}

	if next.Explicit != nil {
		for _, raw := range next.Explicit {
			tag := NormalizeTag(raw)
			if IsJunkTag(tag) {
				continue
			}
			if _, ok := ledger.have[tag]; !ok {
				toAdd = append(toAdd, TagRow{Tag: tag, Source: SourceExplicit})
				ledger.hold(tag, SourceExplicit)
			}
		}
	}

	if next.Inline != nil {
		var added []TagRow
		added, toRemove = ledger.reconcileInline(next.Inline)
		toAdd = append(toAdd, added...)
	}

	slices.SortStableFunc(toAdd, func(a, b TagRow) int { return Collate(a.Tag, b.Tag) })
	slices.Sort(toRemove)

	return TagDelta{ToAdd: toAdd, ToRemove: toRemove}
}

type tagLedger struct {
	have  map[string]string
	order []string
}

func (l *tagLedger) hold(tag, source string) {
	if _, ok := l.have[tag]; !ok {
		l.order = append(l.order, tag)
	}
	l.have[tag] = source
}

func (l *tagLedger) reconcileInline(rawTags []string) ([]TagRow, []string) {
	inline := map[string]struct{}{}
	wanted := []string{}
	for _, raw := range rawTags {
		tag := NormalizeTag(raw)
		if IsJunkTag(tag) {
			continue
		}
		if _, dup := inline[tag]; !dup {
			inline[tag] = struct{}{}
			wanted = append(wanted, tag)
		}
	}
	toAdd := []TagRow{}
	toRemove := []string{}
	for _, tag := range wanted {
		if _, ok := l.have[tag]; !ok {
			toAdd = append(toAdd, TagRow{Tag: tag, Source: SourceInline})
			l.hold(tag, SourceInline)
		}
	}
	for _, tag := range l.order {
		if _, kept := inline[tag]; l.have[tag] == SourceInline && !kept {
			toRemove = append(toRemove, tag)
		}
	}

	return toAdd, toRemove
}

const (
	hexShortLen, hexShortAlphaLen, hexLongLen, hexLongAlphaLen = 3, 4, 6, 8
	weightDash, weightSlash, weightLetters                     = 2, 3, 10
)
