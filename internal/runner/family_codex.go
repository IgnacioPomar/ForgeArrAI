package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"dor/pkg/contracts"
)

// codexFamily is `codex exec`. It never resumes a session (every invocation
// is --ephemeral and the whole context travels on stdin) and repairs an
// invalid final message with a new invocation that carries the error.
type codexFamily struct {
	model      string
	extraArgs  []string
	schemaPath string
	runDir     string
	prompt     string // the instruction argument of the CLI
	attempt    int
	lastPath   string // the -o file of the latest invocation
}

// stdin puts the instructions of a Task ahead of the prompt: codex has no
// flag to append to its system prompt.
func (f *codexFamily) stdin(instructions, prompt string) string {
	if instructions == "" {
		return prompt
	}
	return instructions + "\n---\n\n" + prompt
}

func (f *codexFamily) Name() string    { return "codex" }
func (f *codexFamily) CanResume() bool { return false }

func (f *codexFamily) Bin(cfg *Config) string { return cfg.CodexBin }

func (f *codexFamily) Render(*Worker) func(string) (string, bool) { return renderCodex }

func (f *codexFamily) Args(_ *Request, _ bool, _ string) []string {
	f.attempt++
	f.lastPath = filepath.Join(f.runDir, fmt.Sprintf("last-message-%d.json", f.attempt))
	args := []string{"exec", "--json"}
	args = append(args, f.extraArgs...)
	args = append(args, "--skip-git-repo-check", "--ephemeral", "--output-schema", f.schemaPath, "-o", f.lastPath)
	if f.model != "" {
		args = append(args, "-m", f.model)
	}
	return append(args, f.prompt)
}

func (f *codexFamily) NewTranscript() Transcript { return newCodexTranscript() }

func (f *codexFamily) Repair(req *Request, err error) (string, bool) {
	return req.FullPrompt + "\n\n---\n\nYour previous final message was rejected by the platform: " + err.Error() + "\nAnswer again with only a JSON object that matches the output schema.", true
}

func (f *codexFamily) SessionLost(string) bool { return false }

func (t *codexTranscript) spoke() bool          { return t.messages > 0 }
func (t *codexTranscript) failed() bool         { return len(t.errors) > 0 }
func (t *codexTranscript) finalSession() string { return t.threadID }
func (t *codexTranscript) account(acc *metricsAcc, label string) {
	acc.turns += t.turns
	acc.usage = append(acc.usage, map[string]any{"invocation": label, "usage": t.usage, "turns": t.turns, "errors": t.errors})
}

// codexReadOnly describes a Codex run on a read-only checkout whose result
// is the JSON final message: what the review and a Codex elaboration turn
// have in common.
type codexReadOnly struct {
	who            string // names the run in timeout errors
	model          string
	dir, base      string
	log            *os.File
	runDir         string
	schemaName     string
	schema         []byte
	prompt         string // instruction argument of the CLI
	systemPrompt   string // only recorded in the transcript
	input          string // the whole context, on stdin
	timeoutSeconds int
	header         func(label, sessionID string) string
	// parse reads the final message (nil and rerr when there is none) and
	// keeps the result.
	parse func(raw []byte, rerr error) error
}

type codexReadOnlyRun struct {
	sessionID  string
	metrics    contracts.RunMetrics
	invocation contracts.Invocation
}

// runCodexReadOnly runs Codex through Invoke (new session each time, one
// repair turn with the validation error) and checks that the checkout was
// left untouched. The returned run is filled even on error.
func (w *Worker) runCodexReadOnly(ctx context.Context, sink *eventSink, p codexReadOnly) (codexReadOnlyRun, error) {
	var run codexReadOnlyRun
	if err := os.MkdirAll(p.runDir, 0o755); err != nil {
		return run, err
	}
	schemaPath := filepath.Join(p.runDir, p.schemaName)
	if err := os.WriteFile(schemaPath, p.schema, 0o644); err != nil {
		return run, err
	}
	fam := &codexFamily{model: p.model, extraArgs: w.cfg.CodexArgs, schemaPath: schemaPath, runDir: p.runDir, prompt: p.prompt}
	acc := &metricsAcc{start: time.Now()}
	res, err := w.Invoke(ctx, sink, Request{
		Family: fam, Model: p.model, Dir: p.dir, Base: p.base, Log: p.log,
		SystemPrompt: p.systemPrompt, FullPrompt: p.input, Acc: acc, Header: p.header,
		Parse: func(Transcript) (bool, error) {
			raw, rerr := os.ReadFile(fam.lastPath)
			sink.AddFinalText(string(raw))
			return true, p.parse(raw, rerr)
		},
	})
	run.sessionID, run.invocation = res.SessionID, res.Invocation
	run.metrics = acc.metrics(nil)
	run.metrics.ModelUsage = nil
	if ctx.Err() != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return run, &deliveryError{"timeout", fmt.Sprintf("the %s did not finish in %ds", p.who, p.timeoutSeconds)}
		}
		return run, ctx.Err()
	}
	if err != nil {
		return run, &deliveryError{"agent_failed", err.Error()}
	}
	if err := checkReadOnly(ctx, p.dir, p.base); err != nil {
		return run, &deliveryError{"readonly_violation", err.Error()}
	}
	// A Codex repair that cannot run is a CLI failure, not an invalid output.
	if res.RepairErr != nil {
		return run, &deliveryError{"agent_failed", res.RepairErr.Error()}
	}
	if res.ParseErr != nil {
		return run, &deliveryError{"invalid_output", res.ParseErr.Error()}
	}
	return run, nil
}

// decodeFinal unmarshals a final message into v, reporting a missing or
// malformed one as an invalid plan result.
func decodeFinal(raw []byte, rerr error, v any) error {
	switch {
	case rerr != nil:
		return fmt.Errorf("%w: no final message", contracts.ErrInvalidPlanResult)
	case json.Unmarshal(raw, v) != nil:
		return fmt.Errorf("%w: final message is not the expected JSON", contracts.ErrInvalidPlanResult)
	}
	return nil
}
