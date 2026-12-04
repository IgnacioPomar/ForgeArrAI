// Package runner implements the worker: it pulls leased actions from the
// control plane, runs agents and tools in per-task worktrees, keeps leases
// alive and publishes results. It also streams its output to viewers.
package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"dor/pkg/client"
	"dor/pkg/contracts"
)

type Config struct {
	RunnerID   string
	Workdir    string
	ClaudeBin  string
	ClaudeArgs []string // extra arguments for every development (agent) run
	// PlanClaudeArgs are extra arguments for planner runs. ClaudeArgs do not
	// apply: they usually skip permissions, which would defeat plan mode.
	PlanClaudeArgs []string
	// CodexBin enables adversarial reviews; empty disables them.
	CodexBin  string
	CodexArgs []string // sandbox options, e.g. --sandbox read-only
	// Capabilities announced to the server; nil derives them from the
	// configured binaries.
	Capabilities []string
	// Agents announced to the server (CLI, version, models); informational.
	Agents       []contracts.AgentInfo
	PollInterval time.Duration
	// SocketPath is where viewers connect; empty disables the viewer socket.
	SocketPath string
	// Ready, when set, gates the claim of work: while it returns false the
	// worker does not ask for actions (e.g. a runner not assigned to a
	// project yet).
	Ready func() bool
	// Updater, when set, keeps the runner on the version of the server: while
	// an update is pending the worker asks for no work, and Run ends with
	// ErrRestartForUpdate once the new version is installed.
	Updater *Updater
	// Progress is how much the console tells while an action runs: events
	// (default), heartbeat or quiet. ProgressInterval is the silence after
	// which a heartbeat is logged (default 30s).
	Progress         string
	ProgressInterval time.Duration
	// ToolOutputLimit caps the test output published to the transcript per
	// step, in bytes (default 2 MiB); the local logs keep all of it.
	ToolOutputLimit int
	// RepoRoot is the root of the git working copy the runner runs in. A
	// workspace with RepoURL works on its main repository, whose origin must
	// be that URL; empty makes such workspaces fail.
	RepoRoot string
}

// DefaultSocketPath is the viewer socket inside a runner workdir.
func DefaultSocketPath(workdir string) string {
	return filepath.Join(workdir, "runner.sock")
}

type Worker struct {
	cfg Config
	api *client.Runner
	hub *Hub
	log *slog.Logger

	mu      sync.Mutex
	current string // task or work item being executed

	helpOnce sync.Once
	help     string // output of `claude --help`, to detect its options
}

func NewWorker(cfg Config, api *client.Runner, log *slog.Logger) *Worker {
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = time.Second
	}
	if cfg.ClaudeBin == "" {
		cfg.ClaudeBin = "claude"
	}
	if !ValidProgressMode(cfg.Progress) {
		cfg.Progress = ProgressEvents
	}
	if cfg.ToolOutputLimit <= 0 {
		cfg.ToolOutputLimit = defaultToolOutputLimit
	}
	if cfg.Capabilities == nil {
		cfg.Capabilities = []string{contracts.CapabilityAgent, contracts.CapabilityTool, contracts.CapabilityIntegrate, contracts.CapabilityIntegrateChecked,
			contracts.CapabilityStoryBranches, contracts.CapabilityAgileV1, contracts.CapabilityTaskBranches}
		if _, err := exec.LookPath(cfg.ClaudeBin); err == nil {
			cfg.Capabilities = append(cfg.Capabilities, contracts.CapabilityPlanClaude)
			cfg.Capabilities = append(cfg.Capabilities, modelCapabilities(contracts.CapabilityPlanClaude, cfg.Agents, "claude")...)
			cfg.Capabilities = append(cfg.Capabilities, contracts.CapabilityElaborateClaude)
			cfg.Capabilities = append(cfg.Capabilities, modelCapabilities(contracts.CapabilityElaborateClaude, cfg.Agents, "claude")...)
			cfg.Capabilities = append(cfg.Capabilities, contracts.CapabilityImplement)
			cfg.Capabilities = append(cfg.Capabilities, modelCapabilities(contracts.CapabilityImplement, cfg.Agents, "claude")...)
			cfg.Capabilities = append(cfg.Capabilities, featureCapabilities(cfg.Agents, "claude")...)
		}
		if cfg.CodexBin != "" {
			if _, err := exec.LookPath(cfg.CodexBin); err == nil {
				cfg.Capabilities = append(cfg.Capabilities, contracts.CapabilityReviewCodex)
				cfg.Capabilities = append(cfg.Capabilities, modelCapabilities(contracts.CapabilityReviewCodex, cfg.Agents, "codex")...)
				cfg.Capabilities = append(cfg.Capabilities, contracts.CapabilityElaborateCodex)
				cfg.Capabilities = append(cfg.Capabilities, modelCapabilities(contracts.CapabilityElaborateCodex, cfg.Agents, "codex")...)
			}
		}
	}
	api.Capabilities = cfg.Capabilities
	api.Agents = cfg.Agents
	return &Worker{cfg: cfg, api: api, hub: NewHub(), log: log}
}

// Capabilities returns what the worker announces to the server.
func (w *Worker) Capabilities() []string { return w.cfg.Capabilities }

// Hub exposes the worker output, e.g. for tests.
func (w *Worker) Hub() *Hub { return w.hub }

// Run pulls and executes actions one at a time until ctx ends. Server errors
// are retried with backoff: the worker outlives server restarts. With an
// Updater it also returns, with ErrRestartForUpdate, after updating.
func (w *Worker) Run(ctx context.Context) error {
	if w.cfg.SocketPath != "" {
		go func() {
			if err := w.hub.Serve(ctx, w.cfg.SocketPath); err != nil {
				w.log.Error("viewer socket failed", "error", err)
			}
		}()
	}
	w.hub.UpdateStatus(func(s *Status) { *s = Status{State: "esperando trabajo"} })
	backoff := w.cfg.PollInterval
	incompatible := false // the last request was refused because of the version
	u := w.cfg.Updater
	updating := false    // an update was pending in the last turn
	unconfirmed := false // the last refusal asked for an update the version check did not confirm
	if u != nil {
		u.check(ctx)
	}
	for ctx.Err() == nil {
		// Updating comes before Ready: an unassigned runner updates too.
		if u != nil {
			if u.due() {
				u.check(ctx)
			}
			if u.Pending() {
				updating, unconfirmed = true, false
				backoff = w.cfg.PollInterval
				if w.update(ctx) && ctx.Err() == nil {
					return ErrRestartForUpdate
				}
				sleep(ctx, w.cfg.PollInterval)
				continue
			}
			if updating {
				updating = false
				w.hub.UpdateStatus(func(s *Status) { s.State = "esperando trabajo" })
			}
		}
		if w.cfg.Ready != nil && !w.cfg.Ready() {
			w.hub.UpdateStatus(func(s *Status) { s.State = "sin proyecto asignado" })
			sleep(ctx, w.cfg.PollInterval)
			continue
		}
		action, err := w.api.NextAction(ctx, w.cfg.RunnerID)
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			// The server changed since the last check: ask it now. A new major
			// version is refused as incompatible, so the first of those
			// refusals asks too.
			if u != nil && (client.IsUpdateRequired(err) || client.IsVersionIncompatible(err) && !incompatible) {
				u.check(ctx)
				if u.Pending() {
					incompatible = false
					continue
				}
			}
			if u != nil && client.IsUpdateRequired(err) {
				// The version check failed or disagrees, so there is nothing to
				// install yet. Each new refusal checks again, ever less often,
				// and the streak is warned about once.
				if !unconfirmed {
					w.log.Warn("the server asks for an update that its version does not confirm: no work until it is confirmed or the server accepts this runner", "error", err)
				}
				unconfirmed, incompatible = true, false
				w.hub.UpdateStatus(func(s *Status) { s.State = "actualización requerida: no se puede confirmar la versión del servidor" })
				sleep(ctx, backoff)
				backoff = min(backoff*2, 15*time.Second)
				continue
			}
			if client.IsVersionIncompatible(err) {
				// Only replacing the runner or the server changes the answer:
				// keep polling at the normal pace and warn once, not on every
				// poll.
				if !incompatible {
					w.log.Warn("the server gives no work to this runner: incompatible version; install a runner with the same major version as the server", "error", err)
				}
				incompatible, unconfirmed = true, false
				w.hub.UpdateStatus(func(s *Status) { s.State = "versión incompatible con el servidor" })
				backoff = w.cfg.PollInterval
				sleep(ctx, w.cfg.PollInterval)
				continue
			}
			incompatible, unconfirmed = false, false
			w.log.Warn("next-action failed", "error", err, "retry_in", backoff)
			w.hub.UpdateStatus(func(s *Status) { s.State = "servidor no disponible" })
			sleep(ctx, backoff)
			backoff = min(backoff*2, 15*time.Second)
			continue
		}
		backoff = w.cfg.PollInterval
		if incompatible || unconfirmed {
			incompatible, unconfirmed = false, false
			w.hub.UpdateStatus(func(s *Status) { s.State = "esperando trabajo" })
		}
		if action == nil {
			sleep(ctx, w.cfg.PollInterval)
			continue
		}
		w.setCurrent(actionLabel(action))
		w.handle(ctx, action)
		w.setCurrent("")
	}
	w.log.Info("worker stopped")
	return nil
}

func (w *Worker) handle(ctx context.Context, action *contracts.RunnerAction) {
	log := w.log.With("work_item_id", action.ID, "attempt", action.Attempt, "task_id", action.ExecutionID, "idea_id", action.StoryID, "step", action.StepID)
	started := time.Now()
	progress := newProgress(log, w.cfg.Progress, w.cfg.ProgressInterval, time.Now)
	progress.Start("kind", action.Kind, "lease_expires_at", action.LeaseExpiresAt)
	status := "failed"
	defer func() { progress.Finish(status) }()
	// Every line of the transcript also goes to the console progress.
	newSink := func() *eventSink { return newEventSink(w.api, w.cfg.RunnerID, action, log, progress.Observe) }
	w.hub.UpdateStatus(func(s *Status) {
		s.ExecutionID, s.StepID, s.Round, s.MaxCorrections = action.ExecutionID, action.StepID, action.Round, action.MaxCorrections
		if action.StoryID != "" {
			s.ExecutionID, s.StepID = action.StoryID, action.Kind
		}
		if action.Plan != nil || action.Review != nil || action.Elaborate != nil {
			s.SessionID = ""
			if action.Plan != nil {
				s.SessionID = action.Plan.SessionID
			}
			if action.Elaborate != nil {
				s.SessionID = action.Elaborate.SessionID
			}
			s.State = "agente trabajando (" + action.Kind + ")"
			s.AgentState = "trabajando"
		} else if action.Agent != nil {
			s.SessionID = action.Agent.SessionID
			s.State = "agente trabajando"
			s.AgentState = "trabajando"
		} else if action.Integrate != nil {
			s.State = "integrando en " + action.Integrate.TargetBranch
		} else if action.SyncTarget != nil {
			s.State = "trayendo " + action.SyncTarget.Target + " a " + action.SyncTarget.StoryBranch
		} else if action.CreateTaskBranch != nil {
			s.State = "creando la rama de la Task " + action.CreateTaskBranch.TaskID
		} else if action.MergeTask != nil {
			s.State = "fusionando la Task en " + action.MergeTask.StoryBranch
		} else if action.PublishTask != nil {
			s.State = "publicando la Task en " + action.PublishTask.StoryBranch
		} else if action.IntegrationPrepare != nil {
			s.State = "preparando la integración de " + action.IntegrationPrepare.StoryBranch + " en " + action.IntegrationPrepare.Target
		} else if action.IntegrationPublish != nil {
			s.State = "publicando la integración de " + action.IntegrationPublish.StoryBranch + " en " + action.IntegrationPublish.Target
		} else if action.IntegrationCancel != nil {
			s.State = "cancelando la integración " + action.IntegrationCancel.OperationID
		} else if action.ResolveConflicts != nil {
			s.SessionID = action.ResolveConflicts.SessionID
			s.State = "resolviendo los conflictos de " + action.ResolveConflicts.StoryBranch + " en " + action.ResolveConflicts.Target
			s.AgentState = "trabajando"
		} else if action.TaskReport != nil {
			s.SessionID = action.TaskReport.SessionID
			s.State = "redactando el informe de la Task " + action.TaskReport.TaskID
			s.AgentState = "trabajando"
		} else if action.CleanupStory != nil {
			s.State = "limpiando la copia local de la historia " + action.CleanupStory.StoryID
		} else {
			s.State = "ejecutando herramienta"
			s.ToolState = "ejecutando"
			if s.AgentState != "" {
				s.AgentState = "esperando pruebas"
			}
		}
	})

	execCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	lost := make(chan struct{})
	cancelled := make(chan struct{})
	go w.keepLease(execCtx, cancel, action, lost, cancelled, log)

	var (
		output any
		err    error
		est    *contracts.TokenEstimate
	)
	switch {
	case action.Kind == "tool" && action.Tool != nil && len(action.Tool.Command) > 0:
		sink := newSink()
		out := w.runTool(execCtx, action, sink)
		sink.Close()
		output = out
		w.hub.UpdateStatus(func(s *Status) {
			s.ToolState = out.Outcome
			s.State = "herramienta terminada: " + out.Outcome
		})
		if out.Outcome == contracts.OutcomeExecutionError && out.Classification == "cancelled" {
			err = context.Canceled
		}
	case action.Kind == "agent" && action.Agent != nil:
		sink := newSink()
		var out contracts.AgentOutput
		out, err = w.runAgent(execCtx, action, sink)
		sink.Close()
		est = sink.Estimate()
		out.Estimate = est
		output = out
		if err == nil {
			w.hub.UpdateStatus(func(s *Status) {
				s.SessionID = out.SessionID
				s.AgentState = "entregado " + short(out.Commit) + ", sesión en espera"
				s.State = "entrega publicada"
			})
		} else {
			w.hub.UpdateStatus(func(s *Status) { s.AgentState = "fallo: " + err.Error() })
		}
	case action.Kind == contracts.KindPlan && action.Plan != nil:
		sink := newSink()
		var out contracts.PlanOutput
		out, err = w.runPlan(execCtx, action, sink)
		sink.Close()
		est = sink.Estimate()
		out.Metrics.Estimate = est
		output = out
		w.agentDone(err, "plan "+out.Result.Status)
	case action.Kind == contracts.KindElaborate && action.Elaborate != nil:
		sink := newSink()
		var out contracts.ElaborateOutput
		out, err = w.runElaborate(execCtx, action, sink)
		sink.Close()
		est = sink.Estimate()
		out.Metrics.Estimate = est
		output = out
		w.agentDone(err, "elaboración: verificación "+out.Result.Verification.Status)
	case action.Kind == contracts.KindReview && action.Review != nil:
		sink := newSink()
		var out contracts.ReviewOutput
		out, err = w.runReview(execCtx, action, sink)
		sink.Close()
		est = sink.Estimate()
		out.Metrics.Estimate = est
		output = out
		w.agentDone(err, fmt.Sprintf("revisión: %d hallazgos", len(out.Result.Findings)))
	case action.Kind == contracts.KindIntegrate && action.Integrate != nil:
		var out contracts.IntegrateOutput
		out, err = w.runIntegrate(execCtx, action, log)
		output = out
		w.hub.UpdateStatus(func(s *Status) {
			switch {
			case err != nil:
				s.State = "integración fallida"
			case out.Outcome == contracts.OutcomePrepared:
				s.State = "candidato de integración preparado"
			case out.Moved:
				s.State = "la base se movió durante la integración"
			default:
				s.State = "integrado (" + out.Mode + ")"
			}
		})
	case action.Kind == contracts.KindPublishTask && action.PublishTask != nil:
		var out contracts.PublishTaskOutput
		out, err = w.runPublishTask(execCtx, action, log)
		output = out
		w.hub.UpdateStatus(func(s *Status) {
			if err != nil {
				s.State = "publicación de la Task fallida"
			} else {
				s.State = "Task: " + out.Outcome
			}
		})
	case action.Kind == contracts.KindCreateTaskBranch && action.CreateTaskBranch != nil:
		var out contracts.CreateTaskBranchOutput
		out, err = w.runCreateTaskBranch(execCtx, action, log)
		output = out
		w.hub.UpdateStatus(func(s *Status) {
			if err != nil {
				s.State = "creación de la rama de la Task fallida"
			} else {
				s.State = "rama de la Task: " + out.Outcome
			}
		})
	case action.Kind == contracts.KindMergeTask && action.MergeTask != nil:
		var out contracts.MergeTaskOutput
		out, err = w.runMergeTask(execCtx, action, log)
		output = out
		w.hub.UpdateStatus(func(s *Status) {
			if err != nil {
				s.State = "fusión de la Task fallida"
			} else {
				s.State = "fusión de la Task: " + out.Outcome
			}
		})
	case action.Kind == contracts.KindSyncTarget && action.SyncTarget != nil:
		sink := newSink()
		var out contracts.SyncTargetOutput
		out, err = w.runSyncTarget(execCtx, action, log)
		transcribeSync(sink, action.SyncTarget, out, err)
		sink.Close()
		output = out
		w.hub.UpdateStatus(func(s *Status) {
			if err != nil {
				s.State = "sincronización fallida"
			} else {
				s.State = "sincronización: " + out.Outcome
			}
		})
	case action.Kind == contracts.KindIntegrationPrepare && action.IntegrationPrepare != nil:
		var out contracts.IntegrationPrepareOutput
		sink := newSink()
		out, err = w.runIntegrationPrepare(execCtx, action, log)
		transcribePrepare(sink, action.IntegrationPrepare, out, err)
		sink.Close()
		output = out
		w.hub.UpdateStatus(func(s *Status) {
			if err != nil {
				s.State = "preparación de la integración fallida"
			} else {
				s.State = "integración: " + out.Outcome
			}
		})
	case action.Kind == contracts.KindIntegrationPublish && action.IntegrationPublish != nil:
		var out contracts.IntegrationPublishOutput
		sink := newSink()
		out, err = w.runIntegrationPublish(execCtx, action, log)
		transcribePublish(sink, action.IntegrationPublish, out, err)
		if err == nil {
			progress.SetOutcome(out.Outcome, out.Reason)
		}
		sink.Close()
		output = out
		w.hub.UpdateStatus(func(s *Status) {
			if err != nil {
				s.State = "publicación de la integración fallida"
			} else {
				s.State = "integración publicada: " + out.Outcome
			}
		})
	case action.Kind == contracts.KindCleanupStory && action.CleanupStory != nil:
		var out contracts.CleanupStoryOutput
		out, err = w.runCleanupStory(execCtx, action, log)
		output = out
		w.hub.UpdateStatus(func(s *Status) {
			if err != nil {
				s.State = "limpieza de la historia fallida"
			} else {
				s.State = "historia limpiada"
			}
		})
	case action.Kind == contracts.KindIntegrationCancel && action.IntegrationCancel != nil:
		var out contracts.IntegrationCancelOutput
		sink := newSink()
		out, err = w.runIntegrationCancel(execCtx, action, log)
		transcribeCancel(sink, action.IntegrationCancel, out, err)
		sink.Close()
		output = out
		w.hub.UpdateStatus(func(s *Status) {
			if err != nil {
				s.State = "cancelación de la integración fallida"
			} else {
				s.State = "integración cancelada"
			}
		})
	case action.Kind == contracts.KindTaskReport && action.TaskReport != nil:
		sink := newSink()
		var out contracts.TaskReportOutput
		out, err = w.runTaskReport(execCtx, action, sink)
		sink.Close()
		out.Metrics.Estimate = sink.Estimate()
		output = out
		w.agentDone(err, "informe de Task")
	case action.Kind == contracts.KindResolveConflicts && action.ResolveConflicts != nil:
		sink := newSink()
		var out contracts.ResolveConflictsOutput
		out, err = w.runResolveConflicts(execCtx, action, sink)
		sink.Close()
		est = sink.Estimate()
		out.Estimate = est
		output = out
		w.agentDone(err, "resolución de conflictos: "+out.Outcome)
	case action.Kind == contracts.KindIntegrationAdopt && action.IntegrationAdopt != nil:
		var out contracts.IntegrationAdoptOutput
		sink := newSink()
		out, err = w.runIntegrationAdopt(execCtx, action, log)
		sink.Close()
		output = out
		w.hub.UpdateStatus(func(s *Status) {
			if err != nil {
				s.State = "adopción de la resolución manual fallida"
			} else {
				s.State = "resolución manual: " + out.Outcome
			}
		})
	default:
		err = &deliveryError{"unsupported_action", fmt.Sprintf("kind %q without a matching spec", action.Kind)}
	}

	select {
	case <-lost:
		log.Warn("lease lost; result discarded")
		status = "lease_lost"
		w.hub.UpdateStatus(func(s *Status) { s.State = "lease perdido" })
		return
	case <-cancelled:
		log.Info("action cancelled by the server")
		status = "cancelled"
		w.publishFailure(action, "cancelled", false, "cancelled by the user", log, nil)
		w.hub.UpdateStatus(func(s *Status) { s.State = "cancelado"; s.AgentState = "cancelado" })
		return
	default:
	}

	var dErr *deliveryError
	switch {
	case err == nil:
		status = "succeeded"
		if out, ok := output.(contracts.ToolOutput); ok {
			status = out.Outcome
		}
		raw, _ := json.Marshal(output)
		w.publishResult(action, raw, log)
	case errors.As(err, &dErr):
		status = "failed: " + dErr.kind
		log.Error("action failed", "error_kind", dErr.kind, "error", dErr.msg)
		var metrics *contracts.FailureMetrics
		var mErr *meteredError
		if errors.As(err, &mErr) {
			metrics = mErr.metrics
		}
		if est != nil {
			if metrics == nil {
				metrics = &contracts.FailureMetrics{DurationMS: time.Since(started).Milliseconds()}
			}
			metrics.Estimate = est
		}
		w.publishFailure(action, dErr.kind, false, dErr.msg, log, metrics)
	case ctx.Err() != nil:
		status = "interrupted"
		// The worker is stopping: the attempt can be retried later.
		w.publishFailure(action, "cancelled", true, "runner stopped", log, nil)
	default:
		w.publishFailure(action, "runner_error", true, err.Error(), log, nil)
	}
	w.hub.UpdateStatus(func(s *Status) { s.State = "esperando trabajo" })
}

func (w *Worker) agentDone(err error, done string) {
	w.hub.UpdateStatus(func(s *Status) {
		if err == nil {
			s.AgentState, s.State = done, "resultado publicado"
		} else {
			s.AgentState = "fallo: " + err.Error()
		}
	})
}

// keepLease renews the lease while the action runs. If the server says the
// lease is gone, the execution is cancelled and lost is closed; if it asks
// to cancel, the execution is cancelled and cancelled is closed.
func (w *Worker) keepLease(ctx context.Context, cancel context.CancelFunc, action *contracts.RunnerAction, lost, cancelled chan struct{}, log *slog.Logger) {
	interval := max(time.Until(action.LeaseExpiresAt)/3, time.Second)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		resp, err := w.api.Heartbeat(ctx, contracts.HeartbeatRequest{RunnerID: w.cfg.RunnerID, WorkItemID: action.ID, Attempt: action.Attempt})
		if err == nil && resp.Cancel {
			close(cancelled)
			cancel()
			return
		}
		var apiErr *client.APIError
		if errors.As(err, &apiErr) && apiErr.Permanent() {
			log.Error("lease lost", "code", apiErr.Code)
			close(lost)
			cancel()
			return
		}
		if err != nil && ctx.Err() == nil {
			log.Warn("heartbeat failed", "error", err)
		}
	}
}

// publishResult retries transient errors; the idempotency key makes a
// repeated publication return the original receipt.
func (w *Worker) publishResult(action *contracts.RunnerAction, output json.RawMessage, log *slog.Logger) {
	req := contracts.ResultRequest{RunnerID: w.cfg.RunnerID, WorkItemID: action.ID, Attempt: action.Attempt, InputGitCommit: action.InputGitCommit, Output: output}
	err := retry(func(ctx context.Context) error {
		receipt, err := w.api.Result(ctx, req)
		if err == nil {
			log.Info("result published", "version", receipt.ResultVersion, "replayed", receipt.Replayed)
		}
		return err
	})
	if err != nil {
		log.Error("result not published", "error", err)
		w.hub.UpdateStatus(func(s *Status) { s.State = "publicación fallida: " + err.Error() })
	}
}

func (w *Worker) publishFailure(action *contracts.RunnerAction, kind string, retryable bool, msg string, log *slog.Logger, metrics *contracts.FailureMetrics) {
	req := contracts.FailureRequest{RunnerID: w.cfg.RunnerID, WorkItemID: action.ID, Attempt: action.Attempt, ErrorKind: kind, Retryable: retryable, Message: tail(msg, 8192), Metrics: metrics}
	if err := retry(func(ctx context.Context) error { return w.api.Failure(ctx, req) }); err != nil {
		log.Error("failure not published", "error", err)
	}
	panel := PanelAgent
	if action.Kind == "tool" {
		panel = PanelTools
	}
	w.hub.Line(panel, "✖ fallo "+kind+": "+tail(msg, 2048))
}

// retry runs fn with its own timeout so a publication completes even while
// the worker is stopping. Permanent API errors are not retried.
func retry(fn func(context.Context) error) error {
	var err error
	delay := 500 * time.Millisecond
	for range 6 {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		err = fn(ctx)
		cancel()
		var apiErr *client.APIError
		if err == nil || (errors.As(err, &apiErr) && apiErr.Permanent()) {
			return err
		}
		time.Sleep(delay)
		delay *= 2
	}
	return err
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// modelCapabilities expands base into one capability per model the agent cli
// offers, so the server only hands a worker the models it can run. An agent
// without models offers its CLI default, which is the base capability itself.
func modelCapabilities(base string, agents []contracts.AgentInfo, cli string) []string {
	var out []string
	for _, a := range agents {
		if a.CLI != cli {
			continue
		}
		for _, m := range a.Models {
			out = append(out, contracts.ModelCapability(base, m))
		}
	}
	return out
}

func (w *Worker) setCurrent(execution string) {
	w.mu.Lock()
	w.current = execution
	w.mu.Unlock()
}

// Activity reports whether the worker is executing an action, and which.
func (w *Worker) Activity() (busy bool, execution string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.current != "", w.current
}

// actionLabel names an action for the registry: its task, story or item.
func actionLabel(a *contracts.RunnerAction) string {
	switch {
	case a.ExecutionID != "":
		return a.ExecutionID
	case a.StoryID != "":
		return a.StoryID
	default:
		return a.ID
	}
}

// featureCapabilities returns the enforcement capabilities the agent cli
// verified. Codex has no equivalent controls and is never asked.
func featureCapabilities(agents []contracts.AgentInfo, cli string) []string {
	var out []string
	for _, a := range agents {
		if a.CLI == cli {
			out = append(out, a.Features...)
		}
	}
	return out
}
