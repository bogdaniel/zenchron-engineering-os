package openaichat_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	kernel "github.com/bogdaniel/zenchron-engineering-os/internal/agentkernel"
	"github.com/bogdaniel/zenchron-engineering-os/internal/agentkernel/openaichat"
)

// fixture is a deterministic Chat Completions endpoint: it records each request body and answers in order.
type fixture struct {
	requests []map[string]any
	answers  []func(http.ResponseWriter)
}

func (f *fixture) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" {
		http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		return
	}
	body, _ := io.ReadAll(r.Body)
	var decoded map[string]any
	_ = json.Unmarshal(body, &decoded)
	f.requests = append(f.requests, decoded)
	answer := f.answers[0]
	f.answers = f.answers[1:]
	answer(w)
}

func reply(status int, body string) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) { w.WriteHeader(status); _, _ = io.WriteString(w, body) }
}

func serve(t *testing.T, answers ...func(http.ResponseWriter)) (*openaichat.Provider, *fixture) {
	t.Helper()
	f := &fixture{answers: answers}
	server := httptest.NewServer(f)
	t.Cleanup(server.Close)
	provider, err := openaichat.New(openaichat.Config{BaseURL: server.URL + "/v1/", Doer: server.Client(),
		MaxResponseBytes: 64 << 10})
	if err != nil {
		t.Fatal(err)
	}
	return provider, f
}

var binding = kernel.Binding{Provider: "local-endpoint", Model: "qwen-coder", MaxOutputTokens: 512}

func TestCompleteEncodesTheProtocolAndDecodesToolCalls(t *testing.T) {
	provider, f := serve(t, reply(200, `{"model":"qwen-coder:7b","choices":[{"finish_reason":"tool_calls",
		"message":{"role":"assistant","content":null,"tool_calls":[
		{"id":"c1","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"a.go\"}"}},
		{"type":"function","function":{"name":"search","arguments":{"pattern":"x"}}}]}}],
		"usage":{"prompt_tokens":120,"completion_tokens":9,"prompt_tokens_details":{"cached_tokens":64}}}`))
	call := kernel.ProviderRequest{Binding: binding, MaxOutputTokens: 256,
		Tools: []kernel.ToolSpec{{Name: "read_file", Description: "Read.",
			InputSchema: json.RawMessage(`{"type":"object"}`)}},
		Messages: []kernel.Message{{Role: kernel.RoleUser, Content: "Fix it."},
			{Role: kernel.RoleAssistant, ToolCalls: []kernel.ToolCall{{ID: "p", Name: "read_file",
				Arguments: json.RawMessage(`{"path":"b.go"}`)}}},
			{Role: kernel.RoleTool, ToolCallID: "p", Content: "package b"}}}
	response, err := provider.Complete(context.Background(), call)
	if err != nil {
		t.Fatal(err)
	}
	sent := f.requests[0]
	tools := sent["tools"].([]any)[0].(map[string]any)
	messages := sent["messages"].([]any)
	proposed := messages[1].(map[string]any)["tool_calls"].([]any)[0].(map[string]any)["function"].(map[string]any)
	if sent["model"] != "qwen-coder" || sent["max_tokens"] != float64(256) || sent["stream"] != false ||
		tools["type"] != "function" || tools["function"].(map[string]any)["name"] != "read_file" ||
		proposed["arguments"] != `{"path":"b.go"}` || messages[2].(map[string]any)["tool_call_id"] != "p" {
		t.Fatalf("request = %v", sent)
	}
	if response.Stop != kernel.StopToolUse || len(response.ToolCalls) != 2 || response.ToolCalls[0].ID != "c1" ||
		string(response.ToolCalls[0].Arguments) != `{"path":"a.go"}` || response.ToolCalls[1].ID != "zenchron_call_1" ||
		string(response.ToolCalls[1].Arguments) != `{"pattern":"x"}` || response.ModelVersionObserved != "qwen-coder:7b" {
		t.Fatalf("response = %+v", response)
	}
	if *response.Usage.Input != 120 || *response.Usage.Output != 9 || *response.Usage.CachedInput != 64 ||
		response.Usage.CacheWriteInput != nil {
		t.Fatalf("usage = %+v", response.Usage)
	}
}

func TestCompleteMapsStopsAndLeavesMissingUsageUnknown(t *testing.T) {
	for reason, want := range map[string]kernel.StopReason{"stop": kernel.StopEnd, "length": kernel.StopMaxTokens,
		"content_filter": kernel.StopRefused, "something_new": kernel.StopOther} {
		provider, _ := serve(t, reply(200, `{"choices":[{"finish_reason":"`+reason+`","message":{"content":"ok"}}]}`))
		response, err := provider.Complete(context.Background(), kernel.ProviderRequest{Binding: binding})
		if err != nil || response.Stop != want || response.Text != "ok" || response.Usage.Input != nil {
			t.Errorf("%s: response %+v, err %v", reason, response, err)
		}
	}
}

func TestCompleteRefusesMalformedResponsesAndClassifiesFailures(t *testing.T) {
	cases := map[string]struct {
		answer func(http.ResponseWriter)
		class  kernel.ProviderErrorClass
	}{
		"no choices": {reply(200, `{"choices":[]}`), kernel.ProviderMalformed},
		"not json":   {reply(200, `<html>`), kernel.ProviderMalformed},
		"array arguments": {reply(200, `{"choices":[{"message":{"tool_calls":`+
			`[{"function":{"name":"x","arguments":"[1]"}}]}}]}`), kernel.ProviderMalformed},
		"unnamed tool": {reply(200, `{"choices":[{"message":{"tool_calls":`+
			`[{"function":{"arguments":"{}"}}]}}]}`), kernel.ProviderMalformed},
		"duplicate ids": {reply(200, `{"choices":[{"message":{"tool_calls":[{"id":"d","function":{"name":"x",`+
			`"arguments":"{}"}},{"id":"d","function":{"name":"y","arguments":"{}"}}]}}]}`), kernel.ProviderMalformed},
		"rate limited":     {reply(429, `{"error":{"message":"slow down"}}`), kernel.ProviderRateLimited},
		"unauthorized":     {reply(401, `{}`), kernel.ProviderAuth},
		"model not loaded": {reply(503, `{}`), kernel.ProviderUnavailable},
		"server error":     {reply(500, `{}`), kernel.ProviderServer},
		"oversized response": {reply(200, `{"choices":[{"message":{"content":"`+strings.Repeat("x", 70<<10)+`"}}]}`),
			kernel.ProviderOversized},
	}
	for name, c := range cases {
		provider, _ := serve(t, c.answer)
		_, err := provider.Complete(context.Background(), kernel.ProviderRequest{Binding: binding})
		var failure *kernel.ProviderError
		if !errors.As(err, &failure) || failure.Class != c.class {
			t.Errorf("%s: error %v, want class %s", name, err, c.class)
		}
	}
}

func TestCompleteHonorsCancellation(t *testing.T) {
	provider, _ := serve(t, reply(200, `{}`))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := provider.Complete(ctx, kernel.ProviderRequest{Binding: binding})
	var failure *kernel.ProviderError
	if !errors.As(err, &failure) || failure.Class != kernel.ProviderCancelled {
		t.Fatalf("cancelled call = %v", err)
	}
}

// The adapter drives the recovered loop end to end: a tool round, then a final answer, against the fixture.
func TestTheLoopRunsAToolRoundOverTheProtocol(t *testing.T) {
	provider, f := serve(t,
		reply(200, `{"choices":[{"finish_reason":"tool_calls","message":{"tool_calls":[{"id":"r",`+
			`"function":{"name":"read_file","arguments":"{\"path\":\"a.go\"}"}}]}}],`+
			`"usage":{"prompt_tokens":10,"completion_tokens":2}}`),
		reply(200, `{"choices":[{"finish_reason":"stop","message":{"content":"Done."}}],`+
			`"usage":{"prompt_tokens":20,"completion_tokens":3}}`))
	executor := toolFunc(func(call kernel.ToolCall) kernel.ToolResult {
		return kernel.ToolResult{Status: kernel.ToolOK, Output: "package a"}
	})
	prompt := []kernel.Message{{Role: kernel.RoleUser, Content: "Go."}}
	result := kernel.Run(context.Background(), provider, binding, prompt,
		[]kernel.ToolSpec{{Name: "read_file", InputSchema: json.RawMessage(`{"type":"object"}`)}}, executor,
		kernel.Limits{MaxIterations: 3, MaxOutputTokens: 512}, nil)
	if result.Outcome != kernel.OutcomeCompleted || result.FinalText != "Done." || *result.Usage.Input != 30 {
		t.Fatalf("result = %+v", result)
	}
	if last := f.requests[1]["messages"].([]any); last[len(last)-1].(map[string]any)["content"] != "package a" {
		t.Fatalf("the tool result did not reach the second request: %v", last)
	}
}

type toolFunc func(kernel.ToolCall) kernel.ToolResult

func (f toolFunc) Execute(_ context.Context, call kernel.ToolCall) kernel.ToolResult { return f(call) }

// A synthesized id never collides with one the server sent in the same response.
func TestSynthesizedToolCallIDsDoNotCollide(t *testing.T) {
	provider, _ := serve(t, reply(200, `{"choices":[{"message":{"tool_calls":[`+
		`{"id":"zenchron_call_1","function":{"name":"a","arguments":"{}"}},{"function":{"name":"b","arguments":"{}"}},`+
		`{"function":{"name":"c","arguments":"{}"}}]}}]}`))
	response, err := provider.Complete(context.Background(), kernel.ProviderRequest{Binding: binding})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, call := range response.ToolCalls {
		if seen[call.ID] || call.ID == "" {
			t.Fatalf("tool call ids are not unique: %+v", response.ToolCalls)
		}
		seen[call.ID] = true
	}
}
