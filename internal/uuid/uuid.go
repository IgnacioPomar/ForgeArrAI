// Package uuid generates RFC 9562 UUIDv7 identifiers: a 48-bit millisecond
// timestamp followed by random bits, so values sort by creation time.
package uuid

import (
	"crypto/rand"
	"encoding/hex"
	"regexp"
	"strings"
	"time"
)

// NewV7 returns a new UUIDv7 in canonical text form.
func NewV7() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	ms := uint64(time.Now().UnixMilli())
	b[0], b[1], b[2], b[3], b[4], b[5] = byte(ms>>40), byte(ms>>32), byte(ms>>24), byte(ms>>16), byte(ms>>8), byte(ms)
	b[6] = (b[6] & 0x0f) | 0x70
	b[8] = (b[8] & 0x3f) | 0x80
	h := hex.EncodeToString(b[:])
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

var canonical = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// Valid reports whether s is a UUID in canonical text form (any version).
func Valid(s string) bool { return canonical.MatchString(s) }

// IsV7 reports whether s is a canonical UUID of version 7 and RFC 9562
// variant.
func IsV7(s string) bool {
	if !Valid(s) {
		return false
	}
	return s[14] == '7' && strings.ContainsRune("89abAB", rune(s[19]))
}
