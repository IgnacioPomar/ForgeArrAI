// Package client implements calls to the public runner API.
package client

import (
	"bytes"
	"context"
	"encoding/json"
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
}

func NewRunner(rawURL string, httpClient *http.Client) (*Runner, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("invalid server URL: %q", rawURL)
	}
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	return &Runner{baseURL: u, http: httpClient}, nil
}

// NextAction requests work. A 204 response means no work is available yet.
func (c *Runner) NextAction(ctx context.Context, runnerID string) (*contracts.RunnerAction, error) {
	body, err := json.Marshal(contracts.NextActionRequest{RunnerID: runnerID})
	if err != nil {
		return nil, err
	}
	u := *c.baseURL
	u.Path = strings.TrimRight(u.Path, "/") + "/runner/v1/next-action"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNoContent {
		return nil, nil
	}
	if resp.StatusCode != http.StatusOK {
		message, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return nil, fmt.Errorf("next-action: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(message)))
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
