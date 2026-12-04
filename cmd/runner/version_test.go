package main

import (
	"bytes"
	"testing"
)

func TestPrintVersion(t *testing.T) {
	old := version
	version = "1.0.20261203+0a1b2c3d"
	t.Cleanup(func() { version = old })
	var out bytes.Buffer
	if err := printVersion(&out); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != version+"\n" {
		t.Fatalf("printVersion wrote %q", got)
	}
}
