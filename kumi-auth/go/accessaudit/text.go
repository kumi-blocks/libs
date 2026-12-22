package accessaudit

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxPathBytes   = 1024
	maxIDBytes     = 255
	maxShortBytes  = 64
	maxMethodBytes = 32

	cutMark = "…"
)

// cleanText makes text of the caller fit for a log record and for the trail: valid UTF-8, no control characters, at
// most limit bytes. A byte it cannot keep is written as %XX, and a cut text ends with an ellipsis.
func cleanText(text string, limit int) string {
	if len(text) <= limit && isClean(text) {
		return text
	}
	var out strings.Builder
	kept := 0
	for i := 0; i < len(text); {
		r, size := utf8.DecodeRuneInString(text[i:])
		piece := text[i : i+size]
		if !isCleanRune(r, size) {
			piece = escapeBytes(piece)
		}
		if out.Len()+len(piece) > limit {
			return out.String()[:kept] + cutMark
		}
		out.WriteString(piece)
		if out.Len()+len(cutMark) <= limit {
			kept = out.Len()
		}
		i += size
	}
	return out.String()
}

func isClean(text string) bool {
	for i := 0; i < len(text); {
		r, size := utf8.DecodeRuneInString(text[i:])
		if !isCleanRune(r, size) {
			return false
		}
		i += size
	}
	return true
}

func isCleanRune(r rune, size int) bool {
	return !unicode.IsControl(r) && (r != utf8.RuneError || size > 1)
}

func escapeBytes(raw string) string {
	var out strings.Builder
	for i := range len(raw) {
		fmt.Fprintf(&out, "%%%02X", raw[i])
	}
	return out.String()
}
