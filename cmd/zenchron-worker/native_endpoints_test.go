package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/agentkernel"
	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// endpointFixture is a deterministic OpenAI-compatible endpoint serving one model.
type endpointFixture struct {
	mu       sync.Mutex
	model    string
	answers  []string
	requests []map[string]any
}

func (f *endpointFixture) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.URL.Path {
	case "/v1/models":
		_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": []map[string]string{{"id": f.model}}})
	case "/v1/chat/completions":
		body, _ := io.ReadAll(r.Body)
		var decoded map[string]any
		_ = json.Unmarshal(body, &decoded)
		f.requests = append(f.requests, decoded)
		answer := f.answers[0]
		f.answers = f.answers[1:]
		_, _ = io.WriteString(w, answer)
	default:
		http.NotFound(w, r)
	}
}

func declaredEndpoint(baseURL string, toolCalling bool) nativeEndpoint {
	return nativeEndpoint{ID: "local:coder", Protocol: nativeProtocolOpenAIChat, BaseURL: baseURL, Model: "qwen-coder",
		ContextWindow: 32768, MaxOutputTokens: 2048, ToolCalling: toolCalling}
}

func TestNativeEndpointDeclarationsAreValidated(t *testing.T) {
	valid := declaredEndpoint("http://127.0.0.1:11434/v1", true)
	if problem := valid.problem(); problem != "" {
		t.Fatalf("a valid declaration was refused: %s", problem)
	}
	for name, change := range map[string]func(*nativeEndpoint){
		"cli id":           func(e *nativeEndpoint) { e.ID = workerapi.ProviderCodex },
		"bad id":           func(e *nativeEndpoint) { e.ID = "local:Coder!" },
		"protocol":         func(e *nativeEndpoint) { e.Protocol = "ollama" },
		"no scheme":        func(e *nativeEndpoint) { e.BaseURL = "127.0.0.1:11434/v1" },
		"credentials":      func(e *nativeEndpoint) { e.BaseURL = "http://user:pass@127.0.0.1:11434/v1" },
		"query":            func(e *nativeEndpoint) { e.BaseURL = "http://127.0.0.1:11434/v1?key=x" },
		"model":            func(e *nativeEndpoint) { e.Model = "bad model" },
		"output >= window": func(e *nativeEndpoint) { e.MaxOutputTokens = e.ContextWindow },
		"timeout":          func(e *nativeEndpoint) { e.TimeoutSeconds = 4000 },
	} {
		endpoint := valid
		change(&endpoint)
		if endpoint.problem() == "" {
			t.Errorf("%s was accepted", name)
		}
	}
	// worker.json refuses an invalid or duplicate declaration at startup.
	write := func(endpoints ...nativeEndpoint) error {
		path := filepath.Join(t.TempDir(), "worker.json")
		data, _ := json.Marshal(map[string]any{"native_endpoints": endpoints})
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("ZENCHRON_WORKER_CONFIG", path)
		_, err := loadWorkerConfig()
		return err
	}
	if err := write(valid); err != nil {
		t.Fatalf("valid worker.json refused: %v", err)
	}
	if err := write(valid, valid); err == nil || !strings.Contains(err.Error(), "twice") {
		t.Fatalf("a duplicate endpoint = %v", err)
	}
	bad := valid
	bad.Protocol = "ollama"
	if err := write(bad); err == nil {
		t.Fatal("an unsupported protocol was accepted")
	}
}

// Readiness comes from the endpoint's own model list, and no endpoint means no native provider.
func TestNativeEndpointReadinessFollowsTheModelList(t *testing.T) {
	if providers, err := nativeProviders(&workerConfig{}); err != nil || len(providers) != 0 {
		t.Fatalf("a worker without declarations has native providers: %v %v", providers, err)
	}
	fixture := &endpointFixture{model: "qwen-coder"}
	server := httptest.NewServer(fixture)
	t.Cleanup(server.Close)
	providers, err := nativeProviders(&workerConfig{NativeEndpoints: []nativeEndpoint{
		declaredEndpoint(server.URL+"/v1", true)}})
	if err != nil {
		t.Fatal(err)
	}
	provider := providers["local:coder"]
	if provider.readyForRuns() {
		t.Fatal("an endpoint was ready before it was probed")
	}
	if status := provider.status(t.Context()); !status.Ready || status.SandboxedCommands {
		t.Fatalf("served model status = %+v", status)
	}
	fixture.mu.Lock()
	fixture.model = "llama3"
	fixture.mu.Unlock()
	if status := provider.status(t.Context()); status.Ready || !strings.Contains(status.Reason, "qwen-coder") ||
		provider.readyForRuns() {
		t.Fatalf("a model the endpoint no longer serves is still ready: %+v", status)
	}
	server.Close()
	if status := provider.status(t.Context()); status.Ready || !strings.Contains(status.Reason, "not reachable") {
		t.Fatalf("an unreachable endpoint = %+v", status)
	}
}

// localHarness runs the worker's run path against a declared local endpoint served by a fixture.
func localHarness(t *testing.T, toolCalling bool, answers ...string) (*runHarness, *endpointFixture) {
	t.Helper()
	harness := newRunHarness(t, "exit 0", nil)
	fixture := &endpointFixture{model: "qwen-coder", answers: answers}
	server := httptest.NewServer(fixture)
	t.Cleanup(server.Close)
	providers, err := nativeProviders(&workerConfig{NativeEndpoints: []nativeEndpoint{
		declaredEndpoint(server.URL+"/v1", toolCalling)}})
	if err != nil {
		t.Fatal(err)
	}
	provider := providers["local:coder"]
	provider.status(t.Context())
	harness.runner.providers["local:coder"] = provider
	harness.command.Profile.Provider, harness.command.Profile.Model = "local:coder", "qwen-coder"
	harness.command.Profile.Tools = []string{"code.write"}
	return harness, fixture
}

const localDone = `{"choices":[{"finish_reason":"stop","message":{"content":"Nothing to change."}}],` +
	`"usage":{"prompt_tokens":300,"completion_tokens":5}}`

func TestLocalEndpointRunsAnAttemptWithoutToolsItWasNotDeclaredFor(t *testing.T) {
	harness, fixture := localHarness(t, false, localDone)
	if err := harness.process(); err != nil {
		t.Fatalf("process run: %v", err)
	}
	result := harness.lastResult()
	if result.Status != "succeeded" || result.ProviderVersion != "openai-chat qwen-coder" ||
		result.Usage == nil || *result.Usage.InputTokens != 300 {
		t.Fatalf("local run = status %q version %q usage %+v error %q", result.Status, result.ProviderVersion,
			result.Usage, result.Error)
	}
	if _, offered := fixture.requests[0]["tools"]; offered {
		t.Fatal("tools were offered to a model the operator did not declare tool-capable")
	}
}

func TestLocalEndpointRefusesATaskBeyondItsContextWindow(t *testing.T) {
	harness, fixture := localHarness(t, false, localDone)
	harness.command.Prompt = strings.Repeat("x", 4*40000)
	if err := harness.process(); err != nil {
		t.Fatalf("process run: %v", err)
	}
	if result := harness.lastResult(); result.Status != "failed" || !strings.Contains(result.Error, "context window") ||
		len(fixture.requests) != 0 {
		t.Fatalf("oversized task = status %q error %q requests %d", result.Status, result.Error, len(fixture.requests))
	}
}

// The worker reports file-edit capability from the operator's declaration and the host sandbox, never from the model.
func TestNativeEndpointReportsFileEditCapabilityFromItsDeclaration(t *testing.T) {
	fixture := &endpointFixture{model: "qwen-coder"}
	server := httptest.NewServer(fixture)
	t.Cleanup(server.Close)
	launcher, _ := verificationLauncher(runtime.GOOS, exec.LookPath)
	for _, toolCalling := range []bool{false, true} {
		providers, err := nativeProviders(&workerConfig{NativeEndpoints: []nativeEndpoint{
			declaredEndpoint(server.URL+"/v1", toolCalling)}})
		if err != nil {
			t.Fatal(err)
		}
		status := providers["local:coder"].status(t.Context())
		if want := !toolCalling || launcher == ""; status.NoFileEdits != want {
			t.Errorf("tool calling %v, sandbox %q: no_file_edits = %v, want %v", toolCalling, launcher, status.NoFileEdits, want)
		}
	}
}

// A redirect is refused, for the probe and for a model call: the worker calls exactly the declared base URL and never
// re-sends a prompt to wherever an endpoint points it.
func TestNativeEndpointRefusesRedirects(t *testing.T) {
	var elsewhere int
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { elsewhere++ }))
	t.Cleanup(other.Close)
	redirecting := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+r.URL.Path, http.StatusPermanentRedirect)
	}))
	t.Cleanup(redirecting.Close)
	providers, err := nativeProviders(&workerConfig{NativeEndpoints: []nativeEndpoint{
		declaredEndpoint(redirecting.URL+"/v1", false)}})
	if err != nil {
		t.Fatal(err)
	}
	provider := providers["local:coder"].(*kernelProvider)
	if status := provider.status(t.Context()); status.Ready {
		t.Fatal("a redirecting endpoint was ready")
	}
	if _, err := provider.model.Complete(t.Context(), agentkernel.ProviderRequest{Binding: provider.binding,
		Messages: []agentkernel.Message{{Role: agentkernel.RoleUser, Content: "secret task"}}}); err == nil {
		t.Fatal("a redirected model call succeeded")
	}
	if elsewhere != 0 {
		t.Fatalf("the worker followed a redirect %d times", elsewhere)
	}
}
