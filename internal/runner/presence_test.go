package runner

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"dor/internal/identity"
	"dor/pkg/client"
	"dor/pkg/contracts"
)

func presenceIdentity(t *testing.T) *identity.Identity {
	t.Helper()
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	id, err := identity.Resolve(context.Background(), identity.Options{
		Dir: dir, Devcontainer: &identity.DevcontainerPaths{System: filepath.Join(t.TempDir(), "dc.uuid")},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = id.Close() })
	return id
}

type fakeRegistry struct {
	mu          sync.Mutex
	registers   []contracts.RegisterRunnerRequest
	conflicts   int // instance_conflict answers left
	project     *contracts.ProjectRef
	beats       []contracts.RunnerPresenceRequest
	deregisters int
}

func (f *fakeRegistry) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.URL.Path == "/runner/v1/runners/register":
		var req contracts.RegisterRunnerRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		f.registers = append(f.registers, req)
		if f.conflicts > 0 {
			f.conflicts--
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(contracts.ErrorResponse{Code: "instance_conflict"})
			return
		}
		status := contracts.RegistrationUnassigned
		if f.project != nil {
			status = contracts.RegistrationMatched
		}
		_ = json.NewEncoder(w).Encode(contracts.RegisterRunnerResponse{Status: status, Project: f.project, HeartbeatIntervalS: 1,
			AbsorbableProjects: []contracts.ProjectRef{{ID: "p1", Name: "Empty"}}})
	case strings.HasSuffix(r.URL.Path, "/heartbeat"):
		var req contracts.RunnerPresenceRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		f.beats = append(f.beats, req)
		status := contracts.RegistrationUnassigned
		if f.project != nil {
			status = contracts.RegistrationMatched
		}
		_ = json.NewEncoder(w).Encode(contracts.RunnerPresenceResponse{Status: status, Project: f.project, Changed: true, HeartbeatIntervalS: 1})
	case strings.HasSuffix(r.URL.Path, "/deregister"):
		f.deregisters++
		w.WriteHeader(http.StatusNoContent)
	default:
		http.NotFound(w, r)
	}
}

func newPresence(t *testing.T, h http.Handler, id *identity.Identity) *Presence {
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	api, err := client.NewRunner(srv.URL, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	return NewPresence(api, id, slog.New(slog.DiscardHandler))
}

func TestPresenceUnassignedThenAbsorbed(t *testing.T) {
	ctx := context.Background()
	id := presenceIdentity(t)
	fake := &fakeRegistry{}
	p := newPresence(t, fake, id)
	p.Activity = func() (bool, string) { return true, "T-1" }
	if err := p.Register(ctx); err != nil {
		t.Fatal(err)
	}
	if p.Ready() {
		t.Fatal("an unassigned runner must not take work")
	}
	fake.mu.Lock()
	fake.project = &contracts.ProjectRef{ID: "p1", Name: "Empty"}
	fake.mu.Unlock()
	p.beat(ctx)
	if !p.Ready() || p.Project() == nil || p.Project().ID != "p1" {
		t.Fatalf("absorbed runner not ready: %+v", p.Project())
	}
	if b := fake.beats[0]; b.Status != "busy" || b.Execution != "T-1" {
		t.Fatalf("heartbeat %+v", b)
	}
	p.Deregister(ctx)
	if fake.deregisters != 1 {
		t.Fatal("not deregistered")
	}
	r := fake.registers[0]
	if r.RunnerID != id.RunnerID || r.Instance.ID != id.Instance.InstanceID || r.DevcontainerID != id.Devcontainer.ID || r.WorkingCopy.ID != id.WorkingCopyID {
		t.Fatalf("register request %+v", r)
	}
}

func TestPresenceInstanceConflictRenewsInstance(t *testing.T) {
	id := presenceIdentity(t)
	fake := &fakeRegistry{conflicts: 1, project: &contracts.ProjectRef{ID: "p1"}}
	p := newPresence(t, fake, id)
	old := id.Instance.InstanceID
	if err := p.Register(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(fake.registers) != 2 || fake.registers[1].Instance.ID == old || id.Instance.InstanceID == old {
		t.Fatalf("instance not renewed: %+v", fake.registers)
	}
	if !p.Ready() {
		t.Fatal("matched runner not ready")
	}
}

func TestPresenceWithoutRegistry(t *testing.T) {
	id := presenceIdentity(t)
	p := newPresence(t, http.NotFoundHandler(), id)
	if err := p.Register(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !p.Ready() {
		t.Fatal("a server without registry keeps the previous behaviour")
	}
}

func TestPresenceNotRequired(t *testing.T) {
	id := presenceIdentity(t)
	p := newPresence(t, &fakeRegistry{}, id)
	p.RequireProject = false
	if err := p.Register(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !p.Ready() {
		t.Fatal("RequireProject=false takes work while unassigned")
	}
}
