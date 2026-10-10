package main

import (
	"context"
	"io"
	"log/slog"
	"reflect"

	"dor/pkg/contracts"
	"os"
	"path/filepath"
	"testing"
)

func writeExe(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestFindCLI(t *testing.T) {
	home, bin := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", bin)
	const rel, glob = "resources/native-binary/claude", "anthropic.claude-code-*"

	if p, _ := findCLI("claude", "", rel, glob); p != "" {
		t.Fatalf("nothing installed, got %q", p)
	}

	old := filepath.Join(home, ".vscode-server/extensions/anthropic.claude-code-2.1.9-linux-x64", rel)
	newer := filepath.Join(home, ".vscode-server/extensions/anthropic.claude-code-2.2.0-linux-x64", rel)
	writeExe(t, old)
	writeExe(t, newer)
	if p, src := findCLI("claude", "", rel, glob); p != newer || src != "extension" {
		t.Fatalf("got %q (%s), want %q", p, src, newer)
	}

	inPath := filepath.Join(bin, "claude")
	writeExe(t, inPath)
	if p, src := findCLI("claude", "", rel, glob); p != inPath || src != "PATH" {
		t.Fatalf("got %q (%s), want PATH %q", p, src, inPath)
	}
	if p, src := findCLI("claude", old, rel, glob); p != old || src != "flag" {
		t.Fatalf("got %q (%s), want flag %q", p, src, old)
	}
}

func TestDetectAgents(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho '9.9.9 (Fake)'\necho extra\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	got := detectAgents(context.Background(), log, map[string]agentSpec{
		"claude": {bin: bin, models: []string{"m1"}},
		"codex":  {},
	})
	want := []contracts.AgentInfo{{CLI: "claude", Version: "9.9.9 (Fake)", Models: []string{"m1"}}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	if got := splitList(" a, b ,,c"); !reflect.DeepEqual(got, []string{"a", "b", "c"}) {
		t.Fatalf("splitList: %v", got)
	}
}
