package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"runtime"
	"strings"
	"text/tabwriter"
	"time"

	"dor/internal/identity"
	"dor/pkg/client"
	"dor/pkg/contracts"
)

func logIdentity(log *slog.Logger, id *identity.Identity) {
	attrs := []any{
		"runner_id", id.RunnerID, "instance_id", id.Instance.InstanceID, "role", id.Instance.Role,
		"devcontainer_id", id.Devcontainer.ID, "devcontainer_source", id.Devcontainer.Source,
		"working_copy_id", id.WorkingCopyID, "root", id.Root(),
	}
	if r := id.Git.Repo; r != nil {
		attrs = append(attrs, "repo", r.Key, "branch", r.Branch, "project_name", r.ProjectName)
	} else {
		attrs = append(attrs, "repo", "(none)")
	}
	log.Info("runner identity", attrs...)
}

// whoami is the identity seen from outside a runner: the runner id lives only
// in the memory of the runner, so it comes from the lock of each instance.
type whoami struct {
	DevcontainerID     string                   `json:"devcontainer_id"`
	DevcontainerSource string                   `json:"devcontainer_source"`
	DevcontainerFile   string                   `json:"devcontainer_file,omitempty"`
	WorkingCopyID      string                   `json:"working_copy_id"`
	RootPath           string                   `json:"root_path"`
	Cwd                string                   `json:"cwd"`
	Repo               *contracts.RepoInfo      `json:"repo"`
	Host               contracts.HostInfo       `json:"host"`
	Instances          []identity.InstanceState `json:"instances"`
}

func resolveWhoami(ctx context.Context, dir string) (whoami, error) {
	g, err := identity.DetectGit(ctx, dir)
	if err != nil {
		return whoami{}, err
	}
	dev, err := identity.ResolveDevcontainer(identity.DefaultDevcontainerPaths())
	if err != nil {
		return whoami{}, err
	}
	root := g.Root
	if root == "" {
		root = g.Cwd
	}
	insts, err := identity.ListInstances(root)
	if err != nil {
		return whoami{}, err
	}
	host, _ := os.Hostname()
	return whoami{
		DevcontainerID: dev.ID, DevcontainerSource: dev.Source, DevcontainerFile: dev.Path,
		WorkingCopyID: identity.WorkingCopyID(dev.ID, root), RootPath: root, Cwd: g.Cwd, Repo: g.Repo,
		Host:      contracts.HostInfo{Hostname: host, OS: runtime.GOOS, RunnerVersion: version},
		Instances: insts,
	}, nil
}

func runWhoami(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("whoami", flag.ExitOnError)
	dir := fs.String("dir", ".", "directory inside the working copy")
	asJSON := fs.Bool("json", false, "print JSON")
	_ = fs.Parse(args)
	w, err := resolveWhoami(ctx, *dir)
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(os.Stdout, w)
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	source := w.DevcontainerSource
	if w.DevcontainerFile != "" {
		source += " " + w.DevcontainerFile
	}
	fmt.Fprintf(tw, "devcontainer\t%s\t(%s)\n", w.DevcontainerID, source)
	fmt.Fprintf(tw, "working copy\t%s\t%s\n", w.WorkingCopyID, w.RootPath)
	if w.Repo != nil {
		key := w.Repo.Key
		if key == "" {
			key = "(no remote)"
		}
		fmt.Fprintf(tw, "repo\t%s\t%s @ %s\n", key, w.Repo.Branch, short(w.Repo.Commit))
		fmt.Fprintf(tw, "project name\t%s\t\n", w.Repo.ProjectName)
		for _, r := range w.Repo.Remotes {
			fmt.Fprintf(tw, "remote\t%s\t%s\n", r.Name, r.URL)
		}
	} else {
		fmt.Fprintf(tw, "repo\t(not a git repository)\t\n")
	}
	fmt.Fprintf(tw, "host\t%s\t%s, runner %s\n", w.Host.Hostname, w.Host.OS, w.Host.RunnerVersion)
	if err := tw.Flush(); err != nil {
		return err
	}
	return printInstances(os.Stdout, w.Instances)
}

func short(commit string) string {
	if len(commit) > 12 {
		return commit[:12]
	}
	return commit
}

func printInstances(out io.Writer, insts []identity.InstanceState) error {
	if len(insts) == 0 {
		fmt.Fprintln(out, "no instances in this working copy")
		return nil
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "INSTANCE\tROLE\tSTATE\tRUNNER\tPID\tSINCE")
	for _, i := range insts {
		role := i.Role
		if role == "" {
			role = "-"
		}
		state, runnerID, pid, since := "free", "-", "-", "-"
		if i.Locked {
			state = "locked"
			if h := i.Holder; h != nil {
				runnerID, pid, since = h.RunnerID, fmt.Sprint(h.PID), h.StartedAt.Local().Format(time.DateTime)
			}
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", i.InstanceID, role, state, runnerID, pid, since)
	}
	return tw.Flush()
}

func runInstances(args []string) error {
	fs := flag.NewFlagSet("instances", flag.ExitOnError)
	dir := fs.String("dir", ".", "directory inside the working copy")
	asJSON := fs.Bool("json", false, "print JSON")
	_ = fs.Parse(args)
	g, err := identity.DetectGit(context.Background(), *dir)
	if err != nil {
		return err
	}
	root := g.Root
	if root == "" {
		root = g.Cwd
	}
	insts, err := identity.ListInstances(root)
	if err != nil {
		return err
	}
	if *asJSON {
		if insts == nil {
			insts = []identity.InstanceState{}
		}
		return printJSON(os.Stdout, insts)
	}
	return printInstances(os.Stdout, insts)
}

// runAttach absorbs a runner of this working copy into a notebook without
// sources: the live runner of --instance, or the only instance with a live
// runner, or the only instance.
func runAttach(ctx context.Context, args []string) error {
	var project string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		project, args = args[0], args[1:]
	}
	fs := flag.NewFlagSet("attach", flag.ExitOnError)
	serverURL := fs.String("server", envOr("CLIENT_API_URL", "http://localhost:8080"), "control plane URL (env CLIENT_API_URL)")
	apiToken := fs.String("api-token", os.Getenv("FORGE_API_TOKEN"), "bearer token of the user API (env FORGE_API_TOKEN)")
	instanceID := fs.String("instance", os.Getenv(identity.EnvInstanceID), "instance to attach (default: the one with a live runner)")
	role := fs.String("role", "source", "repository role of the runner remote in the notebook (source, docs, specs, infra, design, other)")
	dir := fs.String("dir", ".", "directory inside the working copy")
	_ = fs.Parse(args)
	if project == "" && fs.NArg() > 0 {
		project = fs.Arg(0)
	}
	if project == "" {
		return fmt.Errorf("usage: runner attach PROJECT_ID [--instance UUID]")
	}
	w, err := resolveWhoami(ctx, *dir)
	if err != nil {
		return err
	}
	req, err := attachTarget(w.Instances, *instanceID)
	if err != nil {
		return err
	}
	req.Role = *role
	api, err := client.NewAPI(*serverURL, &http.Client{Timeout: 30 * time.Second})
	if err != nil {
		return err
	}
	resp, err := api.WithToken(*apiToken).AbsorbRunner(ctx, project, req)
	if err != nil {
		return err
	}
	fmt.Printf("instance %s attached to %q (%s)\n", resp.InstanceID, resp.Project.Name, resp.Project.ID)
	if resp.SourceRepository != nil {
		fmt.Printf("%s repository of the notebook: %s (%s)\n", resp.SourceRepository.Role, resp.SourceRepository.URL, resp.SourceRepository.DefaultBranch)
	} else {
		fmt.Println("the runner has no remote: only the instance was bound")
	}
	fmt.Println("the runner takes work after its next heartbeat")
	return nil
}

func attachTarget(insts []identity.InstanceState, explicit string) (contracts.AbsorbRunnerRequest, error) {
	pick := func(i identity.InstanceState) contracts.AbsorbRunnerRequest {
		if i.Holder != nil && i.Holder.RunnerID != "" {
			return contracts.AbsorbRunnerRequest{RunnerID: i.Holder.RunnerID}
		}
		return contracts.AbsorbRunnerRequest{InstanceID: i.InstanceID}
	}
	if explicit != "" {
		for _, i := range insts {
			if strings.EqualFold(i.InstanceID, explicit) {
				return pick(i), nil
			}
		}
		return contracts.AbsorbRunnerRequest{InstanceID: strings.ToLower(explicit)}, nil
	}
	var live []identity.InstanceState
	for _, i := range insts {
		if i.Locked {
			live = append(live, i)
		}
	}
	switch {
	case len(live) == 1:
		return pick(live[0]), nil
	case len(live) == 0 && len(insts) == 1:
		return pick(insts[0]), nil
	case len(insts) == 0:
		return contracts.AbsorbRunnerRequest{}, fmt.Errorf("no runner instance in this working copy: start a runner first")
	default:
		var ids []string
		for _, i := range insts {
			ids = append(ids, i.InstanceID)
		}
		return contracts.AbsorbRunnerRequest{}, fmt.Errorf("several instances, choose one with --instance: %s", strings.Join(ids, ", "))
	}
}

// runDevcontainerID prints the devcontainer UUID, creating it if needed. Run
// as root (installer, login) it creates /etc/forgearrai/devcontainer.uuid.
func runDevcontainerID() error {
	dev, err := identity.ResolveDevcontainer(identity.DefaultDevcontainerPaths())
	if err != nil {
		return err
	}
	fmt.Println(dev.ID)
	if dev.Path != "" {
		fmt.Fprintf(os.Stderr, "%s (%s)\n", dev.Path, dev.Source)
	}
	return nil
}

func printJSON(out io.Writer, v any) error {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
