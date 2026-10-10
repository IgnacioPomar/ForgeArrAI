package main

import (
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
