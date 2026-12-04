package server_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/server"
	"dor/pkg/client"
	"dor/pkg/contracts"
)

const (
	versionPath  = "/runner/v1/version"
	downloadPath = "/runner/v1/runner-binary/linux/amd64"
)

func binaryHandler(version, dir, token string) http.Handler {
	return server.NewHandler(server.Deps{ServerVersion: version, RunnerDir: dir, RunnerToken: token, NewRequestID: func() string { return "req-1" }})
}

// runnerDir returns a directory holding a runner binary with content.
func runnerDir(t *testing.T, content []byte) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "runner-linux-amd64"), content, 0o755))
	return dir
}

func sha(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func getVersion(t *testing.T, h http.Handler) contracts.ServerVersionResponse {
	t.Helper()
	rec := do(t, h, http.MethodGet, versionPath, "", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var out contracts.ServerVersionResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out
}

func TestServerVersionWithoutBinary(t *testing.T) {
	asDirectory := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(asDirectory, "runner-linux-amd64"), 0o755))
	for name, dir := range map[string]string{"no dir": "", "empty dir": t.TempDir(), "missing dir": "/nonexistent/forge", "not a file": asDirectory} {
		t.Run(name, func(t *testing.T) {
			h := binaryHandler("dev", dir, "")
			rec := do(t, h, http.MethodGet, versionPath, "", nil)
			assert.Equal(t, http.StatusOK, rec.Code)
			assert.JSONEq(t, `{"version":"dev","major":null,"runners":[]}`, rec.Body.String())
			assertError(t, do(t, h, http.MethodGet, downloadPath, "", nil), http.StatusNotFound, "runner_binary_not_found")
		})
	}
}

func TestServerVersionWithBinary(t *testing.T) {
	content := []byte("\x7fELF\x00runner")
	h := binaryHandler("2.3.20261204-SNAPSHOT+0a1b2c3d", runnerDir(t, content), "")
	major := 2
	assert.Equal(t, contracts.ServerVersionResponse{
		Version: "2.3.20261204-SNAPSHOT+0a1b2c3d",
		Major:   &major,
		Runners: []contracts.RunnerBinary{{OS: "linux", Arch: "amd64", SHA256: sha(content), Size: int64(len(content)), Path: downloadPath}},
	}, getVersion(t, h))
}

func TestDownloadRunnerBinary(t *testing.T) {
	content := bytes.Repeat([]byte{0, 1, 2, 0xff}, 100_000)
	h := binaryHandler("dev", runnerDir(t, content), "")
	for range 2 { // the second one uses the cached checksum
		rec := do(t, h, http.MethodGet, downloadPath, "", nil)
		require.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, "application/octet-stream", rec.Header().Get("Content-Type"))
		assert.Equal(t, strconv.Itoa(len(content)), rec.Header().Get("Content-Length"))
		assert.Equal(t, sha(content), rec.Header().Get("X-Checksum-Sha256"))
		assert.True(t, bytes.Equal(content, rec.Body.Bytes()), "body differs from the file")
	}
	for _, platform := range []string{"darwin/amd64", "linux/arm64", "windows/386"} {
		assertError(t, do(t, h, http.MethodGet, "/runner/v1/runner-binary/"+platform, "", nil), http.StatusNotFound, "runner_binary_not_found")
	}
}

// A binary that appears or is replaced while the server runs is never served
// with the checksum of another one.
func TestRunnerBinaryReplaced(t *testing.T) {
	dir := t.TempDir()
	h := binaryHandler("dev", dir, "")
	assert.Empty(t, getVersion(t, h).Runners)
	for _, content := range []string{"first", "second one"} {
		tmp := filepath.Join(dir, "new")
		require.NoError(t, os.WriteFile(tmp, []byte(content), 0o755))
		require.NoError(t, os.Rename(tmp, filepath.Join(dir, "runner-linux-amd64")))
		runners := getVersion(t, h).Runners
		require.Len(t, runners, 1)
		assert.Equal(t, sha([]byte(content)), runners[0].SHA256)
		rec := do(t, h, http.MethodGet, downloadPath, "", nil)
		assert.Equal(t, content, rec.Body.String())
		assert.Equal(t, sha([]byte(content)), rec.Header().Get("X-Checksum-Sha256"))
	}
}

func TestRunnerBinaryEndpointsRequireRunnerToken(t *testing.T) {
	h := binaryHandler("dev", runnerDir(t, []byte("bin")), "secret")
	for _, path := range []string{versionPath, downloadPath} {
		assertError(t, do(t, h, http.MethodGet, path, "", nil), http.StatusUnauthorized, "unauthorized")
		assertError(t, do(t, h, http.MethodGet, path, "", map[string]string{"Authorization": "Bearer other"}), http.StatusUnauthorized, "unauthorized")
		assert.Equal(t, http.StatusOK, do(t, h, http.MethodGet, path, "", map[string]string{"Authorization": "Bearer secret"}).Code)
	}
}

func TestClientDownloadsRunnerFromServer(t *testing.T) {
	content := bytes.Repeat([]byte("runner\x00"), 50_000)
	srv := httptest.NewServer(binaryHandler("1.0.20261204+0a1b2c3d", runnerDir(t, content), "secret"))
	defer srv.Close()
	c, err := client.NewRunner(srv.URL, srv.Client())
	require.NoError(t, err)
	c.WithToken("secret")
	info, err := c.Version(context.Background())
	require.NoError(t, err)
	require.Len(t, info.Runners, 1)
	var out bytes.Buffer
	sum, err := c.DownloadRunner(context.Background(), info.Runners[0].Path, &out)
	require.NoError(t, err)
	assert.Equal(t, info.Runners[0].SHA256, sum)
	assert.True(t, bytes.Equal(content, out.Bytes()), "download differs from the file")
}
