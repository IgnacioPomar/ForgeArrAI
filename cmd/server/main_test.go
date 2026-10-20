package main

import "testing"

func TestAuthRequired(t *testing.T) {
	tests := []struct {
		name            string
		apiToken        string
		readOnlyToken   string
		wantAuthRequire bool
	}{
		{"no tokens", "", "", false},
		{"full token", "at", "", true},
		{"read-only token only", "", "ro", true},
		{"both tokens", "at", "ro", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := authRequired(tt.apiToken, tt.readOnlyToken); got != tt.wantAuthRequire {
				t.Fatalf("authRequired(%q, %q) = %v, want %v", tt.apiToken, tt.readOnlyToken, got, tt.wantAuthRequire)
			}
		})
	}
}
