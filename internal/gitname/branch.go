// Package gitname derives git branch names from free text.
package gitname

import (
	"strings"
	"time"

	"dor/internal/slug"
)

// MaxSlugLen is the longest slug kept before the date is appended.
const MaxSlugLen = 40

// Prefix of the branches of the tasks.
const Prefix = "forge/"

// Slug turns s into lowercase ASCII words joined by "_".
func Slug(s string) string { return slug.Make(s, "_") }

// BranchName is "forge/" + the slug of base. A slug longer than MaxSlugLen
// is cut at the last word boundary within the limit (or in the middle of a
// word when there is none) and suffixed with "_yyyymmdd". It returns "" when
// base has no slug.
func BranchName(base string, date time.Time) string {
	s := Slug(base)
	if s == "" {
		return ""
	}
	if len(s) > MaxSlugLen {
		cut := s[:MaxSlugLen]
		if i := strings.LastIndexByte(cut, '_'); i > 0 {
			cut = cut[:i]
		}
		s = strings.TrimRight(cut, "_") + "_" + date.Format("20060102")
	}
	return Prefix + s
}

// MaxLen is the longest branch name accepted.
const MaxLen = 100

// Valid reports whether name is a safe branch name, after the rules of git
// check-ref-format: no blanks or control characters, none of ~^:?*[\, no
// "..", "@{" or "//", no leading "-", no component starting with "." or
// ending with ".lock", and no trailing "/" or ".".
func Valid(name string) bool {
	if name == "" || len(name) > MaxLen || name == "@" {
		return false
	}
	if strings.ContainsAny(name, " \t\r\n~^:?*[\\") || strings.Contains(name, "..") ||
		strings.Contains(name, "@{") || strings.Contains(name, "//") {
		return false
	}
	if strings.HasPrefix(name, "-") || strings.HasPrefix(name, "/") || strings.HasSuffix(name, "/") || strings.HasSuffix(name, ".") {
		return false
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	for _, part := range strings.Split(name, "/") {
		if strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return true
}
