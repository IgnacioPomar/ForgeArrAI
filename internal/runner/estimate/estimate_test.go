package estimate

import (
	"bufio"
	"os"
	"strings"
	"testing"

	"dor/pkg/contracts"
)

func TestTokensRoundsUpRunes(t *testing.T) {
	for s, want := range map[string]int64{"": 0, "a": 1, "abcd": 1, "abcde": 2, "ñññññ": 2, "日本語日": 1} {
		if got := Tokens(s); got != want {
			t.Errorf("Tokens(%q) = %d, want %d", s, got, want)
		}
	}
}

func TestEstimateCountsPromptsAndMessages(t *testing.T) {
	lines := []string{
		`{"type":"system","subtype":"init"}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"abcdefgh"},{"type":"tool_use","name":"Read","input":{"a":1}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"x","content":[{"type":"text","text":"12345678"}]}]}}`,
		`{"type":"user","message":{"content":"abcd"}}`,
		`not json`,
		`{"type":"result","result":"ignored ignored ignored"}`,
	}
	got := Estimate("12345678", "abcd", lines)
	// input: 1 (system) + 2 (prompt) + 2 (tool_result) + 1 (user string);
	// output: 2 (text) + 1 (Read) + 2 ({"a":1}, 7 runes).
	want := contracts.TokenEstimate{Method: "chars4-v1", InputTokens: 6, OutputTokens: 5}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestEstimateOnTestdataStream(t *testing.T) {
	f, err := os.Open("../testdata/claude-plan-round2.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var lines []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 8<<20)
	for sc.Scan() {
		lines = append(lines, sc.Text())
	}
	got := Estimate(strings.Repeat("x", 40), "", lines)
	if got.Method != contracts.TokenEstimateMethod || got.InputTokens <= 10 || got.OutputTokens <= 0 {
		t.Fatalf("estimate of the stream = %+v", got)
	}
}

func TestCounterFinalTextFallback(t *testing.T) {
	var c Counter
	c.AddPrompt("", "abcd")
	c.AddLine(`{"type":"thread.started"}`)
	if c.Parsed() {
		t.Fatal("codex lines must not count as parsed")
	}
	c.AddOutput("abcdefgh")
	if e := c.Estimate(); e.InputTokens != 1 || e.OutputTokens != 2 {
		t.Fatalf("got %+v", e)
	}
}
