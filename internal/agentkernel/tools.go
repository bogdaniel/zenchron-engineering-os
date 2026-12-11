package agentkernel

import (
	"context"
	"encoding/json"
)

// ToolSpec describes one tool to a provider. InputSchema is a JSON Schema object.
type ToolSpec struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"input_schema"`
}

// ToolCall is a model's proposal. It is untrusted until the host executes it under its own enforcement.
type ToolCall struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// ToolStatus is the outcome of one proposal.
type ToolStatus string

const (
	ToolOK      ToolStatus = "ok"
	ToolError   ToolStatus = "error"
	ToolRefused ToolStatus = "refused"
)

// ToolResult is what the model sees back. Errors and truncation are always preserved.
type ToolResult struct {
	CallID    string     `json:"call_id"`
	Status    ToolStatus `json:"status"`
	Output    string     `json:"output"`
	Error     string     `json:"error,omitempty"`
	Truncated bool       `json:"truncated"`
}

// ToolExecutor is the host's tool boundary: the worker executes a proposal under its existing confinement. The loop
// only refuses proposals for tools it did not offer; it never runs a tool itself.
type ToolExecutor interface {
	Execute(ctx context.Context, call ToolCall) ToolResult
}
