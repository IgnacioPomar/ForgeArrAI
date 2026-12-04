package version

import (
	"errors"
	"testing"
)

func TestParse(t *testing.T) {
	tests := []struct {
		in    string
		major int
		ok    bool
	}{
		{"1.0.20261203+0a1b2c3d", 1, true},
		{"12.3.20261203-SNAPSHOT+0a1b2c3d", 12, true},
		{"0.1.20261203+nogit", 0, true},
		{"dev", 0, false},
		{"", 0, false},
		{"0.1", 0, false},
		{"1.0.2026120+0a1b2c3d", 0, false},
		{"1.0.20261203+ZZZZZZZZ", 0, false},
		{"01.0.20261203+0a1b2c3d", 0, false},
		{"x.0.20261203+0a1b2c3d", 0, false},
		{"99999999999999999999.0.20261203+0a1b2c3d", 0, false},
	}
	for _, tt := range tests {
		major, ok := Parse(tt.in)
		if major != tt.major || ok != tt.ok {
			t.Errorf("Parse(%q) = %d, %v; want %d, %v", tt.in, major, ok, tt.major, tt.ok)
		}
	}
}

func TestAdmit(t *testing.T) {
	const (
		s1a = "1.0.20261203+0a1b2c3d"
		s1b = "1.4.20261210+ffffffff"
		s2  = "2.0.20261203+0a1b2c3d"
		dev = "dev"
	)
	tests := []struct {
		name       string
		server     string
		runner     string
		autoUpdate bool
		want       error
	}{
		{"dev server admits dev runner", dev, dev, false, nil},
		{"dev server admits versioned runner", dev, s1a, false, nil},
		{"dev server admits other major", dev, s2, true, nil},
		{"dev server admits dev runner with autoupdate", dev, dev, true, nil},
		{"versioned server rejects dev runner", s1a, dev, false, ErrIncompatible},
		{"versioned server rejects dev runner with autoupdate", s1a, dev, true, ErrIncompatible},
		{"versioned server rejects other major", s1a, s2, false, ErrIncompatible},
		{"versioned server rejects other major with autoupdate", s2, s1a, true, ErrIncompatible},
		{"same version without autoupdate", s1a, s1a, false, nil},
		{"same version with autoupdate", s1a, s1a, true, nil},
		{"same major other rest without autoupdate", s1a, s1b, false, nil},
		{"same major other rest with autoupdate", s1a, s1b, true, ErrUpdateRequired},
		{"versioned server rejects unparsable runner", s1a, "garbage", false, ErrIncompatible},
		{"versioned server rejects runner with major out of range", s1a, "99999999999999999999.0.20261203+0a1b2c3d", false, ErrIncompatible},
		{"server with major out of range rejects every runner", "99999999999999999999.0.20261203+0a1b2c3d", s1a, false, ErrIncompatible},
		{"server with major out of range rejects dev runner", "99999999999999999999.0.20261203+0a1b2c3d", dev, false, ErrIncompatible},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Admit(tt.server, tt.runner, tt.autoUpdate)
			if !errors.Is(got, tt.want) && got != tt.want {
				t.Fatalf("Admit(%q, %q, %v) = %v; want %v", tt.server, tt.runner, tt.autoUpdate, got, tt.want)
			}
		})
	}
}
