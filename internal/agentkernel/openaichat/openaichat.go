// Package openaichat adapts the OpenAI-compatible Chat Completions protocol (POST <base>/chat/completions) to the
// native harness's Provider (#256 K6). It is a protocol adapter, not a vendor runtime: local servers that implement the
// protocol (Ollama, llama.cpp server, vLLM, LM Studio) are reached through the same code, at an endpoint the operator
// authorizes. Every call sends the whole transcript and keeps no server-side conversation state.
//
// Wire shapes follow the OpenAI Chat Completions reference (developers.openai.com/api/reference/resources/chat,
// retrieved 2026-12-11) and Ollama's OpenAI-compatibility notes (docs.ollama.com/api/openai-compatibility, same date),
// which document max_tokens and tools but no response schema. What neither states is treated defensively: tool-call
// arguments may arrive as a JSON string or an object and must decode to an object; a missing tool-call id gets a
// per-response id; absent usage counts are unknown, never zero.
package openaichat

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	api "github.com/bogdaniel/zenchron-engineering-os/internal/agentkernel"
	"github.com/bogdaniel/zenchron-engineering-os/internal/agentkernel/internal/wire"
)

// Config wires one adapter instance to one authorized endpoint.
type Config struct {
	// BaseURL is the protocol base the operator authorized, for example "http://127.0.0.1:11434/v1".
	BaseURL          string
	Doer             wire.Doer
	MaxResponseBytes int64
}

// Provider is the Chat Completions adapter.
type Provider struct{ config Config }

// New validates the configuration.
func New(config Config) (*Provider, error) {
	if config.BaseURL == "" || config.Doer == nil || config.MaxResponseBytes <= 0 {
		return nil, fmt.Errorf("openaichat: base URL, doer and max response bytes are required")
	}
	config.BaseURL = strings.TrimRight(config.BaseURL, "/")
	return &Provider{config: config}, nil
}

type toolCall struct {
	ID       string `json:"id,omitempty"`
	Type     string `json:"type"`
	Function struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	} `json:"function"`
}

type message struct {
	Role       string     `json:"role"`
	Content    *string    `json:"content"`
	ToolCalls  []toolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
}

type tool struct {
	Type     string `json:"type"`
	Function struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Parameters  json.RawMessage `json:"parameters"`
	} `json:"function"`
}

type request struct {
	Model     string    `json:"model"`
	Messages  []message `json:"messages"`
	Tools     []tool    `json:"tools,omitempty"`
	MaxTokens int64     `json:"max_tokens"`
	Stream    bool      `json:"stream"`
}

type response struct {
	Model   string `json:"model"`
	Choices []struct {
		Message      message `json:"message"`
		FinishReason string  `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens        *int64 `json:"prompt_tokens"`
		CompletionTokens    *int64 `json:"completion_tokens"`
		PromptTokensDetails *struct {
			CachedTokens     *int64 `json:"cached_tokens"`
			CacheWriteTokens *int64 `json:"cache_write_tokens"`
		} `json:"prompt_tokens_details"`
	} `json:"usage"`
}

// Complete performs one bounded call.
func (provider *Provider) Complete(ctx context.Context, call api.ProviderRequest) (api.ProviderResponse, error) {
	body, err := json.Marshal(encode(call))
	if err != nil {
		return api.ProviderResponse{}, &api.ProviderError{Class: api.ProviderRejected,
			Detail: "encode request: " + err.Error()}
	}
	status, raw, failure := wire.Post(ctx, provider.config.Doer, wire.Call{Endpoint: provider.config.BaseURL +
		"/chat/completions", Header: http.Header{}, Body: body, MaxResponseBytes: provider.config.MaxResponseBytes})
	if failure != nil {
		return api.ProviderResponse{}, failure
	}
	if status < 200 || status > 299 {
		return api.ProviderResponse{}, wire.Classify(status, raw, "")
	}
	decoded, failure := decode(raw)
	if failure != nil {
		return api.ProviderResponse{}, failure
	}
	return decoded, nil
}

func encode(call api.ProviderRequest) request {
	encoded := request{Model: call.Binding.Model, MaxTokens: call.MaxOutputTokens}
	for _, spec := range call.Tools {
		var item tool
		item.Type, item.Function.Name, item.Function.Description = "function", spec.Name, spec.Description
		item.Function.Parameters = spec.InputSchema
		encoded.Tools = append(encoded.Tools, item)
	}
	for _, entry := range call.Messages {
		content := entry.Content
		item := message{Role: string(entry.Role), Content: &content, ToolCallID: entry.ToolCallID}
		for _, proposed := range entry.ToolCalls {
			var wireCall toolCall
			wireCall.ID, wireCall.Type, wireCall.Function.Name = proposed.ID, "function", proposed.Name
			// The protocol carries arguments as a JSON-encoded string.
			raw := proposed.Arguments
			if len(raw) == 0 {
				raw = json.RawMessage("{}")
			}
			arguments, _ := json.Marshal(string(raw))
			wireCall.Function.Arguments = arguments
			item.ToolCalls = append(item.ToolCalls, wireCall)
		}
		encoded.Messages = append(encoded.Messages, item)
	}
	return encoded
}

var stops = map[string]api.StopReason{"stop": api.StopEnd, "tool_calls": api.StopToolUse, "length": api.StopMaxTokens,
	"content_filter": api.StopRefused}

func decode(raw []byte) (api.ProviderResponse, *api.ProviderError) {
	var decoded response
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return api.ProviderResponse{}, wire.Malformed("decode response: %v", err)
	}
	if len(decoded.Choices) == 0 {
		return api.ProviderResponse{}, wire.Malformed("the response has no choices")
	}
	choice := decoded.Choices[0]
	result := api.ProviderResponse{Stop: api.StopOther, ModelVersionObserved: decoded.Model}
	if stop, known := stops[choice.FinishReason]; known {
		result.Stop = stop
	}
	if choice.Message.Content != nil {
		result.Text = *choice.Message.Content
	}
	// Every call's result is matched back by id, so ids must be unique within the response: a duplicate the server sent
	// is malformed, and an id the server left out gets one no other call in the response uses.
	used := map[string]bool{}
	for _, proposed := range choice.Message.ToolCalls {
		if proposed.ID == "" {
			continue
		}
		if used[proposed.ID] {
			return api.ProviderResponse{}, wire.Malformed("tool call id %q appears twice", proposed.ID)
		}
		used[proposed.ID] = true
	}
	for index, proposed := range choice.Message.ToolCalls {
		arguments, ok := objectArguments(proposed.Function.Arguments)
		if proposed.Function.Name == "" || !ok {
			return api.ProviderResponse{}, wire.Malformed("tool call %d needs a name and object arguments", index)
		}
		id := proposed.ID
		for suffix := index; id == ""; suffix++ {
			// Correlates results within this execution only; the protocol does not guarantee an id.
			if candidate := fmt.Sprintf("zenchron_call_%d", suffix); !used[candidate] {
				id, used[candidate] = candidate, true
			}
		}
		result.ToolCalls = append(result.ToolCalls, api.ToolCall{ID: id, Name: proposed.Function.Name,
			Arguments: arguments})
	}
	if usage := decoded.Usage; usage != nil {
		result.Usage.Input, result.Usage.Output = usage.PromptTokens, usage.CompletionTokens
		if details := usage.PromptTokensDetails; details != nil {
			result.Usage.CachedInput, result.Usage.CacheWriteInput = details.CachedTokens, details.CacheWriteTokens
		}
	}
	return result, nil
}

// objectArguments accepts arguments as a JSON-encoded string, as the protocol specifies, or as an object, as some
// servers send them, and returns them only when they are a JSON object.
func objectArguments(raw json.RawMessage) (json.RawMessage, bool) {
	var encoded string
	if json.Unmarshal(raw, &encoded) == nil {
		raw = json.RawMessage(encoded)
	}
	if !wire.ValidArguments(raw) {
		return nil, false
	}
	return raw, true
}

// Ready reports whether the endpoint serves model, from its model list (GET <base>/models). It is the trusted
// readiness probe: what a model says about itself never establishes readiness or capability.
func (provider *Provider) Ready(ctx context.Context, model string) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, provider.config.BaseURL+"/models", nil)
	if err != nil {
		return fmt.Errorf("build the model list request: %w", err)
	}
	response, err := provider.config.Doer.Do(request)
	if err != nil {
		return fmt.Errorf("the endpoint is not reachable: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("the endpoint's model list answered HTTP %d", response.StatusCode)
	}
	var listed struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	body := io.LimitReader(response.Body, provider.config.MaxResponseBytes)
	if err := json.NewDecoder(body).Decode(&listed); err != nil {
		return fmt.Errorf("the endpoint's model list is not valid: %w", err)
	}
	for _, entry := range listed.Data {
		if entry.ID == model {
			return nil
		}
	}
	return fmt.Errorf("the endpoint does not serve model %q", model)
}
