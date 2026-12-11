package main

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/agentkernel"
	"github.com/bogdaniel/zenchron-engineering-os/internal/agentkernel/openaichat"
)

// nativeEndpoint is a model endpoint the operator authorizes in worker.json for the native harness (#256 K6). The
// declaration is the trust: the worker calls exactly this base URL, through its own transport, and nothing else on the
// host; a model never widens it. Capabilities come from the declaration and the readiness probe, never from the model.
type nativeEndpoint struct {
	// ID is the provider id profiles name, for example "local:coder".
	ID string `json:"id"`
	// Protocol is the wire protocol the endpoint speaks; "openai-chat" is the only one supported.
	Protocol string `json:"protocol"`
	// BaseURL is the protocol base, for example "http://127.0.0.1:11434/v1".
	BaseURL string `json:"base_url"`
	Model   string `json:"model"`
	// ContextWindow and MaxOutputTokens are the model's limits as the operator configured them on the server.
	ContextWindow   int64 `json:"context_window"`
	MaxOutputTokens int64 `json:"max_output_tokens"`
	// ToolCalling declares that the endpoint and model support function calling; without it no tools are offered.
	ToolCalling    bool `json:"tool_calling"`
	TimeoutSeconds int  `json:"timeout_seconds"`
}

const (
	nativeProtocolOpenAIChat = "openai-chat"
	maxNativeResponseBytes   = 8 << 20
	// nativeMaxIterations bounds the model turns of one native attempt.
	nativeMaxIterations = 60
	nativeMaxRetries    = 2
)

var (
	nativeEndpointIDPattern = regexp.MustCompile(`^local:[a-z0-9][a-z0-9-]{0,39}$`)
	nativeModelPattern      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,127}$`)
)

// problem refuses a declaration the worker could not use safely or exactly.
func (endpoint nativeEndpoint) problem() string {
	parsed, err := url.Parse(endpoint.BaseURL)
	switch {
	case !nativeEndpointIDPattern.MatchString(endpoint.ID):
		return "id must be local:<name> with 1 to 40 lowercase letters, digits or dashes"
	case endpoint.Protocol != nativeProtocolOpenAIChat:
		return fmt.Sprintf("protocol %q is not supported; use %q", endpoint.Protocol, nativeProtocolOpenAIChat)
	case err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "":
		return "base_url must be an absolute http or https URL"
	case parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "":
		return "base_url must not carry credentials, a query or a fragment"
	case !nativeModelPattern.MatchString(endpoint.Model):
		return "model must be a model name the endpoint lists"
	case endpoint.ContextWindow <= 0 || endpoint.MaxOutputTokens <= 0 ||
		endpoint.MaxOutputTokens >= endpoint.ContextWindow:
		return "context_window and max_output_tokens must be positive, with room for input"
	case endpoint.TimeoutSeconds < 0 || endpoint.TimeoutSeconds > 3600:
		return "timeout_seconds must be between 0 (default) and 3600"
	}
	return ""
}

// nativeProviders builds the kernel providers worker.json authorizes. None exist unless the operator declares them.
func nativeProviders(config *workerConfig) (map[string]agentProvider, error) {
	providers := map[string]agentProvider{}
	if config == nil {
		return providers, nil
	}
	for _, endpoint := range config.NativeEndpoints {
		timeout := time.Duration(endpoint.TimeoutSeconds) * time.Second
		if timeout == 0 {
			timeout = 5 * time.Minute
		}
		// Redirects are refused: the authorization is this exact base URL, so a redirect, which would re-send the
		// prompt elsewhere, is an endpoint failure instead.
		client := &http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}}
		adapter, err := openaichat.New(openaichat.Config{BaseURL: endpoint.BaseURL, Doer: client,
			MaxResponseBytes: maxNativeResponseBytes})
		if err != nil {
			return nil, fmt.Errorf("native endpoint %s: %w", endpoint.ID, err)
		}
		model := endpoint.Model
		providers[endpoint.ID] = &kernelProvider{id: endpoint.ID, version: endpoint.Protocol + " " + model, model: adapter,
			binding: agentkernel.Binding{Provider: endpoint.ID, Model: model, MaxOutputTokens: endpoint.MaxOutputTokens},
			limits: agentkernel.Limits{MaxIterations: nativeMaxIterations, MaxRetries: nativeMaxRetries,
				MaxOutputTokens: endpoint.MaxOutputTokens},
			contextWindow: endpoint.ContextWindow, toolCalling: endpoint.ToolCalling,
			probe: func(ctx context.Context) error { return adapter.Ready(ctx, model) }}
	}
	return providers, nil
}
