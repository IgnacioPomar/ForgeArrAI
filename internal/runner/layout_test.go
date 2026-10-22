package runner

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLayoutUsesTheNewNamesForWhatIsNew(t *testing.T) {
	wd := t.TempDir()
	assert.Equal(t, filepath.Join(wd, "stories", "I-1"), storyDir(wd, "I-1"))
	assert.Equal(t, filepath.Join(wd, "executions", "T-1"), executionDir(wd, "T-1"))
	assert.Equal(t, filepath.Join(wd, "executions", "T-1", "tasks", "2"), taskDir(wd, "T-1", 2))
}

// What an older runner created is used where it is, so that an execution in
// flight is never moved, and the cleanup looks in both places.
func TestLayoutKeepsWhatAnOlderRunnerCreated(t *testing.T) {
	wd := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(wd, "ideas", "I-1"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(wd, "tasks", "T-1", "units", "1"), 0o755))

	assert.Equal(t, filepath.Join(wd, "ideas", "I-1"), storyDir(wd, "I-1"))
	assert.Equal(t, filepath.Join(wd, "tasks", "T-1"), executionDir(wd, "T-1"))
	assert.Equal(t, filepath.Join(wd, "tasks", "T-1", "units", "1"), taskDir(wd, "T-1", 1))
	assert.Equal(t, filepath.Join(wd, "stories", "I-2"), storyDir(wd, "I-2"), "another story is new")
	assert.Equal(t, filepath.Join(wd, "executions", "T-2", "tasks", "1"), taskDir(wd, "T-2", 1), "another execution is new")

	assert.Equal(t, []string{filepath.Join(wd, "stories", "I-1"), filepath.Join(wd, "ideas", "I-1")}, storyDirs(wd, "I-1"))
	assert.Equal(t, []string{filepath.Join(wd, "executions", "T-1"), filepath.Join(wd, "tasks", "T-1")}, executionDirs(wd, "T-1"))

	// Once the new directory exists, it wins.
	require.NoError(t, os.MkdirAll(filepath.Join(wd, "stories", "I-1"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(wd, "executions", "T-1"), 0o755))
	assert.Equal(t, filepath.Join(wd, "stories", "I-1"), storyDir(wd, "I-1"))
	assert.Equal(t, filepath.Join(wd, "executions", "T-1", "tasks", "1"), taskDir(wd, "T-1", 1))
}
