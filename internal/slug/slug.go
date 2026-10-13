// Package slug turns free text into lowercase ASCII words joined by a
// separator.
package slug

import (
	"regexp"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)

// Make lowercases s, drops the accents (á → a, ñ → n) and replaces every run
// of characters outside [a-z0-9] with sep, trimmed at both ends. Other non
// ASCII characters (emojis, CJK) are dropped.
func Make(s, sep string) string {
	var b strings.Builder
	for _, r := range norm.NFD.String(strings.ToLower(s)) {
		if unicode.Is(unicode.Mn, r) {
			continue // accents
		}
		b.WriteRune(r)
	}
	return strings.Trim(nonSlug.ReplaceAllString(b.String(), sep), sep)
}
