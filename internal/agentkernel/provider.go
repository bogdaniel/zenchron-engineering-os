// Package agentkernel is the native agent harness's bounded model/tool loop and its provider-neutral contract (#256).
//
// Recovered selectively from bogdaniel/zenchron-engineering@d474cfc3 (agentkernel/api, engine/loop.go,
// providers/scripted). Only the loop and its contract are recovered: context compilation, routing, storage, memory and
// budgeting stay with their current owners (docs/architecture/ownership-map.md). The host (the worker) owns process
// confinement, tool enforcement, run identity, retries across attempts and accounting.
package agentkernel

import (
	"context"
	"encoding/json"
	"fmt"
)

// Role is a transcript message role in provider-neutral form.
type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

// Message is one provider-neutral transcript entry.
type Message struct {
	Role       Role       `json:"role"`
	Content    string     `json:"content,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	IsError    bool       `json:"is_error,omitempty"`
	// Replay is opaque adapter state for an assistant turn, sent back verbatim within the same execution. The loop
	// never interprets it, so correctness never depends on provider-held session state.
	Replay json.RawMessage `json:"replay,omitempty"`
}

// Binding names the provider and model a call goes to and its per-call output bound.
type Binding struct {
	Provider        string `json:"provider"`
	Model           string `json:"model"`
	MaxOutputTokens int64  `json:"max_output_tokens"`
}

// ProviderRequest is one bounded model call. It carries the whole transcript.
type ProviderRequest struct {
	Binding         Binding    `json:"binding"`
	Messages        []Message  `json:"messages"`
	Tools           []ToolSpec `json:"tools"`
	MaxOutputTokens int64      `json:"max_output_tokens"`
}

// StopReason is the provider-neutral reason a response ended.
type StopReason string

const (
	StopEnd       StopReason = "end"
	StopToolUse   StopReason = "tool_use"
	StopMaxTokens StopReason = "max_tokens"
	StopRefused   StopReason = "refused"
	StopOther     StopReason = "other"
)

// ProviderResponse is one normalized model response.
type ProviderResponse struct {
	Text      string     `json:"text,omitempty"`
	ToolCalls []ToolCall `json:"tool_calls,omitempty"`
	Stop      StopReason `json:"stop"`
	// Usage is what the provider reported; nil counts are unknown.
	Usage                TokenUsage      `json:"usage"`
	ModelVersionObserved string          `json:"model_version_observed,omitempty"`
	Replay               json.RawMessage `json:"replay,omitempty"`
}

// Provider is a model adapter. It performs exactly one bounded call per Complete and owns no retry, routing or budget
// decision.
type Provider interface {
	Complete(ctx context.Context, request ProviderRequest) (ProviderResponse, error)
}

// ProviderErrorClass is the typed category of a provider failure.
type ProviderErrorClass string

const (
	ProviderTransport   ProviderErrorClass = "transport"
	ProviderRateLimited ProviderErrorClass = "rate_limited"
	ProviderUnavailable ProviderErrorClass = "unavailable"
	ProviderAuth        ProviderErrorClass = "auth"
	ProviderMalformed   ProviderErrorClass = "malformed"
	ProviderOversized   ProviderErrorClass = "oversized"
	ProviderRejected    ProviderErrorClass = "rejected"
	ProviderServer      ProviderErrorClass = "server"
	ProviderCancelled   ProviderErrorClass = "cancelled"
	ProviderDeadline    ProviderErrorClass = "deadline"
)

// ProviderError is the only error shape adapters return. Detail is redacted by the adapter.
type ProviderError struct {
	Class     ProviderErrorClass `json:"class"`
	Status    int                `json:"status,omitempty"`
	Retryable bool               `json:"retryable"`
	Detail    string             `json:"detail,omitempty"`
}

// Error describes the failure by class, status and redacted detail.
func (e *ProviderError) Error() string {
	return fmt.Sprintf("provider %s (status %d): %s", e.Class, e.Status, e.Detail)
}
