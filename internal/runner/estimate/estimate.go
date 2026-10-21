// Package estimate counts the tokens of an LLM call with the chars4-v1
// heuristic: every block of text counts ceil(runes/4). It measures the
// content that goes in and out, not the billed tokens: cache re-reads are
// not included.
package estimate

import (
	"encoding/json"
	"unicode/utf8"

	"dor/pkg/contracts"
)

// Tokens is the chars4-v1 estimate of one block of text.
func Tokens(s string) int64 {
	return int64((utf8.RuneCountInString(s) + 3) / 4)
}

// Counter accumulates the estimate of a call over the lines of its
// stream-json, which it can take one by one. A zero Counter is ready.
type Counter struct {
	in, out int64
	// seen is true once a line of a format it understands was read.
	seen bool
}

// AddPrompt counts the system and user prompts of an invocation as input.
func (c *Counter) AddPrompt(systemPrompt, prompt string) {
	c.in += Tokens(systemPrompt) + Tokens(prompt)
}

// AddInput and AddOutput count a block of text the line format did not
// provide (for example the final message of a CLI whose lines are opaque).
func (c *Counter) AddInput(s string)  { c.in += Tokens(s) }
func (c *Counter) AddOutput(s string) { c.out += Tokens(s) }

// Parsed reports whether any line was understood.
func (c *Counter) Parsed() bool { return c.seen }

type block struct {
	Type    string          `json:"type"`
	Text    string          `json:"text"`
	Input   json.RawMessage `json:"input"`
	Name    string          `json:"name"`
	Content json.RawMessage `json:"content"`
}

type line struct {
	Type    string `json:"type"`
	Message struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

// AddLine counts one line of stream-json: the text and tool_use of the
// assistant messages as output; the user and tool_result content as input.
// Other lines, and lines that are not JSON, count nothing.
func (c *Counter) AddLine(l string) {
	var ev line
	if len(l) == 0 || l[0] != '{' || json.Unmarshal([]byte(l), &ev) != nil {
		return
	}
	if ev.Type != "assistant" && ev.Type != "user" {
		return
	}
	c.seen = true
	n := c.count(ev.Message.Content)
	if ev.Type == "assistant" {
		c.out += n
	} else {
		c.in += n
	}
}

// count adds up a content that is a string or a list of blocks.
func (c *Counter) count(raw json.RawMessage) int64 {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return Tokens(s)
	}
	var blocks []block
	if json.Unmarshal(raw, &blocks) != nil {
		return 0
	}
	var n int64
	for _, b := range blocks {
		switch b.Type {
		case "text":
			n += Tokens(b.Text)
		case "tool_use":
			n += Tokens(b.Name) + Tokens(string(b.Input))
		case "tool_result":
			n += c.count(b.Content)
		}
	}
	return n
}

// Estimate returns the estimate so far.
func (c *Counter) Estimate() contracts.TokenEstimate {
	return contracts.TokenEstimate{Method: contracts.TokenEstimateMethod, InputTokens: c.in, OutputTokens: c.out}
}

// Estimate is the estimate of a call from its prompts and the stream-json
// lines of its transcript.
func Estimate(prompt, systemPrompt string, lines []string) contracts.TokenEstimate {
	var c Counter
	c.AddPrompt(systemPrompt, prompt)
	for _, l := range lines {
		c.AddLine(l)
	}
	return c.Estimate()
}
