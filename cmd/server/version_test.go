package main

import (
	"bytes"
	"testing"
)

func TestPrintVersionIfRequested(t *testing.T) {
	saved := version
	version = "1.2.3"
	t.Cleanup(func() { version = saved })

	var out bytes.Buffer
	if printVersionIfRequested(false, &out) || out.Len() != 0 {
		t.Fatalf("without the flag: printed %q", out.String())
	}

	out.Reset()
	if !printVersionIfRequested(true, &out) {
		t.Fatal("with the flag: reported not printed")
	}
	if got, want := out.String(), "1.2.3\n"; got != want {
		t.Fatalf("output = %q, want %q", got, want)
	}
}
