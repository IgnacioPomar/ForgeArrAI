package contracts

import "time"

// Runner registry: who a runner is (devcontainer, working copy, instance,
// process) and which notebook ("project") it belongs to.

// Registration statuses.
const (
	RegistrationMatched    = "matched"
	RegistrationUnassigned = "unassigned"
)

// Runner process states shown in listings. Offline is derived: the runner
// deregistered or missed three heartbeats in a row.
const (
	RunnerIdle    = "idle"
	RunnerBusy    = "busy"
	RunnerOffline = "offline"
)

// RegisterRunnerRequest announces a runner process when it starts.
type RegisterRunnerRequest struct {
	RunnerID       string              `json:"runner_id"`
	Instance       InstanceIdentity    `json:"instance"`
	DevcontainerID string              `json:"devcontainer_id"`
	WorkingCopy    WorkingCopyIdentity `json:"working_copy"`
	// Repo is nil when the runner does not run inside a git repository.
	Repo *RepoInfo `json:"repo"`
	Host HostInfo  `json:"host"`
}

type InstanceIdentity struct {
	ID   string `json:"id"`
	Role string `json:"role,omitempty"`
}

// WorkingCopyIdentity: ID is sha256(devcontainer_id + absolute git root).
type WorkingCopyIdentity struct {
	ID       string `json:"id"`
	RootPath string `json:"root_path"`
	Cwd      string `json:"cwd"`
	// RelPath is Cwd relative to RootPath ("." at the root).
	RelPath string `json:"rel_path,omitempty"`
}

// RepoInfo is what git says about the working copy. URLs carry no
// credentials. Key is the normalized remote "host/owner/repo" of the
// preferred remote (origin, else the first one); empty without remotes.
type RepoInfo struct {
	Key           string      `json:"key,omitempty"`
	Remotes       []GitRemote `json:"remotes"`
	Branch        string      `json:"branch,omitempty"`
	Commit        string      `json:"commit,omitempty"`
	ProjectName   string      `json:"project_name,omitempty"`
	DefaultBranch string      `json:"default_branch,omitempty"`
}

type GitRemote struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

type HostInfo struct {
	Hostname      string `json:"hostname"`
	OS            string `json:"os"`
	RunnerVersion string `json:"runner_version"`
}

// ProjectRef names a notebook (space) a runner works for.
type ProjectRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type RegisterRunnerResponse struct {
	Status  string      `json:"status"`
	Project *ProjectRef `json:"project"`
	// AbsorbableProjects are the notebooks without a source repository the
	// runner can be absorbed into (only when unassigned).
	AbsorbableProjects []ProjectRef `json:"absorbable_projects"`
	HeartbeatIntervalS int          `json:"heartbeat_interval_s"`
}

// RunnerPresenceRequest is the periodic heartbeat of a runner process (not
// the lease heartbeat of a work item).
type RunnerPresenceRequest struct {
	Status    string `json:"status"` // idle | busy
	Execution string `json:"task,omitempty"`
	Branch    string `json:"branch,omitempty"`
	Commit    string `json:"commit,omitempty"`
}

// RunnerPresenceResponse carries the current assignment; Changed is set when
// it differs from the previous one.
type RunnerPresenceResponse struct {
	Status             string      `json:"status"`
	Project            *ProjectRef `json:"project"`
	Changed            bool        `json:"changed,omitempty"`
	HeartbeatIntervalS int         `json:"heartbeat_interval_s"`
}

// AbsorbRunnerRequest absorbs a runner into a notebook without sources. One
// of RunnerID (a process) or InstanceID (its latest process) is required.
type AbsorbRunnerRequest struct {
	RunnerID   string `json:"runner_id,omitempty"`
	InstanceID string `json:"instance_id,omitempty"`
	// Role is the repository role the runner's remote takes in the
	// notebook (source, docs, ...); empty means source. A notebook has at
	// most one primary repository per role.
	Role string `json:"role,omitempty"`
}

type AbsorbRunnerResponse struct {
	Project ProjectRef `json:"project"`
	// SourceRepository is the repository the runner's remote added to the
	// notebook in the requested role; nil when the runner had no remote or
	// the notebook already had it (binding only).
	SourceRepository *SpaceRepositoryView `json:"source_repository,omitempty"`
	InstanceID       string               `json:"instance_id"`
}

// RunnerProcessView is a runner process in a listing.
type RunnerProcessView struct {
	ID              string      `json:"id"`
	InstanceID      string      `json:"instance_id"`
	Role            string      `json:"role,omitempty"`
	DevcontainerID  string      `json:"devcontainer_id"`
	WorkingCopyID   string      `json:"working_copy_id"`
	RootPath        string      `json:"root_path"`
	Cwd             string      `json:"cwd,omitempty"`
	Status          string      `json:"status"`
	Execution       string      `json:"task,omitempty"`
	Branch          string      `json:"branch,omitempty"`
	Commit          string      `json:"commit,omitempty"`
	Hostname        string      `json:"hostname,omitempty"`
	Version         string      `json:"version,omitempty"`
	Repo            *RepoInfo   `json:"repo,omitempty"`
	Project         *ProjectRef `json:"project,omitempty"`
	StartedAt       time.Time   `json:"started_at"`
	LastHeartbeatAt time.Time   `json:"last_heartbeat_at"`
	EndedAt         *time.Time  `json:"ended_at,omitempty"`
}

// ProjectRunners is the tree devcontainer → working copy → instance →
// runner of one notebook.
type ProjectRunners struct {
	Project       ProjectRef         `json:"project"`
	Devcontainers []DevcontainerNode `json:"devcontainers"`
}

type DevcontainerNode struct {
	ID            string            `json:"id"`
	WorkingCopies []WorkingCopyNode `json:"working_copies"`
}

type WorkingCopyNode struct {
	ID        string         `json:"id"`
	RootPath  string         `json:"root_path"`
	Hostname  string         `json:"hostname,omitempty"`
	Instances []InstanceNode `json:"instances"`
}

// InstanceNode shows the latest runner process of an instance.
type InstanceNode struct {
	ID     string            `json:"id"`
	Role   string            `json:"role,omitempty"`
	Runner RunnerProcessView `json:"runner"`
}

// RunnerList answers GET /api/v1/runners.
type RunnerList struct {
	Runners []RunnerProcessView `json:"runners"`
	// AbsorbableProjects is filled for unassigned=true.
	AbsorbableProjects []ProjectRef `json:"absorbable_projects,omitempty"`
}

// Preferred returns the remote "origin", else the first one; nil without
// remotes.
func (r *RepoInfo) Preferred() *GitRemote {
	if r == nil {
		return nil
	}
	for i := range r.Remotes {
		if r.Remotes[i].Name == "origin" {
			return &r.Remotes[i]
		}
	}
	if len(r.Remotes) > 0 {
		return &r.Remotes[0]
	}
	return nil
}
