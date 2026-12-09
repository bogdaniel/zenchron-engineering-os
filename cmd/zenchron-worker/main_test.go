package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

func TestValidateWorkerName(t *testing.T) {
	tests := []struct {
		label   string
		name    string
		wantErr string
	}{
		{label: "valid", name: "dev-machine"},
		{label: "empty", name: "", wantErr: "worker name must be between 1 and 128 bytes"},
		{label: "too long", name: strings.Repeat("a", 129), wantErr: "worker name must be between 1 and 128 bytes"},
		{label: "newline", name: "dev\nmachine", wantErr: "worker name must not contain control characters"},
		{label: "tab", name: "dev\tmachine", wantErr: "worker name must not contain control characters"},
		{label: "delete", name: "dev\x7fmachine", wantErr: "worker name must not contain control characters"},
	}
	for _, test := range tests {
		t.Run(test.label, func(t *testing.T) {
			err := validateWorkerName(test.name)
			if test.wantErr == "" {
				if err != nil {
					t.Fatalf("validateWorkerName(%q): %v", test.name, err)
				}
				return
			}
			if err == nil || err.Error() != test.wantErr {
				t.Fatalf("validateWorkerName(%q) error = %v, want %q", test.name, err, test.wantErr)
			}
		})
	}
}

func TestSendHeartbeatUsesWorkerEndpoint(t *testing.T) {
	project := discoveredProject{
		ID: "abcdef0123456789abcdef0123456789", Name: "repo", Branch: "feature/test",
		Remote: "github.com/acme/repo", Path: "/private/repo",
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut || r.URL.Path != "/api/v1/workers/0123456789abcdef0123456789abcdef/heartbeat" {
			t.Errorf("request = %s %s, want worker heartbeat PUT", r.Method, r.URL.Path)
		}
		var body struct {
			Name     string `json:"name"`
			Projects []struct {
				ID     string `json:"id"`
				Name   string `json:"name"`
				Branch string `json:"branch"`
				Remote string `json:"git_remote"`
				Path   string `json:"path"`
			} `json:"projects"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Name != "dev-machine" ||
			len(body.Projects) != 1 || body.Projects[0].ID != project.ID ||
			body.Projects[0].Name != "repo" || body.Projects[0].Branch != project.Branch ||
			body.Projects[0].Remote != project.Remote || body.Projects[0].Path != "" {
			t.Errorf("heartbeat body = %#v, decode error = %v", body, err)
		}
		_ = json.NewEncoder(w).Encode(workerapi.HeartbeatReply{SkippedProjects: []workerapi.SkippedProject{{
			ID: project.ID, Reason: workerapi.SkippedProjectRepositoryNotGranted,
		}}})
	}))
	defer server.Close()
	baseURL, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	reply, err := sendHeartbeat(context.Background(), server.Client(), baseURL,
		"0123456789abcdef0123456789abcdef", workerapi.Heartbeat{Name: "dev-machine",
			Projects: wireProjects([]discoveredProject{project}, nil)})
	if err != nil {
		t.Fatalf("sendHeartbeat: %v", err)
	}
	skipped := reply.SkippedProjects
	if len(skipped) != 1 || skipped[0].ID != project.ID || skipped[0].Reason != workerapi.SkippedProjectRepositoryNotGranted {
		t.Fatalf("skipped projects = %#v", skipped)
	}
}

func TestProviderDetectionDoesNotBlockWorkerHeartbeat(t *testing.T) {
	binDir := t.TempDir()
	if err := os.WriteFile(binDir+"/fake-cli", []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+":"+os.Getenv("PATH"))
	started := make(chan struct{})
	release := make(chan struct{})
	provider := &cliProvider{
		binary: "fake-cli", versionArgs: []string{"--version"}, readyArgs: []string{"auth"},
		isReady: func([]byte, error) bool { return true },
		confinement: func(context.Context, string) error {
			close(started)
			<-release
			return nil
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	_, done := detectProvidersAsync(ctx, map[string]*cliProvider{"fake": provider})
	var releaseOnce sync.Once
	stopDetection := func() {
		cancel()
		releaseOnce.Do(func() { close(release) })
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("provider detection did not stop after its blocked probe was released")
		}
	}
	t.Cleanup(stopDetection)
	select {
	case <-started:
	case <-done:
		t.Fatal("provider detection exited before reaching the blocked confinement probe")
	case <-time.After(5 * time.Second):
		t.Fatal("provider detection did not reach the confinement probe")
	}
	select {
	case <-done:
		t.Fatal("provider detection completed before the blocked probe was released")
	default:
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(workerapi.HeartbeatReply{})
	}))
	defer server.Close()
	baseURL, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sendHeartbeat(context.Background(), server.Client(), baseURL,
		"0123456789abcdef0123456789abcdef", workerapi.Heartbeat{ProtocolVersion: workerapi.ProtocolVersion,
			ReleaseRevision: "main-test"}); err != nil {
		t.Fatalf("heartbeat while provider detection is blocked: %v", err)
	}
	stopDetection()
}

func TestSkippedProjectsAreLoggedOnlyWhenSetChanges(t *testing.T) {
	projects := []discoveredProject{{ID: "project-1", Name: "private-repo"}}
	skipped := []workerapi.SkippedProject{{ID: "project-1", Reason: workerapi.SkippedProjectRepositoryNotGranted}}
	var output bytes.Buffer
	previous := reportSkippedProjects(&output, nil, skipped, projects)
	if got, want := output.String(), "project \"private-repo\" skipped: repository_not_granted\n"; got != want {
		t.Fatalf("first log = %q, want %q", got, want)
	}
	output.Reset()
	previous = reportSkippedProjects(&output, previous, skipped, projects)
	if output.Len() != 0 {
		t.Fatalf("unchanged skipped projects logged again: %q", output.String())
	}
	previous = reportSkippedProjects(&output, previous, nil, projects)
	if len(previous) != 0 {
		t.Fatalf("cleared skipped-project set = %#v", previous)
	}
	previous = reportSkippedProjects(&output, previous, skipped, projects)
	if output.Len() == 0 {
		t.Fatal("skipped project was not logged after the set changed and returned")
	}
}

func TestWorkerHTTPClientAddsBearerCredential(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer worker-secret-for-auth-tests-1234567890" {
			t.Errorf("Authorization = %q", r.Header.Get("Authorization"))
		}
		origin, err := url.Parse(r.Header.Get("Origin"))
		if err != nil || origin.Scheme != "http" || origin.Host != r.Host {
			t.Errorf("Origin = %q, want local server origin", r.Header.Get("Origin"))
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	request, err := http.NewRequest(http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := newWorkerHTTPClient("worker-secret-for-auth-tests-1234567890").Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		t.Fatalf("response status = %d", response.StatusCode)
	}
}

func TestWorkerHTTPClientAddsOriginForUnauthenticatedLoopback(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin, err := url.Parse(r.Header.Get("Origin"))
		if err != nil || origin.Scheme != "http" || origin.Host != r.Host {
			t.Errorf("Origin = %q, want the loopback request origin", r.Header.Get("Origin"))
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	response, err := newWorkerHTTPClient("").Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		t.Fatalf("response status = %d", response.StatusCode)
	}
}

func TestWorkerHTTPClientDoesNotForwardCredentialOnRedirect(t *testing.T) {
	targetAuthorization := make(chan string, 1)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetAuthorization <- r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer redirect.Close()
	response, err := newWorkerHTTPClient("worker-secret-for-auth-tests-1234567890").Get(redirect.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusFound {
		t.Fatalf("redirect status = %d", response.StatusCode)
	}
	select {
	case authorization := <-targetAuthorization:
		t.Fatalf("redirect target received Authorization %q", authorization)
	default:
	}
}

func TestDiscoverProjectsFindsGitCheckoutsWithoutExposingPaths(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"alpha", "beta", "plain"} {
		path := root + "/" + name
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
		if name != "plain" {
			if err := os.Mkdir(path+"/.git", 0o700); err != nil {
				t.Fatal(err)
			}
		}
	}
	projects, err := discoverProjects(root, "0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	if len(projects) != 2 || projects[0].Name != "alpha" || projects[1].Name != "beta" {
		t.Fatalf("projects = %#v", projects)
	}
	if projects[0].ID != stableID("0123456789abcdef0123456789abcdef\x00"+projects[0].Path) {
		t.Fatalf("project ID is not stable")
	}
	body, err := json.Marshal(projects)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), root) {
		t.Fatalf("heartbeat payload exposed local root: %s", body)
	}
}

func TestDiscoverProjectsAcceptsGitWorktreeFile(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(root+"/.git", []byte("gitdir: /private/git"), 0o600); err != nil {
		t.Fatal(err)
	}
	projects, err := discoverProjects(root, "0123456789abcdef0123456789abcdef")
	if err != nil || len(projects) != 1 {
		t.Fatalf("projects = %#v, error = %v", projects, err)
	}
}

func TestCurrentBranchReadsBranchFromGitMetadata(t *testing.T) {
	root := t.TempDir()
	gitDir := root + "/.git"
	if err := os.Mkdir(gitDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(gitDir+"/HEAD", []byte("ref: refs/heads/feature/live-status\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if branch := currentBranch(root); branch != "feature/live-status" {
		t.Fatalf("currentBranch() = %q, want feature/live-status", branch)
	}
}

func TestCurrentBranchReadsWorktreeMetadataAndHidesExternalPointers(t *testing.T) {
	root := t.TempDir()
	checkout := root + "/checkout"
	gitDir := root + "/.git/worktrees/checkout"
	if err := os.MkdirAll(checkout, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(gitDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(checkout+"/.git", []byte("gitdir: ../.git/worktrees/checkout\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(gitDir+"/HEAD", []byte("ref: refs/heads/review/one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if branch := currentBranch(checkout); branch != "review/one" {
		t.Fatalf("worktree currentBranch() = %q, want review/one", branch)
	}
	if err := os.WriteFile(checkout+"/.git", []byte("gitdir: /private/elsewhere\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if branch := currentBranch(checkout); branch != "Unknown" {
		t.Fatalf("external gitdir currentBranch() = %q, want Unknown", branch)
	}
}

// #703: the heartbeat says, per checkout, whether this worker has verify commands for its repository.
func TestHeartbeatReportsVerificationSetup(t *testing.T) {
	config := &workerConfig{Repositories: map[string]repositoryConfig{"github.com/acme/shop": {Verify: [][]string{{"go", "test", "./..."}}}}}
	wire := wireProjects([]discoveredProject{{ID: "a", Remote: "github.com/acme/shop"}, {ID: "b", Remote: "github.com/acme/other"}}, config)
	if wire[0].Verification != workerapi.VerificationSetupConfigured || wire[1].Verification != workerapi.VerificationSetupMissing {
		t.Fatalf("verification setup = %q, %q", wire[0].Verification, wire[1].Verification)
	}
}
