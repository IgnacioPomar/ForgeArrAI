package runner

import (
	"cmp"
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"dor/pkg/contracts"
)

// Transcript is what a family reads from the CLI stream of one invocation.
type Transcript interface {
	add(line string)
	// spoke reports whether the assistant said anything: a resume that failed
	// before that loaded no conversation.
	spoke() bool
	// failed reports that the invocation ended without a usable result.
	failed() bool
	// finalSession is the session id the CLI reported, if any.
	finalSession() string
	// account adds the metrics of the invocation to acc.
	account(acc *metricsAcc, label string)
}

// Family is a provider CLI the runner can invoke: how to build its argv, read
// its stream and repair its output.
type Family interface {
	Name() string
	CanResume() bool
	// Bin is the executable of the CLI.
	Bin(cfg *Config) string
	// Render shows a line of the CLI stream in the agent panel.
	Render(w *Worker) func(line string) (string, bool)
	Args(req *Request, resume bool, sessionID string) []string
	NewTranscript() Transcript
	// Repair returns the prompt of a repair turn for an invalid output, or
	// false when the family cannot repair in place.
	Repair(req *Request, err error) (string, bool)
	// SessionLost reports that a failed resume was because the session does
	// not exist.
	SessionLost(err string) bool
}

// runControl is implemented by a family whose invocations are bounded and
// classified by the runner (the agent mode of Claude): extra environment, a
// context with the time limit and the error an invocation ends with.
type runControl interface {
	// Env is added to the environment of the CLI.
	Env() []string
	// Limit returns the context an invocation runs in.
	Limit(ctx context.Context) (context.Context, context.CancelFunc)
	// Finish turns the end of an invocation into the error to report: parent
	// is the context of the request, runCtx the one Limit returned.
	Finish(parent, runCtx context.Context, err error, elapsed time.Duration) error
}

// Request is one logical call to a provider. Invoke owns the policy: resume
// with the delta, new session with the full prompt, fall back to a new
// session when the resume loads nothing, and one repair turn.
type Request struct {
	Family       Family
	Model        string
	Dir, Base    string
	Log          *os.File
	SystemPrompt string
	// Instructions are the standing instructions of a Task, which every
	// invocation, the repair turn included, hands to the CLI besides the
	// prompt: Claude in agent mode appends them to its system prompt, Codex
	// reads them ahead of the prompt on stdin. SystemPrompt is not them: a
	// read-only caller puts it in its own context.
	Instructions string
	SessionID    string
	WantResume   bool
	DeltaPrompt  string // only what is new: sent when resuming
	FullPrompt   string // the whole context: sent on a new session
	Acc          *metricsAcc
	// Event completes the runner event that opens each invocation; its keys
	// win over the ones Invoke sets.
	Event map[string]any
	// Header is the line that opens each invocation in the agent panel.
	Header func(label, sessionID string) string
	// Parse reads the output of a finished invocation. A repairable error
	// gets one repair turn.
	Parse func(Transcript) (repairable bool, err error)
}

// Outcome is what Invoke hands back, filled even on error.
type Outcome struct {
	SessionID  string
	All        Transcript // every invocation together
	Last       Transcript // the one whose output was parsed
	ParseErr   error      // the output is still invalid after the repair
	RepairErr  error      // the repair turn could not run; ParseErr is then the first output's
	Repairable bool
	Invocation contracts.Invocation
	// Started reports that the process of at least one invocation ran.
	Started bool
}

// Invoke applies the common invocation policy. A non-nil error is a context
// error or a CLI failure; an invalid output is reported in ParseErr.
func (w *Worker) Invoke(ctx context.Context, sink *eventSink, req Request) (Outcome, error) {
	fam := req.Family
	out := Outcome{All: fam.NewTranscript()}
	inv := &out.Invocation
	inv.Family, inv.RequestedResume = fam.Name(), req.WantResume

	run := func(label, sessionID string, resume bool, prompt, kind string) (Transcript, error) {
		t := fam.NewTranscript()
		w.hub.Line(PanelAgent, req.Header(label, sessionID))
		ev := map[string]any{"invocation": label, "session_id": sessionID, "resume": resume, "model": req.Model, "dir": req.Dir, "base_commit": req.Base}
		for k, v := range req.Event {
			ev[k] = v
		}
		ev["label"] = label
		runnerEvent(sink, ev)
		sink.AddPrompt(cmp.Or(req.Instructions, req.SystemPrompt), prompt)
		runCtx, cancel, env := ctx, context.CancelFunc(func() {}), []string(nil)
		ctl, controlled := fam.(runControl)
		if controlled {
			runCtx, cancel = ctl.Limit(ctx)
			env = ctl.Env()
		}
		stdin := prompt
		if s, ok := fam.(interface{ stdin(string, string) string }); ok {
			stdin = s.stdin(req.Instructions, prompt)
		}
		started := time.Now()
		err := w.runCLIEnv(runCtx, fam.Bin(&w.cfg), fam.Args(&req, resume, sessionID), env, req.Dir, strings.NewReader(stdin), fam.Render(w), func(line string) {
			t.add(line)
			out.All.add(line)
			sink.Add(fam.Name(), line)
		}, req.Log)
		var notStarted *notStartedError
		if !errors.As(err, &notStarted) {
			out.Started = true
		}
		if controlled {
			err = ctl.Finish(ctx, runCtx, err, time.Since(started))
		}
		cancel()
		t.account(req.Acc, label)
		step := contracts.InvocationStep{Label: label, SessionID: sessionID, Resumed: resume, PromptSent: kind}
		if err != nil {
			step.Error = tail(err.Error(), 500)
		}
		inv.Invocations = append(inv.Invocations, step)
		return t, err
	}

	fallback := func(reason string, lost bool) {
		inv.Fallback, inv.SessionLost = true, lost
		inv.FallbackReason = "resume of session " + req.SessionID + " failed: " + tail(reason, 500)
		w.hub.Line(PanelAgent, "⚠ "+inv.FallbackReason+"; nueva sesión con el contexto completo")
	}
	var t Transcript
	var err error
	sessionID := req.SessionID
	if req.WantResume && fam.CanResume() && req.SessionID == "" {
		// A resume without a session cannot load anything: straight to a new one.
		fallback("no session id to resume", false)
		sessionID = newSessionID()
		t, err = run("fallback-stateless", sessionID, false, req.FullPrompt, contracts.PromptSentFull)
		inv.PromptSent = contracts.PromptSentFull
	} else {
		resume := req.WantResume && fam.CanResume()
		prompt, kind := req.FullPrompt, contracts.PromptSentFull
		if resume {
			prompt, kind = req.DeltaPrompt, contracts.PromptSentDelta
		}
		t, err = run("main", sessionID, resume, prompt, kind)
		inv.Resumed, inv.PromptSent = resume, kind
		if resume && ctx.Err() == nil && !t.spoke() && (err != nil || t.failed()) && !noFallback(err) {
			reason := "no conversation was loaded"
			if err != nil {
				reason = err.Error()
			}
			fallback(reason, fam.SessionLost(reason))
			sessionID = newSessionID()
			t, err = run("fallback-stateless", sessionID, false, req.FullPrompt, contracts.PromptSentFull)
			inv.Resumed, inv.PromptSent = false, contracts.PromptSentFull
		}
	}
	out.Last = t
	out.SessionID, inv.SessionID = sessionID, sessionID
	if ctx.Err() != nil {
		return out, ctx.Err()
	}
	if err != nil {
		return out, err
	}
	if s := t.finalSession(); s != "" {
		out.SessionID, inv.SessionID = s, s
		sessionID = s
	}
	out.Repairable, out.ParseErr = req.Parse(t)
	if out.ParseErr != nil && out.Repairable {
		if rp, ok := fam.Repair(&req, out.ParseErr); ok {
			w.hub.Line(PanelAgent, "⚠ salida inválida, turno de reparación: "+out.ParseErr.Error())
			// A family that cannot resume repairs on a new session: its repair
			// prompt carries the whole context.
			kind := contracts.PromptSentDelta
			if !fam.CanResume() {
				kind = contracts.PromptSentFull
			}
			t2, err := run("repair", sessionID, fam.CanResume(), rp, kind)
			if err == nil {
				out.Last = t2
				out.Repairable, out.ParseErr = req.Parse(t2)
				inv.Repaired = true
			} else if ctx.Err() != nil {
				return out, ctx.Err()
			} else {
				// The first output stays as ParseErr; the caller decides whether a
				// repair that could not run is fatal.
				out.RepairErr = err
			}
		}
	}
	return out, nil
}

// noFallback is a failure that a new session would not cure: a limit the
// runner imposed (time, budget) or the usage limit of the provider. Retrying
// would spend again for the same answer.
func noFallback(err error) bool {
	if err == nil {
		return false
	}
	var de *deliveryError
	return errors.As(err, &de) || temporaryUsageLimit(err.Error())
}
