package main

import (
	"reflect"
	"testing"
)

func TestCommandFor(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		wantCmd  string
		wantRest []string
	}{
		{"no arguments is the worker", nil, "worker", nil},
		{"worker flags stay with the worker", []string{"--server", "http://x"}, "worker", []string{"--server", "http://x"}},
		{"version subcommand", []string{"version"}, "version", []string{}},
		{"--version flag is the version command", []string{"--version"}, "version", []string{}},
		{"--version does not reach worker flag parsing", []string{"--version", "--server", "x"}, "version", []string{"--server", "x"}},
		{"other subcommand keeps its arguments", []string{"whoami", "--json"}, "whoami", []string{"--json"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd, rest := commandFor(tt.args)
			if cmd != tt.wantCmd {
				t.Fatalf("cmd = %q, want %q", cmd, tt.wantCmd)
			}
			if len(rest) != len(tt.wantRest) || (len(rest) > 0 && !reflect.DeepEqual(rest, tt.wantRest)) {
				t.Fatalf("rest = %v, want %v", rest, tt.wantRest)
			}
		})
	}
}
