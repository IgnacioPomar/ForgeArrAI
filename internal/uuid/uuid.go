// Package uuid generates RFC 9562 UUIDv7 identifiers: a 48-bit millisecond
// timestamp followed by random bits, so values sort by creation time.
package uuid

import (
	"crypto/rand"
	"encoding/hex"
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
