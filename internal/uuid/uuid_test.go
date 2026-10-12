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

func TestValidAndIsV7(t *testing.T) {
	cases := map[string][2]bool{
		NewV7():                                 {true, true},
		"0190a1b2-c3d4-7e5f-8a6b-7c8d9e0f1a2b":  {true, true},
		"0190A1B2-C3D4-7E5F-BA6B-7C8D9E0F1A2B":  {true, true},
		"6ba7b810-9dad-41d1-80b4-00c04fd430c8":  {true, false}, // v4
		"0190a1b2-c3d4-7e5f-ca6b-7c8d9e0f1a2b":  {true, false}, // wrong variant
		"not-a-uuid":                            {false, false},
		"0190a1b2c3d47e5f8a6b7c8d9e0f1a2b":      {false, false},
		"../0190a1b2-c3d4-7e5f-8a6b-7c8d9e0f1a": {false, false},
	}
	for s, want := range cases {
		if Valid(s) != want[0] || IsV7(s) != want[1] {
			t.Errorf("%q: Valid=%v IsV7=%v, want %v", s, Valid(s), IsV7(s), want)
		}
	}
}
