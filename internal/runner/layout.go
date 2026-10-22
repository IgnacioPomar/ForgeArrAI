package runner

import (
	"os"
	"path/filepath"
	"strconv"
)

// The directories of the runner use the agile vocabulary: the checkout of the
// planning of a story is <workdir>/stories/<story>, and everything an
// execution keeps is under <workdir>/executions/<execution>, the worktree of
// each task in tasks/<n>. What an older runner created stays where it is
// (<workdir>/ideas/<idea>, <workdir>/tasks/<execution> with units/<n>): a
// directory that exists in the old place is used there, so that an execution
// in flight is never moved, and only a new one is created in the new.

func isDir(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}

// storyDir is the planning directory of a story.
func storyDir(workdir, storyID string) string {
	cur := filepath.Join(workdir, "stories", storyID)
	if old := filepath.Join(workdir, "ideas", storyID); !isDir(cur) && isDir(old) {
		return old
	}
	return cur
}

// storyDirs are the planning directories a story may have, the current one
// first, for the cleanup.
func storyDirs(workdir, storyID string) []string {
	return []string{filepath.Join(workdir, "stories", storyID), filepath.Join(workdir, "ideas", storyID)}
}

// executionDirs are the directories an execution may have, the current one
// first, for the cleanup.
func executionDirs(workdir, executionID string) []string {
	return []string{filepath.Join(workdir, "executions", executionID), filepath.Join(workdir, "tasks", executionID)}
}

// legacyExecutionDir reports whether the directory of the execution is the
// old one (tasks/<execution>, with units/<n>).
func legacyExecutionDir(workdir, executionID string) bool {
	return !isDir(filepath.Join(workdir, "executions", executionID)) && isDir(filepath.Join(workdir, "tasks", executionID))
}

// executionDir is the directory of an execution.
func executionDir(workdir, executionID string) string {
	if legacyExecutionDir(workdir, executionID) {
		return filepath.Join(workdir, "tasks", executionID)
	}
	return filepath.Join(workdir, "executions", executionID)
}

// taskDir is the directory of the task number index (1-based) of an
// execution: its worktree, and the detached one of its publication.
func taskDir(workdir, executionID string, index int) string {
	sub := "tasks"
	if legacyExecutionDir(workdir, executionID) {
		sub = "units"
	}
	return filepath.Join(executionDir(workdir, executionID), sub, strconv.Itoa(index))
}
