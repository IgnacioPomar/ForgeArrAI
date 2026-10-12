package identity

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"dor/internal/uuid"
)

// EnvDevcontainerID overrides the devcontainer UUID (tests, special setups).
const EnvDevcontainerID = "FORGEARRAI_DEVCONTAINER_ID"

// SystemDevcontainerFile is preferred: /etc belongs to the container, so it
// is not shared through a bind-mounted $HOME. /etc/machine-id is not used:
// it usually comes from the image and repeats across containers.
const SystemDevcontainerFile = "/etc/forgearrai/devcontainer.uuid"

// HomeDevcontainerFile is the fallback when /etc is not writable.
func HomeDevcontainerFile(home string) string {
	return filepath.Join(home, ".forgearrai", "devcontainer.uuid")
}

// Devcontainer sources reported by ResolveDevcontainer.
const (
	SourceEnv     = "env"
	SourceSystem  = "system"
	SourceHome    = "home"
	SourceCreated = "created"
)

// DevcontainerID is a resolved devcontainer UUID and where it came from.
type DevcontainerID struct {
	ID     string
	Path   string // file holding it ("" for the environment variable)
	Source string // env | system | home, or created when this call wrote it
}

// DevcontainerPaths are the inputs of the resolution; DefaultDevcontainerPaths
// reads them from the environment.
type DevcontainerPaths struct {
	Env    string // value of FORGEARRAI_DEVCONTAINER_ID
	System string // "" disables the system file
	Home   string // "" disables the home file
}

func DefaultDevcontainerPaths() DevcontainerPaths {
	p := DevcontainerPaths{Env: os.Getenv(EnvDevcontainerID), System: SystemDevcontainerFile}
	if home, err := os.UserHomeDir(); err == nil {
		p.Home = HomeDevcontainerFile(home)
	}
	return p
}

// ResolveDevcontainer returns the devcontainer UUID: the environment
// variable, else the system file, else the home file; if neither exists it
// creates one in the first writable location (system 0644, home 0600).
// Creation is atomic: when another agent wins the race its value is used.
func ResolveDevcontainer(p DevcontainerPaths) (DevcontainerID, error) {
	if v := strings.TrimSpace(p.Env); v != "" {
		if !uuid.Valid(v) {
			return DevcontainerID{}, fmt.Errorf("%s is not a UUID: %q", EnvDevcontainerID, v)
		}
		return DevcontainerID{ID: strings.ToLower(v), Source: SourceEnv}, nil
	}
	type candidate struct {
		path, source string
		dirMode      fs.FileMode
		fileMode     fs.FileMode
	}
	var cands []candidate
	if p.System != "" {
		cands = append(cands, candidate{p.System, SourceSystem, 0o755, 0o644})
	}
	if p.Home != "" {
		cands = append(cands, candidate{p.Home, SourceHome, 0o700, 0o600})
	}
	if len(cands) == 0 {
		return DevcontainerID{}, errors.New("no location for the devcontainer UUID")
	}
	for _, c := range cands {
		id, err := readUUIDFile(c.path)
		if err == nil {
			return DevcontainerID{ID: id, Path: c.path, Source: c.source}, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return DevcontainerID{}, err
		}
	}
	var errs []error
	for _, c := range cands {
		id, created, err := createUUIDFile(c.path, c.dirMode, c.fileMode)
		if err != nil {
			// No permission in /etc: fall back to $HOME silently.
			errs = append(errs, err)
			continue
		}
		src := c.source
		if created {
			src = SourceCreated
		}
		return DevcontainerID{ID: id, Path: c.path, Source: src}, nil
	}
	return DevcontainerID{}, fmt.Errorf("cannot create the devcontainer UUID: %w", errors.Join(errs...))
}

func readUUIDFile(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	v := strings.TrimSpace(string(b))
	if !uuid.Valid(v) {
		return "", fmt.Errorf("%s does not hold a UUID", path)
	}
	return strings.ToLower(v), nil
}

// createUUIDFile writes a new UUIDv7 to a temporary file and links it to
// path: link fails if path exists (like O_EXCL), so exactly one creator wins
// and the others read its value. created reports whether this call won.
func createUUIDFile(path string, dirMode, fileMode fs.FileMode) (id string, created bool, err error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return "", false, err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*")
	if err != nil {
		return "", false, err
	}
	defer os.Remove(tmp.Name())
	id = uuid.NewV7()
	_, err = tmp.WriteString(id + "\n")
	if err == nil {
		err = tmp.Chmod(fileMode)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", false, err
	}
	if err := os.Link(tmp.Name(), path); err != nil {
		if errors.Is(err, fs.ErrExist) {
			existing, rerr := readUUIDFile(path)
			return existing, false, rerr
		}
		return "", false, err
	}
	return id, true, nil
}
