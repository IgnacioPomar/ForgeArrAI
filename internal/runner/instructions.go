package runner

import (
	"fmt"
	"os"
	"path/filepath"

	"dor/pkg/contracts"
)

// maxSystemPromptArg keeps the instructions under the limit of one argument of
// a command (128 KiB on Linux).
const maxSystemPromptArg = 100_000

// instructionsPath is <workdir>/stories/<story>/instructions/<task>.md,
// outside every worktree. An execution without a story keeps it in its own
// directory, and one without Tasks names it "execution".
func instructionsPath(workdir, executionID string, in *contracts.AgentInstructions) (string, error) {
	name := in.TaskID
	if name == "" {
		name = "execution"
	}
	for _, part := range []string{name, in.StoryID} {
		if part != "" && (part != filepath.Base(part) || part == "." || part == "..") {
			return "", fmt.Errorf("invalid name %q in the instructions", part)
		}
	}
	root := executionDir(workdir, executionID)
	if in.StoryID != "" {
		root = storyDir(workdir, in.StoryID)
	}
	return filepath.Join(root, "instructions", name+".md"), nil
}

// writeInstructions writes the instructions file of the step and returns what
// is appended to the system prompt of the CLI: its text, or an order to read
// it when it does not fit in an argument.
func writeInstructions(workdir, executionID string, in *contracts.AgentInstructions) (path, system string, err error) {
	if path, err = instructionsPath(workdir, executionID, in); err != nil {
		return "", "", err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", "", err
	}
	text := in.Render()
	if err = os.WriteFile(path, []byte(text), 0o644); err != nil {
		return "", "", err
	}
	if len(text) > maxSystemPromptArg {
		text = "Before anything else, read the whole file " + path + " and follow it: it holds the instructions for this task."
	}
	return path, text, nil
}
