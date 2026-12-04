package client

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/pkg/contracts"
)

func serve(t *testing.T, h http.HandlerFunc) *Runner {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	// The base URL carries a prefix, which every path must keep.
	c, err := NewRunner(srv.URL+"/prefix/", srv.Client())
	require.NoError(t, err)
	return c.WithToken("secret")
}

func TestVersion(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "GET /prefix/runner/v1/version", r.Method+" "+r.URL.Path)
		assert.Equal(t, "Bearer secret", r.Header.Get("Authorization"))
		_, _ = w.Write([]byte(`{"version":"2.1.20261204+0a1b2c3d","major":2,"runners":[{"os":"linux","arch":"amd64","sha256":"ab","size":7,"path":"/p"}]}`))
	})
	got, err := c.Version(context.Background())
	require.NoError(t, err)
	major := 2
	assert.Equal(t, contracts.ServerVersionResponse{
		Version: "2.1.20261204+0a1b2c3d",
		Major:   &major,
		Runners: []contracts.RunnerBinary{{OS: "linux", Arch: "amd64", SHA256: "ab", Size: 7, Path: "/p"}},
	}, got)
}

func TestVersionErrors(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"code":"unauthorized"}`))
	})
	_, err := c.Version(context.Background())
	var apiErr *APIError
	require.True(t, errors.As(err, &apiErr), "%v", err)
	assert.Equal(t, "unauthorized", apiErr.Code)

	c = serve(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	_, err = c.Version(context.Background())
	assert.Error(t, err)
}

func TestDownloadRunner(t *testing.T) {
	body := []byte("\x7fELF\x00binary")
	digest := sha256.Sum256(body)
	sum := hex.EncodeToString(digest[:])
	tests := []struct {
		name     string
		status   int
		checksum string
		length   string
		wantErr  string
	}{
		{name: "ok", status: http.StatusOK, checksum: sum},
		{name: "wrong checksum", status: http.StatusOK, checksum: "00", wantErr: "checksum mismatch"},
		{name: "no checksum", status: http.StatusOK, wantErr: "without X-Checksum-Sha256"},
		{name: "truncated", status: http.StatusOK, checksum: sum, length: "1000", wantErr: "unexpected EOF"},
		{name: "no content", status: http.StatusNoContent, checksum: sum, wantErr: "unexpected HTTP 204"},
		{name: "not found", status: http.StatusNotFound, wantErr: "HTTP 404"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := serve(t, func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "GET /prefix/bin", r.Method+" "+r.URL.Path)
				assert.Equal(t, "Bearer secret", r.Header.Get("Authorization"))
				if tt.checksum != "" {
					w.Header().Set(contracts.HeaderChecksumSHA256, tt.checksum)
				}
				if tt.length != "" {
					w.Header().Set("Content-Length", tt.length)
				}
				w.WriteHeader(tt.status)
				_, _ = w.Write(body)
			})
			var out bytes.Buffer
			got, err := c.DownloadRunner(context.Background(), "/bin", &out)
			if tt.wantErr != "" {
				assert.ErrorContains(t, err, tt.wantErr)
				assert.Empty(t, got)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, sum, got)
			assert.Equal(t, body, out.Bytes())
		})
	}
}

func TestDownloadRunnerRejectsRelativePath(t *testing.T) {
	c := serve(t, func(http.ResponseWriter, *http.Request) { t.Error("request sent") })
	_, err := c.DownloadRunner(context.Background(), "bin", &bytes.Buffer{})
	assert.Error(t, err)
}
