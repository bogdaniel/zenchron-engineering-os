package agentkernel

import (
	"context"
	"crypto/sha256"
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
	// Unchanged is the host executor's own observation that this call changed no state (#1001). Only a tool whose
	// semantics establish that sets it: a read, a successful write whose target already held the content, a call
	// refused before anything ran. Nil means the call changed state or its effect is unknown (side effects, polling,
	// waiting), and such a call never counts towards no progress. The model neither sees nor sets it.
	Unchanged *Unchanged `json:"-"`
}

// Unchanged identifies the full, untruncated result of a call that changed no state, so two results that differ only
// past the output bound are different.
type Unchanged struct {
	Digest [sha256.Size]byte
}

// ToolExecutor is the host's tool boundary: the worker executes a proposal under its existing confinement. The loop
// only refuses proposals for tools it did not offer; it never runs a tool itself.
type ToolExecutor interface {
	Execute(ctx context.Context, call ToolCall) ToolResult
}
