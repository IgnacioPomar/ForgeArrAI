package runner

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"dor/internal/identity"
	"dor/pkg/client"
	"dor/pkg/contracts"
)

// Presence keeps the runner process registered: it registers at start,
// sends a heartbeat every interval the server asks for, registers again if
// the server forgot it and deregisters when the runner stops. It knows the
// project the runner works for; an unassigned runner stays connected and
// visible but takes no work until it is absorbed.
type Presence struct {
	api *client.Runner
	id  *identity.Identity
	log *slog.Logger
	// ServerURL is shown in the hint printed while unassigned.
	ServerURL string
	// RequireProject gates work on being assigned to a project. Without it
	// an unassigned runner takes work like before the registry existed.
	RequireProject bool
	// Activity reports what the worker is doing; nil means always idle.
	Activity func() (busy bool, execution string)
	// UpdatePending reports that the runner must update before it takes more
	// work; nil means never.
	UpdatePending func() bool

	mu         sync.Mutex
	registered bool
	// legacy: the server has no registry (older server or no database).
	legacy   bool
	status   string
	project  *contracts.ProjectRef
	interval time.Duration
}

func NewPresence(api *client.Runner, id *identity.Identity, log *slog.Logger) *Presence {
	return &Presence{api: api, id: id, log: log, interval: 30 * time.Second, RequireProject: true}
}

// Ready reports whether the worker may claim work.
func (p *Presence) Ready() bool {
	if p.UpdatePending != nil && p.UpdatePending() {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	switch {
	case p.legacy || !p.RequireProject:
		return true
	case !p.registered:
		return false
	default:
		return p.status == contracts.RegistrationMatched
	}
}

// Project returns the current assignment (nil when unassigned).
func (p *Presence) Project() *contracts.ProjectRef {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.project
}

// noRegistry reports whether the server lacks the registry endpoints.
func noRegistry(err error) bool {
	var apiErr *client.APIError
	return errors.As(err, &apiErr) && (apiErr.Status == http.StatusNotFound || apiErr.Status == http.StatusNotImplemented) && apiErr.Code != "not_found"
}

func isCode(err error, status int, code string) bool {
	var apiErr *client.APIError
	return errors.As(err, &apiErr) && apiErr.Status == status && (code == "" || apiErr.Code == code)
}

// Register registers the process. When the server reports the instance
// alive in another working copy (a copied .forgearr/), the runner takes a
// new instance and registers again.
func (p *Presence) Register(ctx context.Context) error {
	for attempt := 0; ; attempt++ {
		resp, err := p.api.Register(ctx, p.id.RegisterRequest())
		if isCode(err, http.StatusConflict, "instance_conflict") && attempt == 0 {
			old := p.id.Instance.InstanceID
			if rerr := p.id.RenewInstance(ctx); rerr != nil {
				return rerr
			}
			p.log.Warn("instance alive in another working copy: took a new one", "old_instance_id", old, "instance_id", p.id.Instance.InstanceID)
			continue
		}
		if noRegistry(err) {
			p.mu.Lock()
			p.legacy = true
			p.mu.Unlock()
			p.log.Warn("the server has no runner registry: working without project assignment", "error", err)
			return nil
		}
		if err != nil {
			return err
		}
		p.apply(resp.Status, resp.Project, resp.HeartbeatIntervalS, true)
		if resp.Status == contracts.RegistrationUnassigned {
			p.hint(resp.AbsorbableProjects)
		}
		return nil
	}
}

func (p *Presence) apply(status string, project *contracts.ProjectRef, intervalS int, logIt bool) {
	p.mu.Lock()
	changed := !p.registered || p.status != status || !sameProject(p.project, project)
	p.registered, p.legacy, p.status, p.project = true, false, status, project
	if intervalS > 0 {
		p.interval = time.Duration(intervalS) * time.Second
	}
	p.mu.Unlock()
	if !changed && !logIt {
		return
	}
	if project != nil {
		p.log.Info("runner assigned", "runner_id", p.id.RunnerID, "instance_id", p.id.Instance.InstanceID, "project_id", project.ID, "project", project.Name)
	} else {
		p.log.Warn("runner unassigned: it takes no work until it is absorbed into a project", "runner_id", p.id.RunnerID, "instance_id", p.id.Instance.InstanceID)
	}
}

func sameProject(a, b *contracts.ProjectRef) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.ID == b.ID
}

// hint tells the user how to assign an unassigned runner.
func (p *Presence) hint(projects []contracts.ProjectRef) {
	names := make([]string, 0, len(projects))
	for _, pr := range projects {
		names = append(names, pr.Name+" ("+pr.ID+")")
	}
	p.log.Warn("assign this runner from the web UI or the CLI",
		"url", strings.TrimRight(p.ServerURL, "/")+"/runners",
		"command", "runner attach <project-id> --instance "+p.id.Instance.InstanceID,
		"absorbable_projects", strings.Join(names, ", "))
}

// Run sends heartbeats until ctx ends, registering again when needed.
func (p *Presence) Run(ctx context.Context) {
	for {
		p.mu.Lock()
		interval, registered, legacy := p.interval, p.registered, p.legacy
		p.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
		if legacy {
			continue
		}
		if !registered {
			if err := p.Register(ctx); err != nil && ctx.Err() == nil {
				p.log.Warn("runner registration failed", "error", err)
			}
			continue
		}
		p.beat(ctx)
	}
}

func (p *Presence) beat(ctx context.Context) {
	req := contracts.RunnerPresenceRequest{Status: contracts.RunnerIdle}
	if p.Activity != nil {
		if busy, execution := p.Activity(); busy {
			req.Status, req.Execution = contracts.RunnerBusy, execution
		}
	}
	req.Branch, req.Commit = p.id.RefreshGit(ctx)
	resp, err := p.api.Presence(ctx, p.id.RunnerID, req)
	switch {
	case isCode(err, http.StatusNotFound, "not_found"):
		p.log.Warn("the server forgot this runner: registering again")
		p.mu.Lock()
		p.registered = false
		p.mu.Unlock()
		if err := p.Register(ctx); err != nil && ctx.Err() == nil {
			p.log.Warn("runner registration failed", "error", err)
		}
	case err != nil:
		if ctx.Err() == nil {
			p.log.Warn("runner heartbeat failed", "error", err)
		}
	default:
		p.apply(resp.Status, resp.Project, resp.HeartbeatIntervalS, resp.Changed)
	}
}

// Deregister tells the server the runner stops (SIGTERM/SIGINT).
func (p *Presence) Deregister(ctx context.Context) {
	p.mu.Lock()
	registered := p.registered
	p.mu.Unlock()
	if !registered {
		return
	}
	if err := p.api.Deregister(ctx, p.id.RunnerID); err != nil {
		p.log.Warn("runner deregistration failed", "error", err)
	}
}
