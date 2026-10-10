package uuid

import (
	"regexp"
	"testing"
	"time"
)

var v7 = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func TestNewV7(t *testing.T) {
	a := NewV7()
	time.Sleep(2 * time.Millisecond)
	b := NewV7()
	for _, id := range []string{a, b} {
		if !v7.MatchString(id) {
			t.Fatalf("not a UUIDv7: %s", id)
		}
	}
	if a >= b {
		t.Fatalf("not time-ordered: %s >= %s", a, b)
	}
}
