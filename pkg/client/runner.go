// Package client implements calls to the public runner API.
package client

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"dor/pkg/contracts"
)

type Runner struct {
	baseURL *url.URL
	http    *http.Client
	token   string
	// version and autoUpdate travel in headers on every request.
	version    string
	autoUpdate bool
	// Capabilities are announced on every next-action call.
	Capabilities []string
	// Agents describe the detected CLIs; announced with the capabilities.
	Agents []contracts.AgentInfo
}

// WithToken sets the bearer token sent on every call.
func (c *Runner) WithToken(token string) *Runner {
	c.token = token
	return c
}

// WithVersion sets the runner version and whether the runner updates itself
// (contracts.HeaderRunnerVersion and contracts.HeaderRunnerUpdate).
func (c *Runner) WithVersion(version string, autoUpdate bool) *Runner {
	c.version = version
	c.autoUpdate = autoUpdate
	return c
}

func NewRunner(rawURL string, httpClient *http.Client) (*Runner, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("invalid server URL: %q", rawURL)
	}
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	return &Runner{baseURL: u, http: httpClient, version: "dev"}, nil
}

// APIError is a non-2xx response. Code comes from contracts.ErrorResponse.
type APIError struct {
	Op      string
	Status  int
	Code    string
	Message string
	Body    string
}

func (e *APIError) Error() string {
	if e.Code != "" {
		if e.Message != "" {
			return fmt.Sprintf("%s: HTTP %d: %s: %s", e.Op, e.Status, e.Code, e.Message)
		}
		return fmt.Sprintf("%s: HTTP %d: %s", e.Op, e.Status, e.Code)
	}
	return fmt.Sprintf("%s: HTTP %d: %s", e.Op, e.Status, e.Body)
}

// Permanent reports whether retrying the same request cannot succeed.
func (e *APIError) Permanent() bool {
	return e.Status >= 400 && e.Status < 500
}

// IsUpdateRequired reports whether err is the refusal to give work to a runner
// that must first update to the server version.
func IsUpdateRequired(err error) bool {
	return isRefusal(err, contracts.CodeRunnerUpdateRequired)
}

// IsVersionIncompatible reports whether err is the refusal to give work to a
// runner whose version cannot work with the server.
func IsVersionIncompatible(err error) bool {
	return isRefusal(err, contracts.CodeRunnerVersionIncompatible)
}

func isRefusal(err error, code string) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Status == http.StatusConflict && apiErr.Code == code
}

// setRunnerHeaders announces the runner version and its update mode.
func (c *Runner) setRunnerHeaders(req *http.Request) {
	update := contracts.RunnerUpdateOff
	if c.autoUpdate {
		update = contracts.RunnerUpdateAuto
	}
	version := c.version
	if version == "" {
		version = "dev"
	}
	req.Header.Set(contracts.HeaderRunnerVersion, version)
	req.Header.Set(contracts.HeaderRunnerUpdate, update)
}

func (c *Runner) post(ctx context.Context, op, path string, in any, headers map[string]string) (*http.Response, error) {
	body, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	u := *c.baseURL
	u.Path = strings.TrimRight(u.Path, "/") + path
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	return c.send(op, req)
}

func (c *Runner) get(ctx context.Context, op, path string) (*http.Response, error) {
	u := *c.baseURL
	u.Path = strings.TrimRight(u.Path, "/") + path
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	return c.send(op, req)
}

// send adds the headers common to every request and turns a non-2xx response
// into an *APIError.
func (c *Runner) send(op string, req *http.Request) (*http.Response, error) {
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	c.setRunnerHeaders(req)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	if resp.StatusCode >= 300 {
		defer resp.Body.Close()
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		apiErr := &APIError{Op: op, Status: resp.StatusCode, Body: strings.TrimSpace(string(raw))}
		var e contracts.ErrorResponse
		if json.Unmarshal(raw, &e) == nil {
			apiErr.Code = e.Code
			apiErr.Message = e.Message
		}
		return nil, apiErr
	}
	return resp, nil
}

// NextAction requests work. A 204 response means no work is available yet.
func (c *Runner) NextAction(ctx context.Context, runnerID string) (*contracts.RunnerAction, error) {
	resp, err := c.post(ctx, "next-action", "/runner/v1/next-action", contracts.NextActionRequest{RunnerID: runnerID, Capabilities: c.Capabilities, Agents: c.Agents}, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNoContent {
		return nil, nil
	}
	var action contracts.RunnerAction
	if err := json.NewDecoder(resp.Body).Decode(&action); err != nil {
		return nil, fmt.Errorf("decode next-action: %w", err)
	}
	if action.ID == "" || action.Kind == "" {
		return nil, fmt.Errorf("next-action: incomplete action")
	}
	return &action, nil
}

// Version asks the server for its version and the runner binaries it offers.
func (c *Runner) Version(ctx context.Context) (contracts.ServerVersionResponse, error) {
	var out contracts.ServerVersionResponse
	resp, err := c.get(ctx, "version", "/runner/v1/version")
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return out, fmt.Errorf("decode version: %w", err)
	}
	if out.Version == "" {
		return out, fmt.Errorf("version: incomplete response")
	}
	return out, nil
}

// DownloadRunner writes to w the runner binary at path (RunnerBinary.Path) and
// returns its SHA-256 in lowercase hex. It fails when the bytes received do not
// match the checksum announced by the server. On any error w may have received
// data, which the caller must discard.
func (c *Runner) DownloadRunner(ctx context.Context, path string, w io.Writer) (string, error) {
	if !strings.HasPrefix(path, "/") {
		return "", fmt.Errorf("download-runner: invalid path %q", path)
	}
	resp, err := c.get(ctx, "download-runner", path)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download-runner: unexpected HTTP %d", resp.StatusCode)
	}
	want := resp.Header.Get(contracts.HeaderChecksumSHA256)
	if want == "" {
		return "", fmt.Errorf("download-runner: response without %s", contracts.HeaderChecksumSHA256)
	}
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(w, h), resp.Body); err != nil {
		return "", fmt.Errorf("download-runner: %w", err)
	}
	got := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(got, want) {
		return "", fmt.Errorf("download-runner: checksum mismatch: got %s, server announced %s", got, want)
	}
	return got, nil
}

// Heartbeat renews the lease of one attempt.
func (c *Runner) Heartbeat(ctx context.Context, req contracts.HeartbeatRequest) (contracts.HeartbeatResponse, error) {
	var out contracts.HeartbeatResponse
	resp, err := c.post(ctx, "heartbeat", "/runner/v1/heartbeat", req, nil)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	err = json.NewDecoder(resp.Body).Decode(&out)
	return out, err
}

// Result publishes a result. The idempotency key is derived from the work
// item and attempt, so a retried publication returns the original receipt.
func (c *Runner) Result(ctx context.Context, req contracts.ResultRequest) (contracts.ResultResponse, error) {
	var out contracts.ResultResponse
	key := fmt.Sprintf("%s:%d", req.WorkItemID, req.Attempt)
	resp, err := c.post(ctx, "result", "/runner/v1/result", req, map[string]string{"Idempotency-Key": key})
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	err = json.NewDecoder(resp.Body).Decode(&out)
	return out, err
}

// Failure records a typed execution failure.
func (c *Runner) Failure(ctx context.Context, req contracts.FailureRequest) error {
	key := fmt.Sprintf("%s:%d:failure", req.WorkItemID, req.Attempt)
	resp, err := c.post(ctx, "failure", "/runner/v1/failure", req, map[string]string{"Idempotency-Key": key})
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

// Events publishes transcript lines of the attempt holding the lease.
// Lines carry a sequence number, so a retried publication is harmless.
func (c *Runner) Events(ctx context.Context, req contracts.EventsRequest) error {
	resp, err := c.post(ctx, "events", "/runner/v1/events", req, nil)
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

func decodeBody(resp *http.Response, out any) error {
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNoContent || out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// Register announces the runner process to the registry. A 409 with code
// "instance_conflict" means the instance is alive in another working copy.
func (c *Runner) Register(ctx context.Context, req contracts.RegisterRunnerRequest) (contracts.RegisterRunnerResponse, error) {
	var out contracts.RegisterRunnerResponse
	resp, err := c.post(ctx, "register", "/runner/v1/runners/register", req, nil)
	if err != nil {
		return out, err
	}
	return out, decodeBody(resp, &out)
}

// Presence is the periodic heartbeat of the runner process; a 404 means the
// server forgot it and it must register again.
func (c *Runner) Presence(ctx context.Context, runnerID string, req contracts.RunnerPresenceRequest) (contracts.RunnerPresenceResponse, error) {
	var out contracts.RunnerPresenceResponse
	resp, err := c.post(ctx, "presence", "/runner/v1/runners/"+url.PathEscape(runnerID)+"/heartbeat", req, nil)
	if err != nil {
		return out, err
	}
	return out, decodeBody(resp, &out)
}

// Deregister tells the registry the process is stopping.
func (c *Runner) Deregister(ctx context.Context, runnerID string) error {
	resp, err := c.post(ctx, "deregister", "/runner/v1/runners/"+url.PathEscape(runnerID)+"/deregister", struct{}{}, nil)
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

// API calls the user API (/api/v1) with the API token.
type API struct{ c *Runner }

func NewAPI(rawURL string, httpClient *http.Client) (*API, error) {
	c, err := NewRunner(rawURL, httpClient)
	if err != nil {
		return nil, err
	}
	return &API{c: c}, nil
}

// WithToken sets the bearer token of the user API.
func (a *API) WithToken(token string) *API {
	a.c.WithToken(token)
	return a
}

// AbsorbRunner absorbs a runner into a notebook without sources.
func (a *API) AbsorbRunner(ctx context.Context, spaceID string, req contracts.AbsorbRunnerRequest) (contracts.AbsorbRunnerResponse, error) {
	var out contracts.AbsorbRunnerResponse
	resp, err := a.c.post(ctx, "absorb-runner", "/api/v1/spaces/"+url.PathEscape(spaceID)+"/absorb-runner", req, nil)
	if err != nil {
		return out, err
	}
	return out, decodeBody(resp, &out)
}
