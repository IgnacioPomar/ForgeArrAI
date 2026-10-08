// Package contracts contains the versioned public wire types shared by server
// and runner. These types must not import server implementation packages.
package contracts

import (
	"encoding/json"
	"time"
)

// NextActionRequest identifies a runner asking the control plane for work.
type NextActionRequest struct {
	RunnerID string `json:"runner_id"`
}

// RunnerAction is the public envelope for a leased unit of work. ID is the
// work item id; Kind is the step kind (agent or tool).
type RunnerAction struct {
	ID             string    `json:"id"`
	Kind           string    `json:"kind"`
	LeaseExpiresAt time.Time `json:"lease_expires_at"`
	InputGitCommit string    `json:"input_git_commit"`
	Attempt        int       `json:"attempt"`
}

type HeartbeatRequest struct {
	RunnerID   string `json:"runner_id"`
	WorkItemID string `json:"work_item_id"`
}

type HeartbeatResponse struct {
	LeaseExpiresAt time.Time `json:"lease_expires_at"`
}

// ResultRequest publishes a result. The Idempotency-Key header is required.
type ResultRequest struct {
	RunnerID       string          `json:"runner_id"`
	WorkItemID     string          `json:"work_item_id"`
	InputGitCommit string          `json:"input_git_commit"`
	Output         json.RawMessage `json:"output"`
}

type ResultResponse struct {
	WorkItemID    string `json:"work_item_id"`
	ResultVersion int    `json:"result_version"`
	Replayed      bool   `json:"replayed"`
}

type FailureRequest struct {
	RunnerID   string `json:"runner_id"`
	WorkItemID string `json:"work_item_id"`
	ErrorKind  string `json:"error_kind"`
	Retryable  bool   `json:"retryable"`
}

// ErrorResponse is the body of every non-2xx API response.
type ErrorResponse struct {
	Code      string `json:"code"`
	Message   string `json:"message,omitempty"`
	RequestID string `json:"request_id"`
}
